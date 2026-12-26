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

// Station represents a single FusionBeat radio station entry.
// The fields mirror FusionBeat V3 station metadata so the V3 TSV parser
// can be plugged in directly in the next step.
type Station struct {
	Name                string `json:"name"`
	URL                 string `json:"url"`
	Genre               string `json:"genre,omitempty"`
	MetaSource          string `json:"metaSource,omitempty"`
	Favorite            bool   `json:"favorite,omitempty"`
	LearnedGainValid    bool   `json:"learnedGainValid,omitempty"`
	LearnedGainTenthsDB int16  `json:"learnedGainTenthsDb,omitempty"`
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
