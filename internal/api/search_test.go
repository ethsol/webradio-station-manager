package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"webradio-station-manager/internal/meta"
	"webradio-station-manager/internal/radio"
)

func TestSearchEndpoints(t *testing.T) {
	rbMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/json/stations/search" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{
				"stationuuid":  "rb-1",
				"name":         "Bartók Rádió",
				"url_resolved": "https://icast.connectmedia.hu/4741/mr3.mp3",
				"codec":        "MP3",
				"bitrate":      128,
				"country":      "Hungary",
				"countrycode":  "HU",
				"language":     "hungarian",
				"tags":         "classical,public",
				"favicon":      "https://example.org/bartok.png",
				"votes":        300,
			},
		})
	}))
	defer rbMock.Close()

	morMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/kereses", "/search":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<a href="/petofi-radio" data-rid="198">Petőfi Rádió</a>`))
		case "/get-radio-list-songs":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"198":{"title":"Bagossy Brothers - Olyan Ő"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer morMock.Close()

	mockRadio, err := radio.NewMockRadioClient(t.TempDir())
	if err != nil {
		t.Fatalf("NewMockRadioClient: %v", err)
	}
	cfg := meta.Config{
		RadioBrowserURL:  rbMock.URL,
		MyOnlineRadioURL: morMock.URL,
		HTTPTimeout:      2 * time.Second,
	}
	srv, err := NewServer(Config{
		Radio:         mockRadio,
		Meta:          meta.NewManager(cfg),
		RadioBrowser:  meta.NewRadioBrowserClient(cfg),
		MyOnlineRadio: meta.NewMyOnlineRadioClient(cfg),
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()

	ts := httptest.NewServer(srv)
	defer ts.Close()

	// 1. Radio Browser search endpoint
	resp, err := http.Get(ts.URL + "/api/search/radiobrowser?name=bartok&country=HU&limit=5")
	if err != nil {
		t.Fatalf("GET radiobrowser: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("radiobrowser status = %d, want 200", resp.StatusCode)
	}
	var rbRes meta.RadioBrowserSearchResult
	if err := json.NewDecoder(resp.Body).Decode(&rbRes); err != nil {
		t.Fatalf("decode rbRes: %v", err)
	}
	if rbRes.Count != 1 || rbRes.Stations[0].Name != "Bartók Rádió" {
		t.Fatalf("unexpected rbRes: %+v", rbRes)
	}

	// 2. Invalid limit returns 400
	respBad, err := http.Get(ts.URL + "/api/search/radiobrowser?limit=abc")
	if err != nil {
		t.Fatalf("GET bad limit: %v", err)
	}
	respBad.Body.Close()
	if respBad.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad limit status = %d, want 400", respBad.StatusCode)
	}

	// 3. MyOnlineRadio search requires q
	respMissing, err := http.Get(ts.URL + "/api/search/myonlineradio")
	if err != nil {
		t.Fatalf("GET mor missing q: %v", err)
	}
	respMissing.Body.Close()
	if respMissing.StatusCode != http.StatusBadRequest {
		t.Fatalf("mor missing q status = %d, want 400", respMissing.StatusCode)
	}

	// 4. MyOnlineRadio search success
	respMOR, err := http.Get(ts.URL + "/api/search/myonlineradio?q=petofi&country=HU")
	if err != nil {
		t.Fatalf("GET mor: %v", err)
	}
	defer respMOR.Body.Close()
	if respMOR.StatusCode != http.StatusOK {
		t.Fatalf("mor status = %d, want 200", respMOR.StatusCode)
	}
	var morRes meta.MyOnlineRadioSearchResult
	if err := json.NewDecoder(respMOR.Body).Decode(&morRes); err != nil {
		t.Fatalf("decode morRes: %v", err)
	}
	if morRes.Count != 1 || morRes.Stations[0].ID != "198" || morRes.Stations[0].CurrentTitle != "Bagossy Brothers - Olyan Ő" {
		t.Fatalf("unexpected morRes: %+v", morRes)
	}

	// 5. Countries endpoint
	respCountries, err := http.Get(ts.URL + "/api/search/myonlineradio/countries")
	if err != nil {
		t.Fatalf("GET countries: %v", err)
	}
	defer respCountries.Body.Close()
	if respCountries.StatusCode != http.StatusOK {
		t.Fatalf("countries status = %d, want 200", respCountries.StatusCode)
	}
	var countriesBody struct {
		Countries []meta.MyOnlineRadioCountry `json:"countries"`
	}
	if err := json.NewDecoder(respCountries.Body).Decode(&countriesBody); err != nil {
		t.Fatalf("decode countries: %v", err)
	}
	if len(countriesBody.Countries) == 0 || countriesBody.Countries[0].Code != "HU" || !countriesBody.Countries[0].FirmwareCompatible {
		t.Fatalf("unexpected countries list: %+v", countriesBody.Countries)
	}
}
