package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"webradio-station-manager/internal/logo"
	"webradio-station-manager/internal/radio"
)

const maxLogoUploadBytes = 4 * 1024 * 1024 // 4 MiB upload ceiling before conversion to <=256 KiB PNG

type logoLimitsResponse struct {
	MaxDimension        int `json:"maxDimension"`
	ArtworkDimension    int `json:"artworkDimension"`
	MaxFileBytes        int `json:"maxFileBytes"`
	MaxFilenameLen      int `json:"maxFilenameLen"`
	MaxStationNameBytes int `json:"maxStationNameBytes"`
	MaxMapEntries       int `json:"maxMapEntries"`
	MaxUploadBytes      int `json:"maxUploadBytes"`
}

func currentLogoLimits() logoLimitsResponse {
	return logoLimitsResponse{
		MaxDimension:        logo.MaxSourceDimension,
		ArtworkDimension:    logo.ArtworkDimension,
		MaxFileBytes:        logo.MaxLogoFileBytes,
		MaxFilenameLen:      logo.MaxFilenameLen,
		MaxStationNameBytes: logo.MaxStationNameBytes,
		MaxMapEntries:       logo.MaxMapEntries,
		MaxUploadBytes:      maxLogoUploadBytes,
	}
}

func (s *Server) handleGetLogoOptions(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"options": s.logo.GetOptions(),
		"limits":  currentLogoLimits(),
	})
}

func (s *Server) handlePutLogoOptions(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	defer r.Body.Close()

	var opts logo.Options
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&opts); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid logo options JSON: "+err.Error())
		return
	}
	saved, err := s.logo.SetOptions(opts)
	if err != nil {
		s.writeLogoError(w, "save logo options", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"options": saved,
		"limits":  currentLogoLimits(),
	})
}

func (s *Server) handleGetLogoMap(w http.ResponseWriter, r *http.Request) {
	entries, err := s.logo.ReadMap(r.Context())
	if err != nil {
		s.writeRadioError(w, "read logo map", err)
		return
	}
	files, err := s.radio.ListLogos(r.Context())
	if err != nil {
		s.writeRadioError(w, "list logos", err)
		return
	}
	filtered := make([]radio.LogoInfo, 0, len(files))
	for _, f := range files {
		if f.Name == logo.MapFilename {
			continue
		}
		filtered = append(filtered, f)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"entries": entries,
		"files":   filtered,
		"count":   len(entries),
	})
}

func (s *Server) handleLogoCandidates(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 32*1024)
	defer r.Body.Close()

	var req struct {
		Name       string `json:"name"`
		URL        string `json:"url"`
		MetaSource string `json:"metaSource,omitempty"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	if strings.TrimSpace(req.Name) == "" && strings.TrimSpace(req.URL) == "" {
		writeJSONError(w, http.StatusBadRequest, "station name or stream URL is required")
		return
	}

	searchCtx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	cands := s.logo.FindCandidatesWithMeta(searchCtx, req.Name, req.URL, req.MetaSource)
	timedOut := errors.Is(searchCtx.Err(), context.DeadlineExceeded)
	writeJSON(w, http.StatusOK, map[string]any{
		"candidates": cands,
		"count":      len(cands),
		"timedOut":   timedOut,
	})
}

func (s *Server) handleUploadLogo(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxLogoUploadBytes+128*1024)
	defer r.Body.Close()

	if err := r.ParseMultipartForm(2 << 20); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			writeJSONError(w, http.StatusRequestEntityTooLarge, "uploaded image exceeds the 4 MiB limit")
			return
		}
		writeJSONError(w, http.StatusBadRequest, "invalid multipart request: "+err.Error())
		return
	}

	stationName := strings.TrimSpace(r.FormValue("stationName"))
	if stationName == "" {
		writeJSONError(w, http.StatusBadRequest, "stationName field is required")
		return
	}

	opts, err := s.parseMultipartLogoOptions(r)
	if err != nil {
		s.writeLogoError(w, "parse logo options", err)
		return
	}

	file, _, err := r.FormFile("file")
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "missing 'file' field")
		return
	}
	defer file.Close()

	raw, err := io.ReadAll(io.LimitReader(file, maxLogoUploadBytes+1))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "failed to read image file")
		return
	}
	if len(raw) > maxLogoUploadBytes {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "uploaded image exceeds the 4 MiB limit")
		return
	}

	result, err := s.logo.SaveStationLogo(r.Context(), stationName, raw, opts, logo.SourceUpload, "")
	if err != nil {
		s.writeLogoError(w, "upload station logo", err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleImportLogoFromURL(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 32*1024)
	defer r.Body.Close()

	var req struct {
		StationName string        `json:"stationName"`
		ImageURL    string        `json:"imageUrl"`
		Options     *logo.Options `json:"options,omitempty"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON request: "+err.Error())
		return
	}
	opts, err := s.logo.ResolveOptions(req.Options)
	if err != nil {
		s.writeLogoError(w, "resolve logo options", err)
		return
	}
	result, err := s.logo.ImportFromURL(r.Context(), req.StationName, req.ImageURL, opts)
	if err != nil {
		s.writeLogoError(w, "import logo from url", err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handlePreviewLogo(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxLogoUploadBytes+128*1024)
	defer r.Body.Close()

	if err := r.ParseMultipartForm(2 << 20); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			writeJSONError(w, http.StatusRequestEntityTooLarge, "image exceeds the 4 MiB limit")
			return
		}
		writeJSONError(w, http.StatusBadRequest, "invalid multipart request: "+err.Error())
		return
	}

	opts, err := s.parseMultipartLogoOptions(r)
	if err != nil {
		s.writeLogoError(w, "parse preview options", err)
		return
	}

	file, _, err := r.FormFile("file")
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "missing 'file' field")
		return
	}
	defer file.Close()

	raw, err := io.ReadAll(io.LimitReader(file, maxLogoUploadBytes+1))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "failed to read image file")
		return
	}
	if len(raw) > maxLogoUploadBytes {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "image exceeds the 4 MiB limit")
		return
	}

	proc, err := logo.Process(raw, opts)
	if err != nil {
		s.writeLogoError(w, "preview logo", err)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Logo-Width", strconv.Itoa(proc.Width))
	w.Header().Set("X-Logo-Height", strconv.Itoa(proc.Height))
	w.Header().Set("X-Logo-Size", strconv.Itoa(proc.SizeBytes))
	w.Header().Set("X-Logo-Color-Mode", string(proc.ColorMode))
	w.Header().Set("X-Logo-Palette-Colors", strconv.Itoa(proc.PaletteColors))
	w.Header().Set("X-Logo-Source-Format", proc.SourceFormat)
	w.Header().Set("X-Logo-Source-Size", fmt.Sprintf("%dx%d", proc.SourceWidth, proc.SourceHeight))
	if proc.Adjusted {
		w.Header().Set("X-Logo-Adjusted", "1")
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(proc.Data)
}

func (s *Server) handleDeleteStationLogo(w http.ResponseWriter, r *http.Request) {
	stationName := strings.TrimSpace(r.URL.Query().Get("name"))
	if stationName == "" {
		writeJSONError(w, http.StatusBadRequest, "name parameter is required")
		return
	}
	removedFile, deletedDisk, err := s.logo.DeleteStationLogo(r.Context(), stationName)
	if err != nil {
		s.writeLogoError(w, "delete station logo", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"stationName":     stationName,
		"removedFilename": removedFile,
		"deletedFile":     deletedDisk,
	})
}

func (s *Server) handleStartLogoJob(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxStationsBodyBytes)
	defer r.Body.Close()

	var req logo.StartJobRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid logo job request: "+err.Error())
		return
	}
	snap, err := s.logo.StartJob(req)
	if err != nil {
		s.writeLogoError(w, "start logo job", err)
		return
	}
	writeJSON(w, http.StatusAccepted, snap)
}

func (s *Server) handleGetCurrentLogoJob(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"job": s.logo.LatestSnapshot(),
	})
}

func (s *Server) handleGetLogoJob(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	snap, ok := s.logo.Snapshot(id)
	if !ok {
		writeJSONError(w, http.StatusNotFound, logo.ErrJobNotFound.Error())
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleCancelLogoJob(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.logo.Cancel(id); err != nil {
		s.writeLogoError(w, "cancel logo job", err)
		return
	}
	snap, _ := s.logo.Snapshot(id)
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleLogoJobEvents(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSONError(w, http.StatusInternalServerError, "SSE streaming is not supported")
		return
	}

	ch, unsub, err := s.logo.Subscribe(id)
	if err != nil {
		s.writeLogoError(w, "subscribe logo job", err)
		return
	}
	defer unsub()

	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	keepalive := time.NewTicker(15 * time.Second)
	defer keepalive.Stop()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case <-keepalive.C:
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case snap, open := <-ch:
			if !open {
				return
			}
			payload, err := json.Marshal(snap)
			if err != nil {
				continue
			}
			if _, err := fmt.Fprintf(w, "event: snapshot\ndata: %s\n\n", payload); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (s *Server) parseMultipartLogoOptions(r *http.Request) (logo.Options, error) {
	base := s.logo.GetOptions()
	if raw := strings.TrimSpace(r.FormValue("options")); raw != "" {
		var parsed logo.Options
		if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
			return logo.Options{}, fmt.Errorf("%w: invalid options JSON", logo.ErrInvalidOptions)
		}
		parsed = parsed.Normalize()
		if err := parsed.Validate(); err != nil {
			return logo.Options{}, err
		}
		return parsed, nil
	}
	return logo.ParseOptionsQuery(func(key string) string {
		if v := r.FormValue(key); v != "" {
			return v
		}
		return r.URL.Query().Get(key)
	}, base)
}

func (s *Server) writeLogoError(w http.ResponseWriter, action string, err error) {
	switch {
	case errors.Is(err, logo.ErrJobAlreadyRunning):
		writeJSONError(w, http.StatusConflict, err.Error())
	case errors.Is(err, logo.ErrJobNotFound), errors.Is(err, logo.ErrNotFound), errors.Is(err, radio.ErrNotFound):
		writeJSONError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, logo.ErrInvalidOptions),
		errors.Is(err, logo.ErrInvalidURL),
		errors.Is(err, logo.ErrInvalidFilename),
		errors.Is(err, logo.ErrInvalidJobRequest),
		errors.Is(err, logo.ErrUnsupportedFormat),
		errors.Is(err, radio.ErrInvalidName):
		writeJSONError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, logo.ErrImageTooLarge):
		writeJSONError(w, http.StatusRequestEntityTooLarge, err.Error())
	case errors.Is(err, logo.ErrDownloadFailed):
		s.logger.Warn("logo download failed", "action", action, "error", err)
		var dlErr *logo.DownloadError
		if errors.As(err, &dlErr) {
			payload := map[string]any{
				"error":        dlErr.Error(),
				"upstream":     true,
				"upstreamHost": dlErr.FinalHost,
				"upstreamUrl":  dlErr.FinalURL,
			}
			if dlErr.StatusCode > 0 {
				payload["upstreamStatus"] = dlErr.StatusCode
			}
			writeJSON(w, http.StatusBadGateway, payload)
			return
		}
		writeJSONError(w, http.StatusBadGateway, err.Error())
	default:
		s.logger.Error("logo handler error", "action", action, "error", err)
		writeJSONError(w, http.StatusInternalServerError, "internal logo error")
	}
}
