package meta

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestIsValidMyOnlineRadioID(t *testing.T) {
	valid := []string{"1", "198", "123456789"}
	for _, id := range valid {
		if !IsValidMyOnlineRadioID(id) {
			t.Errorf("IsValidMyOnlineRadioID(%q) = false, want true", id)
		}
	}
	invalid := []string{"", "0", "00", "1234567890", "19a", "-1", "https://example.org"}
	for _, id := range invalid {
		if IsValidMyOnlineRadioID(id) {
			t.Errorf("IsValidMyOnlineRadioID(%q) = true, want false", id)
		}
	}
}

func TestParseMyOnlineRadioHTMLAndJSON(t *testing.T) {
	doc := `
	<html><body>
		<div class="radio-list">
			<a href="/petofi-radio" data-rid="198" title="Petőfi Rádió">
				<img src="/img/petofi.png" alt="Petőfi Rádió" />
				<span>Petőfi Rádió</span>
			</a>
			<a href="/bartok-radio" data-radio-id="202">Bartók Rádió</a>
			<div data-id="0">Invalid zero</div>
			<div data-id="9999999999">Too long</div>
		</div>
		<script>
			window.__RADIOS__ = [
				{"rid": 305, "name": "Kossuth Rádió", "slug": "kossuth-radio", "logo": "/img/kossuth.png"},
				{"id": "198", "name": "Petőfi Rádió", "slug": "petofi-radio"}
			];
		</script>
	</body></html>`

	items := ParseMyOnlineRadioContent([]byte(doc), "text/html", "https://myonlineradio.hu", "HU", true, "myonlineradio_search")
	byID := make(map[string]MyOnlineRadioStation, len(items))
	for _, it := range items {
		byID[it.ID] = it
	}

	if len(byID) != 3 {
		t.Fatalf("expected 3 valid unique stations, got %d: %+v", len(byID), items)
	}
	if byID["198"].Name != "Petőfi Rádió" || byID["198"].PageURL != "https://myonlineradio.hu/petofi-radio" || byID["198"].LogoURL != "https://myonlineradio.hu/img/petofi.png" {
		t.Errorf("unexpected station 198: %+v", byID["198"])
	}
	if byID["202"].Name != "Bartók Rádió" {
		t.Errorf("unexpected station 202: %+v", byID["202"])
	}
	if byID["305"].Name != "Kossuth Rádió" || byID["305"].PageURL != "https://myonlineradio.hu/kossuth-radio" {
		t.Errorf("unexpected station 305: %+v", byID["305"])
	}

	// JSON envelope format
	jsonDoc := `{"radios":[{"id":411,"name":"Retro Rádió","slug":"retro-radio","logo":"/img/retro.png"}]}`
	jsonItems := ParseMyOnlineRadioContent([]byte(jsonDoc), "application/json", "https://myonlineradio.hu", "HU", true, "myonlineradio_search")
	if len(jsonItems) != 1 || jsonItems[0].ID != "411" || jsonItems[0].Name != "Retro Rádió" {
		t.Fatalf("unexpected JSON parsed stations: %+v", jsonItems)
	}

	// Firmware /get-radio-list-songs format
	songsJSON := `{"198":{"title":"Azahriah - Four Moods"},"202":{"title":"Bartók Béla - Concerto"},"bad":{"title":"ignored"}}`
	songs, err := ParseMyOnlineRadioSongsJSON([]byte(songsJSON))
	if err != nil {
		t.Fatalf("ParseMyOnlineRadioSongsJSON error: %v", err)
	}
	if len(songs) != 2 || songs["198"] != "Azahriah - Four Moods" || songs["202"] != "Bartók Béla - Concerto" {
		t.Fatalf("unexpected songs map: %+v", songs)
	}
}

func TestMyOnlineRadioClientSearchWithSongEnrichment(t *testing.T) {
	var sawSongsHeaders bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/kereses", "/search":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`
				<a href="/petofi-radio" data-rid="198">Petőfi Rádió</a>
				<a href="/petofi-rock" data-rid="199">Petőfi Rock</a>
				<a href="/bartok-radio" data-rid="202">Bartók Rádió</a>
			`))
		case "/get-radio-list-songs":
			if r.Header.Get("X-Requested-With") == "XMLHttpRequest" && r.Header.Get("Referer") != "" {
				sawSongsHeaders = true
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"198":{"title":"Carson Coma - Kék Hullám"},"199":{"title":"Tankcsapda - Mennyország"}}`))
		case "/retro-radio":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<html><head><title>Retro Rádió - Élő adás</title></head><body><script>var rid = 411;</script></body></html>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := NewMyOnlineRadioClient(Config{
		MyOnlineRadioURL: srv.URL,
		UserAgent:        "FusionBeatTest/1.0",
		HTTPTimeout:      2 * time.Second,
	})

	// Accent-insensitive search ("petofi" matches "Petőfi Rádió" and "Petőfi Rock")
	res, err := client.Search(context.Background(), MyOnlineRadioQuery{
		Query:   "petofi radio",
		Country: "HU",
		Limit:   10,
	})
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}
	if !sawSongsHeaders {
		t.Error("expected firmware-compatible AJAX headers on /get-radio-list-songs")
	}
	if res.Count != 1 && res.Count != 2 {
		t.Fatalf("unexpected count %d: %+v", res.Count, res.Stations)
	}
	if res.Stations[0].ID != "198" || !res.Stations[0].ExactMatch {
		t.Fatalf("expected 198 exact match first, got %+v", res.Stations[0])
	}
	if res.Stations[0].CurrentTitle != "Carson Coma - Kék Hullám" {
		t.Errorf("expected live title enriched from /get-radio-list-songs, got %q", res.Stations[0].CurrentTitle)
	}

	// Direct station page URL lookup
	pageRes, err := client.Search(context.Background(), MyOnlineRadioQuery{
		Query: srv.URL + "/retro-radio",
	})
	if err != nil {
		t.Fatalf("page URL Search failed: %v", err)
	}
	if pageRes.Count != 1 || pageRes.Stations[0].ID != "411" || pageRes.Stations[0].Name != "Retro Rádió" {
		t.Fatalf("unexpected page lookup result: %+v", pageRes)
	}
}

func TestMyOnlineRadioClientErrors(t *testing.T) {
	srv403 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv403.Close()

	client := NewMyOnlineRadioClient(Config{
		MyOnlineRadioURL: srv403.URL,
		HTTPTimeout:      2 * time.Second,
	})

	if _, err := client.Search(context.Background(), MyOnlineRadioQuery{Query: ""}); err == nil {
		t.Error("expected error for empty query")
	}

	_, err := client.Search(context.Background(), MyOnlineRadioQuery{Query: "petofi"})
	if err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("expected HTTP 403 error message, got: %v", err)
	}
}

func TestIsPlaceholderImageURL(t *testing.T) {
	placeholders := []string{
		"",
		"data:image/gif;base64,R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7",
		"https://myonlineradio.hu/public/img/1x1.png",
		"https://example.org/assets/spacer.gif",
		"https://example.org/img/blank.png",
		"https://example.org/img/transparent.png",
		"https://example.org/img/placeholder_logo.png",
		"https://pixel.barion.com/a.gif?ba_pixel_id='BP-0000000000-00'&ev=contentView&noscript=1",
		"https://myonlineradio.hu/public/img/logo/myonlineradio_hu.webp",
	}
	for _, u := range placeholders {
		if !IsPlaceholderImageURL(u) {
			t.Errorf("IsPlaceholderImageURL(%q) = false, want true", u)
		}
	}

	real := []string{
		"https://myonlineradio.hu/public/uploads/radio_img/mr3-bartok-radio/play_250_250.jpg",
		"https://myonlineradio.hu/public/uploads/radio_img/mr2-petofi-radio/list_45.jpg",
		"https://myonlineradio.hu/public/uploads/radio_img/oxygen-music/play_250_250.png",
		"https://radio.example.org/logo.png",
	}
	for _, u := range real {
		if IsPlaceholderImageURL(u) {
			t.Errorf("IsPlaceholderImageURL(%q) = true, want false", u)
		}
	}
}

func TestParseMyOnlineRadioRealMarkupAndLazyLoad(t *testing.T) {
	// 1. Live homepage anchor uses data-src for base64 stream URL and src="/public/img/1x1.png"
	//    with real image in data-lazy-load.
	homeHTML := `<html><body>
		<a data-pNum="1" data-rid="11" class="button1 hasImg mradio" data-src="aHR0cHM6Ly9pY2FzdC5jb25uZWN0bWVkaWEuaHUvNDc0MS9tcjMubXAz" data-name="Bartók Rádió" href="/mr3-bartok-radio" title="Bartók Rádió - Online Rádió">
			<div class="radio-info-cont"><div class="radio-title"><span>Bartók Rádió</span></div></div>
			<img class="js-img-lload" src="/public/img/1x1.png" data-lazy-load="https://myonlineradio.hu/public/uploads/radio_img/mr3-bartok-radio/list_45.jpg" height="45" width="45" alt="Bartók Rádió logó">
		</a>
		<a data-pNum="1" data-rid="4" class="button1 hasImg mradio" data-src="aHR0cHM6Ly9pY2FzdC5jb25uZWN0bWVkaWEuaHUvNDczOC9tcjIubXAz" data-name="Petőfi Rádió" href="/mr2-petofi-radio" title="Petőfi Rádió - Online Rádió">
			<div class="radio-info-cont"><div class="radio-title"><span>Petőfi Rádió</span></div></div>
			<img class="js-img-lload" src="/public/img/1x1.png" data-lazy-load="https://myonlineradio.hu/public/uploads/radio_img/mr2-petofi-radio/list_45.jpg" height="45" width="45" alt="Petőfi Rádió logó">
		</a>
		<a data-rid="99" data-name="Original Attr Radio" href="/orig-radio">
			<img src="https://example.org/spacer.gif" data-original="https://example.org/uploads/orig_128.png" srcset="/uploads/orig_64.png 64w, /uploads/orig_256.png 256w" alt="Original">
		</a>
		<a data-rid="100" data-name="Srcset Only Radio" href="/srcset-radio">
			<img src="/public/img/1x1.png" srcset="https://myonlineradio.hu/public/uploads/radio_img/srcset/list_45.png 45w, https://myonlineradio.hu/public/uploads/radio_img/srcset/play_250_250.png 250w" alt="Srcset">
		</a>
		<a data-rid="101" data-name="WebP OnError Radio" href="/webp-radio">
			<img onerror="this.onerror=null; this.src='https://myonlineradio.hu/public/uploads/radio_img/webp-radio/play_250_250.jpg'" src="https://myonlineradio.hu/public/uploads/radio_img/webp-radio/play_250_250.webp" alt="WebP">
		</a>
	</body></html>`

	items := ParseMyOnlineRadioContent([]byte(homeHTML), "text/html", "https://myonlineradio.hu", "HU", true, "myonlineradio_directory")
	byID := make(map[string]MyOnlineRadioStation, len(items))
	for _, it := range items {
		byID[it.ID] = it
	}
	if byID["11"].LogoURL != "https://myonlineradio.hu/public/uploads/radio_img/mr3-bartok-radio/list_45.jpg" {
		t.Errorf("Bartók logo mismatch: %+v", byID["11"])
	}
	if byID["4"].LogoURL != "https://myonlineradio.hu/public/uploads/radio_img/mr2-petofi-radio/list_45.jpg" {
		t.Errorf("Petőfi logo mismatch: %+v", byID["4"])
	}
	if byID["99"].LogoURL != "https://example.org/uploads/orig_128.png" {
		t.Errorf("data-original logo mismatch: %+v", byID["99"])
	}
	if byID["100"].LogoURL != "https://myonlineradio.hu/public/uploads/radio_img/srcset/play_250_250.png" {
		t.Errorf("srcset highest-res logo mismatch: %+v", byID["100"])
	}
	if byID["101"].LogoURL != "https://myonlineradio.hu/public/uploads/radio_img/webp-radio/play_250_250.jpg" {
		t.Errorf("onerror JPEG fallback logo mismatch: %+v", byID["101"])
	}

	// 2. Live search page has archive rows with data-id="3" + SoundCloud iframe data-src,
	//    and real station result row with play_250_250.jpg (without data-rid).
	//    Client must skip archive rows, fall back to homepage for numeric data-rid,
	//    and upgrade list_45.jpg -> play_250_250.jpg!
	searchHTML := `<html><body>
		<a class="radio-result-row" href="mr2-petofi-radio" target="_blank">
			<div class="col1"><img height="90" src="https://myonlineradio.hu/public/uploads/radio_img/mr2-petofi-radio/play_250_250.jpg" alt="Petőfi Rádió"></div>
			<div class="col2"><div class="row1">Petőfi Rádió - Petőfi Rádió Online</div></div>
		</a>
		<a class="radio-result-row fullw newListContLink" data-id="999" href="https://example.org/news">News item about Petőfi Rádió</a>
		<div class="radio-result-row fullw" data-id="3">
			<div class="col2"><div class="row1">Petőfi Rádió - Ezek a dalok</div></div>
			<div><iframe width="100%" height="166" data-src="https://w.soundcloud.com/player?url=https%3A%2F%2Fapi.soundcloud.com%2Ftracks%2F1"></iframe></div>
			<div class="date1">Feltöltve: 2025.07.04.</div>
		</div>
	</body></html>`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/kereses", "/search":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(searchHTML))
		case "/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(strings.ReplaceAll(homeHTML, "https://myonlineradio.hu", "http://"+r.Host)))
		case "/get-radio-list-songs":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := NewMyOnlineRadioClient(Config{
		MyOnlineRadioURL: srv.URL,
		HTTPTimeout:      2 * time.Second,
	})
	res, err := client.Search(context.Background(), MyOnlineRadioQuery{Query: "Petőfi Rádió", Limit: 5})
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}
	if len(res.Stations) == 0 {
		t.Fatal("expected Petőfi Rádió station")
	}
	top := res.Stations[0]
	if top.ID != "4" {
		t.Errorf("expected real data-rid 4 (not archive data-id 3), got %+v", top)
	}
	if !strings.HasSuffix(top.LogoURL, "/public/uploads/radio_img/mr2-petofi-radio/play_250_250.jpg") {
		t.Errorf("expected logo upgraded to play_250_250.jpg from search row, got %q", top.LogoURL)
	}
}
