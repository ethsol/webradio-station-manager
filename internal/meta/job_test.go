package meta

import (
	"context"
	"fmt"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

func TestJobManager_TwoPassBatchSharedWait(t *testing.T) {
	var hitsA, hitsB atomic.Int32
	var firstPassDone atomic.Int32

	streamA := startMockTCPServer(t, func(conn net.Conn, _ []string) {
		n := hitsA.Add(1)
		if n == 1 {
			firstPassDone.Add(1)
		}
		title := "Artist A - First Track"
		if n >= 2 {
			title = "Artist A - Second Track"
		}
		_, _ = fmt.Fprintf(conn, "ICY 200 OK\r\nContent-Type: audio/mpeg\r\nicy-metaint: 4\r\n\r\n")
		_, _ = conn.Write([]byte("1234"))
		_, _ = conn.Write(makeICYBlock(title))
	})

	streamB := startMockTCPServer(t, func(conn net.Conn, _ []string) {
		n := hitsB.Add(1)
		if n == 1 {
			firstPassDone.Add(1)
		}
		// Stuck/static title across both passes.
		_, _ = fmt.Fprintf(conn, "ICY 200 OK\r\nContent-Type: audio/mpeg\r\nicy-metaint: 4\r\n\r\n")
		_, _ = conn.Write([]byte("1234"))
		_, _ = conn.Write(makeICYBlock("Static Band - Frozen Song"))
	})

	mgr := NewManager(Config{
		DialTimeout:     2 * time.Second,
		ReadTimeout:     2 * time.Second,
		HTTPTimeout:     1 * time.Second,
		Workers:         4,
		WaitDuration3m:  250 * time.Millisecond,
		RadioBrowserURL: "http://127.0.0.1:1",
	})
	defer mgr.Shutdown()

	start := time.Now()
	snap, err := mgr.StartJob(StartJobRequest{
		Mode: Mode3m,
		Stations: []StationInput{
			{RowID: "r1", Index: 0, Name: "Alpha FM", URL: streamA + "/live"},
			{RowID: "r2", Index: 1, Name: "Beta FM", URL: streamB + "/live"},
		},
	})
	if err != nil {
		t.Fatalf("StartJob: %v", err)
	}

	ch, unsub, err := mgr.Subscribe(snap.ID)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer unsub()

	var sawPass1, sawWaiting, sawPass2 bool
	var final JobSnapshot
	timeout := time.After(5 * time.Second)
loop:
	for {
		select {
		case s, ok := <-ch:
			if !ok {
				break loop
			}
			final = s
			if s.Phase == PhasePass1 {
				sawPass1 = true
			}
			if s.Phase == PhaseWaiting {
				sawWaiting = true
				if firstPassDone.Load() != 2 {
					t.Fatalf("entered waiting before both pass 1 samples finished (done=%d)", firstPassDone.Load())
				}
			}
			if s.Phase == PhasePass2 {
				sawPass2 = true
			}
		case <-timeout:
			t.Fatal("timed out waiting for two-pass job completion")
		}
	}

	elapsed := time.Since(start)
	if final.Phase != PhaseCompleted {
		t.Fatalf("final phase = %q, want %q", final.Phase, PhaseCompleted)
	}
	if !sawWaiting || !sawPass2 {
		t.Fatalf("expected waiting and pass2 phases (pass1=%v waiting=%v pass2=%v)", sawPass1, sawWaiting, sawPass2)
	}
	// Shared wait must happen once (~250ms), not twice (>500ms) + reasonable HTTP timeout overhead.
	if elapsed < 220*time.Millisecond {
		t.Fatalf("job finished too quickly (%v), expected shared wait", elapsed)
	}

	// Station A changed titles -> Verified + empty SuggestedMetaSource!
	resA := final.Results[0]
	if resA.Status != StatusVerified || resA.SuggestedMetaSource != "" {
		t.Fatalf("unexpected Station A result: %+v", resA)
	}
	// Station B kept same title -> Unverified!
	resB := final.Results[1]
	if resB.Status != StatusUnverified {
		t.Fatalf("unexpected Station B result: %+v", resB)
	}
	if final.Counts[StatusVerified] != 1 || final.Counts[StatusUnverified] != 1 {
		t.Fatalf("unexpected counts: %+v", final.Counts)
	}
}

func TestJobManager_CancelDuringWait(t *testing.T) {
	stream := startMockTCPServer(t, func(conn net.Conn, _ []string) {
		_, _ = fmt.Fprintf(conn, "ICY 200 OK\r\nContent-Type: audio/mpeg\r\nicy-metaint: 4\r\n\r\n")
		_, _ = conn.Write([]byte("1234"))
		_, _ = conn.Write(makeICYBlock("Band - Song"))
	})

	mgr := NewManager(Config{
		DialTimeout:     2 * time.Second,
		ReadTimeout:     2 * time.Second,
		HTTPTimeout:     1 * time.Second,
		Workers:         2,
		WaitDuration5m:  30 * time.Second,
		RadioBrowserURL: "http://127.0.0.1:1",
	})
	defer mgr.Shutdown()

	snap, err := mgr.StartJob(StartJobRequest{
		Mode:     Mode5m,
		Stations: []StationInput{{RowID: "r1", Index: 0, Name: "Cancel FM", URL: stream + "/live"}},
	})
	if err != nil {
		t.Fatalf("StartJob: %v", err)
	}

	ch, unsub, err := mgr.Subscribe(snap.ID)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer unsub()

	ctx, cancelCtx := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelCtx()

	var cancelledRequested bool
	var final JobSnapshot
loop:
	for {
		select {
		case s, ok := <-ch:
			if !ok {
				break loop
			}
			final = s
			if s.Phase == PhaseWaiting && !cancelledRequested {
				cancelledRequested = true
				if err := mgr.Cancel(snap.ID); err != nil {
					t.Fatalf("Cancel: %v", err)
				}
			}
		case <-ctx.Done():
			t.Fatal("timed out waiting for cancelled job")
		}
	}

	if final.Phase != PhaseCancelled {
		t.Fatalf("final phase = %q, want %q", final.Phase, PhaseCancelled)
	}
}
