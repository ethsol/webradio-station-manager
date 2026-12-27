package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"webradio-station-manager/internal/playlist"
	"webradio-station-manager/internal/radio"
)

// AppSettings holds user-configurable runtime settings persisted to disk.
type AppSettings struct {
	RadioMode string `json:"radioMode"`          // "local" (legacy "mock"), "fusionbeat" (legacy "esp32"), or "yobbradio"
	RadioIP   string `json:"radioIp"`            // e.g. "192.168.1.50" or "http://fusionbeat.local"
	Language  string `json:"language,omitempty"` // "hu" or "en"
}

func defaultAppSettings() AppSettings {
	return AppSettings{
		RadioMode: radio.ModeLocal,
		RadioIP:   "",
		Language:  "hu",
	}
}

func normalizeLanguage(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "en":
		return "en"
	case "hu":
		return "hu"
	default:
		return ""
	}
}

func (a AppSettings) normalize(yobbEnabled bool, fallbackOnDisabled bool) (AppSettings, error) {
	mode, err := radio.NormalizeRadioMode(a.RadioMode)
	if err != nil {
		return AppSettings{}, err
	}
	if mode == radio.ModeYobbRadio && !yobbEnabled {
		if fallbackOnDisabled {
			mode = radio.ModeLocal
		} else {
			return AppSettings{}, radio.ErrYobbRadioDisabled()
		}
	}
	a.RadioMode = mode
	a.RadioIP = strings.TrimSpace(a.RadioIP)
	a.Language = normalizeLanguage(a.Language)
	if a.Language == "" {
		a.Language = "hu"
	}
	return a, nil
}

// SyncJobPhase describes the lifecycle of a radio Read/Write synchronization job.
type SyncJobPhase string

const (
	SyncPhaseQueued    SyncJobPhase = "queued"
	SyncPhaseRunning   SyncJobPhase = "running"
	SyncPhaseCompleted SyncJobPhase = "completed"
	SyncPhaseFailed    SyncJobPhase = "failed"
)

// SyncJobSnapshot represents the current or completed state of a radio Read/Write job.
type SyncJobSnapshot struct {
	ID         string             `json:"id"`
	Operation  string             `json:"operation"` // "read" or "write"
	Target     string             `json:"target"`
	Phase      SyncJobPhase       `json:"phase"`
	Step       string             `json:"step"`
	Message    string             `json:"message"`
	Params     map[string]string  `json:"params,omitempty"`
	Current    int                `json:"current"`
	Total      int                `json:"total"`
	Percent    int                `json:"percent"`
	StartedAt  time.Time          `json:"startedAt"`
	UpdatedAt  time.Time          `json:"updatedAt"`
	FinishedAt *time.Time         `json:"finishedAt,omitempty"`
	Result     *radio.SyncResult  `json:"result,omitempty"`
	Error      string             `json:"error,omitempty"`
}

func (s *SyncJobSnapshot) clone() SyncJobSnapshot {
	cp := *s
	if len(s.Params) > 0 {
		cp.Params = make(map[string]string, len(s.Params))
		for k, v := range s.Params {
			cp.Params[k] = v
		}
	}
	if s.FinishedAt != nil {
		t := *s.FinishedAt
		cp.FinishedAt = &t
	}
	if s.Result != nil {
		r := *s.Result
		if r.Storage != nil {
			st := *r.Storage
			r.Storage = &st
		}
		if r.Player != nil {
			pl := *r.Player
			r.Player = &pl
		}
		cp.Result = &r
	}
	return cp
}

type managedSyncJob struct {
	snap SyncJobSnapshot
	subs map[chan SyncJobSnapshot]struct{}
}

type syncCoordinator struct {
	mu               sync.RWMutex
	settingsPath     string
	yobbRadioEnabled bool
	logger           *slog.Logger
	settings         AppSettings
	lastStatus       *radio.Status
	lastSyncedAt     *time.Time

	seq      atomic.Uint64
	activeID string
	latestID string
	jobs     map[string]*managedSyncJob
	cancelFn context.CancelFunc
}

func newSyncCoordinator(settingsPath string, yobbRadioEnabled bool, logger *slog.Logger) *syncCoordinator {
	if logger == nil {
		logger = slog.Default()
	}
	sc := &syncCoordinator{
		settingsPath:     settingsPath,
		yobbRadioEnabled: yobbRadioEnabled,
		logger:           logger,
		settings:         defaultAppSettings(),
		jobs:             make(map[string]*managedSyncJob),
	}
	if settingsPath != "" {
		if data, err := os.ReadFile(settingsPath); err == nil {
			var loaded AppSettings
			if err := json.Unmarshal(data, &loaded); err == nil {
				rawMode := strings.ToLower(strings.TrimSpace(loaded.RadioMode))
				norm, normErr := loaded.normalize(yobbRadioEnabled, true)
				if normErr != nil {
					logger.Warn("invalid radioMode in settings.json; falling back to local", "radioMode", loaded.RadioMode, "error", normErr)
				} else {
					if rawMode == radio.ModeYobbRadio && !yobbRadioEnabled {
						logger.Warn("yobbradio mode in settings.json is disabled; falling back to local", "env", radio.EnvEnableYobbRadio)
					}
					sc.settings = norm
				}
			} else {
				logger.Warn("failed to parse settings.json; using defaults", "path", settingsPath, "error", err)
			}
		}
	}
	return sc
}

func (sc *syncCoordinator) isYobbRadioEnabled() bool {
	return sc.yobbRadioEnabled
}

func (sc *syncCoordinator) getSettings() AppSettings {
	sc.mu.RLock()
	defer sc.mu.RUnlock()
	return sc.settings
}

func (sc *syncCoordinator) setSettings(next AppSettings) (AppSettings, error) {
	sc.mu.RLock()
	prevLang := sc.settings.Language
	sc.mu.RUnlock()
	if strings.TrimSpace(next.Language) == "" {
		next.Language = prevLang
	}
	normalized, err := next.normalize(sc.yobbRadioEnabled, false)
	if err != nil {
		return AppSettings{}, err
	}
	next = normalized
	if next.RadioIP != "" {
		norm, err := radio.NormalizeBaseURL(next.RadioIP)
		if err != nil {
			return AppSettings{}, err
		}
		next.RadioIP = norm
	}

	sc.mu.Lock()
	changedTarget := sc.settings.RadioIP != next.RadioIP || sc.settings.RadioMode != next.RadioMode
	sc.settings = next
	if changedTarget {
		sc.lastStatus = nil
	}
	sc.mu.Unlock()

	if sc.settingsPath != "" {
		if err := os.MkdirAll(filepath.Dir(sc.settingsPath), 0o755); err != nil {
			return next, err
		}
		data, err := json.MarshalIndent(next, "", "  ")
		if err != nil {
			return next, err
		}
		data = append(data, '\n')
		tmp, err := os.CreateTemp(filepath.Dir(sc.settingsPath), ".settings-*")
		if err != nil {
			return next, err
		}
		tmpName := tmp.Name()
		if _, err := tmp.Write(data); err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
			return next, err
		}
		if err := tmp.Close(); err != nil {
			_ = os.Remove(tmpName)
			return next, err
		}
		if err := os.Rename(tmpName, sc.settingsPath); err != nil {
			_ = os.Remove(tmpName)
			return next, err
		}
	}
	return next, nil
}

func (sc *syncCoordinator) setLastStatus(st radio.Status) {
	sc.mu.Lock()
	cp := st
	sc.lastStatus = &cp
	sc.mu.Unlock()
}

func (sc *syncCoordinator) getLastStatus() *radio.Status {
	sc.mu.RLock()
	defer sc.mu.RUnlock()
	if sc.lastStatus == nil {
		return nil
	}
	cp := *sc.lastStatus
	return &cp
}

func (sc *syncCoordinator) setLastSyncedAt(t time.Time) {
	sc.mu.Lock()
	cp := t
	sc.lastSyncedAt = &cp
	sc.mu.Unlock()
}

func (sc *syncCoordinator) getLastSyncedAt() *time.Time {
	sc.mu.RLock()
	defer sc.mu.RUnlock()
	if sc.lastSyncedAt == nil {
		return nil
	}
	cp := *sc.lastSyncedAt
	return &cp
}

func (sc *syncCoordinator) startJob(op, target string, run func(ctx context.Context, emit func(radio.SyncProgress)) (radio.SyncResult, error)) (SyncJobSnapshot, error) {
	sc.mu.Lock()
	if sc.activeID != "" {
		sc.mu.Unlock()
		return SyncJobSnapshot{}, errors.New("a radio synchronization job is already running")
	}
	id := fmt.Sprintf("sync-%d-%d", time.Now().Unix(), sc.seq.Add(1))
	now := time.Now().UTC()
	mj := &managedSyncJob{
		snap: SyncJobSnapshot{
			ID:        id,
			Operation: op,
			Target:    target,
			Phase:     SyncPhaseQueued,
			Step:      "start",
			Message:   "Preparing...",
			Percent:   0,
			StartedAt: now,
			UpdatedAt: now,
		},
		subs: make(map[chan SyncJobSnapshot]struct{}),
	}
	ctx, cancel := context.WithCancel(context.Background())
	sc.activeID = id
	sc.latestID = id
	sc.cancelFn = cancel
	sc.jobs[id] = mj
	initial := mj.snap.clone()
	sc.mu.Unlock()

	go func() {
		defer func() {
			cancel()
			sc.mu.Lock()
			if sc.activeID == id {
				sc.activeID = ""
				sc.cancelFn = nil
			}
			sc.mu.Unlock()
		}()

		sc.update(mj, func(s *SyncJobSnapshot) {
			s.Phase = SyncPhaseRunning
		})

		emit := func(p radio.SyncProgress) {
			sc.update(mj, func(s *SyncJobSnapshot) {
				s.Step = p.Step
				s.Message = p.Message
				if len(p.Params) > 0 {
					cp := make(map[string]string, len(p.Params))
					for k, v := range p.Params {
						cp[k] = v
					}
					s.Params = cp
				} else {
					s.Params = nil
				}
				s.Current = p.Current
				s.Total = p.Total
				s.Percent = p.Percent
			})
		}

		res, err := run(ctx, emit)
		finished := time.Now().UTC()
		if err != nil {
			sc.update(mj, func(s *SyncJobSnapshot) {
				s.Phase = SyncPhaseFailed
				s.Error = err.Error()
				s.Message = err.Error()
				s.FinishedAt = &finished
			})
			return
		}
		sc.setLastSyncedAt(finished)
		if res.Player != nil || res.Storage != nil {
			st := radio.Status{
				Mode:         radio.ModeFusionBeat,
				Target:       target,
				Connected:    true,
				StationCount: res.StationCount,
				LogoCount:    res.LogoCount,
				UpdatedAt:    finished,
				Storage:      res.Storage,
			}
			if res.Player != nil {
				playing := res.Player.Playing
				paused := res.Player.Paused
				mgr := res.Player.StationManager
				st.Playing = &playing
				st.Paused = &paused
				st.StationManager = &mgr
				st.StationName = res.Player.StationName
				st.PlaylistRevision = res.Player.PlaylistRevision
				st.LogoRevision = res.Player.LogoRevision
			}
			sc.setLastStatus(st)
		}
		sc.update(mj, func(s *SyncJobSnapshot) {
			s.Phase = SyncPhaseCompleted
			s.Percent = 100
			s.Step = "done"
			if op == "read" {
				s.Message = fmt.Sprintf("Read: %d station(s), %d logo(s) (%d downloaded, %d up to date).",
					res.StationCount, res.LogoCount, res.Downloaded, res.Skipped)
			} else {
				s.Message = fmt.Sprintf("Uploaded: %d station(s), %d new/updated logo(s), %d deleted, %d unchanged.",
					res.StationCount, res.Uploaded, res.Deleted, res.Skipped)
			}
			cp := res
			s.Result = &cp
			s.FinishedAt = &finished
		})
	}()

	return initial, nil
}

func (sc *syncCoordinator) update(mj *managedSyncJob, fn func(*SyncJobSnapshot)) {
	sc.mu.Lock()
	fn(&mj.snap)
	mj.snap.UpdatedAt = time.Now().UTC()
	cp := mj.snap.clone()
	subs := make([]chan SyncJobSnapshot, 0, len(mj.subs))
	for ch := range mj.subs {
		subs = append(subs, ch)
	}
	sc.mu.Unlock()

	for _, ch := range subs {
		select {
		case ch <- cp:
		default:
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- cp:
			default:
			}
		}
	}
}

func (sc *syncCoordinator) latestSnapshot() *SyncJobSnapshot {
	sc.mu.RLock()
	defer sc.mu.RUnlock()
	if sc.latestID == "" {
		return nil
	}
	mj, ok := sc.jobs[sc.latestID]
	if !ok {
		return nil
	}
	cp := mj.snap.clone()
	return &cp
}

func (sc *syncCoordinator) snapshot(id string) (SyncJobSnapshot, bool) {
	sc.mu.RLock()
	defer sc.mu.RUnlock()
	mj, ok := sc.jobs[id]
	if !ok {
		return SyncJobSnapshot{}, false
	}
	return mj.snap.clone(), true
}

func (sc *syncCoordinator) subscribe(id string) (<-chan SyncJobSnapshot, func(), error) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	mj, ok := sc.jobs[id]
	if !ok {
		return nil, nil, errors.New("sync job not found")
	}
	ch := make(chan SyncJobSnapshot, 8)
	ch <- mj.snap.clone()
	mj.subs[ch] = struct{}{}

	var once sync.Once
	unsub := func() {
		once.Do(func() {
			sc.mu.Lock()
			if cur, exists := sc.jobs[id]; exists {
				if _, present := cur.subs[ch]; present {
					delete(cur.subs, ch)
					close(ch)
				}
			}
			sc.mu.Unlock()
		})
	}
	return ch, unsub, nil
}

func (sc *syncCoordinator) shutdown() {
	sc.mu.Lock()
	cancel := sc.cancelFn
	sc.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// --- HTTP Handlers ---

func (s *Server) handleGetSettings(w http.ResponseWriter, _ *http.Request) {
	cfg := s.sync.getSettings()
	writeJSON(w, http.StatusOK, map[string]any{
		"radioMode":        cfg.RadioMode,
		"radioIp":          cfg.RadioIP,
		"language":         cfg.Language,
		"yobbradioEnabled": s.sync.isYobbRadioEnabled(),
		"lastStatus":       s.sync.getLastStatus(),
		"lastSyncedAt":     s.sync.getLastSyncedAt(),
		"syncJob":          s.sync.latestSnapshot(),
	})
}

func (s *Server) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8*1024)
	defer r.Body.Close()

	var req AppSettings
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid settings JSON: "+err.Error())
		return
	}
	saved, err := s.sync.setSettings(req)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"radioMode":        saved.RadioMode,
		"radioIp":          saved.RadioIP,
		"language":         saved.Language,
		"yobbradioEnabled": s.sync.isYobbRadioEnabled(),
		"lastStatus":       s.sync.getLastStatus(),
		"lastSyncedAt":     s.sync.getLastSyncedAt(),
	})
}

func (s *Server) handleRadioTest(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8*1024)
	defer r.Body.Close()

	var req struct {
		RadioIP string `json:"radioIp"`
	}
	if r.ContentLength > 0 {
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid request: "+err.Error())
			return
		}
	}

	cfg := s.sync.getSettings()
	if cfg.RadioMode == radio.ModeYobbRadio {
		if !s.sync.isYobbRadioEnabled() {
			writeJSONError(w, http.StatusBadRequest, radio.ErrYobbRadioDisabled().Error())
			return
		}
		target := strings.TrimSpace(req.RadioIP)
		if target == "" {
			target = cfg.RadioIP
		}
		yrClient, err := radio.NewYobbRadioClient(radio.YobbRadioConfig{BaseURL: target})
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		status, err := yrClient.Status(r.Context())
		s.sync.setLastStatus(status)
		writeJSON(w, http.StatusNotImplemented, map[string]any{
			"error":  err.Error(),
			"status": status,
		})
		return
	}

	target := strings.TrimSpace(req.RadioIP)
	if target == "" {
		target = cfg.RadioIP
	}
	if target == "" {
		writeJSONError(w, http.StatusBadRequest, "Please enter the radio IP address or hostname (e.g. 192.168.1.50 or fusionbeat.local).")
		return
	}

	client, err := radio.NewEsp32RadioClient(radio.Esp32Config{BaseURL: target})
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	testCtx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()

	status, err := client.Status(testCtx)
	if err != nil {
		s.sync.setLastStatus(status)
		httpStatus := http.StatusBadGateway
		if errors.Is(err, radio.ErrForbidden) {
			httpStatus = http.StatusForbidden
		}
		writeJSON(w, httpStatus, map[string]any{
			"error":  err.Error(),
			"status": status,
		})
		return
	}
	s.sync.setLastStatus(status)
	writeJSON(w, http.StatusOK, status)
}

func (s *Server) handleRadioReadSync(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8*1024)
	defer r.Body.Close()

	var req struct {
		RadioIP string `json:"radioIp"`
		Force   bool   `json:"force"`
	}
	if r.ContentLength > 0 {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}

	cfg := s.sync.getSettings()
	if cfg.RadioMode == radio.ModeYobbRadio {
		if !s.sync.isYobbRadioEnabled() {
			writeJSONError(w, http.StatusBadRequest, radio.ErrYobbRadioDisabled().Error())
			return
		}
		target := strings.TrimSpace(req.RadioIP)
		if target == "" {
			target = cfg.RadioIP
		}
		yrClient, err := radio.NewYobbRadioClient(radio.YobbRadioConfig{BaseURL: target})
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		_, err = yrClient.PullToStaging(r.Context(), s.staging, nil)
		writeJSONError(w, http.StatusNotImplemented, err.Error())
		return
	}

	if cfg.RadioMode != radio.ModeFusionBeat || s.staging == nil {
		stations, err := s.radio.ReadStations(r.Context())
		if err != nil {
			s.writeRadioError(w, "read stations", err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"mode":     radio.ModeLocal,
			"stations": stations,
			"count":    len(stations),
		})
		return
	}

	target := strings.TrimSpace(req.RadioIP)
	if target == "" {
		target = cfg.RadioIP
	}
	if target == "" {
		writeJSONError(w, http.StatusBadRequest, "Please enter the radio IP address before reading.")
		return
	}

	espClient, err := radio.NewEsp32RadioClient(radio.Esp32Config{BaseURL: target})
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	forceRead := req.Force
	snap, err := s.sync.startJob("read", espClient.BaseURL(), func(ctx context.Context, emit func(radio.SyncProgress)) (radio.SyncResult, error) {
		return espClient.PullToStagingWithOptions(ctx, s.staging, radio.PullOptions{Force: forceRead}, emit)
	})
	if err != nil {
		writeJSONError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, snap)
}

func (s *Server) handleRadioWriteSync(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxStationsBodyBytes)
	defer r.Body.Close()

	var req struct {
		RadioIP  string          `json:"radioIp"`
		Stations []radio.Station `json:"stations"`
		Force    bool            `json:"force"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	if req.Stations == nil {
		writeJSONError(w, http.StatusBadRequest, "stations array is required")
		return
	}

	if issues, ok := playlist.ValidateStations(req.Stations); !ok {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"error":  (&playlist.ValidationError{Issues: issues}).Error(),
			"issues": issues,
		})
		return
	}

	cfg := s.sync.getSettings()
	if cfg.RadioMode == radio.ModeYobbRadio {
		if !s.sync.isYobbRadioEnabled() {
			writeJSONError(w, http.StatusBadRequest, radio.ErrYobbRadioDisabled().Error())
			return
		}
		target := strings.TrimSpace(req.RadioIP)
		if target == "" {
			target = cfg.RadioIP
		}
		yrClient, err := radio.NewYobbRadioClient(radio.YobbRadioConfig{BaseURL: target})
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		_, err = yrClient.PushFromStaging(r.Context(), req.Stations, s.staging, nil)
		writeJSONError(w, http.StatusNotImplemented, err.Error())
		return
	}

	if cfg.RadioMode != radio.ModeFusionBeat || s.staging == nil {
		if err := s.radio.WriteStations(r.Context(), req.Stations); err != nil {
			s.writeRadioError(w, "write stations", err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"mode":     radio.ModeLocal,
			"stations": req.Stations,
			"count":    len(req.Stations),
		})
		return
	}

	target := strings.TrimSpace(req.RadioIP)
	if target == "" {
		target = cfg.RadioIP
	}
	if target == "" {
		writeJSONError(w, http.StatusBadRequest, "Please enter the radio IP address before uploading.")
		return
	}

	// Validate firmware byte/favorite/gain limits synchronously before spawning job.
	if _, err := radio.BuildValidatedPlaylistV3(req.Stations); err != nil {
		writeJSONError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}

	espClient, err := radio.NewEsp32RadioClient(radio.Esp32Config{BaseURL: target})
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	stationsCopy := make([]radio.Station, len(req.Stations))
	copy(stationsCopy, req.Stations)

	forceWrite := req.Force
	snap, err := s.sync.startJob("write", espClient.BaseURL(), func(ctx context.Context, emit func(radio.SyncProgress)) (radio.SyncResult, error) {
		return espClient.PushFromStagingWithOptions(ctx, stationsCopy, s.staging, radio.PushOptions{Force: forceWrite}, emit)
	})
	if err != nil {
		writeJSONError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, snap)
}

func (s *Server) handleGetCurrentSyncJob(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"job": s.sync.latestSnapshot(),
	})
}

func (s *Server) handleGetSyncJob(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	snap, ok := s.sync.snapshot(id)
	if !ok {
		writeJSONError(w, http.StatusNotFound, "sync job not found")
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleSyncJobEvents(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSONError(w, http.StatusInternalServerError, "SSE streaming is not supported")
		return
	}
	ch, unsub, err := s.sync.subscribe(id)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, err.Error())
		return
	}
	defer unsub()

	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	keepalive := time.NewTicker(15 * time.Second)
	defer keepalive.Stop()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case <-keepalive.C:
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case snap, open := <-ch:
			if !open {
				return
			}
			payload, err := json.Marshal(snap)
			if err != nil {
				continue
			}
			if _, err := fmt.Fprintf(w, "event: snapshot\ndata: %s\n\n", payload); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
