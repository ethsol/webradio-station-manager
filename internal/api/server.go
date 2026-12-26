package api

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"time"

	"fusionbeat-web-manager/internal/radio"
)

const (
	maxStationsBodyBytes = 1 << 20   // 1 MiB
	maxLogoBodyBytes     = 512 << 10 // 512 KiB
)

// Config configures the HTTP API and SPA server.
type Config struct {
	Radio     radio.RadioClient
	StaticFS  fs.FS
	Version   string
	Logger    *slog.Logger
	StartedAt time.Time
}

// Server exposes the REST API and embedded frontend SPA.
type Server struct {
	radio     radio.RadioClient
	staticFS  fs.FS
	version   string
	logger    *slog.Logger
	startedAt time.Time
	mux       *http.ServeMux
}

// NewServer constructs an HTTP handler wired to the given RadioClient and SPA filesystem.
func NewServer(cfg Config) (*Server, error) {
	if cfg.Radio == nil {
		return nil, errors.New("api server requires a RadioClient")
	}
	if cfg.Version == "" {
		cfg.Version = "0.1.0-dev"
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.StartedAt.IsZero() {
		cfg.StartedAt = time.Now().UTC()
	}

	s := &Server{
		radio:     cfg.Radio,
		staticFS:  cfg.StaticFS,
		version:   cfg.Version,
		logger:    cfg.Logger,
		startedAt: cfg.StartedAt,
		mux:       http.NewServeMux(),
	}
	s.routes()
	return s, nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /api/health", s.handleHealth)
	s.mux.HandleFunc("GET /api/radio/status", s.handleRadioStatus)
	s.mux.HandleFunc("GET /api/radio/stations", s.handleGetStations)
	s.mux.HandleFunc("PUT /api/radio/stations", s.handlePutStations)
	s.mux.HandleFunc("GET /api/radio/logos", s.handleListLogos)
	s.mux.HandleFunc("GET /api/radio/logos/{name}", s.handleGetLogo)
	s.mux.HandleFunc("PUT /api/radio/logos/{name}", s.handlePutLogo)
	s.mux.HandleFunc("DELETE /api/radio/logos/{name}", s.handleDeleteLogo)
	s.mux.HandleFunc("/api/", s.handleAPINotFound)
	s.mux.HandleFunc("/", s.handleSPA)
}

type healthResponse struct {
	Status        string  `json:"status"`
	Version       string  `json:"version"`
	RadioMode     string  `json:"radioMode"`
	Connected     bool    `json:"connected"`
	UptimeSeconds float64 `json:"uptimeSeconds"`
	Timestamp     string  `json:"timestamp"`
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
		Status:        "ok",
		Version:       s.version,
		RadioMode:     status.Mode,
		Connected:     status.Connected,
		UptimeSeconds: time.Since(s.startedAt).Seconds(),
		Timestamp:     time.Now().UTC().Format(time.RFC3339),
	})
}

func (s *Server) handleRadioStatus(w http.ResponseWriter, r *http.Request) {
	status, err := s.radio.Status(r.Context())
	if err != nil {
		s.writeRadioError(w, "get radio status", err)
		return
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

	if err := s.radio.WriteStations(r.Context(), payload.Stations); err != nil {
		s.writeRadioError(w, "write stations", err)
		return
	}
	writeJSON(w, http.StatusOK, stationsPayload{
		Stations: payload.Stations,
		Count:    len(payload.Stations),
	})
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
	w.Header().Set("Content-Type", contentType)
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
	case errors.Is(err, radio.ErrInvalidName):
		writeJSONError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, radio.ErrNotFound):
		writeJSONError(w, http.StatusNotFound, err.Error())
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
