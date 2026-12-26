package meta

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

var (
	// ErrJobNotFound is returned when querying or cancelling an unknown job ID.
	ErrJobNotFound = errors.New("META job not found")
	// ErrJobAlreadyRunning is returned when starting a job while another job is active.
	ErrJobAlreadyRunning = errors.New("a META analysis job is already running")
	// ErrInvalidJobRequest is returned for invalid mode or empty station lists.
	ErrInvalidJobRequest = errors.New("invalid META job request")
)

type jobEntry struct {
	mu          sync.RWMutex
	snapshot    JobSnapshot
	cancel      context.CancelFunc
	subscribers map[chan JobSnapshot]struct{}
	done        chan struct{}
}

// Manager runs background META analysis jobs with a parallel worker pool,
// two-pass batch waiting, cancellation, snapshots, and live subscriber streams.
type Manager struct {
	baseCfg Config

	mu       sync.RWMutex
	jobs     map[string]*jobEntry
	activeID string
	latestID string
}

// NewManager constructs a background META job manager.
func NewManager(cfg Config) *Manager {
	return &Manager{
		baseCfg: cfg.withDefaults(),
		jobs:    make(map[string]*jobEntry),
	}
}

// StartJob validates req, launches a detached background job, and returns its initial snapshot.
func (m *Manager) StartJob(req StartJobRequest) (*JobSnapshot, error) {
	if !req.Mode.Valid() {
		return nil, fmt.Errorf("%w: unknown mode (%q)", ErrInvalidJobRequest, req.Mode)
	}
	if len(req.Stations) == 0 {
		return nil, fmt.Errorf("%w: at least one station is required", ErrInvalidJobRequest)
	}

	m.mu.Lock()
	if m.activeID != "" {
		if active, ok := m.jobs[m.activeID]; ok {
			active.mu.RLock()
			phase := active.snapshot.Phase
			active.mu.RUnlock()
			if phase == PhaseQueued || phase == PhasePass1 || phase == PhaseWaiting || phase == PhasePass2 {
				m.mu.Unlock()
				return nil, ErrJobAlreadyRunning
			}
		}
	}

	cfg := m.baseCfg
	if req.TimeoutSeconds > 0 {
		if req.TimeoutSeconds > 30 {
			req.TimeoutSeconds = 30
		}
		d := time.Duration(req.TimeoutSeconds) * time.Second
		cfg.DialTimeout = d
		cfg.ReadTimeout = d
		cfg.HTTPTimeout = d
	}
	if req.Workers > 0 {
		if req.Workers > 16 {
			req.Workers = 16
		}
		cfg.Workers = req.Workers
	}

	id := newJobID()
	now := cfg.Now().UTC()
	results := make([]StationResult, len(req.Stations))
	for i, st := range req.Stations {
		results[i] = StationResult{
			RowID:               st.RowID,
			Index:               st.Index,
			Name:                st.Name,
			CurrentURL:          st.URL,
			CurrentMetaSource:   st.MetaSource,
			Protected:           strings.TrimSpace(st.MetaSource) != "",
			Status:              "",
			Source:              SourceNone,
			SuggestedMetaSource: "",
			MatchType:           MatchNone,
			Completed:           false,
		}
	}

	waitTotal := 0
	if req.Mode == Mode3m {
		waitTotal = int(cfg.WaitDuration3m.Round(time.Second).Seconds())
	} else if req.Mode == Mode5m {
		waitTotal = int(cfg.WaitDuration5m.Round(time.Second).Seconds())
	}

	ctx, cancel := context.WithCancel(context.Background())
	entry := &jobEntry{
		snapshot: JobSnapshot{
			ID:               id,
			Mode:             req.Mode,
			Phase:            PhaseQueued,
			WaitTotalSeconds: waitTotal,
			Total:            len(req.Stations),
			Workers:          cfg.Workers,
			TimeoutSeconds:   int(cfg.HTTPTimeout.Seconds()),
			StartedAt:        now,
			UpdatedAt:        now,
			Results:          results,
			Counts:           map[Status]int{},
		},
		cancel:      cancel,
		subscribers: make(map[chan JobSnapshot]struct{}),
		done:        make(chan struct{}),
	}

	m.jobs[id] = entry
	m.activeID = id
	m.latestID = id
	snap := entry.snapshot.clone()
	m.mu.Unlock()

	stationsCopy := append([]StationInput(nil), req.Stations...)
	go m.runJob(ctx, cfg, entry, stationsCopy)

	return &snap, nil
}

// Snapshot returns a copy of the snapshot for the given job ID.
func (m *Manager) Snapshot(id string) (*JobSnapshot, bool) {
	m.mu.RLock()
	entry, ok := m.jobs[id]
	m.mu.RUnlock()
	if !ok {
		return nil, false
	}
	entry.mu.RLock()
	snap := entry.snapshot.clone()
	entry.mu.RUnlock()
	return &snap, true
}

// LatestSnapshot returns the active job snapshot if running, otherwise the most recent job.
func (m *Manager) LatestSnapshot() *JobSnapshot {
	m.mu.RLock()
	id := m.activeID
	if id == "" {
		id = m.latestID
	}
	entry := m.jobs[id]
	m.mu.RUnlock()
	if entry == nil {
		return nil
	}
	entry.mu.RLock()
	snap := entry.snapshot.clone()
	entry.mu.RUnlock()
	return &snap
}

// Cancel requests cancellation of the specified job.
func (m *Manager) Cancel(id string) error {
	m.mu.RLock()
	entry, ok := m.jobs[id]
	m.mu.RUnlock()
	if !ok {
		return ErrJobNotFound
	}
	entry.cancel()
	return nil
}

// Subscribe attaches a listener channel that receives live JobSnapshot updates.
// The returned unsubscribe function must be called when the client disconnects.
func (m *Manager) Subscribe(id string) (<-chan JobSnapshot, func(), error) {
	m.mu.RLock()
	entry, ok := m.jobs[id]
	m.mu.RUnlock()
	if !ok {
		return nil, nil, ErrJobNotFound
	}
	ch := make(chan JobSnapshot, 32)
	entry.mu.Lock()
	ch <- entry.snapshot.clone()
	phase := entry.snapshot.Phase
	terminal := phase == PhaseCompleted || phase == PhaseCancelled || phase == PhaseFailed
	if terminal {
		close(ch)
		entry.mu.Unlock()
		return ch, func() {}, nil
	}
	entry.subscribers[ch] = struct{}{}
	entry.mu.Unlock()

	var once sync.Once
	unsub := func() {
		once.Do(func() {
			entry.mu.Lock()
			if _, exists := entry.subscribers[ch]; exists {
				delete(entry.subscribers, ch)
				close(ch)
			}
			entry.mu.Unlock()
		})
	}
	return ch, unsub, nil
}

// Shutdown cancels any active job and waits briefly for cleanup.
func (m *Manager) Shutdown() {
	m.mu.RLock()
	var active *jobEntry
	if m.activeID != "" {
		active = m.jobs[m.activeID]
	}
	m.mu.RUnlock()
	if active != nil {
		active.cancel()
		select {
		case <-active.done:
		case <-time.After(2 * time.Second):
		}
	}
}

func (m *Manager) runJob(ctx context.Context, cfg Config, entry *jobEntry, stations []StationInput) {
	defer close(entry.done)
	defer entry.cancel()
	defer func() {
		m.mu.Lock()
		if m.activeID == entry.snapshot.ID {
			m.activeID = ""
		}
		m.mu.Unlock()
	}()

	analyzer := NewAnalyzer(cfg)
	twoPass := entry.snapshot.Mode == Mode3m || entry.snapshot.Mode == Mode5m

	// --- Pass 1: Sample all stations in parallel ---
	m.update(entry, func(s *JobSnapshot) {
		s.Phase = PhasePass1
		s.UpdatedAt = cfg.Now().UTC()
		s.ETASeconds = estimateETA(s, cfg, twoPass)
	})

	samples1 := make([]SampleResult, len(stations))
	runPool(ctx, len(stations), cfg.Workers, func(idx int) {
		st := stations[idx]
		sample := analyzer.sampleStream(ctx, st.URL, st.Name)
		samples1[idx] = sample

		if !twoPass {
			res := analyzer.evaluateStation(ctx, st, &sample, nil, false)
			m.update(entry, func(s *JobSnapshot) {
				s.Results[idx] = res
				s.Pass1Done++
				s.Done++
				s.Counts = countStatuses(s.Results)
				s.UpdatedAt = cfg.Now().UTC()
				s.ETASeconds = estimateETA(s, cfg, false)
			})
			return
		}

		m.update(entry, func(s *JobSnapshot) {
			fs := sample
			s.Results[idx].FirstSample = &fs
			if sample.Source != SourceNone {
				s.Results[idx].Source = sample.Source
			}
			if sample.Title != "" {
				s.Results[idx].Titles = []string{sample.Title}
			}
			s.Pass1Done++
			s.UpdatedAt = cfg.Now().UTC()
			s.ETASeconds = estimateETA(s, cfg, true)
		})
	})

	if ctx.Err() != nil {
		m.finish(entry, cfg, PhaseCancelled, "")
		return
	}

	if !twoPass {
		m.finish(entry, cfg, PhaseCompleted, "")
		return
	}

	// --- Single shared wait interval for ALL stations (two-pass batch!) ---
	waitDur := cfg.WaitDuration3m
	if entry.snapshot.Mode == Mode5m {
		waitDur = cfg.WaitDuration5m
	}
	waitEnd := cfg.Now().UTC().Add(waitDur)

	m.update(entry, func(s *JobSnapshot) {
		s.Phase = PhaseWaiting
		s.WaitEndsAt = &waitEnd
		s.WaitSeconds = int(waitDur.Round(time.Second).Seconds())
		s.WaitTotalSeconds = s.WaitSeconds
		s.UpdatedAt = cfg.Now().UTC()
		s.ETASeconds = estimateETA(s, cfg, true)
	})

	if err := waitWithCountdown(ctx, cfg.Now, waitEnd, func(remaining time.Duration) {
		remSec := int(remaining.Round(time.Second).Seconds())
		if remSec < 0 {
			remSec = 0
		}
		m.update(entry, func(s *JobSnapshot) {
			s.WaitSeconds = remSec
			s.UpdatedAt = cfg.Now().UTC()
			s.ETASeconds = estimateETA(s, cfg, true)
		})
	}); err != nil {
		m.finish(entry, cfg, PhaseCancelled, "")
		return
	}

	// --- Pass 2: Second sample + comparison + Icecast/Shoutcast/RB fallbacks ---
	m.update(entry, func(s *JobSnapshot) {
		s.Phase = PhasePass2
		s.WaitSeconds = 0
		s.UpdatedAt = cfg.Now().UTC()
		s.ETASeconds = estimateETA(s, cfg, true)
	})

	runPool(ctx, len(stations), cfg.Workers, func(idx int) {
		st := stations[idx]
		s1 := samples1[idx]
		s2 := analyzer.sampleStream(ctx, st.URL, st.Name)
		res := analyzer.evaluateStation(ctx, st, &s1, &s2, true)
		m.update(entry, func(s *JobSnapshot) {
			s.Results[idx] = res
			s.Pass2Done++
			s.Done++
			s.Counts = countStatuses(s.Results)
			s.UpdatedAt = cfg.Now().UTC()
			s.ETASeconds = estimateETA(s, cfg, true)
		})
	})

	if ctx.Err() != nil {
		m.finish(entry, cfg, PhaseCancelled, "")
		return
	}

	m.finish(entry, cfg, PhaseCompleted, "")
}

func (m *Manager) finish(entry *jobEntry, cfg Config, phase JobPhase, errMsg string) {
	now := cfg.Now().UTC()
	entry.mu.Lock()
	entry.snapshot.Phase = phase
	entry.snapshot.WaitSeconds = 0
	entry.snapshot.ETASeconds = 0
	entry.snapshot.UpdatedAt = now
	entry.snapshot.FinishedAt = &now
	entry.snapshot.Error = errMsg
	entry.snapshot.Counts = countStatuses(entry.snapshot.Results)
	snap := entry.snapshot.clone()
	for ch := range entry.subscribers {
		select {
		case ch <- snap:
		default:
		}
		close(ch)
		delete(entry.subscribers, ch)
	}
	entry.mu.Unlock()
}

func (m *Manager) update(entry *jobEntry, fn func(s *JobSnapshot)) {
	entry.mu.Lock()
	fn(&entry.snapshot)
	snap := entry.snapshot.clone()
	for ch := range entry.subscribers {
		select {
		case ch <- snap:
		default:
			// Drop oldest buffered update if slow consumer lags behind.
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- snap:
			default:
			}
		}
	}
	entry.mu.Unlock()
}

func runPool(ctx context.Context, total, workers int, work func(idx int)) {
	if total <= 0 {
		return
	}
	if workers <= 0 {
		workers = 1
	}
	if workers > total {
		workers = total
	}
	jobs := make(chan int, total)
	for i := 0; i < total; i++ {
		jobs <- i
	}
	close(jobs)

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if ctx.Err() != nil {
					return
				}
				work(idx)
			}
		}()
	}
	wg.Wait()
}

func waitWithCountdown(ctx context.Context, nowFn func() time.Time, waitEnd time.Time, onTick func(time.Duration)) error {
	for {
		rem := waitEnd.Sub(nowFn())
		if rem <= 0 {
			return nil
		}
		step := time.Second
		if rem < step {
			step = rem
		}
		timer := time.NewTimer(step)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
			rem = waitEnd.Sub(nowFn())
			if rem <= 0 {
				onTick(0)
				return nil
			}
			onTick(rem)
		}
	}
}

func countStatuses(results []StationResult) map[Status]int {
	counts := make(map[Status]int)
	for _, r := range results {
		if r.Completed && r.Status != "" {
			counts[r.Status]++
		}
	}
	return counts
}

func estimateETA(s *JobSnapshot, cfg Config, twoPass bool) int {
	perStationSec := 2.0
	if s.Workers <= 0 {
		return 0
	}
	switch s.Phase {
	case PhasePass1:
		rem1 := s.Total - s.Pass1Done
		est := float64(rem1) * perStationSec / float64(s.Workers)
		if twoPass {
			est += float64(s.WaitTotalSeconds)
			est += float64(s.Total) * perStationSec / float64(s.Workers)
		}
		return int(est + 0.5)
	case PhaseWaiting:
		rem2 := s.Total - s.Pass2Done
		est := float64(s.WaitSeconds) + float64(rem2)*perStationSec/float64(s.Workers)
		return int(est + 0.5)
	case PhasePass2:
		rem2 := s.Total - s.Pass2Done
		est := float64(rem2) * perStationSec / float64(s.Workers)
		return int(est + 0.5)
	default:
		return 0
	}
}

func newJobID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "meta-" + hex.EncodeToString(b[:])
}
