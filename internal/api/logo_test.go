package api

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"webradio-station-manager/internal/logo"
	"webradio-station-manager/internal/radio"
)

func makeAPITestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x * 3), G: uint8(y * 3), B: 180, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func TestLogoAPIEndpoints(t *testing.T) {
	pngData := makeAPITestPNG(t, 64, 48)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/logo.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngData)
		case "/json/stations/search":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"name":    "Teszt Rádió",
					"url":     "https://example.org/stream.mp3",
					"favicon": "http://" + r.Host + "/logo.png",
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	mockClient, err := radio.NewMockRadioClient(t.TempDir())
	if err != nil {
		t.Fatalf("NewMockRadioClient: %v", err)
	}
	logoMgr := logo.NewManager(mockClient, logo.Config{
		RadioBrowserURL: upstream.URL,
		DownloadTimeout: 3 * time.Second,
	})
	srv, err := NewServer(Config{Radio: mockClient, Logo: logoMgr})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()

	// 1. GET/PUT logo options
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/logos/options", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/logos/options status = %d", rec.Code)
	}

	optsBody := `{"size":96,"fit":"cover","colorMode":"palette128","quality":80,"background":""}`
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/logos/options", strings.NewReader(optsBody))
	req.Header.Set("Content-Type", "application/json")
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/logos/options status = %d body=%s", rec.Code, rec.Body.String())
	}

	// 2. POST /api/logos/preview
	var previewBuf bytes.Buffer
	pw := multipart.NewWriter(&previewBuf)
	fw, _ := pw.CreateFormFile("file", "test.png")
	_, _ = fw.Write(pngData)
	_ = pw.Close()

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/logos/preview", &previewBuf)
	req.Header.Set("Content-Type", pw.FormDataContentType())
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("POST /api/logos/preview status=%d ct=%q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if rec.Header().Get("X-Logo-Width") != "96" || rec.Header().Get("X-Logo-Color-Mode") != "palette128" {
		t.Errorf("unexpected preview headers: w=%q cm=%q", rec.Header().Get("X-Logo-Width"), rec.Header().Get("X-Logo-Color-Mode"))
	}

	// 3. POST /api/logos/upload
	var upBuf bytes.Buffer
	uw := multipart.NewWriter(&upBuf)
	_ = uw.WriteField("stationName", "Bartók Rádió")
	ufw, _ := uw.CreateFormFile("file", "bartok.png")
	_, _ = ufw.Write(pngData)
	_ = uw.Close()

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/logos/upload", &upBuf)
	req.Header.Set("Content-Type", uw.FormDataContentType())
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/logos/upload status=%d body=%s", rec.Code, rec.Body.String())
	}
	var upRes logo.UploadResult
	if err := json.Unmarshal(rec.Body.Bytes(), &upRes); err != nil {
		t.Fatalf("unmarshal upload response: %v", err)
	}
	if upRes.Filename != "bartok_radio.png" {
		t.Fatalf("expected bartok_radio.png, got %q", upRes.Filename)
	}

	// 4. GET /api/radio/logos/{name} and map.csv Content-Type
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/radio/logos/"+upRes.Filename, nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("GET logo unexpected: status=%d ct=%q", rec.Code, rec.Header().Get("Content-Type"))
	}

	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/radio/logos/map.csv", nil))
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/csv") {
		t.Fatalf("GET map.csv unexpected: status=%d ct=%q", rec.Code, rec.Header().Get("Content-Type"))
	}

	// 5. POST /api/logos/from-url
	rec = httptest.NewRecorder()
	fromURLBody := `{"stationName":"Petőfi Rádió","imageUrl":"` + upstream.URL + `/logo.png"}`
	req = httptest.NewRequest(http.MethodPost, "/api/logos/from-url", strings.NewReader(fromURLBody))
	req.Header.Set("Content-Type", "application/json")
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/logos/from-url status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 6. GET /api/logos/map
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/logos/map", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/logos/map status=%d", rec.Code)
	}
	var mapRes struct {
		Entries []logo.MapEntry `json:"entries"`
		Count   int             `json:"count"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &mapRes); err != nil || mapRes.Count != 2 {
		t.Fatalf("unexpected map response: count=%d err=%v", mapRes.Count, err)
	}

	// 7. POST /api/logos/jobs (batch search using httptest RB server)
	jobReq := `{"scope":"selected","stations":[{"rowId":"r3","index":0,"name":"Teszt Rádió","url":"https://example.org/stream.mp3"}]}`
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/logos/jobs", strings.NewReader(jobReq))
	req.Header.Set("Content-Type", "application/json")
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST /api/logos/jobs status=%d body=%s", rec.Code, rec.Body.String())
	}
	var jobSnap logo.JobSnapshot
	_ = json.Unmarshal(rec.Body.Bytes(), &jobSnap)

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		r2 := httptest.NewRecorder()
		srv.ServeHTTP(r2, httptest.NewRequest(http.MethodGet, "/api/logos/jobs/"+jobSnap.ID, nil))
		_ = json.Unmarshal(r2.Body.Bytes(), &jobSnap)
		if jobSnap.Phase == logo.PhaseCompleted {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if jobSnap.Phase != logo.PhaseCompleted || jobSnap.Saved != 1 {
		t.Fatalf("expected completed job with 1 saved, got %+v", jobSnap)
	}

	// 8. DELETE /api/logos/station
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/logos/station?name=Bart%C3%B3k%20R%C3%A1di%C3%B3", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE /api/logos/station status=%d body=%s", rec.Code, rec.Body.String())
	}
}
