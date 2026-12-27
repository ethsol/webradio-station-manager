package radio

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func makeTestPNG(tag string) []byte {
	var b bytes.Buffer
	b.Write(pngMagicSignature)
	b.WriteString(tag)
	return b.Bytes()
}

type mockESP32 struct {
	mu             sync.Mutex
	server         *httptest.Server
	playlistRaw    string
	logos          map[string][]byte
	totalBytes     int64
	usedBytes      int64
	player         PlayerState
	events         []string
	maxConcurrent  atomic.Int32
	curConcurrent  atomic.Int32
	fail503Once    map[string]bool
	fail507OnFile  string
	fail403OnPath  string
	requireHeaders bool
}

func newMockESP32(t *testing.T) *mockESP32 {
	t.Helper()
	m := &mockESP32{
		logos:          make(map[string][]byte),
		totalBytes:     1024 * 1024, // 1 MiB
		usedBytes:      200 * 1024,  // 200 KiB used -> 824 KiB free
		fail503Once:    make(map[string]bool),
		requireHeaders: true,
		player: PlayerState{
			Ready:            true,
			Playing:          true,
			Station:          1,
			Count:            2,
			Volume:           45,
			PlaylistRevision: 101,
			LogoRevision:     202,
			StationName:      "Bartók Rádió",
		},
	}

	m.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := m.curConcurrent.Add(1)
		defer m.curConcurrent.Add(-1)
		for {
			prev := m.maxConcurrent.Load()
			if cur <= prev || m.maxConcurrent.CompareAndSwap(prev, cur) {
				break
			}
		}

		// Simulate tiny delay so concurrent requests would overlap if not serialized.
		time.Sleep(5 * time.Millisecond)

		m.mu.Lock()
		defer m.mu.Unlock()

		key := r.Method + " " + r.URL.RequestURI()
		if m.fail403OnPath != "" && strings.HasPrefix(r.URL.Path, m.fail403OnPath) {
			http.Error(w, "Forbidden by test", http.StatusForbidden)
			return
		}
		if m.fail503Once[key] {
			delete(m.fail503Once, key)
			http.Error(w, "Player busy", http.StatusServiceUnavailable)
			return
		}

		switch r.URL.Path {
		case "/api/player":
			if r.Method != http.MethodGet {
				http.Error(w, "method", http.StatusMethodNotAllowed)
				return
			}
			m.events = append(m.events, "GET /api/player")
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_ = json.NewEncoder(w).Encode(m.player)

		case "/api/station-manager":
			if m.requireHeaders && r.Header.Get("X-FusionBeat-Manager") != "1" {
				http.Error(w, "Station Manager header required", http.StatusForbidden)
				return
			}
			body, _ := io.ReadAll(r.Body)
			action := string(body)
			if action != "begin" && action != "end" {
				http.Error(w, "Unknown command", http.StatusBadRequest)
				return
			}
			m.player.StationManager = action == "begin"
			if action == "begin" {
				m.player.Playing = false
			}
			m.events = append(m.events, "POST /api/station-manager:"+action)
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte("Queued"))

		case "/api/playlist":
			if r.Method == http.MethodGet {
				m.events = append(m.events, "GET /api/playlist")
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				_, _ = w.Write([]byte(m.playlistRaw))
				return
			}
			if r.Method == http.MethodPost {
				if m.requireHeaders && r.Header.Get("X-FusionBeat-Editor") != "1" {
					http.Error(w, "Editor header required", http.StatusForbidden)
					return
				}
				body, _ := io.ReadAll(r.Body)
				m.playlistRaw = string(body)
				m.player.PlaylistRevision++
				m.events = append(m.events, "POST /api/playlist")
				w.WriteHeader(http.StatusAccepted)
				_, _ = w.Write([]byte("Saved; live reload queued"))
				return
			}

		case "/api/station-logo":
			switch r.Method {
			case http.MethodGet:
				if r.URL.Query().Get("list") == "1" {
					m.events = append(m.events, "GET /api/station-logo?list=1")
					w.Header().Set("Content-Type", "text/tab-separated-values; charset=utf-8")
					fmt.Fprintf(w, "#storage\t%d\t%d\n", m.totalBytes, m.usedBytes)
					for name, data := range m.logos {
						fmt.Fprintf(w, "%s\t%d\n", name, len(data))
					}
					return
				}
				name := r.URL.Query().Get("name")
				data, ok := m.logos[name]
				if !ok {
					http.Error(w, "Station logo file not found", http.StatusNotFound)
					return
				}
				m.events = append(m.events, "GET /api/station-logo?name="+name)
				if name == "map.csv" {
					w.Header().Set("Content-Type", "text/csv; charset=utf-8")
				} else {
					w.Header().Set("Content-Type", "image/png")
				}
				_, _ = w.Write(data)

			case http.MethodPost:
				if m.requireHeaders && r.Header.Get("X-FusionBeat-Logo") != "1" {
					http.Error(w, "Station-logo header required", http.StatusForbidden)
					return
				}
				name := r.Header.Get("X-FusionBeat-Filename")
				if !IsValidEsp32LogoName(name) {
					http.Error(w, "Bad filename", http.StatusBadRequest)
					return
				}
				if m.fail507OnFile == name {
					m.events = append(m.events, "POST /api/station-logo:"+name+":507")
					http.Error(w, "Not enough LittleFS space while preserving the 64 KiB safety reserve", http.StatusInsufficientStorage)
					return
				}
				data, _ := io.ReadAll(r.Body)
				if name != "map.csv" && !bytes.HasPrefix(data, pngMagicSignature) {
					http.Error(w, "Not a PNG", http.StatusBadRequest)
					return
				}
				m.logos[name] = data
				if name == "map.csv" {
					m.player.LogoRevision++
				}
				m.events = append(m.events, "POST /api/station-logo:"+name)
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte("Saved"))

			case http.MethodDelete:
				if m.requireHeaders && r.Header.Get("X-FusionBeat-Logo") != "1" {
					http.Error(w, "Station-logo header required", http.StatusForbidden)
					return
				}
				name := r.URL.Query().Get("name")
				if name == "map.csv" {
					http.Error(w, "Cannot delete map.csv", http.StatusBadRequest)
					return
				}
				if _, ok := m.logos[name]; !ok {
					http.Error(w, "Not found", http.StatusNotFound)
					return
				}
				delete(m.logos, name)
				m.events = append(m.events, "DELETE /api/station-logo:"+name)
				_, _ = w.Write([]byte("Removed"))
			}

		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(m.server.Close)
	return m
}

func TestEsp32NormalizeBaseURL(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"192.168.1.50", "http://192.168.1.50", true},
		{"192.168.1.50:8080/", "http://192.168.1.50:8080", true},
		{"fusionbeat.local", "http://fusionbeat.local", true},
		{"https://radio.example.com/api/", "https://radio.example.com/api", true},
		{"", "", false},
		{"ftp://192.168.1.50", "", false},
	}
	for _, tc := range cases {
		got, err := NormalizeBaseURL(tc.in)
		if tc.ok && err != nil {
			t.Errorf("NormalizeBaseURL(%q) unexpected error: %v", tc.in, err)
		}
		if !tc.ok && err == nil {
			t.Errorf("NormalizeBaseURL(%q) expected error, got %q", tc.in, got)
		}
		if tc.ok && got != tc.want {
			t.Errorf("NormalizeBaseURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestEsp32ReadAndWriteOrderAndProtection(t *testing.T) {
	ctx := context.Background()
	esp := newMockESP32(t)

	// Seed radio with V3 + 6th gain column, a normal PNG, an orphan PNG, map.csv, and protected plmode*.png.
	esp.playlistRaw = strings.Join([]string{
		"#FUSIONBEAT_PLAYLIST_V3",
		"Bartók Rádió\thttps://icast.connectmedia.hu/4741/mr3.mp3\t1\t\t\t-1.5",
		"Petőfi Rádió\thttps://icast.connectmedia.hu/4738/mr2.mp3\t0\tPop\t198\t+2.0",
	}, "\n") + "\n"
	esp.logos["map.csv"] = []byte("Bartók Rádió\tbartok.png\n")
	esp.logos["bartok.png"] = makeTestPNG("bartok-v1")
	esp.logos["orphan.png"] = makeTestPNG("orphan")
	esp.logos["plmodeweb.png"] = makeTestPNG("protected-web")
	esp.logos["plmodebt.png"] = makeTestPNG("protected-bt")

	client, err := NewEsp32RadioClient(Esp32Config{
		BaseURL:    esp.server.URL,
		RetryDelay: 1 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewEsp32RadioClient: %v", err)
	}

	// Verify DeleteLogo refuses protected files locally.
	for _, protected := range []string{"map.csv", "plmodeweb.png", "plmodesd.png", "plmodedlna.png", "plmodebt.png", "plmodecustom.png"} {
		if err := client.DeleteLogo(ctx, protected); !errors.Is(err, ErrForbidden) {
			t.Errorf("DeleteLogo(%q): want ErrForbidden, got %v", protected, err)
		}
	}

	staging, err := NewMockRadioClient(t.TempDir())
	if err != nil {
		t.Fatalf("NewMockRadioClient: %v", err)
	}

	// --- PullToStaging ---
	readRes, err := client.PullToStaging(ctx, staging, nil)
	if err != nil {
		t.Fatalf("PullToStaging: %v", err)
	}
	if readRes.StationCount != 2 || readRes.LogoCount != 2 || readRes.Downloaded != 3 {
		t.Fatalf("unexpected read result: %+v", readRes)
	}

	// Verify 6th gain column survived round-trip into staging.
	stagedStations, err := staging.ReadStations(ctx)
	if err != nil {
		t.Fatalf("staging.ReadStations: %v", err)
	}
	if len(stagedStations) != 2 {
		t.Fatalf("expected 2 staged stations, got %d", len(stagedStations))
	}
	if stagedStations[0].LearnedGainTenthsDB == nil || *stagedStations[0].LearnedGainTenthsDB != -15 {
		t.Fatalf("expected station[0] gain -15, got %v", stagedStations[0].LearnedGainTenthsDB)
	}
	if stagedStations[1].LearnedGainTenthsDB == nil || *stagedStations[1].LearnedGainTenthsDB != 20 {
		t.Fatalf("expected station[1] gain +20, got %v", stagedStations[1].LearnedGainTenthsDB)
	}

	// Verify Read started with begin and ended with end.
	esp.mu.Lock()
	if len(esp.events) < 2 || esp.events[0] != "POST /api/station-manager:begin" || esp.events[len(esp.events)-1] != "POST /api/station-manager:end" {
		t.Fatalf("expected begin..end on read, got events: %v", esp.events)
	}
	esp.events = nil
	esp.mu.Unlock()

	// Modify staging: update map.csv to keep bartok.png (unchanged!) and add petofi.png (new),
	// so orphan.png must be deleted, bartok.png skipped, petofi.png uploaded, map.csv uploaded,
	// playlist uploaded, and plmode*.png untouched!
	if err := staging.WriteLogo(ctx, "petofi.png", makeTestPNG("petofi-v1")); err != nil {
		t.Fatalf("staging.WriteLogo(petofi): %v", err)
	}
	if err := staging.WriteLogo(ctx, "map.csv", []byte("Bartók Rádió\tbartok.png\nPetőfi Rádió\tpetofi.png\n")); err != nil {
		t.Fatalf("staging.WriteLogo(map): %v", err)
	}

	writeRes, err := client.PushFromStaging(ctx, stagedStations, staging, nil)
	if err != nil {
		t.Fatalf("PushFromStaging: %v", err)
	}
	if writeRes.Deleted != 1 || writeRes.Uploaded != 1 || writeRes.Skipped != 1 {
		t.Fatalf("unexpected write result: %+v", writeRes)
	}

	// Check exact event sequence:
	// pre-flight read active map.csv + list -> begin -> DELETE true orphan -> POST petofi -> POST map.csv -> POST /api/playlist -> end.
	wantEvents := []string{
		"GET /api/station-logo?name=map.csv",
		"GET /api/station-logo?list=1",
		"POST /api/station-manager:begin",
		"GET /api/player",
		"DELETE /api/station-logo:orphan.png",
		"POST /api/station-logo:petofi.png",
		"POST /api/station-logo:map.csv",
		"POST /api/playlist",
		"POST /api/station-manager:end",
		"GET /api/station-logo?list=1",
		"GET /api/player",
	}
	esp.mu.Lock()
	gotEvents := append([]string(nil), esp.events...)
	_, hasWeb := esp.logos["plmodeweb.png"]
	_, hasBt := esp.logos["plmodebt.png"]
	_, hasMap := esp.logos["map.csv"]
	_, hasOrphan := esp.logos["orphan.png"]
	savedPlaylist := esp.playlistRaw
	esp.mu.Unlock()

	if !reflect.DeepEqual(gotEvents, wantEvents) {
		t.Fatalf("event order mismatch:\n got: %v\nwant: %v", gotEvents, wantEvents)
	}
	if !hasWeb || !hasBt || !hasMap {
		t.Fatalf("protected files were deleted: web=%v bt=%v map=%v", hasWeb, hasBt, hasMap)
	}
	if hasOrphan {
		t.Fatalf("orphan.png should have been deleted")
	}
	if !strings.Contains(savedPlaylist, "\t-1.5\n") || !strings.Contains(savedPlaylist, "\t+2.0\n") {
		t.Fatalf("6th gain column missing in uploaded playlist:\n%s", savedPlaylist)
	}
}

func TestEsp32SequentialRequestsAndRetry503(t *testing.T) {
	ctx := context.Background()
	esp := newMockESP32(t)
	esp.fail503Once["GET /api/player"] = true

	client, err := NewEsp32RadioClient(Esp32Config{
		BaseURL:    esp.server.URL,
		MaxRetries: 3,
		RetryDelay: 1 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewEsp32RadioClient: %v", err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := client.GetPlayer(ctx)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent GetPlayer failed: %v", err)
		}
	}
	if esp.maxConcurrent.Load() != 1 {
		t.Fatalf("expected strictly sequential requests (maxConcurrent=1), got %d", esp.maxConcurrent.Load())
	}
}

func TestEsp32ErrorHandlingAndEndSessionGuaranteed(t *testing.T) {
	ctx := context.Background()
	esp := newMockESP32(t)
	esp.fail507OnFile = "big.png"

	staging, err := NewMockRadioClient(t.TempDir())
	if err != nil {
		t.Fatalf("NewMockRadioClient: %v", err)
	}
	_ = staging.WriteLogo(ctx, "big.png", makeTestPNG("big-payload"))
	_ = staging.WriteLogo(ctx, "map.csv", []byte("Test\tbig.png\n"))

	client, err := NewEsp32RadioClient(Esp32Config{
		BaseURL:    esp.server.URL,
		RetryDelay: 1 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewEsp32RadioClient: %v", err)
	}

	stations := []Station{{Name: "Test", URL: "https://example.com/stream.mp3"}}
	_, err = client.PushFromStaging(ctx, stations, staging, nil)
	if !errors.Is(err, ErrInsufficientStorage) {
		t.Fatalf("expected ErrInsufficientStorage, got %v", err)
	}
	if !strings.Contains(err.Error(), "64 KiB") {
		t.Fatalf("expected Hungarian 64 KiB reserve message, got: %v", err)
	}

	esp.mu.Lock()
	events := append([]string(nil), esp.events...)
	stillActive := esp.player.StationManager
	esp.mu.Unlock()

	if stillActive {
		t.Fatalf("station_manager session must be ended after error")
	}
	if len(events) == 0 || events[len(events)-1] != "POST /api/station-manager:end" {
		t.Fatalf("expected end session after 507 error, got events: %v", events)
	}

	// Test 403 Forbidden handling.
	esp.fail403OnPath = "/api/station-manager"
	err = client.BeginSession(ctx)
	if !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden on 403, got %v", err)
	}
}

func TestEsp32ActiveMapProtectedUntilPostCommitAndForcePull(t *testing.T) {
	ctx := context.Background()
	esp := newMockESP32(t)

	esp.playlistRaw = "#FUSIONBEAT_PLAYLIST_V3\nOldStation\thttps://example.org/old.mp3\t0\t\t\n"
	esp.logos["map.csv"] = []byte("OldStation\told_active.png\n")
	esp.logos["old_active.png"] = makeTestPNG("AAA111") // same length as replacement below
	esp.logos["orphan.png"] = makeTestPNG("true-orphan")

	staging, err := NewMockRadioClient(t.TempDir())
	if err != nil {
		t.Fatalf("NewMockRadioClient: %v", err)
	}

	client, err := NewEsp32RadioClient(Esp32Config{
		BaseURL:    esp.server.URL,
		RetryDelay: 1 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewEsp32RadioClient: %v", err)
	}

	// First pull caches old_active.png into staging + manifest.
	if _, err := client.PullToStaging(ctx, staging, nil); err != nil {
		t.Fatalf("initial PullToStaging: %v", err)
	}

	// Mutate old_active.png on the radio to a DIFFERENT payload with the EXACT SAME BYTE SIZE.
	esp.mu.Lock()
	esp.logos["old_active.png"] = makeTestPNG("BBB222")
	esp.mu.Unlock()

	// Normal pull skips both PNGs because size + local manifest hash match.
	normalPull, err := client.PullToStaging(ctx, staging, nil)
	if err != nil {
		t.Fatalf("normal PullToStaging: %v", err)
	}
	if normalPull.Skipped != 2 {
		t.Fatalf("expected normal pull to skip 2 unchanged-size files, got %+v", normalPull)
	}

	// Forced pull re-downloads it despite matching size!
	forcedPull, err := client.PullToStagingWithOptions(ctx, staging, PullOptions{Force: true}, nil)
	if err != nil {
		t.Fatalf("forced PullToStaging: %v", err)
	}
	if forcedPull.Skipped != 0 || forcedPull.Downloaded < 2 {
		t.Fatalf("expected forced pull to re-download all files, got %+v", forcedPull)
	}
	gotBytes, _, err := staging.ReadLogo(ctx, "old_active.png")
	if err != nil || !bytes.Equal(gotBytes, makeTestPNG("BBB222")) {
		t.Fatalf("expected forced pull to update old_active.png content, got %q (err=%v)", string(gotBytes), err)
	}

	// Now replace map.csv with new_station.png (dropping old_active.png).
	// orphan.png MUST be deleted before upload; old_active.png MUST be deleted AFTER map.csv + playlist!
	if err := staging.WriteLogo(ctx, "new_station.png", makeTestPNG("new-station-logo")); err != nil {
		t.Fatalf("staging.WriteLogo(new_station): %v", err)
	}
	if err := staging.WriteLogo(ctx, "map.csv", []byte("NewStation\tnew_station.png\n")); err != nil {
		t.Fatalf("staging.WriteLogo(map): %v", err)
	}
	esp.mu.Lock()
	esp.events = nil
	esp.mu.Unlock()

	newStations := []Station{{Name: "NewStation", URL: "https://example.org/new.mp3"}}
	writeRes, err := client.PushFromStaging(ctx, newStations, staging, nil)
	if err != nil {
		t.Fatalf("PushFromStaging: %v", err)
	}
	if writeRes.Deleted != 2 || writeRes.Uploaded != 1 {
		t.Fatalf("expected 2 deletes (1 pre + 1 post) and 1 upload, got %+v", writeRes)
	}

	wantEvents := []string{
		"GET /api/station-logo?name=map.csv",
		"GET /api/station-logo?list=1",
		"POST /api/station-manager:begin",
		"GET /api/player",
		"DELETE /api/station-logo:orphan.png",
		"POST /api/station-logo:new_station.png",
		"POST /api/station-logo:map.csv",
		"POST /api/playlist",
		"DELETE /api/station-logo:old_active.png",
		"POST /api/station-manager:end",
		"GET /api/station-logo?list=1",
		"GET /api/player",
	}
	esp.mu.Lock()
	gotEvents := append([]string(nil), esp.events...)
	esp.mu.Unlock()
	if !reflect.DeepEqual(gotEvents, wantEvents) {
		t.Fatalf("write safety event order mismatch:\n got: %v\nwant: %v", gotEvents, wantEvents)
	}
}

func TestEsp32PreflightLimits(t *testing.T) {
	ctx := context.Background()
	esp := newMockESP32(t)
	// Simulate almost-full LittleFS: 60 KiB free (< 64 KiB reserve).
	esp.totalBytes = 1024 * 1024
	esp.usedBytes = 1024*1024 - 60*1024

	staging, _ := NewMockRadioClient(t.TempDir())
	client, _ := NewEsp32RadioClient(Esp32Config{BaseURL: esp.server.URL, RetryDelay: 1 * time.Millisecond})

	// 1) Insufficient LittleFS space blocks write BEFORE begin session.
	stations := []Station{{Name: "Test", URL: "https://example.com/s.mp3"}}
	_, err := client.PushFromStaging(ctx, stations, staging, nil)
	if !errors.Is(err, ErrInsufficientStorage) {
		t.Fatalf("expected preflight ErrInsufficientStorage, got %v", err)
	}
	esp.mu.Lock()
	for _, ev := range esp.events {
		if strings.Contains(ev, "station-manager:begin") {
			esp.mu.Unlock()
			t.Fatalf("begin session must not be called when preflight storage check fails")
		}
	}
	esp.mu.Unlock()

	// 2) > 96 unique favorites rejected.
	favs := make([]Station, 97)
	for i := range favs {
		favs[i] = Station{
			Name:     fmt.Sprintf("Fav %d", i+1),
			URL:      fmt.Sprintf("https://example.com/s%d.mp3", i+1),
			Favorite: true,
		}
	}
	if _, err := BuildValidatedPlaylistV3(favs); !errors.Is(err, ErrBadRequest) || !strings.Contains(err.Error(), "96") {
		t.Fatalf("expected 96-favorite limit error, got %v", err)
	}

	// 3) > 512 stations rejected.
	many := make([]Station, 513)
	for i := range many {
		many[i] = Station{Name: fmt.Sprintf("S%d", i+1), URL: fmt.Sprintf("https://example.com/s%d.mp3", i+1)}
	}
	if _, err := BuildValidatedPlaylistV3(many); !errors.Is(err, ErrBadRequest) || !strings.Contains(err.Error(), "512") {
		t.Fatalf("expected 512-station limit error, got %v", err)
	}
}
