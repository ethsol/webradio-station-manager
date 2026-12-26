package radio

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// EnvEnableYobbRadio controls whether the experimental YobbRadio mode is enabled.
// It defaults to false so YobbRadio stays hidden and unselectable unless explicitly opted in.
const EnvEnableYobbRadio = "ENABLE_YOBBRADIO"

// IsYobbRadioEnabled reads the ENABLE_YOBBRADIO environment variable (default: false).
func IsYobbRadioEnabled() bool {
	v := strings.TrimSpace(os.Getenv(EnvEnableYobbRadio))
	if v == "" {
		return false
	}
	parsed, err := strconv.ParseBool(v)
	if err != nil {
		return false
	}
	return parsed
}

// YobbRadioConfig configures the future YobbRadioClient backend.
type YobbRadioConfig struct {
	BaseURL string
}

// YobbRadioClient is a stub RadioClient prepared for future YobbRadio integration.
// All operations return ErrNotImplemented until the YobbRadio device protocol is wired.
type YobbRadioClient struct {
	baseURL string
}

// NewYobbRadioClient constructs a YobbRadioClient stub.
func NewYobbRadioClient(cfg YobbRadioConfig) (*YobbRadioClient, error) {
	baseURL := strings.TrimSpace(cfg.BaseURL)
	if baseURL != "" {
		norm, err := NormalizeBaseURL(baseURL)
		if err != nil {
			return nil, err
		}
		baseURL = norm
	}
	return &YobbRadioClient{baseURL: baseURL}, nil
}

// BaseURL returns the configured target URL (may be empty for stub usage).
func (c *YobbRadioClient) BaseURL() string {
	return c.baseURL
}

func yobbNotImplemented(op string) error {
	return fmt.Errorf("%w: YobbRadio %s is not implemented yet", ErrNotImplemented, op)
}

// Status reports the stubbed connection state for YobbRadio.
func (c *YobbRadioClient) Status(_ context.Context) (Status, error) {
	err := yobbNotImplemented("status")
	return Status{
		Mode:      ModeYobbRadio,
		Target:    c.baseURL,
		Connected: false,
		UpdatedAt: time.Now().UTC(),
		Error:     err.Error(),
	}, err
}

// ReadStations is a stub placeholder returning ErrNotImplemented.
func (c *YobbRadioClient) ReadStations(_ context.Context) ([]Station, error) {
	return nil, yobbNotImplemented("ReadStations")
}

// WriteStations is a stub placeholder returning ErrNotImplemented.
func (c *YobbRadioClient) WriteStations(_ context.Context, _ []Station) error {
	return yobbNotImplemented("WriteStations")
}

// ListLogos is a stub placeholder returning ErrNotImplemented.
func (c *YobbRadioClient) ListLogos(_ context.Context) ([]LogoInfo, error) {
	return nil, yobbNotImplemented("ListLogos")
}

// ReadLogo is a stub placeholder returning ErrNotImplemented.
func (c *YobbRadioClient) ReadLogo(_ context.Context, _ string) ([]byte, string, error) {
	return nil, "", yobbNotImplemented("ReadLogo")
}

// WriteLogo is a stub placeholder returning ErrNotImplemented.
func (c *YobbRadioClient) WriteLogo(_ context.Context, _ string, _ []byte) error {
	return yobbNotImplemented("WriteLogo")
}

// DeleteLogo is a stub placeholder returning ErrNotImplemented.
func (c *YobbRadioClient) DeleteLogo(_ context.Context, _ string) error {
	return yobbNotImplemented("DeleteLogo")
}

// PullToStaging is a stub placeholder mirroring Esp32RadioClient.PullToStaging.
func (c *YobbRadioClient) PullToStaging(_ context.Context, _ *MockRadioClient, _ func(SyncProgress)) (SyncResult, error) {
	return SyncResult{Operation: "read"}, yobbNotImplemented("PullToStaging")
}

// PushFromStaging is a stub placeholder mirroring Esp32RadioClient.PushFromStaging.
func (c *YobbRadioClient) PushFromStaging(_ context.Context, _ []Station, _ *MockRadioClient, _ func(SyncProgress)) (SyncResult, error) {
	return SyncResult{Operation: "write"}, yobbNotImplemented("PushFromStaging")
}

// ErrYobbRadioDisabled returns an actionable English error when YobbRadio is disabled.
func ErrYobbRadioDisabled() error {
	return errors.Join(ErrModeDisabled, fmt.Errorf("YobbRadio mode is disabled (set %s=true to enable)", EnvEnableYobbRadio))
}
