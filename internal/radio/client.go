package radio

import (
	"context"
	"errors"
	"time"
)

var (
	// ErrNotFound is returned when a requested station list or logo does not exist.
	ErrNotFound = errors.New("resource not found")
	// ErrInvalidName is returned when a logo filename is invalid or unsafe.
	ErrInvalidName = errors.New("invalid logo filename")
)

// Station represents a single FusionBeat V3 station entry:
// Name, URL, Favorite (0/1), Genre, MetaSource (META ID / URL),
// plus the optional firmware 6th column LearnedGainTenthsDB (-150..60, i.e. -15.0..+6.0 dB)
// preserved as a passthrough field when present.
type Station struct {
	Name                string `json:"name"`
	URL                 string `json:"url"`
	Favorite            bool   `json:"favorite"`
	Genre               string `json:"genre"`
	MetaSource          string `json:"metaSource"`
	LearnedGainTenthsDB *int16 `json:"learnedGainTenthsDb,omitempty"`
}

// LogoInfo describes a station logo stored on the radio (or mock storage).
type LogoInfo struct {
	Name      string    `json:"name"`
	Size      int64     `json:"size"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Status reports the current connection state and summary of the radio backend.
type Status struct {
	Mode         string    `json:"mode"`
	Target       string    `json:"target"`
	Connected    bool      `json:"connected"`
	StationCount int       `json:"stationCount"`
	LogoCount    int       `json:"logoCount"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

// RadioClient abstracts communication with a FusionBeat device.
// Phase 1 uses MockRadioClient backed by local files; Phase 2 will add
// Esp32RadioClient implementing the same interface.
type RadioClient interface {
	Status(ctx context.Context) (Status, error)
	ReadStations(ctx context.Context) ([]Station, error)
	WriteStations(ctx context.Context, stations []Station) error
	ListLogos(ctx context.Context) ([]LogoInfo, error)
	ReadLogo(ctx context.Context, name string) (data []byte, contentType string, err error)
	WriteLogo(ctx context.Context, name string, data []byte) error
	DeleteLogo(ctx context.Context, name string) error
}
