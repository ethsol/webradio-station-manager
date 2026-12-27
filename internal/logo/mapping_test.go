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
		"RemoteOnly2Col\thttps://example.org/logo.png\n" +
		"RemoteOnly3Col\thttps://example.org/logo2.png\t\n" +
		"BadFile\t../secret.png\n" +
		"SomaFM\tsomafm.png\n"

	entries := ParseMap([]byte(raw))
	if len(entries) != 5 {
		t.Fatalf("expected 5 valid entries, got %d: %+v", len(entries), entries)
	}
	if fn, ok := LookupFilename(entries, "Bartók Rádió"); !ok || fn != "bartok.png" {
		t.Errorf("exact UTF-8 lookup failed: ok=%v fn=%q", ok, fn)
	}
	if fn, ok := LookupFilename(entries, ".Petőfi Rádió"); !ok || fn != "petofi.png" {
		t.Errorf("leading-dot 3-col lookup failed: ok=%v fn=%q", ok, fn)
	}
	if entries[1].SourceURL != "https://icast.connectmedia.hu/4738/mr2.mp3" {
		t.Errorf("expected 3-col source URL preserved, got %q", entries[1].SourceURL)
	}
	if _, ok := LookupFilename(entries, "RemoteOnly2Col"); ok {
		t.Errorf("expected remote-only 2-col entry to have no local filename")
	}
	if !entries[2].RemoteOnly || entries[2].SourceURL != "https://example.org/logo.png" {
		t.Errorf("unexpected remote-only 2-col entry: %+v", entries[2])
	}
	if !entries[3].RemoteOnly || entries[3].SourceURL != "https://example.org/logo2.png" {
		t.Errorf("unexpected remote-only 3-col entry: %+v", entries[3])
	}
	if fn, ok := LookupFilename(entries, "somafm"); !ok || fn != "somafm.png" {
		t.Errorf("ASCII case-insensitive lookup failed: ok=%v fn=%q", ok, fn)
	}

	// Upsert & format round-trip (must preserve 3-column source URLs and remote-only entries)
	entries = UpsertMapEntry(entries, "SomaFM", "somafm_new.png")
	entries = UpsertMapEntryWithSource(entries, "Jazz Radio", "jazz.png", "http://cdn-profiles.tunein.com/s123/images/logoq.png")
	formatted := FormatMap(entries)
	reparsed := ParseMap(formatted)
	if len(reparsed) != 6 {
		t.Fatalf("round-trip expected 6 entries, got %d:\n%s", len(reparsed), string(formatted))
	}
	if reparsed[1].SourceURL != "https://icast.connectmedia.hu/4738/mr2.mp3" {
		t.Errorf("source URL lost across ParseMap->FormatMap->ParseMap: %+v", reparsed[1])
	}
	if reparsed[2].SourceURL != "https://example.org/logo.png" || !reparsed[2].RemoteOnly {
		t.Errorf("remote-only 2-col lost across round-trip: %+v", reparsed[2])
	}
	if reparsed[5].SourceURL != "http://cdn-profiles.tunein.com/s123/images/logoq.png" || reparsed[5].Filename != "jazz.png" {
		t.Errorf("UpsertMapEntryWithSource failed: %+v", reparsed[5])
	}
	if fn, ok := LookupFilename(reparsed, "SomaFM"); !ok || fn != "somafm_new.png" {
		t.Errorf("upsert failed: ok=%v fn=%q", ok, fn)
	}

	// Remove
	after, removed, found := RemoveMapEntry(reparsed, "jazz radio")
	if !found || removed != "jazz.png" || len(after) != 5 {
		t.Errorf("remove unexpected: found=%v removed=%q len=%d", found, removed, len(after))
	}
}
