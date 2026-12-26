package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"webradio-station-manager/internal/radio"
)

func newServerWithSettings(t *testing.T, settingsJSON string, yobbEnabled bool) *Server {
	t.Helper()
	dir := t.TempDir()
	mock, err := radio.NewMockRadioClient(filepath.Join(dir, "mock-radio"))
	if err != nil {
		t.Fatalf("NewMockRadioClient: %v", err)
	}
	if err := mock.SeedIfEmpty(context.Background()); err != nil {
		t.Fatalf("SeedIfEmpty: %v", err)
	}
	settingsPath := filepath.Join(dir, "settings.json")
	if settingsJSON != "" {
		if err := os.WriteFile(settingsPath, []byte(settingsJSON), 0o644); err != nil {
			t.Fatalf("write settings.json: %v", err)
		}
	}
	srv, err := NewServer(Config{
		Radio:            mock,
		Staging:          mock,
		SettingsPath:     settingsPath,
		YobbRadioEnabled: yobbEnabled,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	return srv
}

func TestLegacySettingsBackwardCompatibility(t *testing.T) {
	t.Run("legacy mock normalizes to local", func(t *testing.T) {
		srv := newServerWithSettings(t, `{"radioMode":"mock","radioIp":""}`, false)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/settings", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/settings = %d", rec.Code)
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if body["radioMode"] != radio.ModeLocal {
			t.Fatalf("radioMode = %v, want %q", body["radioMode"], radio.ModeLocal)
		}
		if body["yobbradioEnabled"] != false {
			t.Fatalf("yobbradioEnabled = %v, want false", body["yobbradioEnabled"])
		}
	})

	t.Run("legacy esp32 normalizes to fusionbeat", func(t *testing.T) {
		srv := newServerWithSettings(t, `{"radioMode":"esp32","radioIp":"192.168.1.50"}`, false)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/settings", nil))
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if body["radioMode"] != radio.ModeFusionBeat {
			t.Fatalf("radioMode = %v, want %q", body["radioMode"], radio.ModeFusionBeat)
		}
	})

	t.Run("disabled yobbradio in settings.json falls back to local", func(t *testing.T) {
		srv := newServerWithSettings(t, `{"radioMode":"yobbradio","radioIp":"192.168.1.60"}`, false)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/settings", nil))
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if body["radioMode"] != radio.ModeLocal {
			t.Fatalf("radioMode = %v, want %q", body["radioMode"], radio.ModeLocal)
		}
	})
}

func TestYobbRadioFeatureFlagAndEnglishErrors(t *testing.T) {
	t.Run("rejected when disabled with English error", func(t *testing.T) {
		srv := newServerWithSettings(t, "", false)
		req := httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(`{"radioMode":"yobbradio","radioIp":""}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("PUT /api/settings status = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
		}
		if !strings.Contains(strings.ToLower(rec.Body.String()), "disabled") {
			t.Fatalf("expected English disabled error, got %s", rec.Body.String())
		}
	})

	t.Run("accepted when enabled and returns 501 stub errors", func(t *testing.T) {
		srv := newServerWithSettings(t, "", true)
		req := httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(`{"radioMode":"yobbradio","radioIp":"192.168.1.99","language":"en"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("PUT /api/settings status = %d, body=%s", rec.Code, rec.Body.String())
		}
		var saved map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &saved); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if saved["radioMode"] != radio.ModeYobbRadio || saved["language"] != "en" || saved["yobbradioEnabled"] != true {
			t.Fatalf("unexpected saved settings: %+v", saved)
		}

		// Test connection -> 501 English error
		rec = httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/radio/test", nil))
		if rec.Code != http.StatusNotImplemented {
			t.Fatalf("POST /api/radio/test status = %d, want 501", rec.Code)
		}
		if !strings.Contains(strings.ToLower(rec.Body.String()), "not implemented") {
			t.Fatalf("expected English not implemented error, got %s", rec.Body.String())
		}

		// Read sync -> 501 English error
		rec = httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/radio/read", nil))
		if rec.Code != http.StatusNotImplemented {
			t.Fatalf("POST /api/radio/read status = %d, want 501", rec.Code)
		}

		// Write sync -> 501 English error
		writeBody := `{"stations":[{"name":"Demo","url":"https://example.org/s.mp3","favorite":false,"genre":"","metaSource":""}]}`
		req = httptest.NewRequest(http.MethodPost, "/api/radio/write", strings.NewReader(writeBody))
		req.Header.Set("Content-Type", "application/json")
		rec = httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotImplemented {
			t.Fatalf("POST /api/radio/write status = %d, want 501 (body=%s)", rec.Code, rec.Body.String())
		}
	})

	t.Run("validation and api errors are always English even when language is hu", func(t *testing.T) {
		srv := newServerWithSettings(t, `{"radioMode":"local","language":"hu"}`, false)

		// Missing q on myonlineradio search
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/search/myonlineradio", nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d", rec.Code)
		}
		if !strings.Contains(strings.ToLower(rec.Body.String()), "required") {
			t.Fatalf("expected English error, got %s", rec.Body.String())
		}

		// Missing stations on write
		req := httptest.NewRequest(http.MethodPost, "/api/radio/write", strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		rec = httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d", rec.Code)
		}
		if !strings.Contains(strings.ToLower(rec.Body.String()), "stations array is required") {
			t.Fatalf("expected English error, got %s", rec.Body.String())
		}
	})
}
