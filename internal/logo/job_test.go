package logo

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"webradio-station-manager/internal/meta"
	"webradio-station-manager/internal/radio"
)

func TestDownloaderSecurityChecks(t *testing.T) {
	pngBytes := encodeTestPNG(t, makeTestRGBA(64, 64, false))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBytes)
		case "/fake.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("not actually a png file"))
		case "/html":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>nope</html>"))
		case "/big.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(make([]byte, 2048))
		case "/slow":
			time.Sleep(250 * time.Millisecond)
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBytes)
		}
	}))
	defer srv.Close()

	dl := NewDownloader(Config{
		DownloadTimeout:  80 * time.Millisecond,
		MaxDownloadBytes: 1024,
	})
	ctx := context.Background()

	// Valid image succeeds
	smallPNG := encodeTestPNG(t, makeTestRGBA(8, 8, false))
	dlBig := NewDownloader(Config{
		DownloadTimeout:  time.Second,
		MaxDownloadBytes: int64(len(pngBytes) + 100),
	})
	if data, fmtName, err := dlBig.FetchImage(ctx, srv.URL+"/ok.png"); err != nil || fmtName != "png" || len(data) != len(pngBytes) {
		t.Fatalf("FetchImage ok failed: fmt=%q len=%d err=%v", fmtName, len(data), err)
	}
	_ = smallPNG

	if _, _, err := dl.FetchImage(ctx, srv.URL+"/fake.png"); !errors.Is(err, ErrUnsupportedFormat) {
		t.Errorf("fake.png expected ErrUnsupportedFormat, got %v", err)
	}
	if _, _, err := dl.FetchImage(ctx, srv.URL+"/html"); !errors.Is(err, ErrUnsupportedFormat) {
		t.Errorf("html expected ErrUnsupportedFormat, got %v", err)
	}
	if _, _, err := dl.FetchImage(ctx, srv.URL+"/big.png"); !errors.Is(err, ErrImageTooLarge) {
		t.Errorf("big.png expected ErrImageTooLarge, got %v", err)
	}
	if _, _, err := dl.FetchImage(ctx, srv.URL+"/slow"); !errors.Is(err, ErrDownloadFailed) {
		t.Errorf("slow expected ErrDownloadFailed, got %v", err)
	}
	if _, _, err := dl.FetchImage(ctx, "ftp://example.org/a.png"); !errors.Is(err, ErrInvalidURL) {
		t.Errorf("ftp expected ErrInvalidURL, got %v", err)
	}
	if _, _, err := dl.FetchImage(ctx, "https://user:pass@example.org/a.png"); !errors.Is(err, ErrInvalidURL) {
		t.Errorf("credentials expected ErrInvalidURL, got %v", err)
	}
}

func TestManagerBatchJobAndOptionsPersistence(t *testing.T) {
	pngBytes := encodeTestPNG(t, makeTestRGBA(120, 90, false))

	var mockSrv *httptest.Server
	mockSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/json/stations/search":
			qName := r.URL.Query().Get("name")
			w.Header().Set("Content-Type", "application/json")
			if strings.Contains(strings.ToLower(qName), "rb") {
				_ = json.NewEncoder(w).Encode([]rbLogoStation{
					{
						Name:        qName,
						URL:         mockSrv.URL + "/stream/rb.mp3",
						Favicon:     mockSrv.URL + "/img/rb.png",
						Homepage:    mockSrv.URL + "/home/rb",
						Votes:       42,
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode([]rbLogoStation{})
		case "/home/specific":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><head><link rel="apple-touch-icon" href="/img/specific_logo.png"></head></html>`))
		case "/img/rb.png", "/img/site.png", "/img/specific_logo.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBytes)
		default:
			if r.URL.Path == "/" {
				w.Header().Set("Content-Type", "text/html")
				_, _ = w.Write([]byte(`<html><head><meta property="og:image" content="/img/site.png"></head></html>`))
				return
			}
			http.NotFound(w, r)
		}
	}))
	defer mockSrv.Close()

	dir := t.TempDir()
	client, err := radio.NewMockRadioClient(dir)
	if err != nil {
		t.Fatalf("NewMockRadioClient: %v", err)
	}
	optsPath := filepath.Join(dir, "logo-options.json")
	mgr := NewManager(client, Config{
		RadioBrowserURL: mockSrv.URL,
		DownloadTimeout: 3 * time.Second,
		Workers:         2,
		OptionsPath:     optsPath,
	})

	// Save & reload options persistence
	savedOpts, err := mgr.SetOptions(Options{Size: 96, Fit: FitCover, ColorMode: ColorPalette64, Quality: 80})
	if err != nil {
		t.Fatalf("SetOptions: %v", err)
	}
	mgr2 := NewManager(client, Config{RadioBrowserURL: mockSrv.URL, OptionsPath: optsPath})
	if got := mgr2.GetOptions(); got != savedOpts {
		t.Fatalf("reloaded options = %+v, want %+v", got, savedOpts)
	}

	// Run batch job for missing logos (one found via RB, one via generic root HTML meta -> suggested).
	snap, err := mgr.StartJob(StartJobRequest{
		Scope: "missing",
		Stations: []StationTarget{
			{RowID: "r1", Index: 0, Name: "RB Test", URL: mockSrv.URL + "/stream/rb.mp3"},
			{RowID: "r2", Index: 1, Name: "HTML Station", URL: mockSrv.URL + "/stream/live.mp3"},
		},
	})
	if err != nil {
		t.Fatalf("StartJob: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		cur, ok := mgr.Snapshot(snap.ID)
		if ok && (cur.Phase == PhaseCompleted || cur.Phase == PhaseCancelled || cur.Phase == PhaseFailed) {
			snap = cur
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if snap.Phase != PhaseCompleted {
		t.Fatalf("expected completed job, got %+v", snap)
	}
	if snap.Saved != 1 || snap.Suggested != 1 || snap.Failed != 0 || snap.NotFound != 0 {
		t.Fatalf("unexpected counts (expected 1 saved, 1 suggested): %+v", snap)
	}

	// Verify map.csv only contains the auto-saved RB station (not the generic fallback).
	entries, err := mgr.ReadMap(context.Background())
	if err != nil {
		t.Fatalf("ReadMap: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected 1 map entry, got %d: %+v", len(entries), entries)
	}

	// Delete the saved station logo and confirm cleanup.
	removed, deletedDisk, err := mgr.DeleteStationLogo(context.Background(), "RB Test")
	if err != nil || removed == "" || !deletedDisk {
		t.Fatalf("DeleteStationLogo failed: removed=%q deleted=%v err=%v", removed, deletedDisk, err)
	}
	if _, _, err := client.ReadLogo(context.Background(), removed); !errors.Is(err, radio.ErrNotFound) {
		t.Errorf("expected PNG deleted from mock radio, got err=%v", err)
	}

	// Manually save HTML Station logo, then verify second missing job skips it.
	if _, err := mgr.SaveStationLogo(context.Background(), "HTML Station", pngBytes, savedOpts, SourceManualURL, mockSrv.URL+"/img/site.png"); err != nil {
		t.Fatalf("SaveStationLogo: %v", err)
	}
	snap2, err := mgr.StartJob(StartJobRequest{
		Scope: "missing",
		Stations: []StationTarget{
			{RowID: "r2", Index: 0, Name: "HTML Station", URL: mockSrv.URL + "/stream/live.mp3"},
		},
	})
	if err != nil {
		t.Fatalf("StartJob(second): %v", err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cur, _ := mgr.Snapshot(snap2.ID)
		if cur.Phase == PhaseCompleted {
			snap2 = cur
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if snap2.Skipped != 1 || snap2.Saved != 0 {
		t.Errorf("expected 1 skipped, got saved=%d skipped=%d", snap2.Saved, snap2.Skipped)
	}
}

func TestManagerBatchDuplicatePortalFallbackBecomesSuggested(t *testing.T) {
	pngBytes := encodeTestPNG(t, makeTestRGBA(120, 90, false))

	var mockSrv *httptest.Server
	mockSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/json/stations/byurl":
			w.Header().Set("Content-Type", "application/json")
			rawURL := r.URL.Query().Get("url")
			name := "Bartók Rádió"
			if strings.Contains(rawURL, "mr2") {
				name = "Petőfi Rádió"
			}
			_ = json.NewEncoder(w).Encode([]rbLogoStation{
				{Name: name, URL: rawURL, Favicon: "", Homepage: mockSrv.URL + "/"},
			})
		case "/json/stations/search":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]rbLogoStation{})
		case "/":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><head><meta property="og:image" content="/img/mediaklikk_og.png"></head></html>`))
		case "/img/mediaklikk_og.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockSrv.Close()

	client, err := radio.NewMockRadioClient(t.TempDir())
	if err != nil {
		t.Fatalf("NewMockRadioClient: %v", err)
	}
	mgr := NewManager(client, Config{
		RadioBrowserURL: mockSrv.URL,
		DownloadTimeout: 3 * time.Second,
		Workers:         2,
	})

	snap, err := mgr.StartJob(StartJobRequest{
		Scope: "missing",
		Stations: []StationTarget{
			{RowID: "r1", Index: 0, Name: "Bartók Rádió", URL: mockSrv.URL + "/mr3.mp3"},
			{RowID: "r2", Index: 1, Name: "Petőfi Rádió", URL: mockSrv.URL + "/mr2.mp3"},
		},
	})
	if err != nil {
		t.Fatalf("StartJob: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		cur, _ := mgr.Snapshot(snap.ID)
		if cur.Phase == PhaseCompleted {
			snap = cur
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if snap.Phase != PhaseCompleted {
		t.Fatalf("expected completed job, got %+v", snap)
	}
	if snap.Saved != 0 || snap.Suggested != 2 || snap.Failed != 0 {
		t.Fatalf("expected 0 saved and 2 suggested for duplicate portal fallback, got %+v", snap)
	}
	for _, r := range snap.Results {
		if r.Status != ResultSuggested || len(r.Candidates) == 0 {
			t.Errorf("expected ResultSuggested with candidates for %s, got %+v", r.Name, r)
		}
		if !strings.Contains(r.Message, "Bartók Rádió") || !strings.Contains(r.Message, "Petőfi Rádió") {
			t.Errorf("expected duplicate warning message naming both stations, got %q", r.Message)
		}
	}
	entries, err := mgr.ReadMap(context.Background())
	if err != nil || len(entries) != 0 {
		t.Fatalf("expected empty map.csv when only shared portal fallback found, got %d entries err=%v", len(entries), err)
	}
}

func TestDownloaderSendsRefererHeader(t *testing.T) {
	pngBytes := encodeTestPNG(t, makeTestRGBA(32, 32, false))
	var gotReferer string

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotReferer = r.Header.Get("Referer")
		if gotReferer == "" {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>hotlink blocked</html>"))
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngBytes)
	}))
	defer srv.Close()

	dl := NewDownloader(Config{DownloadTimeout: 2 * time.Second})
	if _, _, err := dl.FetchImage(context.Background(), srv.URL+"/logo.png"); err != nil {
		t.Fatalf("FetchImage failed: %v", err)
	}
	if gotReferer != srv.URL+"/" {
		t.Errorf("default Referer = %q, want %q", gotReferer, srv.URL+"/")
	}

	customRef := "https://myonlineradio.hu/mr3-bartok-radio"
	if _, _, err := dl.FetchImageWithReferer(context.Background(), srv.URL+"/logo.png", customRef); err != nil {
		t.Fatalf("FetchImageWithReferer failed: %v", err)
	}
	if gotReferer != customRef {
		t.Errorf("custom Referer = %q, want %q", gotReferer, customRef)
	}
}

func TestManagerBatchContinuesPastFailedTopCandidate(t *testing.T) {
	validPNG := encodeTestPNG(t, makeTestRGBA(64, 64, false))
	blank136PNG := encodeTestPNG(t, image.NewNRGBA(image.Rect(0, 0, 136, 136)))
	tiny1x1PNG := encodeTestPNG(t, image.NewNRGBA(image.Rect(0, 0, 1, 1)))

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/json/stations/byurl":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]rbLogoStation{})
		case "/json/stations/search":
			w.Header().Set("Content-Type", "application/json")
			q := r.URL.Query().Get("name")
			if strings.Contains(q, "Petőfi") {
				_ = json.NewEncoder(w).Encode([]rbLogoStation{
					{Name: "Petőfi Rádió", Favicon: srv.URL + "/img/tiny_1x1.png"},
				})
				return
			}
			_ = json.NewEncoder(w).Encode([]rbLogoStation{})
		case "/kereses":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			q := r.URL.Query().Get("q")
			switch {
			case strings.Contains(q, "Bartók"):
				_, _ = w.Write([]byte(`<a href="/mr3-bartok-radio" data-rid="11" data-name="Bartók Rádió"><img src="` + srv.URL + `/img/blank_136.png" alt="Bartók Rádió"></a>`))
			case strings.Contains(q, "Petőfi"):
				_, _ = w.Write([]byte(`<a href="/mr2-petofi-radio" data-rid="4" data-name="Petőfi Rádió"><img src="` + srv.URL + `/img/html_response.png" alt="Petőfi Rádió"></a>`))
			case strings.Contains(q, "Weak"):
				_, _ = w.Write([]byte(`<a href="/weak-radio" data-rid="99" data-name="Weak Rádió"><img src="` + srv.URL + `/img/html_response.png" alt="Weak Rádió"></a>`))
			}
		case "/get-radio-list-songs":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{}`))
		case "/w/api.php":
			w.Header().Set("Content-Type", "application/json")
			q := r.URL.Query().Get("gsrsearch")
			switch {
			case strings.Contains(q, "Bartók"):
				_ = json.NewEncoder(w).Encode(map[string]any{
					"query": map[string]any{
						"pages": map[string]any{
							"1": map[string]any{
								"title": "File:Bartók Rádió logo.png",
								"imageinfo": []map[string]any{
									{"url": srv.URL + "/img/wm_bartok.png", "mime": "image/png", "width": 256, "height": 256},
								},
							},
						},
					},
				})
			case strings.Contains(q, "Petőfi"):
				_ = json.NewEncoder(w).Encode(map[string]any{
					"query": map[string]any{
						"pages": map[string]any{
							"2": map[string]any{
								"title": "File:Petőfi Rádió logo.png",
								"imageinfo": []map[string]any{
									{"url": srv.URL + "/img/wm_petofi.png", "mime": "image/png", "width": 256, "height": 256},
								},
							},
						},
					},
				})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{"query": map[string]any{"pages": map[string]any{}}})
			}
		case "/weak-home":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><head><meta property="og:image" content="/img/weak_og.png"></head></html>`))
		case "/img/html_response.png":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<html>not an image</html>`))
		case "/img/blank_136.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(blank136PNG)
		case "/img/tiny_1x1.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(tiny1x1PNG)
		case "/img/wm_bartok.png", "/img/wm_petofi.png", "/img/weak_og.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(validPNG)
		default:
			if r.URL.Path == "/" {
				w.Header().Set("Content-Type", "text/html")
				_, _ = w.Write([]byte(`<html><head><meta property="og:image" content="/img/weak_og.png"></head></html>`))
				return
			}
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client, err := radio.NewMockRadioClient(t.TempDir())
	if err != nil {
		t.Fatalf("NewMockRadioClient: %v", err)
	}
	morClient := meta.NewMyOnlineRadioClient(meta.Config{
		MyOnlineRadioURL: srv.URL,
		HTTPTimeout:      2 * time.Second,
	})
	mgr := NewManager(client, Config{
		RadioBrowserURL: srv.URL,
		MyOnlineRadio:   morClient,
		ImageSearchURL:  srv.URL + "/w/api.php",
		DownloadTimeout: 2 * time.Second,
		Workers:         2,
	})

	snap, err := mgr.StartJob(StartJobRequest{
		Scope: "missing",
		Stations: []StationTarget{
			{RowID: "b1", Index: 0, Name: "Bartók Rádió", URL: srv.URL + "/mr3.mp3"},
			{RowID: "p1", Index: 1, Name: "Petőfi Rádió", URL: srv.URL + "/mr2.mp3"},
			{RowID: "w1", Index: 2, Name: "Weak Rádió", URL: srv.URL + "/weak.mp3"},
		},
	})
	if err != nil {
		t.Fatalf("StartJob: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		cur, _ := mgr.Snapshot(snap.ID)
		if cur.Phase == PhaseCompleted {
			snap = cur
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if snap.Phase != PhaseCompleted {
		t.Fatalf("expected completed job, got %+v", snap)
	}
	if snap.Saved != 2 || snap.Suggested != 1 || snap.Failed != 0 || snap.NotFound != 0 {
		t.Fatalf("expected 2 saved (fallback to Wikimedia) and 1 suggested (weak fallback), got %+v", snap)
	}

	if snap.Results[0].Status != ResultSaved || snap.Results[0].SourceKind != SourceImageSearch || !strings.HasSuffix(snap.Results[0].SourceURL, "/img/wm_bartok.png") {
		t.Errorf("Bartók expected saved via Wikimedia after blank 136x136 PNG, got %+v", snap.Results[0])
	}
	if snap.Results[1].Status != ResultSaved || snap.Results[1].SourceKind != SourceImageSearch || !strings.HasSuffix(snap.Results[1].SourceURL, "/img/wm_petofi.png") {
		t.Errorf("Petőfi expected saved via Wikimedia after text/html + 1x1 PNG, got %+v", snap.Results[1])
	}
	if snap.Results[2].Status != ResultSuggested || !strings.HasSuffix(snap.Results[2].SourceURL, "/img/weak_og.png") {
		t.Errorf("Weak Rádió expected suggested with fallback URL (not failed URL), got %+v", snap.Results[2])
	}
}

func TestJobRecordsPerCandidateAttemptsAndPreservesPreviousLogo(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/json/stations/byurl":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]rbLogoStation{
				{Name: "Test FM", URL: srv.URL + "/stream.mp3", Favicon: srv.URL + "/redirect-403.png"},
			})
		case "/json/stations/search":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]rbLogoStation{
				{Name: "Test FM", URL: srv.URL + "/stream.mp3", Favicon: srv.URL + "/logo.webp"},
			})
		case "/redirect-403.png":
			http.Redirect(w, r, srv.URL+"/blocked/final.png", http.StatusFound)
		case "/blocked/final.png":
			http.Error(w, "forbidden", http.StatusForbidden)
		case "/logo.webp":
			w.Header().Set("Content-Type", "image/webp")
			_, _ = w.Write(append([]byte("RIFF\x20\x00\x00\x00WEBP"), make([]byte, 24)...))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client, err := radio.NewMockRadioClient(t.TempDir())
	if err != nil {
		t.Fatalf("NewMockRadioClient: %v", err)
	}
	mgr := NewManager(client, Config{
		RadioBrowserURL: srv.URL,
		TuneInSearchURL: "",
		ImageSearchURL:  "",
		DownloadTimeout: 2 * time.Second,
		Workers:         1,
	})

	// Seed a valid previous logo for Test FM that MUST be preserved when candidates fail.
	origPNG := encodeTestPNG(t, makeTestRGBA(64, 64, false))
	saved, err := mgr.SaveStationLogo(context.Background(), "Test FM", origPNG, DefaultOptions(), SourceManualURL, "https://orig.example/logo.png")
	if err != nil {
		t.Fatalf("SaveStationLogo seed: %v", err)
	}

	snap, err := mgr.StartJob(StartJobRequest{
		Scope: "selected",
		Stations: []StationTarget{
			{RowID: "t1", Index: 0, Name: "Test FM", URL: srv.URL + "/stream.mp3"},
		},
	})
	if err != nil {
		t.Fatalf("StartJob: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		cur, _ := mgr.Snapshot(snap.ID)
		if cur.Phase == PhaseCompleted {
			snap = cur
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	res := snap.Results[0]
	if len(res.Attempts) == 0 {
		t.Fatalf("expected per-candidate Attempts recorded, got %+v", res)
	}
	found403 := false
	for _, a := range res.Attempts {
		if a.StatusCode == http.StatusForbidden && a.Stage == "download" && a.FinalHost != "" && strings.Contains(a.FinalURL, "/blocked/final.png") {
			found403 = true
		}
	}
	if !found403 {
		t.Errorf("expected 403 download attempt with finalHost/finalURL, got %+v", res.Attempts)
	}

	// Verify previous valid logo and its 3-column source URL are completely intact.
	entries, err := mgr.ReadMap(context.Background())
	if err != nil {
		t.Fatalf("ReadMap: %v", err)
	}
	if fn, ok := LookupFilename(entries, "Test FM"); !ok || fn != saved.Filename {
		t.Fatalf("previous valid logo was lost! ok=%v fn=%q want=%q", ok, fn, saved.Filename)
	}
	if entries[0].SourceURL != "https://orig.example/logo.png" {
		t.Errorf("previous source URL lost! got %+v", entries[0])
	}
}
