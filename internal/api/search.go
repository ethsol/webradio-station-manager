package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"webradio-station-manager/internal/meta"
)

const searchRequestTimeout = 10 * time.Second

func (s *Server) handleSearchRadioBrowser(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	name := strings.TrimSpace(q.Get("name"))
	if name == "" {
		name = strings.TrimSpace(q.Get("q"))
	}
	limit := 0
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			writeJSONError(w, http.StatusBadRequest, "limit parameter must be a positive integer")
			return
		}
		limit = parsed
	}
	var hideBroken *bool
	if raw := strings.TrimSpace(q.Get("hidebroken")); raw != "" {
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid hidebroken parameter (expected true or false)")
			return
		}
		hideBroken = &parsed
	}

	ctx, cancel := context.WithTimeout(r.Context(), searchRequestTimeout)
	defer cancel()

	res, err := s.radioBrowser.Search(ctx, meta.RadioBrowserSearchQuery{
		Name:        name,
		Country:     strings.TrimSpace(q.Get("country")),
		CountryCode: strings.TrimSpace(q.Get("countrycode")),
		Language:    strings.TrimSpace(q.Get("language")),
		Tag:         strings.TrimSpace(q.Get("tag")),
		Limit:       limit,
		Order:       strings.TrimSpace(q.Get("order")),
		HideBroken:  hideBroken,
	})
	if err != nil {
		s.writeSearchError(w, "radio browser search", err)
		return
	}

	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleSearchMyOnlineRadio(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	query := strings.TrimSpace(q.Get("q"))
	if query == "" {
		query = strings.TrimSpace(q.Get("name"))
	}
	if query == "" {
		writeJSONError(w, http.StatusBadRequest, "q (station name) parameter is required")
		return
	}
	limit := 0
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			writeJSONError(w, http.StatusBadRequest, "limit parameter must be a positive integer")
			return
		}
		limit = parsed
	}

	ctx, cancel := context.WithTimeout(r.Context(), searchRequestTimeout)
	defer cancel()

	res, err := s.myOnlineRadio.Search(ctx, meta.MyOnlineRadioQuery{
		Query:   query,
		Country: strings.TrimSpace(q.Get("country")),
		Limit:   limit,
	})
	if err != nil {
		s.writeSearchError(w, "myonlineradio search", err)
		return
	}

	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleMyOnlineRadioCountries(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"countries": meta.SupportedMyOnlineRadioCountries(),
	})
}

func (s *Server) writeSearchError(w http.ResponseWriter, action string, err error) {
	switch {
	case errors.Is(err, meta.ErrInvalidSearchRequest):
		writeJSONError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, context.DeadlineExceeded):
		writeJSONError(w, http.StatusGatewayTimeout, "search request timed out")
	case errors.Is(err, meta.ErrUpstreamUnavailable):
		s.logger.Warn("search upstream unavailable", "action", action, "error", err)
		status := http.StatusBadGateway
		if strings.Contains(strings.ToLower(err.Error()), "timed out") || strings.Contains(strings.ToLower(err.Error()), "timeout") {
			status = http.StatusGatewayTimeout
		}
		writeJSONError(w, status, err.Error())
	default:
		s.logger.Error("search error", "action", action, "error", err)
		writeJSONError(w, http.StatusInternalServerError, "internal search error")
	}
}