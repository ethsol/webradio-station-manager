package radio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	mockStationsFile = "stations.json"
	mockLogosDir     = "logos"
)

// MockRadioClient simulates a FusionBeat radio using a local directory.
// Station entries are stored in <dir>/stations.json and logos under <dir>/logos/.
type MockRadioClient struct {
	mu          sync.RWMutex
	dir         string
	logosDir    string
	stationFile string
}

// NewMockRadioClient creates a MockRadioClient rooted at dir and ensures
// the directory layout exists.
func NewMockRadioClient(dir string) (*MockRadioClient, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("mock radio directory must not be empty")
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve mock radio dir: %w", err)
	}
	logosDir := filepath.Join(absDir, mockLogosDir)
	if err := os.MkdirAll(logosDir, 0o755); err != nil {
		return nil, fmt.Errorf("create mock logos dir: %w", err)
	}
	return &MockRadioClient{
		dir:         absDir,
		logosDir:    logosDir,
		stationFile: filepath.Join(absDir, mockStationsFile),
	}, nil
}

// SeedIfEmpty populates stations.json with a small sample dataset only if
// the file does not already exist.
func (m *MockRadioClient) SeedIfEmpty(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, err := os.Stat(m.stationFile); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("stat mock stations file: %w", err)
	}

	samples := []Station{
		{
			Name:       "Bartók Rádió (Mock)",
			URL:        "https://icast.connectmedia.hu/4741/mr3.mp3",
			Favorite:   true,
			Genre:      "",
			MetaSource: "",
		},
		{
			Name:       "Petőfi Rádió (Mock)",
			URL:        "https://icast.connectmedia.hu/4738/mr2.mp3",
			Favorite:   true,
			Genre:      "Pop",
			MetaSource: "198",
		},
		{
			Name:       "SomaFM Groove Salad (Mock)",
			URL:        "https://ice1.somafm.com/groovesalad-128-mp3",
			Favorite:   false,
			Genre:      "",
			MetaSource: "https://ice1.somafm.com/status-json.xsl?mount=/groovesalad-128-mp3",
		},
	}
	return m.writeStationsLocked(samples)
}

func (m *MockRadioClient) Status(ctx context.Context) (Status, error) {
	if err := ctx.Err(); err != nil {
		return Status{}, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	stations, err := m.readStationsLocked()
	if err != nil {
		return Status{}, err
	}
	logos, err := m.listLogosLocked()
	if err != nil {
		return Status{}, err
	}

	updatedAt := time.Now().UTC()
	if info, err := os.Stat(m.stationFile); err == nil {
		updatedAt = info.ModTime().UTC()
	}

	return Status{
		Mode:         "mock",
		Target:       m.dir,
		Connected:    true,
		StationCount: len(stations),
		LogoCount:    len(logos),
		UpdatedAt:    updatedAt,
	}, nil
}

func (m *MockRadioClient) ReadStations(ctx context.Context) ([]Station, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.readStationsLocked()
}

func (m *MockRadioClient) readStationsLocked() ([]Station, error) {
	data, err := os.ReadFile(m.stationFile)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []Station{}, nil
		}
		return nil, fmt.Errorf("read mock stations: %w", err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return []Station{}, nil
	}
	var stations []Station
	if err := json.Unmarshal(data, &stations); err != nil {
		return nil, fmt.Errorf("decode mock stations: %w", err)
	}
	if stations == nil {
		return []Station{}, nil
	}
	return stations, nil
}

func (m *MockRadioClient) WriteStations(ctx context.Context, stations []Station) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	if stations == nil {
		stations = []Station{}
	}
	return m.writeStationsLocked(stations)
}

func (m *MockRadioClient) writeStationsLocked(stations []Station) error {
	data, err := json.MarshalIndent(stations, "", "  ")
	if err != nil {
		return fmt.Errorf("encode mock stations: %w", err)
	}
	data = append(data, '\n')
	return writeFileAtomic(m.stationFile, data, 0o644)
}

func (m *MockRadioClient) ListLogos(ctx context.Context) ([]LogoInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.listLogosLocked()
}

func (m *MockRadioClient) listLogosLocked() ([]LogoInfo, error) {
	entries, err := os.ReadDir(m.logosDir)
	if err != nil {
		return nil, fmt.Errorf("list mock logos: %w", err)
	}
	logos := make([]LogoInfo, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return nil, fmt.Errorf("stat mock logo %q: %w", entry.Name(), err)
		}
		logos = append(logos, LogoInfo{
			Name:      entry.Name(),
			Size:      info.Size(),
			UpdatedAt: info.ModTime().UTC(),
		})
	}
	sort.Slice(logos, func(i, j int) bool {
		return logos[i].Name < logos[j].Name
	})
	return logos, nil
}

func (m *MockRadioClient) ReadLogo(ctx context.Context, name string) ([]byte, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	path, err := m.logoPath(name)
	if err != nil {
		return nil, "", err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, "", ErrNotFound
		}
		return nil, "", fmt.Errorf("read mock logo %q: %w", name, err)
	}
	contentType := detectLogoContentType(name, data)
	return data, contentType, nil
}

func (m *MockRadioClient) WriteLogo(ctx context.Context, name string, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	path, err := m.logoPath(name)
	if err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	return writeFileAtomic(path, data, 0o644)
}

func (m *MockRadioClient) DeleteLogo(ctx context.Context, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	path, err := m.logoPath(name)
	if err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if err := os.Remove(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrNotFound
		}
		return fmt.Errorf("delete mock logo %q: %w", name, err)
	}
	return nil
}

func (m *MockRadioClient) logoPath(name string) (string, error) {
	if err := validateLogoName(name); err != nil {
		return "", err
	}
	return filepath.Join(m.logosDir, name), nil
}

func validateLogoName(name string) error {
	if name == "" || name == "." || name == ".." {
		return ErrInvalidName
	}
	if strings.ContainsAny(name, `/\`) || strings.ContainsRune(name, 0) {
		return ErrInvalidName
	}
	if filepath.Base(name) != name || strings.HasPrefix(name, ".") {
		return ErrInvalidName
	}
	return nil
}

func detectLogoContentType(name string, data []byte) string {
	if ext := filepath.Ext(name); ext != "" {
		if ct := mime.TypeByExtension(ext); ct != "" {
			return ct
		}
	}
	if len(data) > 0 {
		return http.DetectContentType(data)
	}
	return "application/octet-stream"
}

func writeFileAtomic(target string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(target)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}
	if err := os.Rename(tmpPath, target); err != nil {
		return fmt.Errorf("rename temp file: %w", err)
	}
	cleanup = false
	return nil
}
