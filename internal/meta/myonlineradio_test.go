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
