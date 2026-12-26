package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"fusionbeat-web-manager/internal/radio"
)

func newTestServer(t *testing.T) (*Server, *radio.MockRadioClient) {
	t.Helper()
	mock, err := radio.NewMockRadioClient(t.TempDir())
	if err != nil {
		t.Fatalf("NewMockRadioClient: %v", err)
	}
	if err := mock.SeedIfEmpty(context.Background()); err != nil {
		t.Fatalf("SeedIfEmpty: %v", err)
	}
	staticFS := fstest.MapFS{
		"index.html":   &fstest.MapFile{Data: []byte("<!doctype html><html><body>SPA</body></html>")},
		"assets/a.js":  &fstest.MapFile{Data: []byte("console.log('ok');")},
	}
	srv, err := NewServer(Config{
		Radio:    mock,
		StaticFS: staticFS,
		Version:  "test-version",
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	return srv, mock
}

func TestHealthAndRadioStatusEndpoints(t *testing.T) {
	srv, _ := newTestServer(t)

	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/health status = %d, want 200", rec.Code)
	}
	var health map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &health); err != nil {
		t.Fatalf("decode health: %v", err)
	}
	if health["status"] != "ok" || health["radioMode"] != "mock" || health["version"] != "test-version" {
		t.Fatalf("unexpected health response: %+v", health)
	}

	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/radio/status", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/radio/status status = %d, want 200", rec.Code)
	}
	var status radio.Status
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if status.Mode != "mock" || !status.Connected || status.StationCount != 3 {
		t.Fatalf("unexpected radio status: %+v", status)
	}
}

func TestStationsEndpoints(t *testing.T) {
	srv, _ := newTestServer(t)

	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/radio/stations", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/radio/stations status = %d, want 200", rec.Code)
	}
	var initial struct {
		Stations []radio.Station `json:"stations"`
		Count    int             `json:"count"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &initial); err != nil {
		t.Fatalf("decode stations: %v", err)
	}
	if initial.Count != 3 || len(initial.Stations) != 3 {
		t.Fatalf("expected 3 seeded stations, got %+v", initial)
	}

	// Update station list.
	body := `{"stations":[{"name":"New FM","url":"https://example.com/new.mp3","genre":"Pop"}]}`
	req := httptest.NewRequest(http.MethodPut, "/api/radio/stations", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/radio/stations status = %d, body = %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/radio/stations", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/radio/stations after PUT = %d", rec.Code)
	}
	var updated struct {
		Stations []radio.Station `json:"stations"`
		Count    int             `json:"count"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode updated stations: %v", err)
	}
	if updated.Count != 1 || updated.Stations[0].Name != "New FM" {
		t.Fatalf("unexpected updated stations: %+v", updated)
	}

	// Invalid payload returns 400.
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/radio/stations", strings.NewReader(`{"unknown":true}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid payload, got %d", rec.Code)
	}
}

func TestLogosEndpoints(t *testing.T) {
	srv, _ := newTestServer(t)

	logoBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 1, 2, 3}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/radio/logos/demo.png", bytes.NewReader(logoBytes)))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT logo status = %d, body = %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/radio/logos", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET logos status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "demo.png") {
		t.Fatalf("expected demo.png in list: %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/radio/logos/demo.png", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET logo status = %d", rec.Code)
	}
	if !bytes.Equal(rec.Body.Bytes(), logoBytes) {
		t.Fatalf("GET logo body mismatch")
	}

	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/radio/logos/demo.png", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE logo status = %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/radio/logos/demo.png", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after delete, got %d", rec.Code)
	}
}

func TestSPAAndAPINotFound(t *testing.T) {
	srv, _ := newTestServer(t)

	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "SPA") {
		t.Fatalf("GET / failed: code=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/stations/edit", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "SPA") {
		t.Fatalf("GET /stations/edit SPA fallback failed: code=%d", rec.Code)
	}

	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/a.js", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "console.log") {
		t.Fatalf("GET /assets/a.js failed: code=%d", rec.Code)
	}

	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/does-not-exist", nil))
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("GET /api/does-not-exist failed: code=%d ct=%s", rec.Code, rec.Header().Get("Content-Type"))
	}

	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/missing.js", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET /missing.js expected 404, got %d", rec.Code)
	}
}
