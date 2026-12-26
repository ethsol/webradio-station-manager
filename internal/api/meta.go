package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"webradio-station-manager/internal/meta"
)

func (s *Server) handleStartMetaJob(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxStationsBodyBytes)
	defer r.Body.Close()

	var req meta.StartJobRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid META job request: "+err.Error())
		return
	}

	snap, err := s.meta.StartJob(req)
	if err != nil {
		switch {
		case errors.Is(err, meta.ErrJobAlreadyRunning):
			writeJSONError(w, http.StatusConflict, err.Error())
		case errors.Is(err, meta.ErrInvalidJobRequest):
			writeJSONError(w, http.StatusBadRequest, err.Error())
		default:
			s.logger.Error("failed to start meta job", "error", err)
			writeJSONError(w, http.StatusInternalServerError, "failed to start META job")
		}
		return
	}

	writeJSON(w, http.StatusAccepted, snap)
}

func (s *Server) handleGetCurrentMetaJob(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"job": s.meta.LatestSnapshot(),
	})
}

func (s *Server) handleGetMetaJob(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	snap, ok := s.meta.Snapshot(id)
	if !ok {
		writeJSONError(w, http.StatusNotFound, meta.ErrJobNotFound.Error())
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleCancelMetaJob(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.meta.Cancel(id); err != nil {
		if errors.Is(err, meta.ErrJobNotFound) {
			writeJSONError(w, http.StatusNotFound, err.Error())
			return
		}
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	snap, _ := s.meta.Snapshot(id)
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleMetaJobEvents(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSONError(w, http.StatusInternalServerError, "SSE streaming is not supported")
		return
	}

	ch, unsub, err := s.meta.Subscribe(id)
	if err != nil {
		if errors.Is(err, meta.ErrJobNotFound) {
			writeJSONError(w, http.StatusNotFound, err.Error())
			return
		}
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer unsub()

	// Disable the server's 30s WriteTimeout on this SSE stream so 3/5 min jobs stay connected.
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
