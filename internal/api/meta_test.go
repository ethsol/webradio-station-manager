package api

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"webradio-station-manager/internal/meta"
	"webradio-station-manager/internal/radio"
)

func startAPITestICYStream(t *testing.T, title string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				br := bufio.NewReader(c)
				for {
					line, err := br.ReadString('\n')
					if err != nil || strings.TrimRight(line, "\r\n") == "" {
						break
					}
				}
				payload := fmt.Sprintf("StreamTitle='%s';", title)
				pad := (16 - (len(payload) % 16)) % 16
				block := make([]byte, 1+len(payload)+pad)
				block[0] = byte((len(payload) + pad) / 16)
				copy(block[1:], payload)
				_, _ = fmt.Fprintf(c, "ICY 200 OK\r\nContent-Type: audio/mpeg\r\nicy-metaint: 4\r\n\r\n")
				_, _ = c.Write([]byte("1234"))
				_, _ = c.Write(block)
			}(conn)
		}
	}()
	return "http://" + ln.Addr().String() + "/stream.mp3"
}

func TestMetaJobEndpointsAndSSE(t *testing.T) {
	streamURL := startAPITestICYStream(t, "Test Band - Hello World")

	mock, err := radio.NewMockRadioClient(t.TempDir())
	if err != nil {
		t.Fatalf("NewMockRadioClient: %v", err)
	}
	metaMgr := meta.NewManager(meta.Config{
		DialTimeout:     2 * time.Second,
		ReadTimeout:     2 * time.Second,
		HTTPTimeout:     1 * time.Second,
		Workers:         2,
		WaitDuration5m:  20 * time.Second,
		RadioBrowserURL: "http://127.0.0.1:1",
	})
	defer metaMgr.Shutdown()

	srv, err := NewServer(Config{Radio: mock, Meta: metaMgr})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ts := httptest.NewServer(srv)
	defer ts.Close()

	// Empty current job initially.
	resp, err := http.Get(ts.URL + "/api/meta/jobs/current")
	if err != nil {
		t.Fatalf("GET current: %v", err)
	}
	var curBody struct {
		Job *meta.JobSnapshot `json:"job"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&curBody)
	resp.Body.Close()
	if curBody.Job != nil {
		t.Fatalf("expected nil initial job, got %+v", curBody.Job)
	}

	// Start a single-sample job.
	body := fmt.Sprintf(`{"mode":"once","stations":[{"rowId":"r1","index":0,"name":"API FM","url":%q,"metaSource":""}]}`, streamURL)
	resp, err = http.Post(ts.URL+"/api/meta/jobs", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("POST /api/meta/jobs: %v", err)
	}
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST status = %d, want 202", resp.StatusCode)
	}
	var started meta.JobSnapshot
	if err := json.NewDecoder(resp.Body).Decode(&started); err != nil {
		t.Fatalf("decode started: %v", err)
	}
	resp.Body.Close()

	// Subscribe to SSE events and wait until completed.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/meta/jobs/"+started.ID+"/events", nil)
	sseResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET SSE: %v", err)
	}
	defer sseResp.Body.Close()
	if !strings.HasPrefix(sseResp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("unexpected Content-Type: %s", sseResp.Header.Get("Content-Type"))
	}

	var lastSnap meta.JobSnapshot
	scanner := bufio.NewScanner(sseResp.Body)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "data: ") {
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &lastSnap); err == nil {
				if lastSnap.Phase == meta.PhaseCompleted {
					break
				}
			}
		}
	}
	if lastSnap.Phase != meta.PhaseCompleted || lastSnap.Done != 1 {
		t.Fatalf("unexpected SSE final snapshot: %+v", lastSnap)
	}
	if lastSnap.Results[0].FirstSample == nil || lastSnap.Results[0].FirstSample.Title != "Test Band - Hello World" {
		t.Fatalf("unexpected sample result: %+v", lastSnap.Results[0])
	}
	if lastSnap.Results[0].SuggestedMetaSource != "" {
		t.Fatalf("expected empty SuggestedMetaSource for embedded ICY, got %q", lastSnap.Results[0].SuggestedMetaSource)
	}

	// Start a 5m job, verify conflict on second concurrent start, then cancel.
	body5m := fmt.Sprintf(`{"mode":"5m","stations":[{"rowId":"r1","index":0,"name":"Long FM","url":%q,"metaSource":""}]}`, streamURL)
	resp, err = http.Post(ts.URL+"/api/meta/jobs", "application/json", strings.NewReader(body5m))
	if err != nil {
		t.Fatalf("POST 5m: %v", err)
	}
	var job5m meta.JobSnapshot
	_ = json.NewDecoder(resp.Body).Decode(&job5m)
	resp.Body.Close()

	respConflict, err := http.Post(ts.URL+"/api/meta/jobs", "application/json", strings.NewReader(body5m))
	if err != nil {
		t.Fatalf("POST conflict: %v", err)
	}
	respConflict.Body.Close()
	if respConflict.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 conflict for second active job, got %d", respConflict.StatusCode)
	}

	respCancel, err := http.Post(ts.URL+"/api/meta/jobs/"+job5m.ID+"/cancel", "application/json", nil)
	if err != nil {
		t.Fatalf("POST cancel: %v", err)
	}
	respCancel.Body.Close()
	if respCancel.StatusCode != http.StatusOK {
		t.Fatalf("cancel status = %d, want 200", respCancel.StatusCode)
	}
}
