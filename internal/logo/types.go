package logo

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"webradio-station-manager/internal/meta"
)

const (
	// Firmware constants from firmware/src/media/station_artwork.cpp
	// and firmware/src/net/playlist_web.cpp.
	MapFilename         = "map.csv"
	ArtworkDimension    = 136
	MaxSourceDimension  = 256
	MaxLogoFileBytes    = 256 * 1024 // 256 KiB
	MaxMapEntries       = 512
	MaxFilenameLen      = 48
	MaxStationNameBytes = 95 // firmware char station_name[96]

	// Safe download and decode bounds.
	DefaultDownloadTimeout  = 8 * time.Second
	DefaultMaxDownloadBytes = 4 * 1024 * 1024 // 4 MiB
	MinSourceDimension      = 16
	MaxDecodeDimension      = 4096
	DefaultMaxRedirects    = 5
	DefaultWorkers         = 4
	DefaultUserAgent          = "FusionBeatStationManager/0.7"
	DefaultRadioBrowserURL    = "https://de1.api.radio-browser.info"
	DefaultTuneInSearchURL    = "https://opml.radiotime.com/Search.ashx"
	DefaultImageSearchURL     = "https://commons.wikimedia.org/w/api.php"
	DefaultImageSearchTimeout = 4 * time.Second
)

var (
	ErrInvalidOptions    = errors.New("invalid logo options")
	ErrUnsupportedFormat = errors.New("unsupported image format")
	ErrImageTooLarge     = errors.New("image exceeds maximum allowed size")
	ErrDownloadFailed    = errors.New("failed to download image")
	ErrNotFound          = errors.New("logo not found")
	ErrInvalidURL        = errors.New("invalid image URL")
	ErrInvalidFilename   = errors.New("invalid logo filename")
	ErrJobAlreadyRunning = errors.New("a logo search job is already running")
	ErrJobNotFound       = errors.New("logo search job not found")
	ErrInvalidJobRequest = errors.New("invalid logo search job request")

	hexColorRe = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
)

// FitMode controls how a source image is fitted into the target square size.
type FitMode string

const (
	FitContain FitMode = "contain" // Preserve aspect ratio, center on target square canvas.
	FitCover   FitMode = "cover"   // Fill target square completely, center-crop overflow.
	FitStretch FitMode = "stretch" // Stretch directly to target square dimensions.
)

func (f FitMode) Valid() bool {
	switch f {
	case FitContain, FitCover, FitStretch:
		return true
	default:
		return false
	}
}

// ColorMode selects the output PNG color depth / palette mode.
type ColorMode string

const (
	ColorPalette16  ColorMode = "palette16"
	ColorPalette64  ColorMode = "palette64"
	ColorPalette128 ColorMode = "palette128"
	ColorPalette256 ColorMode = "palette256"
	ColorRGBA32     ColorMode = "rgba32"
	ColorRGB24      ColorMode = "rgb24"
)

func (c ColorMode) Valid() bool {
	switch c {
	case ColorPalette16, ColorPalette64, ColorPalette128, ColorPalette256, ColorRGBA32, ColorRGB24:
		return true
	default:
		return false
	}
}

// PaletteLimit returns the maximum palette color count for indexed modes, or 0 for truecolor.
func (c ColorMode) PaletteLimit() int {
	switch c {
	case ColorPalette16:
		return 16
	case ColorPalette64:
		return 64
	case ColorPalette128:
		return 128
	case ColorPalette256:
		return 256
	default:
		return 0
	}
}

// Options configures the "Logo options" image conversion pipeline.
type Options struct {
	Size       int       `json:"size"`       // Output square dimension in pixels (32..256, default 136).
	Fit        FitMode   `json:"fit"`        // contain | cover | stretch
	ColorMode  ColorMode `json:"colorMode"`  // palette16 | palette64 | palette128 | palette256 | rgba32 | rgb24
	Quality    int       `json:"quality"`    // 1..100 (controls compression/dithering tuning)
	Background string    `json:"background"` // "" for transparent, or "#RRGGBB"
}

// DefaultOptions returns firmware-aligned defaults matching StationArtworkService.
func DefaultOptions() Options {
	return Options{
		Size:       ArtworkDimension,
		Fit:        FitContain,
		ColorMode:  ColorPalette256,
		Quality:    85,
		Background: "",
	}
}

// Normalize fills empty fields with defaults and normalizes hex color casing.
func (o Options) Normalize() Options {
	d := DefaultOptions()
	if o.Size == 0 {
		o.Size = d.Size
	}
	if o.Fit == "" {
		o.Fit = d.Fit
	} else {
		o.Fit = FitMode(strings.ToLower(strings.TrimSpace(string(o.Fit))))
	}
	if o.ColorMode == "" {
		o.ColorMode = d.ColorMode
	} else {
		o.ColorMode = ColorMode(strings.ToLower(strings.TrimSpace(string(o.ColorMode))))
	}
	if o.Quality == 0 {
		o.Quality = d.Quality
	}
	o.Background = strings.TrimSpace(o.Background)
	if o.Background != "" && !strings.HasPrefix(o.Background, "#") {
		o.Background = "#" + o.Background
	}
	o.Background = strings.ToLower(o.Background)
	return o
}

// Validate checks that options satisfy firmware constraints.
func (o Options) Validate() error {
	if o.Size < 16 || o.Size > MaxSourceDimension {
		return fmt.Errorf("%w: size must be between 16 and %d pixels", ErrInvalidOptions, MaxSourceDimension)
	}
	if !o.Fit.Valid() {
		return fmt.Errorf("%w: invalid fit mode: %q", ErrInvalidOptions, o.Fit)
	}
	if !o.ColorMode.Valid() {
		return fmt.Errorf("%w: invalid color mode: %q", ErrInvalidOptions, o.ColorMode)
	}
	if o.Quality < 1 || o.Quality > 100 {
		return fmt.Errorf("%w: quality must be between 1 and 100", ErrInvalidOptions)
	}
	if o.Background != "" && !hexColorRe.MatchString(o.Background) {
		return fmt.Errorf("%w: background must be empty (transparent) or #RRGGBB format", ErrInvalidOptions)
	}
	return nil
}

// SourceKind indicates where a logo candidate was discovered.
type SourceKind string

const (
	SourceRadioBrowser  SourceKind = "radio_browser"
	SourceTuneIn        SourceKind = "tunein"
	SourceMyOnlineRadio SourceKind = "myonlineradio"
	SourceImageSearch   SourceKind = "image_search"
	SourceHTMLMeta      SourceKind = "html_meta"
	SourceOriginIcon    SourceKind = "origin_icon"
	SourceManualURL     SourceKind = "manual_url"
	SourceUpload        SourceKind = "upload"
)

// Candidate describes a discovered image URL for a station logo.
type Candidate struct {
	URL        string     `json:"url"`
	Source     SourceKind `json:"source"`
	Label      string     `json:"label"`
	Score      int        `json:"score"`
	SizeHint   int        `json:"sizeHint,omitempty"`
	MatchExact bool       `json:"matchExact,omitempty"`
	Generic    bool       `json:"generic,omitempty"`
}

// ProcessResult holds the converted PNG bytes and diagnostic metadata.
type ProcessResult struct {
	Data          []byte    `json:"-"`
	Width         int       `json:"width"`
	Height        int       `json:"height"`
	ColorMode     ColorMode `json:"colorMode"`
	Quality       int       `json:"quality"`
	PaletteColors int       `json:"paletteColors,omitempty"`
	SizeBytes     int       `json:"sizeBytes"`
	SourceFormat  string    `json:"sourceFormat"`
	SourceWidth   int       `json:"sourceWidth"`
	SourceHeight  int       `json:"sourceHeight"`
	Adjusted      bool      `json:"adjusted,omitempty"`
	Warning       string    `json:"warning,omitempty"`
}

// StationMappingStatus summarizes a station's current logo state on the radio.
type StationMappingStatus struct {
	StationName string     `json:"stationName"`
	Filename    string     `json:"filename,omitempty"`
	Exists      bool       `json:"exists"`
	Size        int64      `json:"size,omitempty"`
	UpdatedAt   *time.Time `json:"updatedAt,omitempty"`
}

// Config configures the logo finder, downloader, and job manager.
type Config struct {
	RadioBrowserURL    string
	TuneInSearchURL    string
	MyOnlineRadio      *meta.MyOnlineRadioClient
	ImageSearchURL     string
	ImageSearchTimeout time.Duration
	UserAgent          string
	DownloadTimeout    time.Duration
	MaxDownloadBytes   int64
	MaxRedirects       int
	Workers            int
	InsecureSkipVerify bool // Intended for local TLS httptest servers in unit tests only.
	OptionsPath        string
	Now                func() time.Time
}

func (c Config) withDefaults() Config {
	if c.RadioBrowserURL == "" {
		c.RadioBrowserURL = DefaultRadioBrowserURL
	}
	if c.TuneInSearchURL == "" {
		c.TuneInSearchURL = DefaultTuneInSearchURL
	}
	if c.ImageSearchTimeout <= 0 {
		if c.DownloadTimeout > 0 && c.DownloadTimeout < DefaultImageSearchTimeout {
			c.ImageSearchTimeout = c.DownloadTimeout
		} else {
			c.ImageSearchTimeout = DefaultImageSearchTimeout
		}
	}
	if c.UserAgent == "" {
		c.UserAgent = DefaultUserAgent
	}
	if c.DownloadTimeout <= 0 {
		c.DownloadTimeout = DefaultDownloadTimeout
	}
	if c.MaxDownloadBytes <= 0 {
		c.MaxDownloadBytes = DefaultMaxDownloadBytes
	}
	if c.MaxRedirects <= 0 {
		c.MaxRedirects = DefaultMaxRedirects
	}
	if c.Workers <= 0 {
		c.Workers = DefaultWorkers
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	return c
}

// StationTarget describes a station submitted for logo discovery/download.
type StationTarget struct {
	RowID      string `json:"rowId,omitempty"`
	Index      int    `json:"index"`
	Name       string `json:"name"`
	URL        string `json:"url"`
	MetaSource string `json:"metaSource,omitempty"`
}

// ResultStatus describes the outcome for a single station in a logo search job.
type ResultStatus string

const (
	ResultPending   ResultStatus = "pending"
	ResultSaved     ResultStatus = "saved"
	ResultSuggested ResultStatus = "suggested"
	ResultSkipped   ResultStatus = "skipped"
	ResultNotFound  ResultStatus = "not_found"
	ResultFailed    ResultStatus = "failed"
)

// CandidateAttempt records the outcome of trying to download/decode/save a single logo candidate.
type CandidateAttempt struct {
	URL        string     `json:"url"`
	Source     SourceKind `json:"source"`
	Label      string     `json:"label"`
	FinalHost  string     `json:"finalHost,omitempty"`
	FinalURL   string     `json:"finalUrl,omitempty"`
	StatusCode int        `json:"statusCode,omitempty"`
	Stage      string     `json:"stage"` // "download" | "decode" | "save"
	Error      string     `json:"error"`
}

// StationResult reports the outcome of searching and processing one station's logo.
type StationResult struct {
	RowID         string             `json:"rowId,omitempty"`
	Index         int                `json:"index"`
	Name          string             `json:"name"`
	URL           string             `json:"url"`
	Status        ResultStatus       `json:"status"`
	Filename      string             `json:"filename,omitempty"`
	SourceURL     string             `json:"sourceUrl,omitempty"`
	SourceKind    SourceKind         `json:"sourceKind,omitempty"`
	SizeBytes     int                `json:"sizeBytes,omitempty"`
	Width         int                `json:"width,omitempty"`
	Height        int                `json:"height,omitempty"`
	ColorMode     ColorMode          `json:"colorMode,omitempty"`
	Candidates    []Candidate        `json:"candidates,omitempty"`
	Attempts      []CandidateAttempt `json:"attempts,omitempty"`
	Message       string             `json:"message,omitempty"`
	MessageCode   string             `json:"messageCode,omitempty"`
	MessageParams map[string]string  `json:"messageParams,omitempty"`
	Error         string             `json:"error,omitempty"`
	Completed     bool               `json:"completed"`
}

// JobPhase describes the lifecycle of a logo batch job.
type JobPhase string

const (
	PhaseQueued    JobPhase = "queued"
	PhaseRunning   JobPhase = "running"
	PhaseCompleted JobPhase = "completed"
	PhaseCancelled JobPhase = "cancelled"
	PhaseFailed    JobPhase = "failed"
)

// JobSnapshot is a point-in-time view of a background logo search job.
type JobSnapshot struct {
	ID         string          `json:"id"`
	Scope      string          `json:"scope"` // "missing" or "selected"
	Phase      JobPhase        `json:"phase"`
	Options    Options         `json:"options"`
	Total      int             `json:"total"`
	Done       int             `json:"done"`
	Saved      int             `json:"saved"`
	Suggested  int             `json:"suggested"`
	Skipped    int             `json:"skipped"`
	NotFound   int             `json:"notFound"`
	Failed     int             `json:"failed"`
	StartedAt  time.Time       `json:"startedAt"`
	UpdatedAt  time.Time       `json:"updatedAt"`
	FinishedAt *time.Time      `json:"finishedAt,omitempty"`
	Error      string          `json:"error,omitempty"`
	Results    []StationResult `json:"results"`
}

func (s *JobSnapshot) clone() JobSnapshot {
	cp := *s
	if s.FinishedAt != nil {
		t := *s.FinishedAt
		cp.FinishedAt = &t
	}
	cp.Results = make([]StationResult, len(s.Results))
	for i, r := range s.Results {
		rc := r
		if len(r.Candidates) > 0 {
			rc.Candidates = append([]Candidate(nil), r.Candidates...)
		}
		if len(r.Attempts) > 0 {
			rc.Attempts = append([]CandidateAttempt(nil), r.Attempts...)
		}
		if len(r.MessageParams) > 0 {
			params := make(map[string]string, len(r.MessageParams))
			for k, v := range r.MessageParams {
				params[k] = v
			}
			rc.MessageParams = params
		}
		cp.Results[i] = rc
	}
	return cp
}

// StartJobRequest defines parameters to start a logo search batch job.
type StartJobRequest struct {
	Scope       string          `json:"scope"` // "missing" | "selected"
	Stations    []StationTarget `json:"stations"`
	Options     *Options        `json:"options,omitempty"`
	OnlyMissing bool            `json:"onlyMissing,omitempty"`
}
