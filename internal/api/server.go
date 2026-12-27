package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"time"

	"webradio-station-manager/internal/logo"
	"webradio-station-manager/internal/meta"
	"webradio-station-manager/internal/playlist"
	"webradio-station-manager/internal/radio"
)

const (
	maxStationsBodyBytes = 1 << 20   // 1 MiB
	maxLogoBodyBytes     = 512 << 10 // 512 KiB
	maxMultipartMemBytes = 2 << 20   // 2 MiB
	defaultExportName    = "fusionbeat_playlist.csv"
)

// Config configures the HTTP API and SPA server.
type Config struct {
	Radio            radio.RadioClient
	Staging          *radio.MockRadioClient
	SettingsPath     string
	YobbRadioEnabled bool
	Meta             *meta.Manager
	Logo          *logo.Manager
	RadioBrowser  *meta.RadioBrowserClient
	MyOnlineRadio *meta.MyOnlineRadioClient
	StaticFS      fs.FS
	Version       string
	Logger        *slog.Logger
	StartedAt     time.Time
}

// Server exposes the REST API and embedded frontend SPA.
type Server struct {
	radio         radio.RadioClient
	staging       *radio.MockRadioClient
	sync          *syncCoordinator
	meta          *meta.Manager
	logo          *logo.Manager
	radioBrowser  *meta.RadioBrowserClient
	myOnlineRadio *meta.MyOnlineRadioClient
	staticFS      fs.FS
	version       string
	logger        *slog.Logger
	startedAt     time.Time
	mux           *http.ServeMux
}

// NewServer constructs an HTTP handler wired to the given RadioClient and SPA filesystem.
func NewServer(cfg Config) (*Server, error) {
	if cfg.Radio == nil {
		return nil, errors.New("api server requires a RadioClient")
	}
	if cfg.Version == "" {
		cfg.Version = "1.0.0-dev"
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.StartedAt.IsZero() {
		cfg.StartedAt = time.Now().UTC()
	}

	if cfg.Meta == nil {
		cfg.Meta = meta.NewManager(meta.DefaultConfig())
	}
	if cfg.RadioBrowser == nil {
		cfg.RadioBrowser = meta.NewRadioBrowserClient(meta.DefaultConfig())
	}
	if cfg.MyOnlineRadio == nil {
		cfg.MyOnlineRadio = meta.NewMyOnlineRadioClient(meta.DefaultConfig())
	}
	if cfg.Logo == nil {
		cfg.Logo = logo.NewManager(cfg.Radio, logo.Config{
			MyOnlineRadio:   cfg.MyOnlineRadio,
			TuneInSearchURL: logo.DefaultTuneInSearchURL,
			ImageSearchURL:  logo.DefaultImageSearchURL,
		})
	}

	staging := cfg.Staging
	if staging == nil {
		if m, ok := cfg.Radio.(*radio.MockRadioClient); ok {
			staging = m
		}
	}

	s := &Server{
		radio:         cfg.Radio,
		staging:       staging,
		sync:          newSyncCoordinator(cfg.SettingsPath, cfg.YobbRadioEnabled, cfg.Logger),
		meta:          cfg.Meta,
		logo:          cfg.Logo,
		radioBrowser:  cfg.RadioBrowser,
		myOnlineRadio: cfg.MyOnlineRadio,
		staticFS:      cfg.StaticFS,
		version:       cfg.Version,
		logger:        cfg.Logger,
		startedAt:     cfg.StartedAt,
		mux:           http.NewServeMux(),
	}
	s.routes()
	return s, nil
}

// Close stops background jobs owned by the API server.
func (s *Server) Close() {
	if s.sync != nil {
		s.sync.shutdown()
	}
	if s.meta != nil {
		s.meta.Shutdown()
	}
	if s.logo != nil {
		s.logo.Shutdown()
	}
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /api/health", s.handleHealth)
	s.mux.HandleFunc("GET /api/settings", s.handleGetSettings)
	s.mux.HandleFunc("PUT /api/settings", s.handlePutSettings)
	s.mux.HandleFunc("GET /api/radio/status", s.handleRadioStatus)
	s.mux.HandleFunc("POST /api/radio/test", s.handleRadioTest)
	s.mux.HandleFunc("POST /api/radio/read", s.handleRadioReadSync)
	s.mux.HandleFunc("POST /api/radio/write", s.handleRadioWriteSync)
	s.mux.HandleFunc("GET /api/radio/sync/current", s.handleGetCurrentSyncJob)
	s.mux.HandleFunc("GET /api/radio/sync/{id}", s.handleGetSyncJob)
	s.mux.HandleFunc("GET /api/radio/sync/{id}/events", s.handleSyncJobEvents)
	s.mux.HandleFunc("GET /api/radio/stations", s.handleGetStations)
	s.mux.HandleFunc("PUT /api/radio/stations", s.handlePutStations)
	s.mux.HandleFunc("POST /api/playlist/import", s.handlePlaylistImport)
	s.mux.HandleFunc("POST /api/playlist/merge", s.handlePlaylistMerge)
	s.mux.HandleFunc("POST /api/playlist/export", s.handlePlaylistExport)
	s.mux.HandleFunc("POST /api/playlist/validate", s.handlePlaylistValidate)
	s.mux.HandleFunc("GET /api/radio/logos", s.handleListLogos)
	s.mux.HandleFunc("GET /api/radio/logos/{name}", s.handleGetLogo)
	s.mux.HandleFunc("PUT /api/radio/logos/{name}", s.handlePutLogo)
	s.mux.HandleFunc("DELETE /api/radio/logos/{name}", s.handleDeleteLogo)
	s.mux.HandleFunc("GET /api/logos/options", s.handleGetLogoOptions)
	s.mux.HandleFunc("PUT /api/logos/options", s.handlePutLogoOptions)
	s.mux.HandleFunc("GET /api/logos/map", s.handleGetLogoMap)
	s.mux.HandleFunc("POST /api/logos/candidates", s.handleLogoCandidates)
	s.mux.HandleFunc("POST /api/logos/upload", s.handleUploadLogo)
	s.mux.HandleFunc("POST /api/logos/from-url", s.handleImportLogoFromURL)
	s.mux.HandleFunc("POST /api/logos/preview", s.handlePreviewLogo)
	s.mux.HandleFunc("DELETE /api/logos/station", s.handleDeleteStationLogo)
	s.mux.HandleFunc("POST /api/logos/jobs", s.handleStartLogoJob)
	s.mux.HandleFunc("GET /api/logos/jobs/current", s.handleGetCurrentLogoJob)
	s.mux.HandleFunc("GET /api/logos/jobs/{id}", s.handleGetLogoJob)
	s.mux.HandleFunc("GET /api/logos/jobs/{id}/events", s.handleLogoJobEvents)
	s.mux.HandleFunc("POST /api/logos/jobs/{id}/cancel", s.handleCancelLogoJob)
	s.mux.HandleFunc("POST /api/meta/jobs", s.handleStartMetaJob)
	s.mux.HandleFunc("GET /api/meta/jobs/current", s.handleGetCurrentMetaJob)
	s.mux.HandleFunc("GET /api/meta/jobs/{id}", s.handleGetMetaJob)
	s.mux.HandleFunc("GET /api/meta/jobs/{id}/events", s.handleMetaJobEvents)
	s.mux.HandleFunc("POST /api/meta/jobs/{id}/cancel", s.handleCancelMetaJob)
	s.mux.HandleFunc("GET /api/search/radiobrowser", s.handleSearchRadioBrowser)
	s.mux.HandleFunc("GET /api/search/myonlineradio", s.handleSearchMyOnlineRadio)
	s.mux.HandleFunc("GET /api/search/myonlineradio/countries", s.handleMyOnlineRadioCountries)
	s.mux.HandleFunc("/api/", s.handleAPINotFound)
	s.mux.HandleFunc("/", s.handleSPA)
}

type healthResponse struct {
	Status           string  `json:"status"`
	Version          string  `json:"version"`
	RadioMode        string  `json:"radioMode"`
	YobbRadioEnabled bool    `json:"yobbradioEnabled"`
	Connected        bool    `json:"connected"`
	UptimeSeconds    float64 `json:"uptimeSeconds"`
	Timestamp        string  `json:"timestamp"`
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	status, err := s.radio.Status(r.Context())
	if err != nil {
		s.logger.Error("health check failed to query radio status", "error", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"status":        "degraded",
			"version":       s.version,
			"connected":     false,
			"error":         err.Error(),
			"uptimeSeconds": time.Since(s.startedAt).Seconds(),
			"timestamp":     time.Now().UTC().Format(time.RFC3339),
		})
		return
	}

	writeJSON(w, http.StatusOK, healthResponse{
		Status:           "ok",
		Version:          s.version,
		RadioMode:        s.sync.getSettings().RadioMode,
		YobbRadioEnabled: s.sync.isYobbRadioEnabled(),
		Connected:        status.Connected,
		UptimeSeconds:    time.Since(s.startedAt).Seconds(),
		Timestamp:        time.Now().UTC().Format(time.RFC3339),
	})
}

func (s *Server) handleRadioStatus(w http.ResponseWriter, r *http.Request) {
	status, err := s.radio.Status(r.Context())
	if err != nil {
		s.writeRadioError(w, "get radio status", err)
		return
	}
	cfg := s.sync.getSettings()
	switch cfg.RadioMode {
	case radio.ModeFusionBeat:
		status.Mode = radio.ModeFusionBeat
		status.Target = cfg.RadioIP
		if last := s.sync.getLastStatus(); last != nil {
			status.Connected = last.Connected
			status.Playing = last.Playing
			status.Paused = last.Paused
			status.StationManager = last.StationManager
			status.StationName = last.StationName
			status.PlaylistRevision = last.PlaylistRevision
			status.LogoRevision = last.LogoRevision
			status.Storage = last.Storage
			status.Error = last.Error
		} else {
			status.Connected = false
		}
	case radio.ModeYobbRadio:
		status.Mode = radio.ModeYobbRadio
		status.Target = cfg.RadioIP
		status.Connected = false
		status.Error = radio.ErrNotImplemented.Error()
	default:
		status.Mode = radio.ModeLocal
	}
	writeJSON(w, http.StatusOK, status)
}

type stationsPayload struct {
	Stations []radio.Station `json:"stations"`
	Count    int             `json:"count"`
}

func (s *Server) handleGetStations(w http.ResponseWriter, r *http.Request) {
	stations, err := s.radio.ReadStations(r.Context())
	if err != nil {
		s.writeRadioError(w, "read stations", err)
		return
	}
	writeJSON(w, http.StatusOK, stationsPayload{
		Stations: stations,
		Count:    len(stations),
	})
}

func (s *Server) handlePutStations(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxStationsBodyBytes)
	defer r.Body.Close()

	var payload struct {
		Stations []radio.Station `json:"stations"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&payload); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid stations payload: "+err.Error())
		return
	}
	if payload.Stations == nil {
		writeJSONError(w, http.StatusBadRequest, "stations array is required")
		return
	}
	if issues, ok := playlist.ValidateStations(payload.Stations); !ok {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"error":  (&playlist.ValidationError{Issues: issues}).Error(),
			"issues": issues,
		})
		return
	}

	if err := s.radio.WriteStations(r.Context(), payload.Stations); err != nil {
		s.writeRadioError(w, "write stations", err)
		return
	}
	writeJSON(w, http.StatusOK, stationsPayload{
		Stations: payload.Stations,
		Count:    len(payload.Stations),
	})
}

func (s *Server) handlePlaylistImport(w http.ResponseWriter, r *http.Request) {
	content, err := readPlaylistContent(w, r)
	if err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			writeJSONError(w, http.StatusRequestEntityTooLarge, "file size exceeds the 1 MiB limit")
			return
		}
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	result, err := playlist.Parse(content)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	strict := strings.EqualFold(r.URL.Query().Get("strict"), "true") || r.URL.Query().Get("strict") == "1"
	if strict && !result.Valid {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"error":        (&playlist.ValidationError{Issues: result.Issues}).Error(),
			"stations":     result.Stations,
			"hasV3Header":  result.HasV3Header,
			"schemaHeader": result.SchemaHeader,
			"issues":       result.Issues,
			"valid":        false,
			"rowCount":     result.RowCount,
		})
		return
	}

	writeJSON(w, http.StatusOK, result)
}

type mergeResponse struct {
	Stations   []radio.Station          `json:"stations"`
	Added      int                      `json:"added"`
	Skipped    int                      `json:"skipped"`
	Updated    int                      `json:"updated"`
	Duplicates []playlist.DuplicateInfo `json:"duplicates"`
	Issues     []playlist.ValidationIssue `json:"issues"`
	Valid      bool                     `json:"valid"`
	RowCount   int                      `json:"rowCount"`
}

func (s *Server) handlePlaylistMerge(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxStationsBodyBytes*2)
	defer r.Body.Close()

	var (
		existing []radio.Station
		incoming []radio.Station
		strategy playlist.MergeStrategy
		issues   []playlist.ValidationIssue
	)

	ct := r.Header.Get("Content-Type")
	if strings.HasPrefix(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(maxMultipartMemBytes); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid multipart request: "+err.Error())
			return
		}
		strategy = playlist.MergeStrategy(strings.TrimSpace(r.FormValue("strategy")))
		if rawExisting := strings.TrimSpace(r.FormValue("existing")); rawExisting != "" {
			if err := json.Unmarshal([]byte(rawExisting), &existing); err != nil {
				writeJSONError(w, http.StatusBadRequest, "invalid existing JSON field: "+err.Error())
				return
			}
		}
		file, _, err := r.FormFile("file")
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "missing 'file' field for merge")
			return
		}
		defer file.Close()
		data, err := io.ReadAll(io.LimitReader(file, maxStationsBodyBytes+1))
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "failed to read file")
			return
		}
		if len(data) > maxStationsBodyBytes {
			writeJSONError(w, http.StatusRequestEntityTooLarge, "file size exceeds the 1 MiB limit")
			return
		}
		parsed, err := playlist.Parse(string(data))
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		incoming = parsed.Stations
		issues = append(issues, parsed.Issues...)
	} else {
		var req struct {
			Existing []radio.Station        `json:"existing"`
			Content  string                 `json:"content"`
			Stations []radio.Station        `json:"stations"`
			Strategy playlist.MergeStrategy `json:"strategy"`
		}
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid merge payload: "+err.Error())
			return
		}
		existing = req.Existing
		strategy = req.Strategy
		switch {
		case req.Content != "":
			parsed, err := playlist.Parse(req.Content)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, err.Error())
				return
			}
			incoming = parsed.Stations
			issues = append(issues, parsed.Issues...)
		case req.Stations != nil:
			incoming = req.Stations
		default:
			writeJSONError(w, http.StatusBadRequest, "content or stations field is required")
			return
		}
	}

	merged := playlist.Merge(existing, incoming, strategy)
	mergedIssues, valid := playlist.ValidateStations(merged.Stations)
	// Preserve any parse-level warnings/errors (like extra_columns_ignored) while avoiding duplicates on valid fields.
	allIssues := make([]playlist.ValidationIssue, 0, len(issues)+len(mergedIssues))
	for _, it := range issues {
		if it.Severity == playlist.SeverityWarning || it.Row == -1 {
			allIssues = append(allIssues, it)
		}
	}
	allIssues = append(allIssues, mergedIssues...)

	writeJSON(w, http.StatusOK, mergeResponse{
		Stations:   merged.Stations,
		Added:      merged.Added,
		Skipped:    merged.Skipped,
		Updated:    merged.Updated,
		Duplicates: merged.Duplicates,
		Issues:     allIssues,
		Valid:      valid,
		RowCount:   len(merged.Stations),
	})
}

func (s *Server) handlePlaylistExport(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxStationsBodyBytes)
	defer r.Body.Close()

	var req struct {
		Stations []radio.Station `json:"stations"`
		Filename string          `json:"filename"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid export payload: "+err.Error())
		return
	}
	if req.Stations == nil {
		writeJSONError(w, http.StatusBadRequest, "stations array is required")
		return
	}

	tsv, err := playlist.Serialize(req.Stations)
	if err != nil {
		var vErr *playlist.ValidationError
		if errors.As(err, &vErr) {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
				"error":  vErr.Error(),
				"issues": vErr.Issues,
			})
			return
		}
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	filename := sanitizeDownloadFilename(req.Filename)
	w.Header().Set("Content-Type", "text/tab-separated-values; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, tsv)
}

func (s *Server) handlePlaylistValidate(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxStationsBodyBytes)
	defer r.Body.Close()

	var req struct {
		Stations []radio.Station `json:"stations"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid validate payload: "+err.Error())
		return
	}
	if req.Stations == nil {
		writeJSONError(w, http.StatusBadRequest, "stations array is required")
		return
	}

	issues, valid := playlist.ValidateStations(req.Stations)
	writeJSON(w, http.StatusOK, map[string]any{
		"valid":  valid,
		"issues": issues,
	})
}

func readPlaylistContent(w http.ResponseWriter, r *http.Request) (string, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxStationsBodyBytes+64*1024)
	defer r.Body.Close()

	ct := r.Header.Get("Content-Type")
	switch {
	case strings.HasPrefix(ct, "multipart/form-data"):
		if err := r.ParseMultipartForm(maxMultipartMemBytes); err != nil {
			return "", fmt.Errorf("invalid multipart request: %w", err)
		}
		file, _, err := r.FormFile("file")
		if err != nil {
			return "", errors.New("missing 'file' field for import")
		}
		defer file.Close()
		data, err := io.ReadAll(io.LimitReader(file, maxStationsBodyBytes+1))
		if err != nil {
			return "", errors.New("failed to read file")
		}
		if len(data) > maxStationsBodyBytes {
			return "", &http.MaxBytesError{Limit: maxStationsBodyBytes}
		}
		return string(data), nil

	case strings.HasPrefix(ct, "application/json"):
		var req struct {
			Content string `json:"content"`
		}
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			return "", fmt.Errorf("invalid import JSON payload: %w", err)
		}
		return req.Content, nil

	default:
		data, err := io.ReadAll(r.Body)
		if err != nil {
			return "", err
		}
		return string(data), nil
	}
}

func sanitizeDownloadFilename(name string) string {
	base := path.Base(strings.ReplaceAll(strings.TrimSpace(name), "\\", "/"))
	if base == "" || base == "." || base == ".." || base == "/" {
		return defaultExportName
	}
	var b strings.Builder
	for i := 0; i < len(base); i++ {
		c := base[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' {
			b.WriteByte(c)
		}
	}
	cleaned := strings.Trim(b.String(), ".")
	if cleaned == "" {
		return defaultExportName
	}
	if !strings.HasSuffix(strings.ToLower(cleaned), ".csv") && !strings.HasSuffix(strings.ToLower(cleaned), ".tsv") {
		cleaned += ".csv"
	}
	return cleaned
}

func (s *Server) handleListLogos(w http.ResponseWriter, r *http.Request) {
	logos, err := s.radio.ListLogos(r.Context())
	if err != nil {
		s.writeRadioError(w, "list logos", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"logos": logos,
		"count": len(logos),
	})
}

func (s *Server) handleGetLogo(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	data, contentType, err := s.radio.ReadLogo(r.Context(), name)
	if err != nil {
		s.writeRadioError(w, "read logo", err)
		return
	}
	if name == logo.MapFilename {
		contentType = "text/csv; charset=utf-8"
	} else if strings.HasSuffix(strings.ToLower(name), ".png") {
		contentType = "image/png"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) handlePutLogo(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	r.Body = http.MaxBytesReader(w, r.Body, maxLogoBodyBytes)
	defer r.Body.Close()

	data, err := io.ReadAll(r.Body)
	if err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			writeJSONError(w, http.StatusRequestEntityTooLarge, "logo exceeds maximum size (512 KiB)")
			return
		}
		writeJSONError(w, http.StatusBadRequest, "failed to read logo body")
		return
	}
	if len(data) == 0 {
		writeJSONError(w, http.StatusBadRequest, "logo body must not be empty")
		return
	}
	if err := s.radio.WriteLogo(r.Context(), name, data); err != nil {
		s.writeRadioError(w, "write logo", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"name": name,
		"size": len(data),
	})
}

func (s *Server) handleDeleteLogo(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := s.radio.DeleteLogo(r.Context(), name); err != nil {
		s.writeRadioError(w, "delete logo", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"deleted": name,
	})
}

func (s *Server) handleAPINotFound(w http.ResponseWriter, _ *http.Request) {
	writeJSONError(w, http.StatusNotFound, "api endpoint not found")
}

func (s *Server) handleSPA(w http.ResponseWriter, r *http.Request) {
	if s.staticFS == nil {
		http.Error(w, "frontend assets not embedded", http.StatusNotFound)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	cleaned := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if cleaned == "" {
		cleaned = "index.html"
	}

	if info, err := fs.Stat(s.staticFS, cleaned); err == nil && !info.IsDir() {
		http.FileServerFS(s.staticFS).ServeHTTP(w, r)
		return
	}

	// SPA fallback: return index.html for client-side routes without file extensions.
	if path.Ext(cleaned) != "" {
		http.NotFound(w, r)
		return
	}

	index, err := fs.ReadFile(s.staticFS, "index.html")
	if err != nil {
		s.logger.Error("missing embedded index.html", "error", err)
		http.Error(w, "index.html not found", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(index)
}

func (s *Server) writeRadioError(w http.ResponseWriter, action string, err error) {
	switch {
	case errors.Is(err, radio.ErrInvalidName), errors.Is(err, radio.ErrBadRequest):
		writeJSONError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, radio.ErrNotFound):
		writeJSONError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, radio.ErrForbidden):
		writeJSONError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, radio.ErrInsufficientStorage):
		writeJSONError(w, http.StatusInsufficientStorage, err.Error())
	case errors.Is(err, radio.ErrPayloadTooLarge):
		writeJSONError(w, http.StatusRequestEntityTooLarge, err.Error())
	case errors.Is(err, radio.ErrServiceUnavailable):
		writeJSONError(w, http.StatusServiceUnavailable, err.Error())
	default:
		s.logger.Error("radio client error", "action", action, "error", err)
		writeJSONError(w, http.StatusInternalServerError, "internal radio error")
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeJSONError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{
		"error": message,
	})
}
