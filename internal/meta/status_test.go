package meta

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestParseIcecastJSON_SingleAndMultiMount(t *testing.T) {
	single := `{"icestats":{"source":{"listenurl":"http://radio.example/live","artist":"Moby","title":"Porcelain >> promo text","bitrate":192}}}`
	cand, ok := parseIcecastJSON([]byte(single), "https://radio.example/status-json.xsl", "/live")
	if !ok {
		t.Fatal("expected single source match")
	}
	if cand.Title != "Moby - Porcelain" {
		t.Fatalf("title = %q, want %q", cand.Title, "Moby - Porcelain")
	}
	if cand.MetaSource != "https://radio.example/status-json.xsl" {
		t.Fatalf("metaSource = %q", cand.MetaSource)
	}
	if !cand.Compatible || cand.MatchType != MatchExact || cand.SourceKind != SourceIcecast {
		t.Fatalf("unexpected candidate: %+v", cand)
	}

	multi := `{"icestats":{"source":[
		{"listenurl":"https://radio.example/rock","title":"AC/DC - Thunderstruck"},
		{"listenurl":"https://radio.example/jazz","artist":"Miles Davis","title":"So What"}
	]}}`
	cand2, ok := parseIcecastJSON([]byte(multi), "https://radio.example/status-json.xsl", "/jazz")
	if !ok {
		t.Fatal("expected multi-source mount match")
	}
	if cand2.Title != "Miles Davis - So What" {
		t.Fatalf("title = %q, want %q", cand2.Title, "Miles Davis - So What")
	}
	wantURL := "https://radio.example/status-json.xsl?mount=/jazz"
	if cand2.MetaSource != wantURL {
		t.Fatalf("metaSource = %q, want %q", cand2.MetaSource, wantURL)
	}

	// Non-matching mount fails.
	if _, ok := parseIcecastJSON([]byte(multi), "https://radio.example/status-json.xsl", "/pop"); ok {
		t.Fatal("expected non-matching mount to fail")
	}
}

func TestParseIcecastXSLAndShoutcastFallbacks(t *testing.T) {
	xsl := `<html><body>
		<div class="roundbox"><h3>Mount Point /rock</h3><table class="yellowkeys"><tr><td>Current Song:</td><td>Led Zeppelin - Stairway</td></tr></table></div>
		<div class="roundbox"><h3>Mount Point /chill</h3><table class="yellowkeys"><tr><td>Current Song:</td><td>Air - La Femme</td></tr></table></div>
	</body></html>`
	cand, ok := parseIcecastXSL([]byte(xsl), "http://host/status.xsl", "/chill")
	if !ok {
		t.Fatal("expected status.xsl match")
	}
	if cand.Title != "Air - La Femme" || cand.MetaSource != "http://host/status.xsl?mount=/chill" {
		t.Fatalf("unexpected status.xsl candidate: %+v", cand)
	}

	scJSON := `{"songtitle":"Pink Floyd - Time","bitrate":128,"streamstatus":1}`
	candSC, ok := parseShoutcastJSON([]byte(scJSON), "http://host/stats?json=1")
	if !ok || candSC.Title != "Pink Floyd - Time" || candSC.SourceKind != SourceShoutcast {
		t.Fatalf("unexpected Shoutcast JSON candidate: %+v (ok=%v)", candSC, ok)
	}

	sc7 := `<html><body>12,1,20,100,10,128,Depeche Mode - Enjoy The Silence</body></html>`
	cand7, ok := parseShoutcast7HTML([]byte(sc7), "http://host/7.html")
	if !ok || cand7.Title != "Depeche Mode - Enjoy The Silence" || cand7.Bitrate != 128 {
		t.Fatalf("unexpected Shoutcast 7.html candidate: %+v (ok=%v)", cand7, ok)
	}
}

func TestValidateMetaURL_Rules(t *testing.T) {
	got, ok := validateMetaURL("https://example.org/status-json.xsl?mount=/my live")
	if !ok || got != "https://example.org/status-json.xsl?mount=/my%20live" {
		t.Fatalf("expected space encoded as %%20, got %q (ok=%v)", got, ok)
	}
	for _, bad := range []string{
		"ftp://example.org/status-json.xsl",
		"https://user:pass@example.org/status-json.xsl",
		"https://example.org/status-json.xsl#frag",
		"https://example.org/" + strings.Repeat("a", 250),
	} {
		if _, ok := validateMetaURL(bad); ok {
			t.Fatalf("expected invalid meta URL %q to be rejected", bad)
		}
	}
}

func TestEvaluateStation_MetaSourceRuleAndProtected(t *testing.T) {
	// Mock Icecast host serving status-json.xsl for the fallback case.
	iceSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/status-json.xsl":
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"icestats":{"source":{"listenurl":"http://127.0.0.1/stuck","title":"Real Artist - Real Track"}}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer iceSrv.Close()

	a := NewAnalyzer(Config{
		DialTimeout:     2 * time.Second,
		ReadTimeout:     2 * time.Second,
		HTTPTimeout:     2 * time.Second,
		RadioBrowserURL: "http://127.0.0.1:1", // unreachable; not needed here
	})

	// 1. Changing embedded metadata in 2-pass mode -> Verified AND SuggestedMetaSource MUST be "".
	s1 := &SampleResult{Source: SourceEmbeddedICY, Title: "Artist 1 - Song A"}
	s2 := &SampleResult{Source: SourceEmbeddedICY, Title: "Artist 2 - Song B"}
	verified := a.evaluateStation(context.Background(), StationInput{
		Name: "Good FM",
		URL:  iceSrv.URL + "/stuck",
	}, s1, s2, true)
	if verified.Status != StatusVerified {
		t.Fatalf("status = %q, want %q", verified.Status, StatusVerified)
	}
	if verified.SuggestedMetaSource != "" {
		t.Fatalf("FusionBeat rule violated: verified embedded stream must have empty SuggestedMetaSource, got %q", verified.SuggestedMetaSource)
	}
	if verified.MatchType != MatchStreamOnly {
		t.Fatalf("matchType = %q, want %q", verified.MatchType, MatchStreamOnly)
	}

	// 2. Stuck/static embedded title in 2-pass mode -> Unverified, triggers Icecast fallback.
	stuck1 := &SampleResult{Source: SourceEmbeddedICY, Title: "Same Artist - Same Song"}
	stuck2 := &SampleResult{Source: SourceEmbeddedICY, Title: "Same Artist - Same Song"}
	fallback := a.evaluateStation(context.Background(), StationInput{
		Name: "Stuck FM",
		URL:  iceSrv.URL + "/stuck",
	}, stuck1, stuck2, true)
	if fallback.Status != StatusUnverified {
		t.Fatalf("status = %q, want %q", fallback.Status, StatusUnverified)
	}
	if fallback.SuggestedMetaSource != iceSrv.URL+"/status-json.xsl" {
		t.Fatalf("suggestedMetaSource = %q, want %q", fallback.SuggestedMetaSource, iceSrv.URL+"/status-json.xsl")
	}
	if fallback.Source != SourceIcecast || fallback.MatchType != MatchExact {
		t.Fatalf("unexpected fallback source/match: %+v", fallback)
	}

	// 3. Protected station -> samples own stream but skips external fallback!
	prot := a.evaluateStation(context.Background(), StationInput{
		Name:       "Protected FM",
		URL:        iceSrv.URL + "/stuck",
		MetaSource: "198",
	}, stuck1, stuck2, true)
	if !prot.Protected {
		t.Fatal("expected Protected=true")
	}
	if prot.SuggestedMetaSource != "" || len(prot.Candidates) != 0 {
		t.Fatalf("protected station must skip external lookups: %+v", prot)
	}
}

func TestLookupRadioBrowser_MaxThreeAlternativesAndExactMatch(t *testing.T) {
	// Start 4 mock alternative streams; only first 3 must be checked.
	altStreams := make([]string, 4)
	for i := range altStreams {
		idx := i
		altStreams[i] = startMockTCPServer(t, func(conn net.Conn, _ []string) {
			_, _ = fmt.Fprintf(conn, "HTTP/1.1 200 OK\r\nContent-Type: audio/mpeg\r\nicy-metaint: 4\r\n\r\n")
			_, _ = conn.Write([]byte("1234"))
			_, _ = conn.Write(makeICYBlock(fmt.Sprintf("Alt %d - Song %d", idx, idx)))
		})
	}

	rbSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		items := []rbStation{
			{Name: "Jazz FM Hungary", URLResolved: altStreams[0] + "/fuzzy1", Codec: "MP3", Bitrate: 128, Votes: 500},
			{Name: "Jazz FM", URLResolved: altStreams[1] + "/exact1", Codec: "MP3", Bitrate: 192, Votes: 100},
			{Name: "jazz fm", URLResolved: altStreams[2] + "/exact2", Codec: "AAC", Bitrate: 96, Votes: 50},
			{Name: "Jazz FM Classic", URLResolved: altStreams[3] + "/fuzzy2", Codec: "FLAC", Bitrate: 800, Votes: 10},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(items)
	}))
	defer rbSrv.Close()

	a := NewAnalyzer(Config{
		DialTimeout:         2 * time.Second,
		ReadTimeout:         2 * time.Second,
		HTTPTimeout:         2 * time.Second,
		RadioBrowserURL:     rbSrv.URL,
		RadioBrowserMaxAlts: 3,
	})

	cands := a.LookupRadioBrowser(context.Background(), "Jazz FM", "http://127.0.0.1:9999/orig")
	if len(cands) != 3 {
		t.Fatalf("got %d candidates, want max 3: %+v", len(cands), cands)
	}
	// Exact matches must be sorted before fuzzy matches.
	if !cands[0].ExactName || !cands[1].ExactName {
		t.Fatalf("expected exact matches first: %+v", cands)
	}
	if cands[2].ExactName {
		t.Fatalf("expected 3rd candidate to be fuzzy match: %+v", cands[2])
	}
}
