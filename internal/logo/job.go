package logo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"webradio-station-manager/internal/radio"
)

// Manager coordinates logo options persistence, RadioClient map/logo storage,
// synchronous upload/URL imports, and background batch logo discovery jobs.
type Manager struct {
	cfg        Config
	radio      radio.RadioClient
	downloader *Downloader
	finder     *Finder

	optionsMu sync.RWMutex
	options   Options

	// mapMu serializes read-modify-write updates to map.csv across concurrent workers.
	mapMu sync.Mutex

	jobMu      sync.RWMutex
	seq        atomic.Uint64
	activeID   string
	cancelFunc context.CancelFunc
	jobs       map[string]*managedJob
	latestID   string
}

type managedJob struct {
	snap JobSnapshot
	subs map[chan JobSnapshot]struct{}
}

// NewManager creates a logo Manager wired to r.
func NewManager(r radio.RadioClient, cfg Config) *Manager {
	c := cfg.withDefaults()
	dl := NewDownloader(c)
	m := &Manager{
		cfg:        c,
		radio:      r,
		downloader: dl,
		finder:     NewFinder(c, dl),
		options:    DefaultOptions(),
		jobs:       make(map[string]*managedJob),
	}
	if c.OptionsPath != "" {
		if loaded, err := readOptionsFile(c.OptionsPath); err == nil {
			m.options = loaded
		}
	}
	return m
}

// GetOptions returns the currently saved Logo options.
func (m *Manager) GetOptions() Options {
	m.optionsMu.RLock()
	defer m.optionsMu.RUnlock()
	return m.options
}

// SetOptions validates, updates, and (if OptionsPath is configured) persists Logo options.
func (m *Manager) SetOptions(opts Options) (Options, error) {
	opts = opts.Normalize()
	if err := opts.Validate(); err != nil {
		return Options{}, err
	}
	m.optionsMu.Lock()
	m.options = opts
	m.optionsMu.Unlock()

	if m.cfg.OptionsPath != "" {
		if err := writeOptionsFile(m.cfg.OptionsPath, opts); err != nil {
			return opts, fmt.Errorf("failed to save logo options: %w", err)
		}
	}
	return opts, nil
}

// ResolveOptions returns override normalized/validated if non-nil, otherwise saved options.
func (m *Manager) ResolveOptions(override *Options) (Options, error) {
	if override == nil {
		return m.GetOptions(), nil
	}
	o := override.Normalize()
	if err := o.Validate(); err != nil {
		return Options{}, err
	}
	return o, nil
}

// ReadMap loads and parses map.csv from the RadioClient. Missing map.csv returns an empty slice.
func (m *Manager) ReadMap(ctx context.Context) ([]MapEntry, error) {
	data, _, err := m.radio.ReadLogo(ctx, MapFilename)
	if err != nil {
		if errors.Is(err, radio.ErrNotFound) {
			return []MapEntry{}, nil
		}
		return nil, err
	}
	return ParseMap(data), nil
}

// MappingStatuses joins map.csv entries with ListLogos results for the given station names.
func (m *Manager) MappingStatuses(ctx context.Context, stationNames []string) ([]StationMappingStatus, []MapEntry, []radio.LogoInfo, error) {
	entries, err := m.ReadMap(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	files, err := m.radio.ListLogos(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	fileByName := make(map[string]radio.LogoInfo, len(files))
	for _, f := range files {
		if f.Name == MapFilename {
			continue
		}
		fileByName[strings.ToLower(f.Name)] = f
	}

	statuses := make([]StationMappingStatus, 0, len(stationNames))
	for _, rawName := range stationNames {
		name := NormalizeStationKey(rawName)
		st := StationMappingStatus{StationName: name}
		if fn, ok := LookupFilename(entries, name); ok {
			st.Filename = fn
			if info, found := fileByName[strings.ToLower(fn)]; found {
				st.Exists = true
				st.Size = info.Size
				t := info.UpdatedAt
				st.UpdatedAt = &t
			}
		}
		statuses = append(statuses, st)
	}
	return statuses, entries, files, nil
}

// UploadResult describes the outcome of processing and storing one station's logo.
type UploadResult struct {
	StationName string        `json:"stationName"`
	Filename    string        `json:"filename"`
	SourceKind  SourceKind    `json:"sourceKind"`
	SourceURL   string        `json:"sourceUrl,omitempty"`
	Process     ProcessResult `json:"process"`
}

// SaveStationLogo converts raw image bytes using opts, stores the PNG via RadioClient,
// and updates map.csv atomically.
func (m *Manager) SaveStationLogo(ctx context.Context, stationName string, raw []byte, opts Options, sourceKind SourceKind, sourceURL string) (UploadResult, error) {
	cleanName := NormalizeStationKey(stationName)
	if cleanName == "" {
		return UploadResult{}, fmt.Errorf("%w: missing station name", ErrInvalidJobRequest)
	}
	if len(cleanName) > MaxStationNameBytes {
		return UploadResult{}, fmt.Errorf("%w: station name must be at most %d bytes", ErrInvalidJobRequest, MaxStationNameBytes)
	}

	processed, err := Process(raw, opts)
	if err != nil {
		return UploadResult{}, err
	}

	m.mapMu.Lock()
	defer m.mapMu.Unlock()

	entries, err := m.ReadMap(ctx)
	if err != nil {
		return UploadResult{}, err
	}

	filename, exists := LookupFilename(entries, cleanName)
	if !exists || !IsValidLogoFilename(filename) || filename == MapFilename || IsProtectedLegacyName(filename) {
		used := UsedFilenames(entries)
		filename = GenerateLogoFilename(cleanName, used)
	}

	// Following firmware convention: upload PNG first, commit map.csv last.
	if err := m.radio.WriteLogo(ctx, filename, processed.Data); err != nil {
		return UploadResult{}, err
	}

	updated := UpsertMapEntryWithSource(entries, cleanName, filename, sourceURL)
	if err := m.radio.WriteLogo(ctx, MapFilename, FormatMap(updated)); err != nil {
		return UploadResult{}, err
	}

	return UploadResult{
		StationName: cleanName,
		Filename:    filename,
		SourceKind:  sourceKind,
		SourceURL:   sourceURL,
		Process:     processed,
	}, nil
}

// ImportFromURL downloads an image safely from imageURL, processes it with opts, and saves it.
func (m *Manager) ImportFromURL(ctx context.Context, stationName, imageURL string, opts Options) (UploadResult, error) {
	raw, _, err := m.downloader.FetchImage(ctx, imageURL)
	if err != nil {
		return UploadResult{}, err
	}
	return m.SaveStationLogo(ctx, stationName, raw, opts, SourceManualURL, strings.TrimSpace(imageURL))
}

// FindCandidates exposes candidate discovery for a single station (e.g. preview / pick UI).
func (m *Manager) FindCandidates(ctx context.Context, stationName, streamURL string) []Candidate {
	return m.finder.FindCandidates(ctx, stationName, streamURL)
}

// FindCandidatesWithMeta exposes candidate discovery with an optional MetaSource hint
// (e.g. a numeric MyOnlineRadio ID such as "198").
func (m *Manager) FindCandidatesWithMeta(ctx context.Context, stationName, streamURL, metaSource string) []Candidate {
	return m.finder.FindCandidatesWithMeta(ctx, stationName, streamURL, metaSource)
}

// DeleteStationLogo unmaps stationName from map.csv and deletes the PNG file if no other
// station references it (and it is not a protected legacy ESP32 image).
func (m *Manager) DeleteStationLogo(ctx context.Context, stationName string) (removedFile string, deletedFromDisk bool, err error) {
	cleanName := NormalizeStationKey(stationName)
	if cleanName == "" {
		return "", false, fmt.Errorf("%w: missing station name", ErrInvalidJobRequest)
	}

	m.mapMu.Lock()
	defer m.mapMu.Unlock()

	entries, err := m.ReadMap(ctx)
	if err != nil {
		return "", false, err
	}
	updated, filename, found := RemoveMapEntry(entries, cleanName)
	if !found {
		return "", false, ErrNotFound
	}
	if err := m.radio.WriteLogo(ctx, MapFilename, FormatMap(updated)); err != nil {
		return "", false, err
	}

	stillReferenced := false
	for _, e := range updated {
		if strings.EqualFold(e.Filename, filename) {
			stillReferenced = true
			break
		}
	}
	if !stillReferenced && !IsProtectedLegacyName(filename) {
		if delErr := m.radio.DeleteLogo(ctx, filename); delErr == nil {
			deletedFromDisk = true
		} else if !errors.Is(delErr, radio.ErrNotFound) {
			return filename, false, delErr
		}
	}
	return filename, deletedFromDisk, nil
}

// StartJob launches a cancelable background batch logo search job.
func (m *Manager) StartJob(req StartJobRequest) (JobSnapshot, error) {
	scope := strings.ToLower(strings.TrimSpace(req.Scope))
	if scope == "" {
		scope = "selected"
	}
	if scope != "missing" && scope != "selected" {
		return JobSnapshot{}, fmt.Errorf("%w: a scope csak 'missing' vagy 'selected' lehet", ErrInvalidJobRequest)
	}
	if len(req.Stations) == 0 {
		return JobSnapshot{}, fmt.Errorf("%w: at least one station is required", ErrInvalidJobRequest)
	}
	opts, err := m.ResolveOptions(req.Options)
	if err != nil {
		return JobSnapshot{}, err
	}

	m.jobMu.Lock()
	if m.activeID != "" {
		m.jobMu.Unlock()
		return JobSnapshot{}, ErrJobAlreadyRunning
	}

	id := fmt.Sprintf("logo-%d-%d", m.cfg.Now().Unix(), m.seq.Add(1))
	now := m.cfg.Now().UTC()

	results := make([]StationResult, len(req.Stations))
	for i, st := range req.Stations {
		results[i] = StationResult{
			RowID:  st.RowID,
			Index:  st.Index,
			Name:   st.Name,
			URL:    st.URL,
			Status: ResultPending,
		}
	}

	snap := JobSnapshot{
		ID:        id,
		Scope:     scope,
		Phase:     PhaseQueued,
		Options:   opts,
		Total:     len(req.Stations),
		StartedAt: now,
		UpdatedAt: now,
		Results:   results,
	}

	mj := &managedJob{
		snap: snap,
		subs: make(map[chan JobSnapshot]struct{}),
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.activeID = id
	m.cancelFunc = cancel
	m.jobs[id] = mj
	m.latestID = id
	initial := mj.snap.clone()
	m.jobMu.Unlock()

	onlyMissing := req.OnlyMissing || scope == "missing"
	go m.runJob(ctx, mj, req.Stations, opts, onlyMissing)
	return initial, nil
}

// LatestSnapshot returns the most recent logo job snapshot, or nil if none exists.
func (m *Manager) LatestSnapshot() *JobSnapshot {
	m.jobMu.RLock()
	defer m.jobMu.RUnlock()
	if m.latestID == "" {
		return nil
	}
	mj, ok := m.jobs[m.latestID]
	if !ok {
		return nil
	}
	cp := mj.snap.clone()
	return &cp
}

// Snapshot returns the job snapshot with the given ID.
func (m *Manager) Snapshot(id string) (JobSnapshot, bool) {
	m.jobMu.RLock()
	defer m.jobMu.RUnlock()
	mj, ok := m.jobs[id]
	if !ok {
		return JobSnapshot{}, false
	}
	return mj.snap.clone(), true
}

// Cancel requests cancellation of a running job.
func (m *Manager) Cancel(id string) error {
	m.jobMu.Lock()
	defer m.jobMu.Unlock()
	if _, ok := m.jobs[id]; !ok {
		return ErrJobNotFound
	}
	if m.activeID == id && m.cancelFunc != nil {
		m.cancelFunc()
	}
	return nil
}

// Shutdown cancels any active job when the HTTP server stops.
func (m *Manager) Shutdown() {
	m.jobMu.Lock()
	cancel := m.cancelFunc
	m.jobMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// Subscribe attaches an SSE listener channel to job id.
func (m *Manager) Subscribe(id string) (<-chan JobSnapshot, func(), error) {
	m.jobMu.Lock()
	defer m.jobMu.Unlock()
	mj, ok := m.jobs[id]
	if !ok {
		return nil, nil, ErrJobNotFound
	}
	ch := make(chan JobSnapshot, 8)
	ch <- mj.snap.clone()
	mj.subs[ch] = struct{}{}

	var once sync.Once
	unsub := func() {
		once.Do(func() {
			m.jobMu.Lock()
			if cur, exists := m.jobs[id]; exists {
				if _, present := cur.subs[ch]; present {
					delete(cur.subs, ch)
					close(ch)
				}
			}
			m.jobMu.Unlock()
		})
	}
	return ch, unsub, nil
}

const genericAutoSaveMinScore = 45

func (m *Manager) runJob(ctx context.Context, mj *managedJob, targets []StationTarget, opts Options, onlyMissing bool) {
	defer func() {
		m.jobMu.Lock()
		if m.activeID == mj.snap.ID {
			m.activeID = ""
			m.cancelFunc = nil
		}
		m.jobMu.Unlock()
	}()

	// Pre-load existing map + files once to skip stations that already have a valid logo file.
	existing := make(map[string]string)
	if onlyMissing {
		names := make([]string, len(targets))
		for i, t := range targets {
			names[i] = t.Name
		}
		if statuses, _, _, err := m.MappingStatuses(ctx, names); err == nil {
			for _, st := range statuses {
				if st.Exists && st.Filename != "" {
					existing[strings.ToLower(NormalizeStationKey(st.StationName))] = st.Filename
				}
			}
		}
	}

	m.updateJob(mj, func(s *JobSnapshot) {
		s.Phase = PhaseRunning
	})

	workers := m.cfg.Workers
	if workers > len(targets) {
		workers = len(targets)
	}
	if workers < 1 {
		workers = 1
	}

	// Phase 1: Discover candidates for all non-skipped stations first so we can detect
	// generic fallback URLs shared by multiple distinct stations in the same batch
	// (e.g. Bartók Rádió and Petőfi Rádió both resolving to mediaklikk.hu og:image).
	discovered := make([][]Candidate, len(targets))
	cleanNames := make([]string, len(targets))
	pending := make([]bool, len(targets))

	discoverCh := make(chan int, len(targets))
	for i := range targets {
		discoverCh <- i
	}
	close(discoverCh)

	var wg1 sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg1.Add(1)
		go func() {
			defer wg1.Done()
			for i := range discoverCh {
				if ctx.Err() != nil {
					return
				}
				t := targets[i]
				res, cands, cleanName, needsSave := m.discoverTarget(ctx, t, onlyMissing, existing)
				if ctx.Err() != nil && !res.Completed && !needsSave {
					return
				}
				cleanNames[i] = cleanName
				discovered[i] = cands
				pending[i] = needsSave
				m.updateJob(mj, func(s *JobSnapshot) {
					s.Results[i] = res
					recountJob(s)
				})
			}
		}()
	}
	wg1.Wait()

	if ctx.Err() != nil {
		m.updateJob(mj, func(s *JobSnapshot) {
			now := m.cfg.Now().UTC()
			s.FinishedAt = &now
			s.Phase = PhaseCancelled
			recountJob(s)
		})
		return
	}

	// Build map of non-exact / generic top candidate URL -> distinct station names using it.
	urlStations := make(map[string]map[string]string)
	for i, cands := range discovered {
		if !pending[i] || len(cands) == 0 {
			continue
		}
		top := cands[0]
		if top.MatchExact && !top.Generic {
			continue
		}
		key := batchDuplicateKey(top.URL)
		if key == "" {
			continue
		}
		normStation := strings.ToLower(cleanNames[i])
		if urlStations[key] == nil {
			urlStations[key] = make(map[string]string)
		}
		urlStations[key][normStation] = cleanNames[i]
	}

	checkShared := func(key string) []string {
		stations := urlStations[key]
		if len(stations) < 2 {
			return nil
		}
		names := make([]string, 0, len(stations))
		for _, n := range stations {
			names = append(names, n)
		}
		sort.Strings(names)
		return names
	}

	var claimMu sync.Mutex
	claimedNonExact := make(map[string]string)
	tryClaim := func(key, cleanName string) (bool, []string) {
		if names := checkShared(key); len(names) >= 2 {
			return false, names
		}
		normStation := strings.ToLower(cleanName)
		claimMu.Lock()
		defer claimMu.Unlock()
		if owner, exists := claimedNonExact[key]; exists && !strings.EqualFold(owner, normStation) {
			return false, []string{owner, cleanName}
		}
		claimedNonExact[key] = normStation
		return true, nil
	}
	releaseClaim := func(key, cleanName string) {
		normStation := strings.ToLower(cleanName)
		claimMu.Lock()
		defer claimMu.Unlock()
		if owner, exists := claimedNonExact[key]; exists && strings.EqualFold(owner, normStation) {
			delete(claimedNonExact, key)
		}
	}

	// Phase 2: Download & save station-specific non-duplicate candidates; mark weak/generic
	// or shared portal fallbacks as ResultSuggested instead of overwriting logos blindly.
	applyCh := make(chan int, len(targets))
	for i := range targets {
		if pending[i] {
			applyCh <- i
		}
	}
	close(applyCh)

	var wg2 sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg2.Add(1)
		go func() {
			defer wg2.Done()
			for i := range applyCh {
				if ctx.Err() != nil {
					return
				}
				t := targets[i]
				res := m.applyTargetCandidates(ctx, t, cleanNames[i], discovered[i], opts, checkShared, tryClaim, releaseClaim)
				if ctx.Err() != nil && res.Status == ResultPending {
					return
				}
				m.updateJob(mj, func(s *JobSnapshot) {
					s.Results[i] = res
					recountJob(s)
				})
			}
		}()
	}
	wg2.Wait()

	m.updateJob(mj, func(s *JobSnapshot) {
		now := m.cfg.Now().UTC()
		s.FinishedAt = &now
		if ctx.Err() != nil {
			s.Phase = PhaseCancelled
		} else {
			s.Phase = PhaseCompleted
		}
		recountJob(s)
	})
}

func (m *Manager) discoverTarget(ctx context.Context, t StationTarget, onlyMissing bool, existing map[string]string) (StationResult, []Candidate, string, bool) {
	res := StationResult{
		RowID:  t.RowID,
		Index:  t.Index,
		Name:   t.Name,
		URL:    t.URL,
		Status: ResultPending,
	}

	cleanName := NormalizeStationKey(t.Name)
	if cleanName == "" {
		res.Status = ResultSkipped
		res.MessageCode = "logo_empty_name"
		res.Message = "Empty station name - skipped."
		res.Completed = true
		return res, nil, "", false
	}
	if len(cleanName) > MaxStationNameBytes {
		res.Status = ResultFailed
		res.Error = "Station name exceeds 95 bytes (firmware limit)."
		res.Completed = true
		return res, nil, cleanName, false
	}

	if onlyMissing {
		if fn, ok := existing[strings.ToLower(cleanName)]; ok {
			res.Status = ResultSkipped
			res.Filename = fn
			res.MessageCode = "logo_already_exists"
			res.Message = "Already has a logo."
			res.Completed = true
			return res, nil, cleanName, false
		}
	}

	cands := m.finder.FindCandidatesWithMeta(ctx, cleanName, t.URL, t.MetaSource)
	if len(cands) > 8 {
		res.Candidates = cands[:8]
	} else {
		res.Candidates = cands
	}
	if ctx.Err() != nil {
		return res, cands, cleanName, false
	}
	if len(cands) == 0 {
		res.Status = ResultNotFound
		res.MessageCode = "logo_no_candidates"
		res.Message = "No logo candidates found (Radio Browser, MyOnlineRadio, image search, or website icons)."
		res.Completed = true
		return res, nil, cleanName, false
	}
	res.MessageCode = "logo_checking_candidates"
	res.MessageParams = map[string]string{"count": fmt.Sprintf("%d", len(cands))}
	res.Message = fmt.Sprintf("Checked %d candidate(s), preparing to save...", len(cands))
	return res, cands, cleanName, true
}

func (m *Manager) applyTargetCandidates(
	ctx context.Context,
	t StationTarget,
	cleanName string,
	cands []Candidate,
	opts Options,
	checkShared func(key string) []string,
	tryClaim func(key, cleanName string) (bool, []string),
	releaseClaim func(key, cleanName string),
) StationResult {
	res := StationResult{
		RowID:  t.RowID,
		Index:  t.Index,
		Name:   t.Name,
		URL:    t.URL,
		Status: ResultPending,
	}
	if len(cands) > 8 {
		res.Candidates = cands[:8]
	} else {
		res.Candidates = cands
	}

	var (
		lastErr        error
		skippedGeneric bool
		sharedNames    []string
		firstFallback  *Candidate
		hasImageSearch bool
		triedURLs      = make(map[string]bool)
	)

	recordFallback := func(c Candidate) {
		if firstFallback == nil {
			cp := c
			firstFallback = &cp
		}
	}

	tryCandidates := func(list []Candidate) (StationResult, bool) {
		for _, cand := range list {
			if ctx.Err() != nil {
				return res, true
			}
			key := batchDuplicateKey(cand.URL)
			if key != "" && triedURLs[key] {
				continue
			}
			if cand.Source == SourceImageSearch {
				hasImageSearch = true
			}
			if cand.Generic || cand.Score < genericAutoSaveMinScore {
				skippedGeneric = true
				recordFallback(cand)
				if len(sharedNames) == 0 && key != "" {
					if names := checkShared(key); len(names) >= 2 {
						sharedNames = names
					}
				}
				continue
			}

			claimedKey := ""
			if !cand.MatchExact && key != "" {
				ok, names := tryClaim(key, cleanName)
				if !ok {
					recordFallback(cand)
					if len(sharedNames) == 0 {
						sharedNames = names
					}
					continue
				}
				claimedKey = key
			}

			if key != "" {
				triedURLs[key] = true
			}
			dlRes, err := m.downloader.FetchImageDetailed(ctx, cand.URL, "")
			if err != nil {
				if claimedKey != "" {
					releaseClaim(claimedKey, cleanName)
				}
				attempt := CandidateAttempt{
					URL:    cand.URL,
					Source: cand.Source,
					Label:  cand.Label,
					Stage:  "download",
					Error:  err.Error(),
				}
				var dlErr *DownloadError
				if errors.As(err, &dlErr) {
					attempt.FinalHost = dlErr.FinalHost
					attempt.FinalURL = dlErr.FinalURL
					attempt.StatusCode = dlErr.StatusCode
				} else if u, parseErr := ValidateHTTPURL(cand.URL); parseErr == nil {
					attempt.FinalHost = u.Host
				}
				res.Attempts = append(res.Attempts, attempt)
				lastErr = err
				continue
			}
			saved, err := m.SaveStationLogo(ctx, cleanName, dlRes.Data, opts, cand.Source, cand.URL)
			if err != nil {
				if claimedKey != "" {
					releaseClaim(claimedKey, cleanName)
				}
				stage := "save"
				if errors.Is(err, ErrUnsupportedFormat) || errors.Is(err, ErrImageTooLarge) {
					stage = "decode"
				}
				res.Attempts = append(res.Attempts, CandidateAttempt{
					URL:       cand.URL,
					Source:    cand.Source,
					Label:     cand.Label,
					FinalHost: dlRes.FinalHost,
					FinalURL:  dlRes.FinalURL,
					Stage:     stage,
					Error:     err.Error(),
				})
				lastErr = err
				continue
			}
			res.Status = ResultSaved
			res.Filename = saved.Filename
			res.SourceURL = cand.URL
			res.SourceKind = cand.Source
			res.SizeBytes = saved.Process.SizeBytes
			res.Width = saved.Process.Width
			res.Height = saved.Process.Height
			res.ColorMode = saved.Process.ColorMode
			if saved.Process.Warning != "" {
				res.Message = saved.Process.Warning
			} else {
				res.MessageCode = "logo_saved"
				res.MessageParams = map[string]string{
					"label":    cand.Label,
					"filename": saved.Filename,
					"width":    fmt.Sprintf("%d", saved.Process.Width),
					"height":   fmt.Sprintf("%d", saved.Process.Height),
					"bytes":    fmt.Sprintf("%d", saved.Process.SizeBytes),
				}
				res.Message = fmt.Sprintf("%s → %s (%dx%d, %d B)", cand.Label, saved.Filename, saved.Process.Width, saved.Process.Height, saved.Process.SizeBytes)
			}
			res.Completed = true
			return res, true
		}
		return res, false
	}

	if out, done := tryCandidates(cands); done {
		return out
	}

	// If every discovered non-generic candidate failed (e.g. text/html, 404, 1x1 or blank PNG)
	// and Wikimedia Commons image search hasn't been tried yet, query it lazily before falling
	// back to suggested/not_found.
	if ctx.Err() == nil && !hasImageSearch && m.finder.imageSearchURL != "" {
		extra := m.finder.searchImageFallback(ctx, cleanName)
		if len(extra) > 0 {
			for _, c := range extra {
				if len(res.Candidates) < 8 {
					res.Candidates = append(res.Candidates, c)
				}
			}
			if out, done := tryCandidates(extra); done {
				return out
			}
		}
	}

	// If a top candidate was skipped because it was generic or duplicated across multiple
	// stations in this batch, expose it as a reviewable suggestion instead of auto-saving.
	if len(sharedNames) > 0 || skippedGeneric {
		best := cands[0]
		if firstFallback != nil {
			best = *firstFallback
		}
		res.Status = ResultSuggested
		res.SourceURL = best.URL
		res.SourceKind = best.Source
		switch {
		case len(sharedNames) >= 2:
			joined := strings.Join(sharedNames, ", ")
			res.MessageCode = "logo_shared_fallback"
			res.MessageParams = map[string]string{"names": joined}
			res.Message = fmt.Sprintf("Multiple stations shared the same fallback image (%s) - not applied automatically; click the logo to choose manually.", joined)
		case skippedGeneric && lastErr != nil:
			res.MessageCode = "logo_specific_failed_generic_remains"
			res.MessageParams = map[string]string{"error": lastErr.Error(), "label": best.Label}
			res.Message = fmt.Sprintf("Station-specific candidate failed (%s); only generic fallback remains (%s) - click the logo to choose.", lastErr.Error(), best.Label)
		default:
			res.MessageCode = "logo_generic_fallback"
			res.MessageParams = map[string]string{"label": best.Label}
			res.Message = fmt.Sprintf("Only a generic/weak fallback candidate was found (%s) - click the logo to confirm or pick another image.", best.Label)
		}
		if lastErr != nil {
			res.Error = lastErr.Error()
		}
		res.Completed = true
		return res
	}

	res.Status = ResultNotFound
	if lastErr != nil {
		res.MessageCode = "logo_candidates_unusable"
		res.MessageParams = map[string]string{"count": fmt.Sprintf("%d", len(cands)), "error": lastErr.Error()}
		res.Message = fmt.Sprintf("Checked %d candidate(s), none were usable: %s", len(cands), lastErr.Error())
		res.Error = lastErr.Error()
	} else {
		res.MessageCode = "logo_download_unusable"
		res.Message = "Failed to download a usable image."
	}
	res.Completed = true
	return res
}

func (m *Manager) updateJob(mj *managedJob, fn func(*JobSnapshot)) {
	m.jobMu.Lock()
	defer m.jobMu.Unlock()
	fn(&mj.snap)
	mj.snap.UpdatedAt = m.cfg.Now().UTC()
	cp := mj.snap.clone()
	for ch := range mj.subs {
		select {
		case ch <- cp:
		default:
			// Drop oldest buffered snapshot so fast updates never block workers.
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

func recountJob(s *JobSnapshot) {
	done, saved, suggested, skipped, notFound, failed := 0, 0, 0, 0, 0, 0
	for _, r := range s.Results {
		if !r.Completed {
			continue
		}
		done++
		switch r.Status {
		case ResultSaved:
			saved++
		case ResultSuggested:
			suggested++
		case ResultSkipped:
			skipped++
		case ResultNotFound:
			notFound++
		case ResultFailed:
			failed++
		}
	}
	s.Done = done
	s.Saved = saved
	s.Suggested = suggested
	s.Skipped = skipped
	s.NotFound = notFound
	s.Failed = failed
}

func readOptionsFile(path string) (Options, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Options{}, err
	}
	var opts Options
	if err := json.Unmarshal(data, &opts); err != nil {
		return Options{}, err
	}
	opts = opts.Normalize()
	if err := opts.Validate(); err != nil {
		return Options{}, err
	}
	return opts, nil
}

func writeOptionsFile(path string, opts Options) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(opts, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(path), ".logo-opts-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, path)
}

// ParseOptionsQuery reads optional Logo options overrides from query parameters.
func ParseOptionsQuery(get func(string) string, base Options) (Options, error) {
	o := base
	if v := strings.TrimSpace(get("size")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return Options{}, fmt.Errorf("%w: invalid size value", ErrInvalidOptions)
		}
		o.Size = n
	}
	if v := strings.TrimSpace(get("fit")); v != "" {
		o.Fit = FitMode(v)
	}
	if v := strings.TrimSpace(get("colorMode")); v != "" {
		o.ColorMode = ColorMode(v)
	}
	if v := strings.TrimSpace(get("quality")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return Options{}, fmt.Errorf("%w: invalid quality value", ErrInvalidOptions)
		}
		o.Quality = n
	}
	if v := get("background"); v != "" {
		if strings.EqualFold(strings.TrimSpace(v), "transparent") {
			o.Background = ""
		} else {
			o.Background = v
		}
	}
	o = o.Normalize()
	if err := o.Validate(); err != nil {
		return Options{}, err
	}
	return o, nil
}
