package api

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"webradio-station-manager/internal/playlist"
	"webradio-station-manager/internal/radio"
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
		"index.html":  &fstest.MapFile{Data: []byte("<!doctype html><html><body>SPA</body></html>")},
		"assets/a.js": &fstest.MapFile{Data: []byte("console.log('ok');")},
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
	if health["status"] != "ok" || health["radioMode"] != radio.ModeLocal || health["version"] != "test-version" {
		t.Fatalf("unexpected health response: %+v", health)
	}
	if health["yobbradioEnabled"] != false {
		t.Fatalf("expected yobbradioEnabled=false by default, got %+v", health["yobbradioEnabled"])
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
	if status.Mode != radio.ModeLocal || !status.Connected || status.StationCount != 3 {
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
	body := `{"stations":[{"name":"New FM","url":"https://example.com/new.mp3","favorite":true,"genre":"Pop","metaSource":"198"}]}`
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

	// Invalid station fails validation with 422.
	badStation := `{"stations":[{"name":"Bad","url":"https://example.com/s.mp3","metaSource":"https://u:p@example.com/m"}]}`
	req = httptest.NewRequest(http.MethodPut, "/api/radio/stations", strings.NewReader(badStation))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for invalid station, got %d body=%s", rec.Code, rec.Body.String())
	}

	// Invalid JSON payload returns 400.
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/radio/stations", strings.NewReader(`{"unknown":true}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid payload, got %d", rec.Code)
	}
}

func TestPlaylistImportMergeExportEndpoints(t *testing.T) {
	srv, _ := newTestServer(t)

	sampleTSV := "#FUSIONBEAT_PLAYLIST_V3\nAlpha\thttps://example.org/a.mp3\t1\tPop\t198\t-2.5\nBeta\thttps://example.org/b.mp3\t0\tRock\thttps://example.org/status-json.xsl?mount=/b\n"

	// 1. Multipart import
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	fw, err := mw.CreateFormFile("file", "list.csv")
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	_, _ = fw.Write([]byte(sampleTSV))
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/playlist/import", &mpBuf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("multipart import status = %d body=%s", rec.Code, rec.Body.String())
	}
	var parsed playlist.ParseResult
	if err := json.Unmarshal(rec.Body.Bytes(), &parsed); err != nil {
		t.Fatalf("decode import: %v", err)
	}
	if !parsed.Valid || parsed.RowCount != 2 {
		t.Fatalf("unexpected import result: %+v", parsed)
	}

	// 2. Strict import rejects invalid META URL with 422.
	badTSV := "#FUSIONBEAT_PLAYLIST_V3\nBad\thttps://example.org/a.mp3\t0\t\thttps://example.org/s#frag\n"
	req = httptest.NewRequest(http.MethodPost, "/api/playlist/import?strict=true", strings.NewReader(badTSV))
	req.Header.Set("Content-Type", "text/tab-separated-values")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 on strict import, got %d body=%s", rec.Code, rec.Body.String())
	}

	// Non-strict import returns 200 with valid=false so editor can highlight errors.
	req = httptest.NewRequest(http.MethodPost, "/api/playlist/import", strings.NewReader(badTSV))
	req.Header.Set("Content-Type", "text/tab-separated-values")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on non-strict import, got %d", rec.Code)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &parsed); err != nil {
		t.Fatalf("decode non-strict import: %v", err)
	}
	if parsed.Valid || len(parsed.Issues) == 0 {
		t.Fatalf("expected invalid result with issues, got %+v", parsed)
	}

	// 3. Merge endpoint (deduplication)
	mergeBody := map[string]any{
		"existing": []radio.Station{
			{Name: "Alpha", URL: "https://EXAMPLE.ORG/a.mp3", Favorite: true, Genre: "", MetaSource: ""},
		},
		"content":  sampleTSV,
		"strategy": "fill",
	}
	mb, _ := json.Marshal(mergeBody)
	req = httptest.NewRequest(http.MethodPost, "/api/playlist/merge", bytes.NewReader(mb))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/playlist/merge status = %d body=%s", rec.Code, rec.Body.String())
	}
	var merged mergeResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &merged); err != nil {
		t.Fatalf("decode merge: %v", err)
	}
	if !merged.Valid || merged.Added != 1 || merged.Updated != 1 || merged.RowCount != 2 {
		t.Fatalf("unexpected merge response: %+v", merged)
	}
	if merged.Stations[0].MetaSource != "198" || merged.Stations[0].Genre != "Pop" ||
		merged.Stations[0].LearnedGainTenthsDB == nil || *merged.Stations[0].LearnedGainTenthsDB != -25 {
		t.Errorf("expected fill merge to populate empty fields including gain, got %+v", merged.Stations[0])
	}

	// 4. Export endpoint returns TSV download preserving 6th column only where present
	exportBody, _ := json.Marshal(map[string]any{
		"stations": merged.Stations,
		"filename": "../evil name.csv",
	})
	req = httptest.NewRequest(http.MethodPost, "/api/playlist/export", bytes.NewReader(exportBody))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/playlist/export status = %d body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/tab-separated-values") {
		t.Errorf("unexpected Content-Type: %q", ct)
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, `filename="evilname.csv"`) {
		t.Errorf("unexpected sanitized Content-Disposition: %q", cd)
	}
	if !strings.HasPrefix(rec.Body.String(), "#FUSIONBEAT_PLAYLIST_V3\n") {
		t.Errorf("exported TSV missing header: %q", rec.Body.String())
	}
	exportedLines := strings.Split(strings.TrimSuffix(rec.Body.String(), "\n"), "\n")
	if len(exportedLines) != 3 {
		t.Fatalf("expected 3 exported lines, got %d: %q", len(exportedLines), rec.Body.String())
	}
	if cols := strings.Split(exportedLines[1], "\t"); len(cols) != 6 || cols[5] != "-2.5" {
		t.Errorf("expected Alpha row to keep 6th column -2.5, got %q", exportedLines[1])
	}
	if cols := strings.Split(exportedLines[2], "\t"); len(cols) != 5 {
		t.Errorf("expected Beta row to stay 5 columns, got %q", exportedLines[2])
	}

	// 5. Export rejects invalid stations with 422
	badExport, _ := json.Marshal(map[string]any{
		"stations": []radio.Station{{Name: "Bad", URL: "https://example.org/a b.mp3"}},
	})
	req = httptest.NewRequest(http.MethodPost, "/api/playlist/export", bytes.NewReader(badExport))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 on invalid export, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 6. Validate endpoint
	valReq, _ := json.Marshal(map[string]any{
		"stations": merged.Stations,
	})
	req = httptest.NewRequest(http.MethodPost, "/api/playlist/validate", bytes.NewReader(valReq))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/playlist/validate status = %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"valid":true`) {
		t.Fatalf("expected valid:true, got %s", rec.Body.String())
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
