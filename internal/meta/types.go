package meta

import (
	"time"
)

// Mode controls whether streams are sampled once or twice with a shared wait interval.
type Mode string

const (
	ModeOnce Mode = "once"
	Mode3m   Mode = "3m"
	Mode5m   Mode = "5m"
)

// Valid reports whether m is a supported analysis mode.
func (m Mode) Valid() bool {
	switch m {
	case ModeOnce, Mode3m, Mode5m:
		return true
	default:
		return false
	}
}

// Status summarizes metadata reliability for a station.
type Status string

const (
	StatusVerified   Status = "verified"
	StatusUnverified Status = "unverified"
	StatusSuspicious Status = "suspicious"
	StatusMissing    Status = "missing"
	StatusOffline    Status = "offline"
)

// SourceKind identifies where a metadata title or candidate came from.
type SourceKind string

const (
	SourceNone         SourceKind = "none"
	SourceEmbeddedICY  SourceKind = "embedded_icy"
	SourceEmbeddedOgg  SourceKind = "embedded_ogg"
	SourceIcecast      SourceKind = "icecast"
	SourceShoutcast    SourceKind = "shoutcast"
	SourceRadioBrowser SourceKind = "radio_browser"
)

// MatchType describes how a suggested metadata source relates to the station stream.
type MatchType string

const (
	MatchNone        MatchType = "none"
	MatchExact       MatchType = "exact"
	MatchAlternative MatchType = "alternative"
	MatchStreamOnly  MatchType = "stream_only"
)

// JobPhase describes the lifecycle phase of a background META analysis job.
type JobPhase string

const (
	PhaseQueued    JobPhase = "queued"
	PhasePass1     JobPhase = "pass1"
	PhaseWaiting   JobPhase = "waiting"
	PhasePass2     JobPhase = "pass2"
	PhaseCompleted JobPhase = "completed"
	PhaseCancelled JobPhase = "cancelled"
	PhaseFailed    JobPhase = "failed"
)

// Config tunes network timeouts, concurrency, and external endpoints for the analyzer.
type Config struct {
	UserAgent           string
	DialTimeout         time.Duration
	ReadTimeout         time.Duration
	HTTPTimeout         time.Duration
	MaxRedirects        int
	MaxStreamBytes      int
	MaxStatusBytes      int
	Workers             int
	RadioBrowserURL     string
	RadioBrowserMaxAlts int
	MyOnlineRadioURL    string
	WaitDuration3m      time.Duration
	WaitDuration5m      time.Duration
	InsecureSkipVerify  bool // Intended for local TLS httptest servers in unit tests only.
	Now                 func() time.Time
}

// DefaultConfig returns sensible production defaults for FusionBeat META analysis.
func DefaultConfig() Config {
	return Config{
		UserAgent:           "FusionBeatStationManager/0.7",
		DialTimeout:         6 * time.Second,
		ReadTimeout:         8 * time.Second,
		HTTPTimeout:         6 * time.Second,
		MaxRedirects:        5,
		MaxStreamBytes:      1 << 20, // 1 MiB safety cap per sample
		MaxStatusBytes:      512 << 10,
		Workers:             8,
		RadioBrowserURL:     "https://de1.api.radio-browser.info",
		RadioBrowserMaxAlts: 3,
		MyOnlineRadioURL:    "https://myonlineradio.hu",
		WaitDuration3m:      3 * time.Minute,
		WaitDuration5m:      5 * time.Minute,
		Now:                 time.Now,
	}
}

func (c Config) withDefaults() Config {
	d := DefaultConfig()
	if c.UserAgent == "" {
		c.UserAgent = d.UserAgent
	}
	if c.DialTimeout <= 0 {
		c.DialTimeout = d.DialTimeout
	}
	if c.ReadTimeout <= 0 {
		c.ReadTimeout = d.ReadTimeout
	}
	if c.HTTPTimeout <= 0 {
		c.HTTPTimeout = d.HTTPTimeout
	}
	if c.MaxRedirects <= 0 {
		c.MaxRedirects = d.MaxRedirects
	}
	if c.MaxStreamBytes <= 0 {
		c.MaxStreamBytes = d.MaxStreamBytes
	}
	if c.MaxStatusBytes <= 0 {
		c.MaxStatusBytes = d.MaxStatusBytes
	}
	if c.Workers <= 0 {
		c.Workers = d.Workers
	}
	if c.RadioBrowserURL == "" {
		c.RadioBrowserURL = d.RadioBrowserURL
	}
	if c.RadioBrowserMaxAlts <= 0 {
		c.RadioBrowserMaxAlts = d.RadioBrowserMaxAlts
	}
	if c.MyOnlineRadioURL == "" {
		c.MyOnlineRadioURL = d.MyOnlineRadioURL
	}
	if c.WaitDuration3m <= 0 {
		c.WaitDuration3m = d.WaitDuration3m
	}
	if c.WaitDuration5m <= 0 {
		c.WaitDuration5m = d.WaitDuration5m
	}
	if c.Now == nil {
		c.Now = d.Now
	}
	return c
}

// StationInput describes a station submitted for META analysis.
type StationInput struct {
	RowID      string `json:"rowId"`
	Index      int    `json:"index"`
	Name       string `json:"name"`
	URL        string `json:"url"`
	MetaSource string `json:"metaSource"`
}

// SampleResult holds the outcome of a single direct stream read.
type SampleResult struct {
	Title         string     `json:"title,omitempty"`
	RawTitle      string     `json:"rawTitle,omitempty"`
	ContentType   string     `json:"contentType,omitempty"`
	Source        SourceKind `json:"source"`
	IcyMetaInt    int        `json:"icyMetaInt,omitempty"`
	RedirectedURL string     `json:"redirectedUrl,omitempty"`
	StatusCode    int        `json:"statusCode,omitempty"`
	Suspicious    bool       `json:"suspicious,omitempty"`
	SuspicionCode string     `json:"suspicionCode,omitempty"`
	SuspicionNote string     `json:"suspicionNote,omitempty"`
	Error         string     `json:"error,omitempty"`
	Timestamp     time.Time  `json:"timestamp"`
}

// Candidate describes a discovered external metadata source or alternative stream.
type Candidate struct {
	MatchType   MatchType         `json:"matchType"`
	SourceKind  SourceKind        `json:"sourceKind"`
	Label       string            `json:"label"`
	LabelCode   string            `json:"labelCode,omitempty"`
	URL         string            `json:"url,omitempty"`
	MetaSource  string            `json:"metaSource,omitempty"`
	Title       string            `json:"title,omitempty"`
	ExactName   bool              `json:"exactName,omitempty"`
	Codec       string            `json:"codec,omitempty"`
	Bitrate     int               `json:"bitrate,omitempty"`
	CountryCode string            `json:"countryCode,omitempty"`
	Compatible  bool              `json:"compatible"`
	Note        string            `json:"note,omitempty"`
	NoteCode    string            `json:"noteCode,omitempty"`
	NoteParams  map[string]string `json:"noteParams,omitempty"`
}

// StationResult is the full analysis result for one station.
type StationResult struct {
	RowID               string            `json:"rowId"`
	Index               int               `json:"index"`
	Name                string            `json:"name"`
	CurrentURL          string            `json:"currentUrl"`
	CurrentMetaSource   string            `json:"currentMetaSource"`
	Protected           bool              `json:"protected"`
	Status              Status            `json:"status"`
	Source              SourceKind        `json:"source"`
	FirstSample         *SampleResult     `json:"firstSample,omitempty"`
	SecondSample        *SampleResult     `json:"secondSample,omitempty"`
	Titles              []string          `json:"titles,omitempty"`
	SuggestedURL        string            `json:"suggestedUrl,omitempty"`
	SuggestedMetaSource string            `json:"suggestedMetaSource"`
	MatchType           MatchType         `json:"matchType"`
	Candidates          []Candidate       `json:"candidates,omitempty"`
	Message             string            `json:"message,omitempty"`
	MessageCode         string            `json:"messageCode,omitempty"`
	MessageParams       map[string]string `json:"messageParams,omitempty"`
	Error               string            `json:"error,omitempty"`
	Completed           bool              `json:"completed"`
}

// JobSnapshot represents a point-in-time view of a background META analysis job.
type JobSnapshot struct {
	ID               string          `json:"id"`
	Mode             Mode            `json:"mode"`
	Phase            JobPhase        `json:"phase"`
	WaitSeconds      int             `json:"waitSeconds"`
	WaitTotalSeconds int             `json:"waitTotalSeconds"`
	WaitEndsAt       *time.Time      `json:"waitEndsAt,omitempty"`
	Total            int             `json:"total"`
	Pass1Done        int             `json:"pass1Done"`
	Pass2Done        int             `json:"pass2Done"`
	Done             int             `json:"done"`
	ETASeconds       int             `json:"etaSeconds"`
	Workers          int             `json:"workers"`
	TimeoutSeconds   int             `json:"timeoutSeconds"`
	StartedAt        time.Time       `json:"startedAt"`
	UpdatedAt        time.Time       `json:"updatedAt"`
	FinishedAt       *time.Time      `json:"finishedAt,omitempty"`
	Error            string          `json:"error,omitempty"`
	Results          []StationResult `json:"results"`
	Counts           map[Status]int  `json:"counts"`
}

// StartJobRequest defines the parameters to launch a background META job.
type StartJobRequest struct {
	Mode           Mode           `json:"mode"`
	Stations       []StationInput `json:"stations"`
	TimeoutSeconds int            `json:"timeoutSeconds,omitempty"`
	Workers        int            `json:"workers,omitempty"`
}

func (s *JobSnapshot) clone() JobSnapshot {
	cp := *s
	if s.WaitEndsAt != nil {
		t := *s.WaitEndsAt
		cp.WaitEndsAt = &t
	}
	if s.FinishedAt != nil {
		t := *s.FinishedAt
		cp.FinishedAt = &t
	}
	cp.Results = make([]StationResult, len(s.Results))
	for i, r := range s.Results {
		rc := r
		if r.FirstSample != nil {
			fs := *r.FirstSample
			rc.FirstSample = &fs
		}
		if r.SecondSample != nil {
			ss := *r.SecondSample
			rc.SecondSample = &ss
		}
		if len(r.Titles) > 0 {
			rc.Titles = append([]string(nil), r.Titles...)
		}
		if len(r.Candidates) > 0 {
			rc.Candidates = make([]Candidate, len(r.Candidates))
			for j, cand := range r.Candidates {
				cc := cand
				if len(cand.NoteParams) > 0 {
					cc.NoteParams = cloneStringMap(cand.NoteParams)
				}
				rc.Candidates[j] = cc
			}
		}
		if len(r.MessageParams) > 0 {
			rc.MessageParams = cloneStringMap(r.MessageParams)
		}
		cp.Results[i] = rc
	}
	cp.Counts = make(map[Status]int, len(s.Counts))
	for k, v := range s.Counts {
		cp.Counts[k] = v
	}
	return cp
}

func cloneStringMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
