package meta

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRadioBrowserSearchFiltersAndNormalization(t *testing.T) {
	var gotQuery string
	var gotUA string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/json/stations/search" {
			http.NotFound(w, r)
			return
		}
		gotQuery = r.URL.RawQuery
		gotUA = r.Header.Get("User-Agent")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{
				"stationuuid":  "uuid-1",
				"name":         "  Petőfi   Rádió  ",
				"url":          "http://old.example.org/petofi.mp3",
				"url_resolved": "https://icast.connectmedia.hu/4738/mr2.mp3",
				"codec":        "MP3",
				"bitrate":      128,
				"country":      "Hungary",
				"countrycode":  "hu",
				"language":     "hungarian",
				"tags":         "pop, public radio, Pop, , hungarian",
				"favicon":      "https://example.org/petofi.png",
				"homepage":     "https://petofilive.hu",
				"votes":        420,
				"clickcount":   900,
				"lastcheckok":  1,
			},
			{
				"stationuuid":  "uuid-dup",
				"name":         "Petőfi Rádió Duplicate",
				"url_resolved": "https://ICAST.CONNECTMEDIA.HU/4738/mr2.mp3",
				"codec":        "MP3",
				"bitrate":      128,
			},
			{
				"stationuuid":  "uuid-space",
				"name":         "Space URL FM",
				"url":          "https://stream.example.org/live one.mp3",
				"codec":        "AAC",
				"bitrate":      96,
				"country":      "Hungary",
				"countrycode":  "HU",
				"favicon":      "javascript:alert(1)",
				"votes":        50,
			},
			{
				"stationuuid":  "uuid-bad",
				"name":         "Bad Creds FM",
				"url":          "https://user:pass@stream.example.org/live.mp3",
				"codec":        "MP3",
				"bitrate":      64,
			},
		})
	}))
	defer srv.Close()

	client := NewRadioBrowserClient(Config{
		RadioBrowserURL: srv.URL,
		UserAgent:       "FusionBeatTest/1.0",
		HTTPTimeout:     2 * time.Second,
	})

	hideBroken := true
	res, err := client.Search(context.Background(), RadioBrowserSearchQuery{
		Name:       "petofi",
		Country:    "hu",
		Language:   "hungarian",
		Tag:        "pop",
		Limit:      10,
		Order:      "clickcount",
		HideBroken: &hideBroken,
	})
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}

	if gotUA != "FusionBeatTest/1.0" {
		t.Errorf("User-Agent = %q, want FusionBeatTest/1.0", gotUA)
	}
	for _, want := range []string{"name=petofi", "countrycode=HU", "language=hungarian", "tag=pop", "limit=10", "order=clickcount", "reverse=true", "hidebroken=true"} {
		if !strings.Contains(gotQuery, want) {
			t.Errorf("query %q missing %q", gotQuery, want)
		}
	}

	if res.Count != 3 || len(res.Stations) != 3 {
		t.Fatalf("got %d stations (dedupe expected 3), %+v", res.Count, res.Stations)
	}

	first := res.Stations[0]
	if first.Name != "Petőfi Rádió" {
		t.Errorf("first.Name = %q", first.Name)
	}
	if first.URL != "https://icast.connectmedia.hu/4738/mr2.mp3" {
		t.Errorf("first.URL = %q", first.URL)
	}
	if first.OriginalURL != "http://old.example.org/petofi.mp3" {
		t.Errorf("first.OriginalURL = %q", first.OriginalURL)
	}
	if first.CountryCode != "HU" || first.Bitrate != 128 || first.Codec != "MP3" {
		t.Errorf("unexpected metadata on first station: %+v", first)
	}
	if len(first.Tags) != 3 || first.Tags[0] != "pop" || first.Tags[1] != "public radio" || first.Tags[2] != "hungarian" {
		t.Errorf("unexpected deduplicated tags: %+v", first.Tags)
	}
	if !first.Valid || first.Favicon != "https://example.org/petofi.png" {
		t.Errorf("unexpected validity/favicon: %+v", first)
	}

	second := res.Stations[1]
	if second.URL != "https://stream.example.org/live%20one.mp3" || !second.Valid {
		t.Errorf("expected space-encoded valid URL, got %+v", second)
	}
	if second.Favicon != "" {
		t.Errorf("expected javascript: favicon stripped, got %q", second.Favicon)
	}

	third := res.Stations[2]
	if third.Valid || third.Issue == "" {
		t.Errorf("expected credential URL flagged invalid, got %+v", third)
	}
}

func TestRadioBrowserSearchLimitAndErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("name") {
		case "error500":
			w.WriteHeader(http.StatusInternalServerError)
		case "badjson":
			_, _ = w.Write([]byte("{not-json"))
		case "slow":
			time.Sleep(120 * time.Millisecond)
			_, _ = w.Write([]byte("[]"))
		default:
			_, _ = w.Write([]byte(`[{"name":"A","url":"https://a.example.org/1"},{"name":"B","url":"https://b.example.org/2"}]`))
		}
	}))
	defer srv.Close()

	client := NewRadioBrowserClient(Config{
		RadioBrowserURL: srv.URL,
		HTTPTimeout:     2 * time.Second,
	})

	// Limit clamping to requested 1
	res, err := client.Search(context.Background(), RadioBrowserSearchQuery{Name: "ok", Limit: 1})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(res.Stations) != 1 {
		t.Fatalf("expected 1 station, got %d", len(res.Stations))
	}

	if _, err := client.Search(context.Background(), RadioBrowserSearchQuery{Name: "error500"}); err == nil {
		t.Error("expected error for HTTP 500")
	}
	if _, err := client.Search(context.Background(), RadioBrowserSearchQuery{Name: "badjson"}); err == nil {
		t.Error("expected error for invalid JSON")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := client.Search(ctx, RadioBrowserSearchQuery{Name: "slow"}); err == nil {
		t.Error("expected timeout error")
	}
}
