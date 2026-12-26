package radio

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestNormalizeRadioModeAndLegacyAliases(t *testing.T) {
	tests := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"", ModeLocal, false},
		{"local", ModeLocal, false},
		{"LOCAL", ModeLocal, false},
		{"mock", ModeLocal, false},
		{"  Mock  ", ModeLocal, false},
		{"fusionbeat", ModeFusionBeat, false},
		{"FusionBeat", ModeFusionBeat, false},
		{"esp32", ModeFusionBeat, false},
		{"ESP32", ModeFusionBeat, false},
		{"yobbradio", ModeYobbRadio, false},
		{"YobbRadio", ModeYobbRadio, false},
		{"unknown", "", true},
	}

	for _, tc := range tests {
		got, err := NormalizeRadioMode(tc.in)
		if tc.wantErr {
			if !errors.Is(err, ErrUnknownMode) {
				t.Errorf("NormalizeRadioMode(%q): got err %v, want ErrUnknownMode", tc.in, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("NormalizeRadioMode(%q) unexpected error: %v", tc.in, err)
		}
		if got != tc.want {
			t.Errorf("NormalizeRadioMode(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestIsYobbRadioEnabled(t *testing.T) {
	cases := []struct {
		val  string
		want bool
	}{
		{"", false},
		{"false", false},
		{"0", false},
		{"invalid", false},
		{"true", true},
		{"1", true},
		{"TRUE", true},
	}
	for _, tc := range cases {
		t.Setenv(EnvEnableYobbRadio, tc.val)
		if got := IsYobbRadioEnabled(); got != tc.want {
			t.Errorf("ENABLE_YOBBRADIO=%q: got %v, want %v", tc.val, got, tc.want)
		}
	}
}

func TestYobbRadioClientStub(t *testing.T) {
	ctx := context.Background()
	client, err := NewYobbRadioClient(YobbRadioConfig{BaseURL: "192.168.1.99"})
	if err != nil {
		t.Fatalf("NewYobbRadioClient: %v", err)
	}
	if client.BaseURL() != "http://192.168.1.99" {
		t.Fatalf("BaseURL = %q, want http://192.168.1.99", client.BaseURL())
	}

	st, err := client.Status(ctx)
	if !errors.Is(err, ErrNotImplemented) {
		t.Fatalf("Status err = %v, want ErrNotImplemented", err)
	}
	if st.Mode != ModeYobbRadio || st.Connected {
		t.Fatalf("unexpected stub status: %+v", st)
	}
	if !strings.Contains(strings.ToLower(err.Error()), "not implemented") {
		t.Fatalf("expected English error message, got %q", err.Error())
	}

	if _, err := client.ReadStations(ctx); !errors.Is(err, ErrNotImplemented) {
		t.Errorf("ReadStations err = %v", err)
	}
	if err := client.WriteStations(ctx, nil); !errors.Is(err, ErrNotImplemented) {
		t.Errorf("WriteStations err = %v", err)
	}
	if _, err := client.ListLogos(ctx); !errors.Is(err, ErrNotImplemented) {
		t.Errorf("ListLogos err = %v", err)
	}
	if _, _, err := client.ReadLogo(ctx, "a.png"); !errors.Is(err, ErrNotImplemented) {
		t.Errorf("ReadLogo err = %v", err)
	}
	if err := client.WriteLogo(ctx, "a.png", nil); !errors.Is(err, ErrNotImplemented) {
		t.Errorf("WriteLogo err = %v", err)
	}
	if err := client.DeleteLogo(ctx, "a.png"); !errors.Is(err, ErrNotImplemented) {
		t.Errorf("DeleteLogo err = %v", err)
	}
	if _, err := client.PullToStaging(ctx, nil, nil); !errors.Is(err, ErrNotImplemented) {
		t.Errorf("PullToStaging err = %v", err)
	}
	if _, err := client.PushFromStaging(ctx, nil, nil, nil); !errors.Is(err, ErrNotImplemented) {
		t.Errorf("PushFromStaging err = %v", err)
	}
}
