package radio

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	// ErrNotFound is returned when a requested station list or logo does not exist.
	ErrNotFound = errors.New("resource not found")
	// ErrInvalidName is returned when a logo filename is invalid or unsafe.
	ErrInvalidName = errors.New("invalid logo filename")
	// ErrForbidden is returned when the radio rejects a request with 403 or a file is protected.
	ErrForbidden = errors.New("access forbidden or protected file")
	// ErrInsufficientStorage is returned when LittleFS lacks space including the 64 KiB reserve.
	ErrInsufficientStorage = errors.New("insufficient storage on radio")
	// ErrServiceUnavailable is returned when the radio reports 503 busy.
	ErrServiceUnavailable = errors.New("radio service unavailable")
	// ErrPayloadTooLarge is returned when a playlist or logo exceeds the 256 KiB limit.
	ErrPayloadTooLarge = errors.New("payload too large")
	// ErrBadRequest is returned when the radio rejects invalid payload data (400).
	ErrBadRequest = errors.New("bad request")
	// ErrNotImplemented is returned by stubbed radio backends (e.g. YobbRadio).
	ErrNotImplemented = errors.New("radio backend not yet implemented")
	// ErrModeDisabled is returned when selecting a radio mode behind a disabled feature flag.
	ErrModeDisabled = errors.New("radio mode is disabled")
	// ErrUnknownMode is returned when an unrecognized radio mode string is supplied.
	ErrUnknownMode = errors.New("unknown radio mode")
)

// Canonical radio mode identifiers.
const (
	ModeLocal      = "local"      // Legacy alias: "mock"
	ModeFusionBeat = "fusionbeat" // Legacy alias: "esp32"
	ModeYobbRadio  = "yobbradio"
)

// NormalizeRadioMode maps canonical and legacy radio mode names to their canonical form.
// Empty string defaults to ModeLocal.
func NormalizeRadioMode(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", ModeLocal, "mock":
		return ModeLocal, nil
	case ModeFusionBeat, "esp32":
		return ModeFusionBeat, nil
	case ModeYobbRadio:
		return ModeYobbRadio, nil
	default:
		return "", fmt.Errorf("%w: %q (expected %q, %q, or %q)", ErrUnknownMode, raw, ModeLocal, ModeFusionBeat, ModeYobbRadio)
	}
}

// Station represents a single FusionBeat V3 station entry:
// Name, URL, Favorite (0/1), Genre, MetaSource (META ID / URL),
// plus the optional firmware 6th column LearnedGainTenthsDB (-150..60, i.e. -15.0..+6.0 dB)
// preserved as a passthrough field when present.
type Station struct {
	Name                string   `json:"name"`
	URL                 string   `json:"url"`
	Favorite            bool     `json:"favorite"`
	Genre               string   `json:"genre"`
	MetaSource          string   `json:"metaSource"`
	LearnedGainTenthsDB *int16   `json:"learnedGainTenthsDb,omitempty"`
	ExtraFields         []string `json:"extraFields,omitempty"`
}

// LogoInfo describes a station logo stored on the radio (or mock storage).
type LogoInfo struct {
	Name      string    `json:"name"`
	Size      int64     `json:"size"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// StorageInfo describes LittleFS capacity reported by GET /api/station-logo?list=1.
type StorageInfo struct {
	TotalBytes   int64 `json:"totalBytes"`
	UsedBytes    int64 `json:"usedBytes"`
	FreeBytes    int64 `json:"freeBytes"`
	ReserveBytes int64 `json:"reserveBytes"`
}

// PlayerState captures relevant fields from the ESP32 GET /api/player endpoint.
type PlayerState struct {
	Ready            bool   `json:"ready"`
	Playing          bool   `json:"playing"`
	Paused           bool   `json:"paused"`
	Standby          bool   `json:"standby"`
	Station          int    `json:"station"`
	Count            int    `json:"count"`
	Volume           int    `json:"volume"`
	Muted            bool   `json:"muted"`
	StationManager   bool   `json:"station_manager"`
	PlaylistRevision uint32 `json:"playlistRevision"`
	LogoRevision     uint32 `json:"logoRevision"`
	StationName      string `json:"stationName"`
	Artist           string `json:"artist"`
	Title            string `json:"title"`
	Codec            string `json:"codec"`
	WifiSSID         string `json:"wifiSsid"`
	WifiIP           string `json:"wifiIp"`
}

// Status reports the current connection state and summary of the radio backend.
type Status struct {
	Mode             string       `json:"mode"`
	Target           string       `json:"target"`
	Connected        bool         `json:"connected"`
	StationCount     int          `json:"stationCount"`
	LogoCount        int          `json:"logoCount"`
	UpdatedAt        time.Time    `json:"updatedAt"`
	Playing          *bool        `json:"playing,omitempty"`
	Paused           *bool        `json:"paused,omitempty"`
	StationManager   *bool        `json:"stationManager,omitempty"`
	StationName      string       `json:"stationName,omitempty"`
	PlaylistRevision uint32       `json:"playlistRevision,omitempty"`
	LogoRevision     uint32       `json:"logoRevision,omitempty"`
	Storage          *StorageInfo `json:"storage,omitempty"`
	Error            string       `json:"error,omitempty"`
}

// SyncProgress reports live progress during PullToStaging or PushFromStaging.
type SyncProgress struct {
	Operation string            `json:"operation"` // "read" or "write"
	Step      string            `json:"step"`
	Message   string            `json:"message"`
	Params    map[string]string `json:"params,omitempty"`
	Current   int               `json:"current"`
	Total     int               `json:"total"`
	Percent   int               `json:"percent"`
}

// SyncResult summarizes a completed Read or Write synchronization with an ESP32 radio.
type SyncResult struct {
	Operation    string       `json:"operation"`
	StationCount int          `json:"stationCount"`
	LogoCount    int          `json:"logoCount"`
	Uploaded     int          `json:"uploaded"`
	Downloaded   int          `json:"downloaded"`
	Deleted      int          `json:"deleted"`
	Skipped      int          `json:"skipped"`
	Storage      *StorageInfo `json:"storage,omitempty"`
	Player       *PlayerState `json:"player,omitempty"`
	SyncedAt     time.Time    `json:"syncedAt"`
}

// RadioClient abstracts communication with a FusionBeat device.
// MockRadioClient backs the local staging workspace; Esp32RadioClient talks to
// the physical FusionBeat ESP32-S3 HTTP server.
type RadioClient interface {
	Status(ctx context.Context) (Status, error)
	ReadStations(ctx context.Context) ([]Station, error)
	WriteStations(ctx context.Context, stations []Station) error
	ListLogos(ctx context.Context) ([]LogoInfo, error)
	ReadLogo(ctx context.Context, name string) (data []byte, contentType string, err error)
	WriteLogo(ctx context.Context, name string, data []byte) error
	DeleteLogo(ctx context.Context, name string) error
}
