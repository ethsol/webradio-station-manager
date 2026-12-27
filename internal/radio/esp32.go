package radio

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// Firmware limits from firmware/src/net/playlist_web.cpp and favorites_store.h.
	MaxEsp32Stations       = 512
	MaxEsp32Favorites      = 96
	MaxEsp32GainProfiles   = 256
	MaxEsp32PayloadBytes   = 256 * 1024 // 256 KiB
	MaxEsp32LogoBytes      = 256 * 1024 // 256 KiB
	Esp32WriteReserveBytes = 64 * 1024  // 64 KiB safety reserve required by LittleFS
	Esp32MaxLogoNameLen    = 48
	Esp32MapFilename       = "map.csv"
	Esp32SchemaV3          = "#FUSIONBEAT_PLAYLIST_V3"
	Esp32SchemaV2          = "#FUSIONBEAT_PLAYLIST_V2"

	headerManager  = "X-FusionBeat-Manager"
	headerEditor   = "X-FusionBeat-Editor"
	headerLogo     = "X-FusionBeat-Logo"
	headerFilename = "X-FusionBeat-Filename"

	defaultEsp32RequestTimeout = 12 * time.Second
	defaultEsp32UploadTimeout  = 25 * time.Second
	defaultEsp32DialTimeout    = 5 * time.Second
	defaultEsp32LeaseRefresh   = 2*time.Minute + 30*time.Second
	defaultEsp32MaxRetries     = 3
	defaultEsp32RetryDelay     = 300 * time.Millisecond

	syncManifestFilename = ".sync-manifest.json"
)

var pngMagicSignature = []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}

// Esp32Config configures Esp32RadioClient.
type Esp32Config struct {
	BaseURL              string
	HTTPClient           *http.Client
	RequestTimeout       time.Duration
	UploadTimeout        time.Duration
	LeaseRefreshInterval time.Duration
	MaxRetries           int
	RetryDelay           time.Duration
}

// Esp32RadioClient communicates with a real FusionBeat ESP32-S3 HTTP server.
// All HTTP calls are serialized behind a single mutex to respect the ESP32
// httpd limit of at most 2 concurrent client sockets.
type Esp32RadioClient struct {
	baseURL              string
	httpClient           *http.Client
	requestTimeout       time.Duration
	uploadTimeout        time.Duration
	leaseRefreshInterval time.Duration
	maxRetries           int
	retryDelay           time.Duration

	// reqMu strictly serializes all requests to the ESP32 radio.
	reqMu sync.Mutex
}

// NormalizeBaseURL validates and normalizes a user-supplied Radio IP / base URL
// (e.g. "192.168.1.50", "fusionbeat.local", "http://192.168.1.50:80/").
func NormalizeBaseURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("radio IP address or URL is empty")
	}
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	parsed, err := url.Parse(s)
	if err != nil {
		return "", fmt.Errorf("invalid radio address: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", fmt.Errorf("only http:// or https:// addresses are allowed (%q)", raw)
	}
	if parsed.Host == "" || parsed.Hostname() == "" {
		return "", fmt.Errorf("missing hostname in radio address (%q)", raw)
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return strings.TrimRight(parsed.String(), "/"), nil
}

// NewEsp32RadioClient constructs an Esp32RadioClient for a FusionBeat device.
func NewEsp32RadioClient(cfg Esp32Config) (*Esp32RadioClient, error) {
	baseURL, err := NormalizeBaseURL(cfg.BaseURL)
	if err != nil {
		return nil, err
	}
	reqTimeout := cfg.RequestTimeout
	if reqTimeout <= 0 {
		reqTimeout = defaultEsp32RequestTimeout
	}
	uploadTimeout := cfg.UploadTimeout
	if uploadTimeout <= 0 {
		uploadTimeout = defaultEsp32UploadTimeout
	}
	leaseRefresh := cfg.LeaseRefreshInterval
	if leaseRefresh <= 0 {
		leaseRefresh = defaultEsp32LeaseRefresh
	}
	maxRetries := cfg.MaxRetries
	if maxRetries <= 0 {
		maxRetries = defaultEsp32MaxRetries
	}
	retryDelay := cfg.RetryDelay
	if retryDelay <= 0 {
		retryDelay = defaultEsp32RetryDelay
	}

	client := cfg.HTTPClient
	if client == nil {
		transport := &http.Transport{
			Proxy: nil, // Never route LAN ESP32 traffic through an HTTP proxy.
			DialContext: (&net.Dialer{
				Timeout:   defaultEsp32DialTimeout,
				KeepAlive: 0,
			}).DialContext,
			MaxIdleConns:          1,
			MaxIdleConnsPerHost:   1,
			MaxConnsPerHost:       1,
			DisableKeepAlives:     true, // Free the limited ESP32 socket immediately after each call.
			ResponseHeaderTimeout: uploadTimeout,
		}
		client = &http.Client{
			Transport: transport,
		}
	}

	return &Esp32RadioClient{
		baseURL:              baseURL,
		httpClient:           client,
		requestTimeout:       reqTimeout,
		uploadTimeout:        uploadTimeout,
		leaseRefreshInterval: leaseRefresh,
		maxRetries:           maxRetries,
		retryDelay:           retryDelay,
	}, nil
}

// BaseURL returns the normalized base URL of the target radio.
func (c *Esp32RadioClient) BaseURL() string {
	return c.baseURL
}

// IsProtectedLogoName returns true for map.csv and protected legacy source-mode PNGs (plmode*.png).
func IsProtectedLogoName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == Esp32MapFilename {
		return true
	}
	return strings.HasPrefix(lower, "plmode") && strings.HasSuffix(lower, ".png")
}

// IsValidEsp32LogoName matches validStationLogoName in firmware/src/net/playlist_web.cpp.
func IsValidEsp32LogoName(name string) bool {
	if name == "" || len(name) > Esp32MaxLogoNameLen {
		return false
	}
	if name == Esp32MapFilename {
		return true
	}
	if len(name) < 5 || !strings.HasSuffix(name, ".png") {
		return false
	}
	if strings.HasPrefix(name, ".") || strings.Contains(name, "..") {
		return false
	}
	for i := 0; i < len(name); i++ {
		ch := name[i]
		ok := (ch >= 'a' && ch <= 'z') ||
			(ch >= 'A' && ch <= 'Z') ||
			(ch >= '0' && ch <= '9') ||
			ch == '_' || ch == '-' || ch == '.'
		if !ok {
			return false
		}
	}
	return true
}

// BeginSession sends POST /api/station-manager with body "begin" (5-minute lease).
func (c *Esp32RadioClient) BeginSession(ctx context.Context) error {
	return c.postSessionAction(ctx, "begin")
}

// EndSession sends POST /api/station-manager with body "end" to restore playback.
func (c *Esp32RadioClient) EndSession(ctx context.Context) error {
	return c.postSessionAction(ctx, "end")
}

func (c *Esp32RadioClient) postSessionAction(ctx context.Context, action string) error {
	if action != "begin" && action != "end" {
		return fmt.Errorf("%w: invalid station-manager action: %q", ErrBadRequest, action)
	}
	resp, body, err := c.do(ctx, http.MethodPost, "/api/station-manager", []byte(action), map[string]string{
		headerManager:  "1",
		"Content-Type": "text/plain",
	}, c.requestTimeout)
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusOK {
		return nil
	}
	return mapEsp32HTTPError(resp.StatusCode, body, "station-manager "+action)
}

// runWithSession calls BeginSession, periodically refreshes the 5-minute lease,
// executes fn, and ALWAYS sends EndSession even if fn fails or ctx is canceled.
func (c *Esp32RadioClient) runWithSession(ctx context.Context, fn func() error) error {
	if err := c.BeginSession(ctx); err != nil {
		return fmt.Errorf("failed to start session: %w", err)
	}

	stopRefresh := make(chan struct{})
	refreshDone := make(chan struct{})
	go func() {
		defer close(refreshDone)
		ticker := time.NewTicker(c.leaseRefreshInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stopRefresh:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				_ = c.BeginSession(ctx)
			}
		}
	}()

	var fnErr error
	defer func() {
		close(stopRefresh)
		<-refreshDone
		// Use WithoutCancel so EndSession is sent even if the caller context timed out/canceled.
		endCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), c.requestTimeout)
		defer cancel()
		endErr := c.EndSession(endCtx)
		if fnErr == nil && endErr != nil {
			fnErr = fmt.Errorf("failed to end session: %w", endErr)
		}
	}()

	fnErr = c.waitForSessionReady(ctx, 25*time.Second)
	if fnErr == nil {
		fnErr = fn()
	}
	return fnErr
}

// waitForSessionReady polls GET /api/player until the radio reports station_manager==true
// and playback has finished stopping, matching FusionBeat's editing session contract.
func (c *Esp32RadioClient) waitForSessionReady(ctx context.Context, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		state, err := c.GetPlayer(ctx)
		if err != nil {
			return fmt.Errorf("player state check failed while preparing editing session: %w", err)
		}
		if state.StationManager && !state.Playing {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("radio did not finish stopping playback for Station Manager access")
		}
		if err := sleepWithCtx(ctx, 120*time.Millisecond); err != nil {
			return err
		}
	}
}

// GetPlayer queries GET /api/player on the ESP32 radio.
func (c *Esp32RadioClient) GetPlayer(ctx context.Context) (PlayerState, error) {
	resp, body, err := c.do(ctx, http.MethodGet, "/api/player", nil, nil, c.requestTimeout)
	if err != nil {
		return PlayerState{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return PlayerState{}, mapEsp32HTTPError(resp.StatusCode, body, "GET /api/player")
	}
	var state PlayerState
	if err := json.Unmarshal(body, &state); err != nil {
		return PlayerState{}, fmt.Errorf("invalid /api/player JSON response: %w", err)
	}
	return state, nil
}

// ListLogosWithStorage queries GET /api/station-logo?list=1 and extracts both
// the logo file list and the LittleFS #storage capacity line.
func (c *Esp32RadioClient) ListLogosWithStorage(ctx context.Context) ([]LogoInfo, *StorageInfo, error) {
	resp, body, err := c.do(ctx, http.MethodGet, "/api/station-logo?list=1", nil, nil, c.requestTimeout)
	if err != nil {
		return nil, nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, nil, mapEsp32HTTPError(resp.StatusCode, body, "GET /api/station-logo?list=1")
	}
	return parseStationLogoList(body)
}

func parseStationLogoList(body []byte) ([]LogoInfo, *StorageInfo, error) {
	var (
		logos   = make([]LogoInfo, 0)
		storage *StorageInfo
	)
	lines := strings.Split(strings.ReplaceAll(string(body), "\r\n", "\n"), "\n")
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		parts := strings.Split(line, "\t")
		if parts[0] == "#storage" {
			if len(parts) >= 3 {
				total, err1 := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
				used, err2 := strconv.ParseInt(strings.TrimSpace(parts[2]), 10, 64)
				if err1 == nil && err2 == nil && total >= 0 && used >= 0 {
					free := total - used
					if free < 0 {
						free = 0
					}
					storage = &StorageInfo{
						TotalBytes:   total,
						UsedBytes:    used,
						FreeBytes:    free,
						ReserveBytes: Esp32WriteReserveBytes,
					}
				}
			}
			continue
		}
		if strings.HasPrefix(line, "#") {
			continue
		}
		if len(parts) < 2 {
			continue
		}
		name := strings.TrimSpace(parts[0])
		if !IsValidEsp32LogoName(name) {
			continue
		}
		size, _ := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
		logos = append(logos, LogoInfo{
			Name: name,
			Size: size,
		})
	}
	sort.Slice(logos, func(i, j int) bool {
		return logos[i].Name < logos[j].Name
	})
	return logos, storage, nil
}

// Status implements RadioClient.Status by querying /api/player and /api/station-logo?list=1.
func (c *Esp32RadioClient) Status(ctx context.Context) (Status, error) {
	player, err := c.GetPlayer(ctx)
	if err != nil {
		return Status{
			Mode:      ModeFusionBeat,
			Target:    c.baseURL,
			Connected: false,
			UpdatedAt: time.Now().UTC(),
			Error:     err.Error(),
		}, err
	}
	logos, storage, listErr := c.ListLogosWithStorage(ctx)
	logoCount := 0
	if listErr == nil {
		for _, l := range logos {
			if l.Name != Esp32MapFilename {
				logoCount++
			}
		}
	}
	playing := player.Playing
	paused := player.Paused
	mgr := player.StationManager
	return Status{
		Mode:             ModeFusionBeat,
		Target:           c.baseURL,
		Connected:        true,
		StationCount:     player.Count,
		LogoCount:        logoCount,
		UpdatedAt:        time.Now().UTC(),
		Playing:          &playing,
		Paused:           &paused,
		StationManager:   &mgr,
		StationName:      player.StationName,
		PlaylistRevision: player.PlaylistRevision,
		LogoRevision:     player.LogoRevision,
		Storage:          storage,
	}, nil
}

// ReadStations implements RadioClient.ReadStations via GET /api/playlist.
func (c *Esp32RadioClient) ReadStations(ctx context.Context) ([]Station, error) {
	resp, body, err := c.do(ctx, http.MethodGet, "/api/playlist", nil, nil, c.requestTimeout)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, mapEsp32HTTPError(resp.StatusCode, body, "GET /api/playlist")
	}
	return ParsePlaylistV3(body)
}

// WriteStations implements RadioClient.WriteStations via POST /api/playlist.
func (c *Esp32RadioClient) WriteStations(ctx context.Context, stations []Station) error {
	payload, err := BuildValidatedPlaylistV3(stations)
	if err != nil {
		return err
	}
	return c.writePlaylistBytes(ctx, payload)
}

func (c *Esp32RadioClient) writePlaylistBytes(ctx context.Context, payload []byte) error {
	resp, body, err := c.do(ctx, http.MethodPost, "/api/playlist", payload, map[string]string{
		headerEditor:   "1",
		"Content-Type": "text/plain; charset=utf-8",
	}, c.uploadTimeout)
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusOK {
		return nil
	}
	return mapEsp32HTTPError(resp.StatusCode, body, "POST /api/playlist")
}

// ListLogos implements RadioClient.ListLogos.
func (c *Esp32RadioClient) ListLogos(ctx context.Context) ([]LogoInfo, error) {
	logos, _, err := c.ListLogosWithStorage(ctx)
	return logos, err
}

// ReadLogo implements RadioClient.ReadLogo via GET /api/station-logo?name=...
func (c *Esp32RadioClient) ReadLogo(ctx context.Context, name string) ([]byte, string, error) {
	if !IsValidEsp32LogoName(name) {
		return nil, "", fmt.Errorf("%w: %q", ErrInvalidName, name)
	}
	endpoint := "/api/station-logo?name=" + url.QueryEscape(name)
	resp, body, err := c.do(ctx, http.MethodGet, endpoint, nil, nil, c.requestTimeout)
	if err != nil {
		return nil, "", err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", mapEsp32HTTPError(resp.StatusCode, body, "GET "+endpoint)
	}
	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		if name == Esp32MapFilename {
			ct = "text/csv; charset=utf-8"
		} else {
			ct = "image/png"
		}
	}
	return body, ct, nil
}

// WriteLogo implements RadioClient.WriteLogo via POST /api/station-logo.
func (c *Esp32RadioClient) WriteLogo(ctx context.Context, name string, data []byte) error {
	if !IsValidEsp32LogoName(name) {
		return fmt.Errorf("%w: %q", ErrInvalidName, name)
	}
	isMap := name == Esp32MapFilename
	if !isMap && len(data) == 0 {
		return fmt.Errorf("%w: PNG logo file is empty (%s)", ErrBadRequest, name)
	}
	if len(data) > MaxEsp32LogoBytes {
		return fmt.Errorf("%w: %s size (%d B) exceeds the 256 KiB limit", ErrPayloadTooLarge, name, len(data))
	}
	if !isMap && !bytes.HasPrefix(data, pngMagicSignature) {
		return fmt.Errorf("%w: %s is not a valid PNG file", ErrBadRequest, name)
	}
	contentType := "image/png"
	if isMap {
		contentType = "text/csv; charset=utf-8"
	}
	resp, body, err := c.do(ctx, http.MethodPost, "/api/station-logo", data, map[string]string{
		headerLogo:     "1",
		headerFilename: name,
		"Content-Type": contentType,
	}, c.uploadTimeout)
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusCreated || resp.StatusCode == http.StatusOK {
		return nil
	}
	return mapEsp32HTTPError(resp.StatusCode, body, "POST /api/station-logo ("+name+")")
}

// DeleteLogo implements RadioClient.DeleteLogo via DELETE /api/station-logo?name=...
// Refuses to delete map.csv or protected plmode*.png files.
func (c *Esp32RadioClient) DeleteLogo(ctx context.Context, name string) error {
	if !IsValidEsp32LogoName(name) {
		return fmt.Errorf("%w: %q", ErrInvalidName, name)
	}
	if IsProtectedLogoName(name) {
		return fmt.Errorf("%w: protected file cannot be deleted (%s)", ErrForbidden, name)
	}
	endpoint := "/api/station-logo?name=" + url.QueryEscape(name)
	resp, body, err := c.do(ctx, http.MethodDelete, endpoint, nil, map[string]string{
		headerLogo: "1",
	}, c.requestTimeout)
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	return mapEsp32HTTPError(resp.StatusCode, body, "DELETE "+endpoint)
}

// PullOptions configures PullToStagingWithOptions behavior.
type PullOptions struct {
	// Force bypasses the local size+manifest hash cache and re-downloads every PNG from the radio.
	Force bool
}

// PushOptions configures PushFromStagingWithOptions behavior.
type PushOptions struct {
	// Force bypasses the local size+manifest hash cache and re-uploads every PNG to the radio.
	Force bool
}

// PullToStaging reads the playlist, logo list, map.csv and missing/changed PNG logos
// from the ESP32 radio into staging within a station-manager begin/end session.
func (c *Esp32RadioClient) PullToStaging(
	ctx context.Context,
	staging *MockRadioClient,
	progress func(SyncProgress),
) (SyncResult, error) {
	return c.PullToStagingWithOptions(ctx, staging, PullOptions{}, progress)
}

// PullToStagingWithOptions reads the playlist, logo list, map.csv and PNG logos from the ESP32
// radio into staging within a station-manager begin/end session.
func (c *Esp32RadioClient) PullToStagingWithOptions(
	ctx context.Context,
	staging *MockRadioClient,
	opts PullOptions,
	progress func(SyncProgress),
) (SyncResult, error) {
	if staging == nil {
		return SyncResult{}, errors.New("staging storage is not configured")
	}
	emit := func(p SyncProgress) {
		if progress != nil {
			progress(p)
		}
	}

	var result SyncResult
	result.Operation = "read"

	err := c.runWithSession(ctx, func() error {
		emit(SyncProgress{Operation: "read", Step: "player", Message: "Querying radio status...", Percent: 5})
		player, _ := c.GetPlayer(ctx)
		if player.Ready || player.StationName != "" || player.Count > 0 || player.PlaylistRevision > 0 {
			p := player
			result.Player = &p
		}

		emit(SyncProgress{Operation: "read", Step: "playlist", Message: "Downloading station list (V3 + gain)...", Percent: 15})
		stations, err := c.ReadStations(ctx)
		if err != nil {
			return fmt.Errorf("failed to read station list: %w", err)
		}
		result.StationCount = len(stations)

		emit(SyncProgress{Operation: "read", Step: "list", Message: "Querying logo list and storage...", Percent: 25})
		remoteLogos, storage, err := c.ListLogosWithStorage(ctx)
		if err != nil {
			return fmt.Errorf("failed to list logos: %w", err)
		}
		result.Storage = storage

		var (
			hasMap  bool
			pngList []LogoInfo
		)
		for _, info := range remoteLogos {
			if info.Name == Esp32MapFilename {
				hasMap = true
			} else if strings.HasSuffix(strings.ToLower(info.Name), ".png") && !IsProtectedLogoName(info.Name) {
				pngList = append(pngList, info)
			}
		}

		totalItems := len(pngList)
		if hasMap {
			totalItems++
		}
		downloadedFiles := make(map[string][]byte, totalItems)
		manifest := loadSyncManifest(staging.dir)
		newManifest := make(map[string]manifestEntry, len(pngList))

		stepIdx := 0
		if hasMap {
			stepIdx++
			emit(SyncProgress{
				Operation: "read",
				Step:      "map",
				Message:   "Downloading map.csv...",
				Current:   stepIdx,
				Total:     totalItems,
				Percent:   calcPercent(25, 90, stepIdx, max(1, totalItems)),
			})
			mapBytes, _, err := c.ReadLogo(ctx, Esp32MapFilename)
			if err != nil {
				if !errors.Is(err, ErrNotFound) {
					return fmt.Errorf("failed to download map.csv: %w", err)
				}
			} else {
				downloadedFiles[Esp32MapFilename] = mapBytes
				result.Downloaded++
				newManifest[Esp32MapFilename] = manifestEntry{
					Size:   int64(len(mapBytes)),
					SHA256: sha256Hex(mapBytes),
				}
			}
		}

		for _, info := range pngList {
			if err := ctx.Err(); err != nil {
				return err
			}
			stepIdx++
			pct := calcPercent(25, 90, stepIdx, max(1, totalItems))

			// Reuse local staging file only if not forcing full re-read and exact size + manifest hash match.
			if !opts.Force {
				if localData, _, readErr := staging.ReadLogo(ctx, info.Name); readErr == nil && int64(len(localData)) == info.Size {
					localHash := sha256Hex(localData)
					if prev, ok := manifest[info.Name]; ok && prev.Size == info.Size && prev.SHA256 == localHash {
						result.Skipped++
						newManifest[info.Name] = prev
						emit(SyncProgress{
							Operation: "read",
							Step:      "logo-up-to-date",
							Message:   fmt.Sprintf("Logo up to date: %s (%d/%d)", info.Name, stepIdx, totalItems),
							Params:    map[string]string{"filename": info.Name},
							Current:   stepIdx,
							Total:     totalItems,
							Percent:   pct,
						})
						continue
					}
				}
			}

			emit(SyncProgress{
				Operation: "read",
				Step:      "logos",
				Message:   fmt.Sprintf("Downloading logo: %s (%d/%d)", info.Name, stepIdx, totalItems),
				Params:    map[string]string{"filename": info.Name},
				Current:   stepIdx,
				Total:     totalItems,
				Percent:   pct,
			})
			data, _, err := c.ReadLogo(ctx, info.Name)
			if err != nil {
				if errors.Is(err, ErrNotFound) {
					continue
				}
				return fmt.Errorf("failed to download logo (%s): %w", info.Name, err)
			}
			downloadedFiles[info.Name] = data
			result.Downloaded++
			newManifest[info.Name] = manifestEntry{
				Size:   int64(len(data)),
				SHA256: sha256Hex(data),
			}
		}

		// Commit downloaded playlist and logos to local staging only after all reads succeed.
		emit(SyncProgress{Operation: "read", Step: "commit", Message: "Saving to local staging workspace...", Percent: 95})
		if err := staging.WriteStations(ctx, stations); err != nil {
			return fmt.Errorf("failed to save local station list: %w", err)
		}
		for name, data := range downloadedFiles {
			if err := staging.WriteLogo(ctx, name, data); err != nil {
				return fmt.Errorf("failed to save local logo (%s): %w", name, err)
			}
		}
		// Remove stale staging logos that no longer exist on the radio.
		keep := make(map[string]bool, len(newManifest))
		for name := range newManifest {
			keep[strings.ToLower(name)] = true
		}
		if localLogos, err := staging.ListLogos(ctx); err == nil {
			for _, lf := range localLogos {
				if !keep[strings.ToLower(lf.Name)] {
					_ = staging.DeleteLogo(ctx, lf.Name)
				}
			}
		}
		_ = saveSyncManifest(staging.dir, newManifest)
		result.LogoCount = len(pngList)
		result.SyncedAt = time.Now().UTC()
		emit(SyncProgress{Operation: "read", Step: "done", Message: "Read complete.", Current: totalItems, Total: totalItems, Percent: 100})
		return nil
	})
	return result, err
}

// PushFromStaging validates the playlist, logos, and estimated LittleFS capacity (with 64 KiB
// reserve) BEFORE opening a session, then sequentially uploads to the ESP32 radio:
//  1. POST /api/station-manager "begin" (with periodic lease refresh)
//  2. DELETE true orphan .png files (neither in active map.csv nor in new map.csv; never map.csv or plmode*.png)
//  3. POST new/modified .png files
//  4. POST map.csv LAST among logos (triggers ReloadStationLogos)
//  5. POST /api/playlist (V3 + 6th gain column)
//  6. DELETE obsolete .png files no longer referenced by the committed new map.csv
//  7. POST /api/station-manager "end" (always runs, even on error)
func (c *Esp32RadioClient) PushFromStaging(
	ctx context.Context,
	stations []Station,
	staging *MockRadioClient,
	progress func(SyncProgress),
) (SyncResult, error) {
	return c.PushFromStagingWithOptions(ctx, stations, staging, PushOptions{}, progress)
}

// PushFromStagingWithOptions performs a safe atomic upload to the ESP32 radio with optional forced re-upload.
func (c *Esp32RadioClient) PushFromStagingWithOptions(
	ctx context.Context,
	stations []Station,
	staging *MockRadioClient,
	opts PushOptions,
	progress func(SyncProgress),
) (SyncResult, error) {
	if staging == nil {
		return SyncResult{}, errors.New("staging storage is not configured")
	}
	emit := func(p SyncProgress) {
		if progress != nil {
			progress(p)
		}
	}

	var result SyncResult
	result.Operation = "write"

	// --- Pre-flight validation (before pausing radio playback!) ---
	emit(SyncProgress{Operation: "write", Step: "validate", Message: "Pre-flight validation (list, favorites, size)...", Percent: 5})
	playlistPayload, err := BuildValidatedPlaylistV3(stations)
	if err != nil {
		return result, err
	}
	result.StationCount = len(stations)

	// Read local staging map.csv and PNG files.
	mapBytes, _, mapErr := staging.ReadLogo(ctx, Esp32MapFilename)
	if mapErr != nil {
		if errors.Is(mapErr, ErrNotFound) {
			mapBytes = []byte{}
		} else {
			return result, fmt.Errorf("failed to read local map.csv: %w", mapErr)
		}
	}
	if len(mapBytes) > MaxEsp32LogoBytes {
		return result, fmt.Errorf("%w: map.csv size (%d B) exceeds the 256 KiB limit", ErrPayloadTooLarge, len(mapBytes))
	}

	referencedPNGs := extractMapFilenames(mapBytes)
	localLogos, err := staging.ListLogos(ctx)
	if err != nil {
		return result, fmt.Errorf("failed to list local logos: %w", err)
	}
	localPNGData := make(map[string][]byte)
	for _, info := range localLogos {
		if info.Name == Esp32MapFilename || !strings.HasSuffix(strings.ToLower(info.Name), ".png") {
			continue
		}
		if IsProtectedLogoName(info.Name) {
			continue
		}
		if _, ok := referencedPNGs[strings.ToLower(info.Name)]; !ok {
			// Skip unreferenced orphan PNGs in local staging so we don't waste LittleFS space.
			continue
		}
		if !IsValidEsp32LogoName(info.Name) {
			return result, fmt.Errorf("%w: invalid ESP32 logo filename (%s)", ErrInvalidName, info.Name)
		}
		data, _, err := staging.ReadLogo(ctx, info.Name)
		if err != nil {
			return result, fmt.Errorf("failed to read local logo (%s): %w", info.Name, err)
		}
		if len(data) == 0 || len(data) > MaxEsp32LogoBytes {
			return result, fmt.Errorf("%w: %s size (%d B) is outside the 1..256 KiB limit", ErrPayloadTooLarge, info.Name, len(data))
		}
		if !bytes.HasPrefix(data, pngMagicSignature) {
			return result, fmt.Errorf("%w: %s is not a valid PNG file", ErrBadRequest, info.Name)
		}
		localPNGData[info.Name] = data
	}

	// Verify all referenced files in map.csv exist locally (unless protected legacy image).
	for _, refName := range sortedMapValues(referencedPNGs) {
		if IsProtectedLogoName(refName) {
			continue
		}
		if _, ok := localPNGData[refName]; !ok {
			// Case-insensitive fallback check.
			found := false
			for existingName := range localPNGData {
				if strings.EqualFold(existingName, refName) {
					found = true
					break
				}
			}
			if !found {
				return result, fmt.Errorf("%w: logo referenced by map.csv is missing from local storage: %s", ErrNotFound, refName)
			}
		}
	}

	// Read currently active map.csv on the radio so images referenced by it stay
	// protected until the new map.csv has been committed (write safety).
	oldMapFiles := make(map[string]string)
	if oldMapBytes, _, oldMapErr := c.ReadLogo(ctx, Esp32MapFilename); oldMapErr != nil {
		if !errors.Is(oldMapErr, ErrNotFound) {
			return result, fmt.Errorf("failed to read active radio map.csv: %w", oldMapErr)
		}
	} else {
		oldMapFiles = extractMapFilenames(oldMapBytes)
	}

	// Check current radio files & LittleFS storage BEFORE starting the modal session.
	emit(SyncProgress{Operation: "write", Step: "check-storage", Message: "Checking radio LittleFS storage...", Percent: 10})
	remoteLogos, storage, err := c.ListLogosWithStorage(ctx)
	if err != nil {
		return result, fmt.Errorf("failed to check radio storage: %w", err)
	}
	result.Storage = storage

	remoteByName := make(map[string]LogoInfo, len(remoteLogos))
	remoteByLower := make(map[string]LogoInfo, len(remoteLogos))
	for _, rl := range remoteLogos {
		remoteByName[rl.Name] = rl
		remoteByLower[strings.ToLower(rl.Name)] = rl
	}

	// Compute true pre-upload orphans (neither referenced by active radio map.csv nor part
	// of the new set) and post-commit obsolete files (in old active set but absent from new set).
	// NEVER delete map.csv or plmode*.png.
	localNamesLower := make(map[string]bool, len(localPNGData))
	for name := range localPNGData {
		localNamesLower[strings.ToLower(name)] = true
	}
	var predelete []LogoInfo
	var postdelete []LogoInfo
	postSeen := make(map[string]bool)
	for _, rl := range remoteLogos {
		if IsProtectedLogoName(rl.Name) {
			continue
		}
		lower := strings.ToLower(rl.Name)
		if !strings.HasSuffix(lower, ".png") {
			continue
		}
		if localNamesLower[lower] {
			continue
		}
		if _, inActiveMap := oldMapFiles[lower]; inActiveMap {
			postdelete = append(postdelete, rl)
			postSeen[lower] = true
		} else {
			predelete = append(predelete, rl)
		}
	}
	// Defensive: also check active map references that might differ in casing.
	for lower, refName := range oldMapFiles {
		if IsProtectedLogoName(refName) || localNamesLower[lower] || postSeen[lower] {
			continue
		}
		if info, ok := remoteByLower[lower]; ok && strings.HasSuffix(lower, ".png") {
			postdelete = append(postdelete, info)
			postSeen[lower] = true
		}
	}
	sort.Slice(predelete, func(i, j int) bool { return predelete[i].Name < predelete[j].Name })
	sort.Slice(postdelete, func(i, j int) bool { return postdelete[i].Name < postdelete[j].Name })

	// Determine which PNGs actually need uploading (skip unchanged files matching size AND manifest hash unless forced).
	manifest := loadSyncManifest(staging.dir)
	var toUpload []string
	var skippedNames []string
	localNamesSorted := make([]string, 0, len(localPNGData))
	for name := range localPNGData {
		localNamesSorted = append(localNamesSorted, name)
	}
	sort.Strings(localNamesSorted)

	for _, name := range localNamesSorted {
		data := localPNGData[name]
		localHash := sha256Hex(data)
		if !opts.Force {
			if remoteInfo, exists := remoteByName[name]; exists && remoteInfo.Size == int64(len(data)) {
				if prev, ok := manifest[name]; ok && prev.Size == int64(len(data)) && prev.SHA256 == localHash {
					skippedNames = append(skippedNames, name)
					continue
				}
			}
		}
		toUpload = append(toUpload, name)
	}

	// Estimate LittleFS space following the exact upload order (only predelete frees space
	// before upload; postdelete files remain on disk until after map.csv commits).
	if storage != nil {
		if err := estimateLittleFSCapacity(storage, predelete, toUpload, localPNGData, remoteByName, mapBytes, playlistPayload); err != nil {
			return result, err
		}
	}

	// Total sequential steps: predelete + toUpload PNGs + map.csv + playlist + postdelete.
	totalSteps := len(predelete) + len(toUpload) + 2 + len(postdelete)
	stepIdx := 0

	newManifest := make(map[string]manifestEntry, len(localPNGData)+1)
	for _, name := range skippedNames {
		newManifest[name] = manifest[name]
	}

	err = c.runWithSession(ctx, func() error {
		// 2) Delete true orphan PNGs (neither in active map.csv nor in new map.csv).
		for _, orph := range predelete {
			if err := ctx.Err(); err != nil {
				return err
			}
			// Extra defense-in-depth guard: never delete protected files.
			if IsProtectedLogoName(orph.Name) {
				continue
			}
			stepIdx++
			emit(SyncProgress{
				Operation: "write",
				Step:      "delete",
				Message:   fmt.Sprintf("Deleting orphan logo: %s (%d/%d)", orph.Name, stepIdx, totalSteps),
				Params:    map[string]string{"filename": orph.Name},
				Current:   stepIdx,
				Total:     totalSteps,
				Percent:   calcPercent(15, 95, stepIdx, max(1, totalSteps)),
			})
			if err := c.DeleteLogo(ctx, orph.Name); err != nil && !errors.Is(err, ErrNotFound) {
				return fmt.Errorf("failed to delete orphan logo (%s): %w", orph.Name, err)
			}
			result.Deleted++
		}

		// 3) Upload new or modified PNGs.
		for _, name := range toUpload {
			if err := ctx.Err(); err != nil {
				return err
			}
			stepIdx++
			data := localPNGData[name]
			emit(SyncProgress{
				Operation: "write",
				Step:      "upload-logo",
				Message:   fmt.Sprintf("Uploading logo: %s (%d/%d)", name, stepIdx, totalSteps),
				Params:    map[string]string{"filename": name},
				Current:   stepIdx,
				Total:     totalSteps,
				Percent:   calcPercent(15, 95, stepIdx, max(1, totalSteps)),
			})
			if err := c.WriteLogo(ctx, name, data); err != nil {
				return fmt.Errorf("failed to upload logo (%s): %w", name, err)
			}
			result.Uploaded++
			newManifest[name] = manifestEntry{
				Size:   int64(len(data)),
				SHA256: sha256Hex(data),
			}
		}
		result.Skipped = len(skippedNames)

		// 4) Upload map.csv LAST among logos to trigger ReloadStationLogos.
		stepIdx++
		emit(SyncProgress{
			Operation: "write",
			Step:      "upload-map",
			Message:   "Uploading map.csv (triggering logo reload)...",
			Current:   stepIdx,
			Total:     totalSteps,
			Percent:   calcPercent(15, 95, stepIdx, max(1, totalSteps)),
		})
		if err := c.WriteLogo(ctx, Esp32MapFilename, mapBytes); err != nil {
			return fmt.Errorf("failed to upload map.csv: %w", err)
		}
		newManifest[Esp32MapFilename] = manifestEntry{
			Size:   int64(len(mapBytes)),
			SHA256: sha256Hex(mapBytes),
		}

		// 5) Upload V3 (+ 6th gain column) playlist.
		stepIdx++
		emit(SyncProgress{
			Operation: "write",
			Step:      "upload-playlist",
			Message:   fmt.Sprintf("Uploading station list (%d stations)...", len(stations)),
			Params:    map[string]string{"count": fmt.Sprintf("%d", len(stations))},
			Current:   stepIdx,
			Total:     totalSteps,
			Percent:   calcPercent(15, 95, stepIdx, max(1, totalSteps)),
		})
		if err := c.writePlaylistBytes(ctx, playlistPayload); err != nil {
			return fmt.Errorf("failed to upload station list: %w", err)
		}

		// 6) Only AFTER map.csv and playlist are committed, delete obsolete PNGs that
		// belonged to the previous active map but are no longer referenced by the new map.
		for _, obs := range postdelete {
			if err := ctx.Err(); err != nil {
				return err
			}
			if IsProtectedLogoName(obs.Name) {
				continue
			}
			stepIdx++
			emit(SyncProgress{
				Operation: "write",
				Step:      "delete-obsolete",
				Message:   fmt.Sprintf("Removing obsolete logo: %s (%d/%d)", obs.Name, stepIdx, totalSteps),
				Params:    map[string]string{"filename": obs.Name},
				Current:   stepIdx,
				Total:     totalSteps,
				Percent:   calcPercent(15, 95, stepIdx, max(1, totalSteps)),
			})
			if err := c.DeleteLogo(ctx, obs.Name); err != nil && !errors.Is(err, ErrNotFound) {
				return fmt.Errorf("failed to remove obsolete logo (%s): %w", obs.Name, err)
			}
			result.Deleted++
		}

		return nil
	})
	if err != nil {
		return result, err
	}

	// Persist updated staging stations and manifest after successful write.
	_ = staging.WriteStations(ctx, stations)
	_ = saveSyncManifest(staging.dir, newManifest)
	result.LogoCount = len(localPNGData)
	result.SyncedAt = time.Now().UTC()

	// Best-effort refresh of storage & player after write.
	if _, latestStorage, listErr := c.ListLogosWithStorage(ctx); listErr == nil && latestStorage != nil {
		result.Storage = latestStorage
	}
	if p, pErr := c.GetPlayer(ctx); pErr == nil {
		result.Player = &p
	}

	emit(SyncProgress{Operation: "write", Step: "done", Message: "Upload complete.", Current: totalSteps, Total: totalSteps, Percent: 100})
	return result, nil
}

const littlefsBlockSize = 4096

func littlefsBlocks(size int64) int64 {
	if size <= 0 {
		return littlefsBlockSize
	}
	return ((size + littlefsBlockSize - 1) / littlefsBlockSize) * littlefsBlockSize
}

func estimateLittleFSCapacity(
	storage *StorageInfo,
	predelete []LogoInfo,
	toUpload []string,
	localPNGData map[string][]byte,
	remoteByName map[string]LogoInfo,
	mapBytes []byte,
	playlistPayload []byte,
) error {
	simFree := storage.FreeBytes
	for _, orph := range predelete {
		simFree += littlefsBlocks(orph.Size)
	}

	// Check each upload step mirrors firmware's hasFilesystemWriteCapacity(tempBytes):
	// temp file is written BEFORE the old file is replaced.
	// LittleFS allocates files in whole 4 KiB blocks.
	checkWrite := func(label string, newSize, oldSize int64) error {
		tempAlloc := littlefsBlocks(newSize)
		needed := tempAlloc + Esp32WriteReserveBytes
		if simFree < needed {
			return fmt.Errorf(
				"%w: insufficient LittleFS storage to write %s (estimated free: %s, required with 64 KiB reserve: %s)",
				ErrInsufficientStorage, label, formatBytes(simFree), formatBytes(needed),
			)
		}
		var oldAlloc int64
		if oldSize > 0 {
			oldAlloc = littlefsBlocks(oldSize)
		}
		simFree = simFree - tempAlloc + oldAlloc
		return nil
	}

	for _, name := range toUpload {
		newSize := int64(len(localPNGData[name]))
		oldSize := int64(0)
		if info, ok := remoteByName[name]; ok {
			oldSize = info.Size
		}
		if err := checkWrite(name, newSize, oldSize); err != nil {
			return err
		}
	}

	oldMapSize := int64(0)
	if info, ok := remoteByName[Esp32MapFilename]; ok {
		oldMapSize = info.Size
	}
	if err := checkWrite(Esp32MapFilename, int64(len(mapBytes)), oldMapSize); err != nil {
		return err
	}

	// For playlist, firmware writes to .tmp before renaming over existing playlist.
	// Conservative check assumes temp bytes + 64 KiB reserve must fit in current free space.
	if err := checkWrite("fusionbeat_playlist.csv", int64(len(playlistPayload)), int64(len(playlistPayload))); err != nil {
		return err
	}
	return nil
}

// ParsePlaylistV3 parses a FusionBeat V3 (or legacy V2) TSV playlist returned by GET /api/playlist,
// preserving the optional 6th learned gain column (-15.0..+6.0 dB).
func ParsePlaylistV3(raw []byte) ([]Station, error) {
	normalized := strings.ReplaceAll(string(raw), "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	lines := strings.Split(normalized, "\n")

	stations := make([]Station, 0)
	hasV3 := false
	for _, rawLine := range lines {
		line := strings.TrimPrefix(rawLine, "\xef\xbb\xbf")
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#") {
			if line == Esp32SchemaV3 {
				hasV3 = true
			}
			continue
		}
		cols := strings.Split(line, "\t")
		if len(cols) < 2 {
			continue
		}
		st := Station{
			Name: cols[0],
			URL:  cols[1],
		}
		if len(cols) >= 3 {
			st.Favorite = cols[2] == "1"
		}
		if len(cols) >= 4 {
			st.Genre = cols[3]
		}
		if len(cols) >= 5 {
			st.MetaSource = cols[4]
		}
		if len(cols) >= 6 && hasV3 && cols[5] != "" {
			if parsed, err := strconv.ParseFloat(strings.TrimSpace(cols[5]), 64); err == nil && !math.IsNaN(parsed) && !math.IsInf(parsed, 0) {
				tenths := int(math.Round(parsed * 10.0))
				if tenths >= -150 && tenths <= 60 {
					v := int16(tenths)
					st.LearnedGainTenthsDB = &v
				}
			}
		}
		if len(cols) > 6 && hasV3 {
			extras := cols[6:]
			if len(extras) > 10 {
				extras = extras[:10]
			}
			hasExtra := false
			for _, v := range extras {
				if v != "" {
					hasExtra = true
					break
				}
			}
			if hasExtra {
				st.ExtraFields = append([]string(nil), extras...)
			}
		}
		stations = append(stations, st)
	}
	return stations, nil
}

// BuildValidatedPlaylistV3 validates firmware limits (max 512 stations, max 96 unique favorites,
// max 256 gain profiles, max 256 KiB payload) and serializes V3 TSV preserving the 6th gain column.
func BuildValidatedPlaylistV3(stations []Station) ([]byte, error) {
	if len(stations) == 0 {
		return nil, fmt.Errorf("%w: at least 1 station is required to write to the radio", ErrBadRequest)
	}
	if len(stations) > MaxEsp32Stations {
		return nil, fmt.Errorf("%w: at most %d stations can be sent to the radio (current: %d)", ErrBadRequest, MaxEsp32Stations, len(stations))
	}

	favSet := make(map[string]struct{})
	gainCount := 0
	var b strings.Builder
	b.WriteString(Esp32SchemaV3)
	b.WriteByte('\n')

	for i, st := range stations {
		if strings.TrimSpace(st.Name) == "" || len(st.Name) >= 96 {
			return nil, fmt.Errorf("%w: row %d - invalid station name length (1..95 bytes)", ErrBadRequest, i+1)
		}
		if (!strings.HasPrefix(st.URL, "http://") && !strings.HasPrefix(st.URL, "https://")) || len(st.URL) >= 256 {
			return nil, fmt.Errorf("%w: row %d - invalid stream URL", ErrBadRequest, i+1)
		}
		fav := "0"
		if st.Favorite {
			fav = "1"
			favSet[st.URL] = struct{}{}
		}
		if len(st.Genre) >= 16 {
			return nil, fmt.Errorf("%w: row %d - genre code is too long (max 15 bytes)", ErrBadRequest, i+1)
		}
		if len(st.MetaSource) >= 256 {
			return nil, fmt.Errorf("%w: row %d - META ID / URL is too long (max 255 bytes)", ErrBadRequest, i+1)
		}
		b.WriteString(st.Name)
		b.WriteByte('\t')
		b.WriteString(st.URL)
		b.WriteByte('\t')
		b.WriteString(fav)
		b.WriteByte('\t')
		b.WriteString(st.Genre)
		b.WriteByte('\t')
		b.WriteString(st.MetaSource)
		if st.LearnedGainTenthsDB != nil || len(st.ExtraFields) > 0 {
			b.WriteByte('\t')
			if st.LearnedGainTenthsDB != nil {
				v := *st.LearnedGainTenthsDB
				if v < -150 || v > 60 {
					return nil, fmt.Errorf("%w: row %d - invalid learned gain (%.1f dB)", ErrBadRequest, i+1, float64(v)/10.0)
				}
				gainCount++
				b.WriteString(fmt.Sprintf("%+.1f", float64(v)/10.0))
			}
			for j, val := range st.ExtraFields {
				if j >= 10 {
					break
				}
				b.WriteByte('\t')
				clean := strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(val, "\t", " "), "\r", " "), "\n", " ")
				b.WriteString(clean)
			}
		}
		b.WriteByte('\n')
	}

	if len(favSet) > MaxEsp32Favorites {
		return nil, fmt.Errorf("%w: at most %d unique favorite stations are allowed (current: %d)", ErrBadRequest, MaxEsp32Favorites, len(favSet))
	}
	if gainCount > MaxEsp32GainProfiles {
		return nil, fmt.Errorf("%w: at most %d learned gain profiles are allowed (current: %d)", ErrBadRequest, MaxEsp32GainProfiles, gainCount)
	}
	payload := []byte(b.String())
	if len(payload) > MaxEsp32PayloadBytes {
		return nil, fmt.Errorf("%w: playlist size (%s) exceeds the radio's 256 KiB limit", ErrPayloadTooLarge, formatBytes(int64(len(payload))))
	}
	return payload, nil
}

// do serializes a single HTTP request to the ESP32 behind reqMu and retries on 503
// or transient connection failures.
func (c *Esp32RadioClient) do(
	ctx context.Context,
	method string,
	pathAndQuery string,
	body []byte,
	headers map[string]string,
	timeout time.Duration,
) (*http.Response, []byte, error) {
	c.reqMu.Lock()
	defer c.reqMu.Unlock()

	targetURL := c.baseURL + pathAndQuery
	var lastErr error

	for attempt := 1; attempt <= c.maxRetries; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}

		reqCtx, cancel := context.WithTimeout(ctx, timeout)
		var bodyReader io.Reader
		if body != nil {
			bodyReader = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(reqCtx, method, targetURL, bodyReader)
		if err != nil {
			cancel()
			return nil, nil, err
		}
		req.Close = true
		if body != nil {
			req.ContentLength = int64(len(body))
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}

		resp, doErr := c.httpClient.Do(req)
		if doErr != nil {
			cancel()
			lastErr = doErr
			if ctx.Err() != nil {
				return nil, nil, ctx.Err()
			}
			if attempt < c.maxRetries && isTransientNetErr(doErr) {
				if err := sleepWithCtx(ctx, c.retryDelay*time.Duration(attempt)); err != nil {
					return nil, nil, err
				}
				continue
			}
			return nil, nil, fmt.Errorf("radio is unreachable (%s): %w", c.baseURL, doErr)
		}

		respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		_ = resp.Body.Close()
		cancel()
		if readErr != nil {
			lastErr = readErr
			if ctx.Err() != nil {
				return nil, nil, ctx.Err()
			}
			if attempt < c.maxRetries && isTransientNetErr(readErr) {
				if err := sleepWithCtx(ctx, c.retryDelay*time.Duration(attempt)); err != nil {
					return nil, nil, err
				}
				continue
			}
			return nil, nil, fmt.Errorf("failed to read radio response: %w", readErr)
		}

		if resp.StatusCode == http.StatusServiceUnavailable && attempt < c.maxRetries {
			lastErr = mapEsp32HTTPError(resp.StatusCode, respBody, method+" "+pathAndQuery)
			if err := sleepWithCtx(ctx, c.retryDelay*time.Duration(attempt)); err != nil {
				return nil, nil, err
			}
			continue
		}

		return resp, respBody, nil
	}

	return nil, nil, lastErr
}

func mapEsp32HTTPError(status int, body []byte, op string) error {
	detail := strings.TrimSpace(string(body))
	if len(detail) > 200 {
		detail = detail[:200]
	}
	switch status {
	case http.StatusInsufficientStorage:
		if detail != "" {
			return fmt.Errorf("%w: insufficient free space on radio LittleFS partition (64 KiB safety reserve required): %s", ErrInsufficientStorage, detail)
		}
		return fmt.Errorf("%w: insufficient free space on radio LittleFS partition (64 KiB safety reserve required)", ErrInsufficientStorage)
	case http.StatusForbidden:
		if detail != "" {
			return fmt.Errorf("%w: radio rejected request (%s, HTTP 403): %s", ErrForbidden, op, detail)
		}
		return fmt.Errorf("%w: radio rejected request (%s, HTTP 403 - missing header or protected file)", ErrForbidden, op)
	case http.StatusServiceUnavailable:
		if detail != "" {
			return fmt.Errorf("%w: radio is currently busy (%s, HTTP 503): %s", ErrServiceUnavailable, op, detail)
		}
		return fmt.Errorf("%w: radio is currently busy (%s, HTTP 503)", ErrServiceUnavailable, op)
	case http.StatusRequestEntityTooLarge:
		return fmt.Errorf("%w: file size exceeds the radio's 256 KiB limit (%s, HTTP 413)", ErrPayloadTooLarge, op)
	case http.StatusNotFound:
		return fmt.Errorf("%w: %s (HTTP 404)", ErrNotFound, op)
	case http.StatusBadRequest:
		if detail != "" {
			return fmt.Errorf("%w: radio rejected invalid request (%s, HTTP 400): %s", ErrBadRequest, op, detail)
		}
		return fmt.Errorf("%w: radio rejected invalid request (%s, HTTP 400)", ErrBadRequest, op)
	default:
		if detail != "" {
			return fmt.Errorf("radio HTTP %d error (%s): %s", status, op, detail)
		}
		return fmt.Errorf("radio HTTP %d error (%s)", status, op)
	}
}

func isTransientNetErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "connection reset") ||
		strings.Contains(msg, "broken pipe") ||
		strings.Contains(msg, "eof") ||
		strings.Contains(msg, "timeout")
}

func sleepWithCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func extractMapFilenames(data []byte) map[string]string {
	refs := make(map[string]string)
	s := strings.TrimPrefix(string(data), "\xef\xbb\xbf")
	for _, rawLine := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 2 {
			continue
		}
		fn := ""
		if len(parts) >= 3 {
			fn = strings.TrimSpace(parts[2])
		} else if !strings.HasPrefix(strings.TrimSpace(parts[1]), "http://") &&
			!strings.HasPrefix(strings.TrimSpace(parts[1]), "https://") {
			fn = strings.TrimSpace(parts[1])
		}
		if fn != "" && fn != Esp32MapFilename {
			refs[strings.ToLower(fn)] = fn
		}
	}
	return refs
}

func sortedMapValues(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

type manifestEntry struct {
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

func loadSyncManifest(dir string) map[string]manifestEntry {
	data, err := os.ReadFile(filepath.Join(dir, syncManifestFilename))
	if err != nil {
		return map[string]manifestEntry{}
	}
	var m map[string]manifestEntry
	if err := json.Unmarshal(data, &m); err != nil || m == nil {
		return map[string]manifestEntry{}
	}
	return m
}

func saveSyncManifest(dir string, m map[string]manifestEntry) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writeFileAtomic(filepath.Join(dir, syncManifestFilename), data, 0o644)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func calcPercent(start, end, current, total int) int {
	if total <= 0 {
		return end
	}
	if current >= total {
		return end
	}
	return start + ((end - start) * current / total)
}

func formatBytes(b int64) string {
	if b >= 1024 {
		return fmt.Sprintf("%.1f KiB", float64(b)/1024.0)
	}
	return fmt.Sprintf("%d B", b)
}
