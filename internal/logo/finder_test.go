package logo

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"webradio-station-manager/internal/meta"
)

func TestFinderRadioBrowserByURLAndSchemeFallback(t *testing.T) {
	var byURLCalls atomic.Int32
	var searchCalls atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/json/stations/byurl":
			byURLCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Query().Get("url") == strings.Replace(srv.URL, "http://", "https://", 1)+"/4741/mr3.mp3" {
				_ = json.NewEncoder(w).Encode([]rbLogoStation{})
				return
			}
			_ = json.NewEncoder(w).Encode([]rbLogoStation{
				{
					Name:     "MR3 Bartók Rádió",
					URL:      srv.URL + "/4741/mr3.mp3",
					Favicon:  srv.URL + "/img/bartok.png",
					Homepage: srv.URL + "/home/bartok",
				},
			})
		case "/json/stations/search":
			searchCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]rbLogoStation{})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg := Config{RadioBrowserURL: srv.URL, DownloadTimeout: 2 * time.Second}
	finder := NewFinder(cfg, NewDownloader(cfg))

	// Use custom "(Mock)" name AND https:// scheme; byurl should resolve it without falling back to name search.
	httpsStream := strings.Replace(srv.URL, "http://", "https://", 1) + "/4741/mr3.mp3"
	cands := finder.FindCandidates(context.Background(), "Egyedi Saját Név (Mock)", httpsStream)
	if len(cands) == 0 {
		t.Fatal("expected candidates from byurl lookup")
	}
	if cands[0].URL != srv.URL+"/img/bartok.png" || cands[0].Source != SourceRadioBrowser || !cands[0].MatchExact {
		t.Fatalf("unexpected top candidate: %+v", cands[0])
	}
	if byURLCalls.Load() != 2 {
		t.Errorf("expected 2 byurl calls (https then http fallback), got %d", byURLCalls.Load())
	}
	if searchCalls.Load() != 0 {
		t.Errorf("expected 0 name search calls when byurl succeeded, got %d", searchCalls.Load())
	}
}

func TestFinderStripsParentheticalSuffixFallback(t *testing.T) {
	var seenQueries []string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/json/stations/byurl":
			_ = json.NewEncoder(w).Encode([]rbLogoStation{})
		case "/json/stations/search":
			q := r.URL.Query().Get("name")
			seenQueries = append(seenQueries, q)
			if q == "Bartók Rádió" {
				_ = json.NewEncoder(w).Encode([]rbLogoStation{
					{
						Name:    "Bartók Rádió",
						URL:     "https://other.example/stream.mp3",
						Favicon: srv.URL + "/img/bartok.png",
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode([]rbLogoStation{})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg := Config{RadioBrowserURL: srv.URL, DownloadTimeout: 2 * time.Second}
	finder := NewFinder(cfg, NewDownloader(cfg))

	cands := finder.FindCandidates(context.Background(), "Bartók Rádió (Mock)", srv.URL+"/no-match.mp3")
	if len(cands) == 0 || cands[0].URL != srv.URL+"/img/bartok.png" || !cands[0].MatchExact {
		t.Fatalf("expected exact match from cleaned name fallback, got %+v", cands)
	}
	if len(seenQueries) != 2 || seenQueries[0] != "Bartók Rádió (Mock)" || seenQueries[1] != "Bartók Rádió" {
		t.Errorf("unexpected search queries: %v", seenQueries)
	}
}

func TestFinderMyOnlineRadioFallback(t *testing.T) {
	var morCalls atomic.Int32
	var rbFavicon atomic.Bool

	var rbSrv *httptest.Server
	rbSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if rbFavicon.Load() && r.URL.Path == "/json/stations/search" {
			_ = json.NewEncoder(w).Encode([]rbLogoStation{
				{Name: "Bartók Rádió", Favicon: rbSrv.URL + "/rb.png"},
			})
			return
		}
		if r.URL.Path == "/json/stations/byurl" || r.URL.Path == "/json/stations/search" {
			_ = json.NewEncoder(w).Encode([]rbLogoStation{})
			return
		}
		http.NotFound(w, r)
	}))
	defer rbSrv.Close()

	var morSrv *httptest.Server
	morSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/get-radio-list-songs" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{}`))
			return
		}
		morCalls.Add(1)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><body>
			<a href="/bartok-radio" data-rid="199" title="Bartók Rádió">
				<img src="` + morSrv.URL + `/logos/bartok.png" alt="Bartók Rádió" />
				Bartók Rádió
			</a>
		</body></html>`))
	}))
	defer morSrv.Close()

	morClient := meta.NewMyOnlineRadioClient(meta.Config{
		MyOnlineRadioURL: morSrv.URL,
		HTTPTimeout:      2 * time.Second,
	})
	cfg := Config{
		RadioBrowserURL: rbSrv.URL,
		MyOnlineRadio:   morClient,
		DownloadTimeout: 2 * time.Second,
	}
	finder := NewFinder(cfg, NewDownloader(cfg))

	// 1. RB and stream host return nothing -> MyOnlineRadio fallback supplies the logo ahead of blind origin guesses.
	cands := finder.FindCandidates(context.Background(), "Bartók Rádió (Mock)", rbSrv.URL+"/stream.mp3")
	if len(cands) == 0 {
		t.Fatal("expected MyOnlineRadio fallback candidate")
	}
	if cands[0].Source != SourceMyOnlineRadio || cands[0].URL != morSrv.URL+"/logos/bartok.png" || !cands[0].MatchExact {
		t.Fatalf("unexpected top candidate: %+v", cands[0])
	}
	if morCalls.Load() == 0 {
		t.Errorf("expected MyOnlineRadio to be called")
	}

	// 2. When RB already returns an exact favicon (and no numeric MetaSource ID), MyOnlineRadio fallback must NOT be called.
	morCalls.Store(0)
	rbFavicon.Store(true)
	cands2 := finder.FindCandidates(context.Background(), "Bartók Rádió", rbSrv.URL+"/stream.mp3")
	if len(cands2) == 0 || cands2[0].Source != SourceRadioBrowser {
		t.Fatalf("expected Radio Browser candidate first, got %+v", cands2)
	}
	if morCalls.Load() != 0 {
		t.Errorf("expected MyOnlineRadio not to be called when RB matched, got %d calls", morCalls.Load())
	}
}

func TestFinderEmptyByURLFaviconFallsBackToNameRBAndBeatsHomepageOG(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/json/stations/byurl":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]rbLogoStation{
				{
					Name:     "Bartók Rádió",
					URL:      srv.URL + "/4741/mr3.mp3",
					Favicon:  "",
					Homepage: srv.URL + "/",
				},
			})
		case "/json/stations/search":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]rbLogoStation{
				{Name: "Bartók Rádió", URL: "https://other.example/empty.mp3", Favicon: "   "},
				{Name: "Bartók Rádió", URL: "https://other.example/mr3.mp3", Favicon: srv.URL + "/logos/bartok_rb.png"},
			})
		case "/":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><head>
				<meta property="og:image" content="/wp-content/uploads/mediaklikk_og.jpg">
				<link rel="apple-touch-icon" sizes="180x180" href="/apple-touch-icon.png">
			</head></html>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg := Config{RadioBrowserURL: srv.URL, DownloadTimeout: 2 * time.Second}
	finder := NewFinder(cfg, NewDownloader(cfg))

	cands := finder.FindCandidates(context.Background(), "Bartók Rádió", srv.URL+"/4741/mr3.mp3")
	if len(cands) < 2 {
		t.Fatalf("expected RB and HTML fallback candidates, got %+v", cands)
	}
	if cands[0].Source != SourceRadioBrowser || cands[0].URL != srv.URL+"/logos/bartok_rb.png" || !cands[0].MatchExact {
		t.Fatalf("expected RB name favicon first, got %+v", cands[0])
	}
	for _, c := range cands {
		if strings.Contains(c.URL, "mediaklikk_og.jpg") {
			if !c.Generic {
				t.Errorf("expected portal og:image to be flagged Generic, got %+v", c)
			}
			if c.Score >= cands[0].Score {
				t.Errorf("expected portal og:image score (%d) < RB score (%d)", c.Score, cands[0].Score)
			}
		}
	}
}

func TestFinderWhitespaceByURLFaviconDoesNotStopNameLookup(t *testing.T) {
	var searchCalls atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/json/stations/byurl":
			_ = json.NewEncoder(w).Encode([]rbLogoStation{
				{Name: "Petőfi Rádió", URL: srv.URL + "/mr2.mp3", Favicon: "   "},
			})
		case "/json/stations/search":
			searchCalls.Add(1)
			_ = json.NewEncoder(w).Encode([]rbLogoStation{
				{Name: "Petőfi Rádió", URL: "https://other.example/mr2.mp3", Favicon: srv.URL + "/petofi.png"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg := Config{RadioBrowserURL: srv.URL, DownloadTimeout: 2 * time.Second}
	finder := NewFinder(cfg, NewDownloader(cfg))

	cands := finder.FindCandidates(context.Background(), "Petőfi Rádió", srv.URL+"/mr2.mp3")
	if len(cands) == 0 || cands[0].URL != srv.URL+"/petofi.png" {
		t.Fatalf("expected RB name match after whitespace byurl favicon, got %+v", cands)
	}
	if searchCalls.Load() == 0 {
		t.Errorf("expected name search to run when byurl favicon was whitespace")
	}
}

func TestFinderMyOnlineRadioIDAndExactMatchBeatHomepageOG(t *testing.T) {
	var rbReturnExact atomic.Bool

	var rbSrv *httptest.Server
	rbSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/json/stations/byurl":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]rbLogoStation{
				{Name: "Petőfi Rádió", URL: rbSrv.URL + "/mr2.mp3", Favicon: "", Homepage: rbSrv.URL + "/"},
			})
		case "/json/stations/search":
			w.Header().Set("Content-Type", "application/json")
			if rbReturnExact.Load() {
				_ = json.NewEncoder(w).Encode([]rbLogoStation{
					{Name: "Petőfi Rádió", URL: "https://other.example/mr2.mp3", Favicon: rbSrv.URL + "/rb_petofi.png"},
				})
				return
			}
			_ = json.NewEncoder(w).Encode([]rbLogoStation{})
		case "/":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><head>
				<meta property="og:image" content="/mediaklikk_share.jpg">
				<link rel="apple-touch-icon" sizes="180x180" href="/portal-touch.png">
			</head></html>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer rbSrv.Close()

	var morSrv *httptest.Server
	morSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/get-radio-list-songs" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{}`))
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/kereses" && r.URL.Query().Get("q") == "Saját Petőfi" {
			_, _ = w.Write([]byte(`<html><body></body></html>`))
			return
		}
		_, _ = w.Write([]byte(`<html><body>
			<a href="/petofi-radio" data-rid="198" title="Petőfi Rádió">
				<img src="` + morSrv.URL + `/logos/petofi_198.png" alt="Petőfi Rádió" />
				Petőfi Rádió
			</a>
			<a href="/bartok-radio" data-rid="199" title="Bartók Rádió">
				<img src="` + morSrv.URL + `/logos/bartok_199.png" alt="Bartók Rádió" />
				Bartók Rádió
			</a>
		</body></html>`))
	}))
	defer morSrv.Close()

	morClient := meta.NewMyOnlineRadioClient(meta.Config{
		MyOnlineRadioURL: morSrv.URL,
		HTTPTimeout:      2 * time.Second,
	})
	cfg := Config{
		RadioBrowserURL: rbSrv.URL,
		MyOnlineRadio:   morClient,
		DownloadTimeout: 2 * time.Second,
	}
	finder := NewFinder(cfg, NewDownloader(cfg))

	// A. Numeric MetaSource ID "198" with custom name beats homepage og:image and apple-touch-icon.
	candsA := finder.FindCandidatesWithMeta(context.Background(), "Saját Petőfi", rbSrv.URL+"/mr2.mp3", "198")
	if len(candsA) == 0 || candsA[0].Source != SourceMyOnlineRadio || candsA[0].URL != morSrv.URL+"/logos/petofi_198.png" {
		t.Fatalf("expected MyOnlineRadio ID candidate first, got %+v", candsA)
	}
	if candsA[0].Score < 90 || candsA[0].Score > 95 || !candsA[0].MatchExact {
		t.Errorf("expected MyOnlineRadio ID score in 90..95 and exact, got %+v", candsA[0])
	}

	// B. Exact name match without MetaSource ID beats homepage og:image and apple-touch-icon.
	candsB := finder.FindCandidatesWithMeta(context.Background(), "Bartók Rádió", rbSrv.URL+"/mr3.mp3", "")
	if len(candsB) == 0 || candsB[0].Source != SourceMyOnlineRadio || candsB[0].URL != morSrv.URL+"/logos/bartok_199.png" {
		t.Fatalf("expected MyOnlineRadio exact name match first, got %+v", candsB)
	}
	if candsB[0].Score < 90 || candsB[0].Score > 95 || !candsB[0].MatchExact {
		t.Errorf("expected MyOnlineRadio exact score in 90..95 and exact, got %+v", candsB[0])
	}

	// C. Numeric MetaSource ID "198" even outranks RB exact name match (95 vs 92).
	rbReturnExact.Store(true)
	candsC := finder.FindCandidatesWithMeta(context.Background(), "Petőfi Rádió", rbSrv.URL+"/mr2.mp3", "198")
	if len(candsC) < 2 || candsC[0].Source != SourceMyOnlineRadio || candsC[0].Score != 95 {
		t.Fatalf("expected MyOnlineRadio MetaSource ID #198 (95) above RB name match, got %+v", candsC)
	}
	if candsC[1].Source != SourceRadioBrowser {
		t.Errorf("expected RB name match second, got %+v", candsC[1])
	}
}

func TestFinderImageSearchFallbackAndPriority(t *testing.T) {
	var imgSrv *httptest.Server
	imgSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{
			"query": map[string]any{
				"pages": map[string]any{
					"1": map[string]any{
						"title": "File:Bartók Rádió logo.svg",
						"imageinfo": []map[string]any{
							{
								"url":       imgSrv.URL + "/orig/bartok.svg",
								"thumburl":  imgSrv.URL + "/thumb/bartok_256.png",
								"mime":      "image/svg+xml",
								"thumbmime": "image/png",
								"width":     512,
								"height":    512,
							},
						},
					},
					"2": map[string]any{
						"title": "File:Budapest skyline.jpg",
						"imageinfo": []map[string]any{
							{
								"url":    imgSrv.URL + "/skyline.jpg",
								"mime":   "image/jpeg",
								"width":  800,
								"height": 600,
							},
						},
					},
					"3": map[string]any{
						"title": "File:Bartók Rádió building.jpg",
						"imageinfo": []map[string]any{
							{
								"url":    imgSrv.URL + "/building.jpg",
								"mime":   "image/jpeg",
								"width":  800,
								"height": 600,
							},
						},
					},
				},
			},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer imgSrv.Close()

	var hostSrv *httptest.Server
	hostSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/json/stations/byurl", "/json/stations/search":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]rbLogoStation{})
		case "/":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><head><meta property="og:image" content="/mediaklikk_og.jpg"></head></html>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer hostSrv.Close()

	cfg := Config{
		RadioBrowserURL: hostSrv.URL,
		ImageSearchURL:  imgSrv.URL + "/w/api.php",
		DownloadTimeout: 2 * time.Second,
	}
	finder := NewFinder(cfg, NewDownloader(cfg))

	cands := finder.FindCandidates(context.Background(), "Bartók Rádió", hostSrv.URL+"/stream.mp3")
	if len(cands) == 0 {
		t.Fatal("expected image search fallback candidate")
	}
	if cands[0].Source != SourceImageSearch || cands[0].URL != imgSrv.URL+"/thumb/bartok_256.png" {
		t.Fatalf("expected Wikimedia raster thumburl first, got %+v", cands[0])
	}
	for _, c := range cands {
		if strings.Contains(c.URL, "skyline") || strings.Contains(c.URL, "building") || strings.HasSuffix(c.URL, ".svg") {
			t.Errorf("unexpected filtered candidate in results: %+v", c)
		}
	}
}

func TestFinderGenericPortalDetection(t *testing.T) {
	portalCands := ExtractHTMLIconsWithContext(
		`<meta property="og:image" content="https://mediaklikk.hu/wp-content/uploads/mediaklikk_og.jpg">`,
		"https://mediaklikk.hu/",
		"Bartók Rádió",
		"https://mediaklikk.hu/",
	)
	if len(portalCands) != 1 || !portalCands[0].Generic || portalCands[0].Score >= 30 {
		t.Fatalf("expected generic portal og:image flagged and low score, got %+v", portalCands)
	}

	specificPortalCands := ExtractHTMLIconsWithContext(
		`<meta property="og:image" content="https://mediaklikk.hu/uploads/bartok_logo.png">`,
		"https://mediaklikk.hu/bartok-radio/",
		"Bartók Rádió",
		"https://mediaklikk.hu/bartok-radio/",
	)
	if len(specificPortalCands) != 1 || specificPortalCands[0].Generic || specificPortalCands[0].Score >= 55 {
		t.Fatalf("expected station-specific og:image not generic and still below DB/image search, got %+v", specificPortalCands)
	}

	ownDomainCands := ExtractHTMLIconsWithContext(
		`<meta property="og:image" content="https://tilos.hu/img/og.png">`,
		"https://tilos.hu/",
		"Tilos Rádió",
		"https://tilos.hu/",
	)
	if len(ownDomainCands) != 1 || ownDomainCands[0].Generic {
		t.Fatalf("expected own-domain station homepage og:image not flagged generic, got %+v", ownDomainCands)
	}
}

func TestFinderTuneInSearchAndDownloadFallbacks(t *testing.T) {
	if got := buildTuneInQuery(".TESZT Radioparadise (FLAC)"); got != "Radio Paradise" {
		t.Errorf("buildTuneInQuery = %q, want %q", got, "Radio Paradise")
	}
	if got := buildTuneInQuery("ParkFM"); got != "Park FM" {
		t.Errorf("buildTuneInQuery(ParkFM) = %q, want %q", got, "Park FM")
	}

	tiURL := "https://cdn-profiles.tunein.com/s15877/images/logoq.png?t=1"
	alts := TuneInDownloadCandidates(tiURL)
	if len(alts) < 4 {
		t.Fatalf("expected TuneIn alternate CDN URLs, got %+v", alts)
	}
	if !strings.HasPrefix(alts[0], "http://cdn-profiles.tunein.com/") {
		t.Errorf("expected https://*.tunein.com normalized to http://, got %q", alts[0])
	}
	if alts[1] != "http://cdn-radiotime-logos.tunein.com/s15877d.png" {
		t.Errorf("unexpected fallback[1]: %q", alts[1])
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/Search.ashx" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"body": []map[string]any{
					{
						"type": "link",
						"text": "Group",
						"children": []map[string]any{
							{
								"type":     "audio",
								"guide_id": "s15877",
								"text":     "Retro Rádió",
								"image":    "https://cdn-profiles.tunein.com/s15877/images/logoq.png",
							},
						},
					},
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	cfg := Config{
		RadioBrowserURL: "",
		TuneInSearchURL: srv.URL + "/Search.ashx",
		ImageSearchURL:  "",
		DownloadTimeout: 2 * time.Second,
	}
	finder := NewFinder(cfg, NewDownloader(cfg))
	cands := finder.FindCandidates(context.Background(), "Retro Rádió", "")
	if len(cands) == 0 || cands[0].Source != SourceTuneIn || !cands[0].MatchExact {
		t.Fatalf("expected exact TuneIn candidate, got %+v", cands)
	}
	if !strings.HasPrefix(cands[0].URL, "http://") {
		t.Errorf("expected TuneIn image URL normalized to http://, got %q", cands[0].URL)
	}
}
