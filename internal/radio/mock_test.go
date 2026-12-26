package radio

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"testing"
)

func TestMockRadioClientStationsLifecycle(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	client, err := NewMockRadioClient(dir)
	if err != nil {
		t.Fatalf("NewMockRadioClient: %v", err)
	}

	// Empty directory returns an empty station list.
	stations, err := client.ReadStations(ctx)
	if err != nil {
		t.Fatalf("ReadStations(empty): %v", err)
	}
	if len(stations) != 0 {
		t.Fatalf("expected 0 stations, got %d", len(stations))
	}

	gain := int16(-25)
	// Write and read back.
	want := []Station{
		{
			Name:       "Test Radio 1",
			URL:        "https://example.com/stream1.mp3",
			Favorite:   true,
			Genre:      "Rock",
			MetaSource: "198",
		},
		{
			Name:                "Test Radio 2",
			URL:                 "https://example.com/stream2.mp3",
			Favorite:            false,
			Genre:               "Jazz",
			MetaSource:          "https://example.com/status-json.xsl?mount=/stream2.mp3",
			LearnedGainTenthsDB: &gain,
		},
	}
	if err := client.WriteStations(ctx, want); err != nil {
		t.Fatalf("WriteStations: %v", err)
	}

	// Re-open from the same directory to verify persistence.
	reopened, err := NewMockRadioClient(dir)
	if err != nil {
		t.Fatalf("NewMockRadioClient(reopen): %v", err)
	}
	got, err := reopened.ReadStations(ctx)
	if err != nil {
		t.Fatalf("ReadStations(reopen): %v", err)
	}
	if len(got) != len(want) {
		t.Fatalf("expected %d stations, got %d", len(want), len(got))
	}
	for i := range want {
		if !reflect.DeepEqual(got[i], want[i]) {
			t.Errorf("station[%d]: got %+v, want %+v", i, got[i], want[i])
		}
	}

	status, err := reopened.Status(ctx)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if status.Mode != ModeLocal || !status.Connected || status.StationCount != 2 {
		t.Errorf("unexpected status: %+v", status)
	}
}

func TestMockRadioClientSeedIfEmpty(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	client, err := NewMockRadioClient(dir)
	if err != nil {
		t.Fatalf("NewMockRadioClient: %v", err)
	}

	if err := client.SeedIfEmpty(ctx); err != nil {
		t.Fatalf("SeedIfEmpty: %v", err)
	}
	seeded, err := client.ReadStations(ctx)
	if err != nil {
		t.Fatalf("ReadStations: %v", err)
	}
	if len(seeded) == 0 {
		t.Fatal("expected seeded stations, got 0")
	}
	for _, st := range seeded {
		if st.Name == "" || bytes.Contains([]byte(st.Name), []byte("(Mock)")) {
			t.Errorf("unexpected seeded station name: %q", st.Name)
		}
	}

	// Overwrite with empty list; SeedIfEmpty must not re-populate an existing file.
	if err := client.WriteStations(ctx, []Station{}); err != nil {
		t.Fatalf("WriteStations(empty): %v", err)
	}
	if err := client.SeedIfEmpty(ctx); err != nil {
		t.Fatalf("SeedIfEmpty(existing): %v", err)
	}
	after, err := client.ReadStations(ctx)
	if err != nil {
		t.Fatalf("ReadStations(after): %v", err)
	}
	if len(after) != 0 {
		t.Fatalf("expected 0 stations after explicit empty write, got %d", len(after))
	}
}

func TestMockRadioClientLogosCRUDAndValidation(t *testing.T) {
	ctx := context.Background()
	client, err := NewMockRadioClient(t.TempDir())
	if err != nil {
		t.Fatalf("NewMockRadioClient: %v", err)
	}

	pngHeader := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0}
	if err := client.WriteLogo(ctx, "bartok.png", pngHeader); err != nil {
		t.Fatalf("WriteLogo: %v", err)
	}

	logos, err := client.ListLogos(ctx)
	if err != nil {
		t.Fatalf("ListLogos: %v", err)
	}
	if len(logos) != 1 || logos[0].Name != "bartok.png" || logos[0].Size != int64(len(pngHeader)) {
		t.Fatalf("unexpected logos list: %+v", logos)
	}

	data, ct, err := client.ReadLogo(ctx, "bartok.png")
	if err != nil {
		t.Fatalf("ReadLogo: %v", err)
	}
	if !bytes.Equal(data, pngHeader) {
		t.Fatalf("ReadLogo content mismatch")
	}
	if ct != "image/png" {
		t.Fatalf("expected image/png, got %q", ct)
	}

	if err := client.DeleteLogo(ctx, "bartok.png"); err != nil {
		t.Fatalf("DeleteLogo: %v", err)
	}
	if _, _, err := client.ReadLogo(ctx, "bartok.png"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
	if err := client.DeleteLogo(ctx, "missing.png"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound deleting missing logo, got %v", err)
	}

	badNames := []string{"", ".", "..", "../secret.png", "sub/logo.png", `sub\logo.png`, ".hidden"}
	for _, name := range badNames {
		if err := client.WriteLogo(ctx, name, []byte("x")); !errors.Is(err, ErrInvalidName) {
			t.Errorf("WriteLogo(%q): expected ErrInvalidName, got %v", name, err)
		}
		if _, _, err := client.ReadLogo(ctx, name); !errors.Is(err, ErrInvalidName) {
			t.Errorf("ReadLogo(%q): expected ErrInvalidName, got %v", name, err)
		}
		if err := client.DeleteLogo(ctx, name); !errors.Is(err, ErrInvalidName) {
			t.Errorf("DeleteLogo(%q): expected ErrInvalidName, got %v", name, err)
		}
	}
}
