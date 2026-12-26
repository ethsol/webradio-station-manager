package logo

import (
	"strings"
	"testing"
)

func TestIsValidLogoFilename(t *testing.T) {
	valid := []string{
		"map.csv",
		"a.png",
		"bartok_radio.png",
		"MR-2_198.png",
		"01234567890123456789012345678901234567890123.png", // exactly 48 chars
	}
	for _, name := range valid {
		if !IsValidLogoFilename(name) {
			t.Errorf("IsValidLogoFilename(%q) = false, want true", name)
		}
	}

	invalid := []string{
		"",
		".png",
		"a.PNG",
		"a.jpg",
		".hidden.png",
		"a..b.png",
		"../a.png",
		"dir/a.png",
		"bad name.png",
		"árvíz.png",
		strings.Repeat("a", 45) + ".png", // 49 chars (> 48 firmware limit)
	}
	for _, name := range invalid {
		if IsValidLogoFilename(name) {
			t.Errorf("IsValidLogoFilename(%q) = true, want false", name)
		}
	}
}

func TestGenerateLogoFilename(t *testing.T) {
	used := make(map[string]bool)

	got := GenerateLogoFilename("Bartók Rádió (Mock)", used)
	if got != "bartok_radio_mock.png" {
		t.Errorf("got %q, want bartok_radio_mock.png", got)
	}
	if !IsValidLogoFilename(got) {
		t.Errorf("generated invalid filename %q", got)
	}
	used[got] = true

	// Collision appends _2
	got2 := GenerateLogoFilename("Bartók Rádió (Mock)", used)
	if got2 != "bartok_radio_mock_2.png" {
		t.Errorf("got collision %q, want bartok_radio_mock_2.png", got2)
	}
	used[got2] = true

	// Very long Hungarian name still stays <= 48 chars and valid.
	longName := strings.Repeat("Kossuth Rádió Budapest Hírek ", 4)
	longFN := GenerateLogoFilename(longName, used)
	if len(longFN) > MaxFilenameLen || !IsValidLogoFilename(longFN) {
		t.Errorf("long filename invalid (len=%d): %q", len(longFN), longFN)
	}

	// Symbol-only name gets deterministic hash fallback.
	symFN := GenerateLogoFilename("!!!", used)
	if !IsValidLogoFilename(symFN) || !strings.HasPrefix(symFN, "st_") {
		t.Errorf("unexpected symbol fallback: %q", symFN)
	}

	// Protected legacy name must not be generated directly.
	protFN := GenerateLogoFilename("plmodeweb", map[string]bool{})
	if IsProtectedLegacyName(protFN) || !IsValidLogoFilename(protFN) {
		t.Errorf("expected protected legacy name avoidance, got %q", protFN)
	}
}

func TestMapParseFormatAndLookup(t *testing.T) {
	raw := "\xef\xbb\xbf# comment line\n\n" +
		".Bartók Rádió\tbartok.png\n" +
		"Petőfi Rádió\thttps://icast.connectmedia.hu/4738/mr2.mp3\tpetofi.png\n" +
		"InvalidRemote\thttps://example.org/stream.mp3\n" +
		"BadFile\t../secret.png\n" +
		"SomaFM\tsomafm.png\n"

	entries := ParseMap([]byte(raw))
	if len(entries) != 3 {
		t.Fatalf("expected 3 valid entries, got %d: %+v", len(entries), entries)
	}
	if fn, ok := LookupFilename(entries, "Bartók Rádió"); !ok || fn != "bartok.png" {
		t.Errorf("exact UTF-8 lookup failed: ok=%v fn=%q", ok, fn)
	}
	if fn, ok := LookupFilename(entries, ".Petőfi Rádió"); !ok || fn != "petofi.png" {
		t.Errorf("leading-dot 3-col lookup failed: ok=%v fn=%q", ok, fn)
	}
	if fn, ok := LookupFilename(entries, "somafm"); !ok || fn != "somafm.png" {
		t.Errorf("ASCII case-insensitive lookup failed: ok=%v fn=%q", ok, fn)
	}

	// Upsert & format round-trip
	entries = UpsertMapEntry(entries, "SomaFM", "somafm_new.png")
	entries = UpsertMapEntry(entries, "Jazz Radio", "jazz.png")
	formatted := FormatMap(entries)
	reparsed := ParseMap(formatted)
	if len(reparsed) != 4 {
		t.Fatalf("round-trip expected 4 entries, got %d", len(reparsed))
	}
	if fn, ok := LookupFilename(reparsed, "SomaFM"); !ok || fn != "somafm_new.png" {
		t.Errorf("upsert failed: ok=%v fn=%q", ok, fn)
	}

	// Remove
	after, removed, found := RemoveMapEntry(reparsed, "jazz radio")
	if !found || removed != "jazz.png" || len(after) != 3 {
		t.Errorf("remove unexpected: found=%v removed=%q len=%d", found, removed, len(after))
	}
}
