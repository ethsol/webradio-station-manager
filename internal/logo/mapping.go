package logo

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"unicode"
)

// MapEntry matches a single line in /edgefs/data/images/stations/map.csv.
// Firmware supports both "station_name\tfilename.png" and "station_name\turl\tfilename.png".
type MapEntry struct {
	StationName string `json:"stationName"`
	Filename    string `json:"filename"`
}

// protectedLegacyImages match protectedLegacyStationImage in firmware/src/net/playlist_web.cpp.
var protectedLegacyImages = map[string]bool{
	"plmodeweb.png":  true,
	"plmodesd.png":   true,
	"plmodedlna.png": true,
	"plmodebt.png":   true,
}

// IsProtectedLegacyName reports whether name is a protected legacy source-mode PNG on ESP32.
func IsProtectedLegacyName(name string) bool {
	return protectedLegacyImages[strings.ToLower(strings.TrimSpace(name))]
}

// NormalizeStationKey mirrors firmware/src/media/station_artwork.cpp normalization:
// trims whitespace and strips a single leading '.' favorite marker.
func NormalizeStationKey(name string) string {
	s := strings.TrimSpace(name)
	if strings.HasPrefix(s, ".") {
		s = strings.TrimSpace(s[1:])
	}
	return s
}

// IsValidLogoFilename validates filenames strictly according to firmware's
// validStationLogoName / validPngName rules (map.csv or 5..48 char [a-zA-Z0-9_.-] ending in .png),
// plus prevents traversal sequences like ".." or leading ".".
func IsValidLogoFilename(name string) bool {
	if name == MapFilename {
		return true
	}
	if len(name) < 5 || len(name) > MaxFilenameLen {
		return false
	}
	if !strings.HasSuffix(name, ".png") {
		return false
	}
	if strings.HasPrefix(name, ".") || strings.Contains(name, "..") {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		ok := (c >= 'a' && c <= 'z') ||
			(c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') ||
			c == '_' || c == '-' || c == '.'
		if !ok {
			return false
		}
	}
	return true
}

// GenerateLogoFilename creates a deterministic, firmware-safe PNG filename (<= 48 chars,
// [a-z0-9_], lowercase .png) from a station name and avoids collisions with used names.
func GenerateLogoFilename(stationName string, used map[string]bool) string {
	base := slugifyASCII(NormalizeStationKey(stationName))
	if base == "" {
		sum := sha256.Sum256([]byte(NormalizeStationKey(stationName)))
		base = "st_" + hex.EncodeToString(sum[:4])
	}
	// Reserve 4 bytes for ".png"
	const maxStem = MaxFilenameLen - 4
	if len(base) > maxStem {
		base = strings.TrimRight(base[:maxStem], "_-")
		if base == "" {
			sum := sha256.Sum256([]byte(stationName))
			base = "st_" + hex.EncodeToString(sum[:4])
		}
	}

	candidate := base + ".png"
	if IsProtectedLegacyName(candidate) {
		base = "st_" + base
		if len(base) > maxStem {
			base = strings.TrimRight(base[:maxStem], "_-")
		}
		candidate = base + ".png"
	}

	if used == nil || !used[strings.ToLower(candidate)] {
		return candidate
	}

	for n := 2; n < 1000; n++ {
		suffix := fmt.Sprintf("_%d", n)
		stem := base
		if len(stem)+len(suffix) > maxStem {
			stem = strings.TrimRight(stem[:maxStem-len(suffix)], "_-")
		}
		cand := stem + suffix + ".png"
		if !used[strings.ToLower(cand)] && IsValidLogoFilename(cand) {
			return cand
		}
	}

	sum := sha256.Sum256([]byte(fmt.Sprintf("%s#%d", stationName, len(used))))
	h := "_" + hex.EncodeToString(sum[:4])
	stem := base
	if len(stem)+len(h) > maxStem {
		stem = strings.TrimRight(stem[:maxStem-len(h)], "_-")
	}
	return stem + h + ".png"
}

var translitMap = map[rune]string{
	'á': "a", 'à': "a", 'â': "a", 'ä': "a", 'ã': "a", 'å': "a", 'ā': "a", 'ă': "a", 'ą': "a",
	'é': "e", 'è': "e", 'ê': "e", 'ë': "e", 'ē': "e", 'ė': "e", 'ę': "e", 'ě': "e",
	'í': "i", 'ì': "i", 'î': "i", 'ï': "i", 'ī': "i", 'į': "i",
	'ó': "o", 'ò': "o", 'ô': "o", 'ö': "o", 'ő': "o", 'õ': "o", 'ø': "o", 'ō': "o",
	'ú': "u", 'ù': "u", 'û': "u", 'ü': "u", 'ű': "u", 'ū': "u", 'ů': "u", 'ų': "u",
	'ý': "y", 'ÿ': "y",
	'ç': "c", 'ć': "c", 'č': "c",
	'ď': "d", 'đ': "d",
	'ł': "l",
	'ñ': "n", 'ń': "n", 'ň': "n",
	'ř': "r",
	'ś': "s", 'š': "s", 'ş': "s", 'ș': "s",
	'ť': "t", 'ţ': "t", 'ț': "t",
	'ź': "z", 'ż': "z", 'ž': "z",
	'ß': "ss", 'æ': "ae", 'œ': "oe",
}

func slugifyASCII(s string) string {
	var b strings.Builder
	prevUnderscore := true
	for _, r := range strings.ToLower(s) {
		if repl, ok := translitMap[r]; ok {
			b.WriteString(repl)
			prevUnderscore = false
			continue
		}
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevUnderscore = false
			continue
		}
		if unicode.IsSpace(r) || r == '-' || r == '_' || r == '.' || r == '/' || r == ':' || r == '|' {
			if !prevUnderscore {
				b.WriteByte('_')
				prevUnderscore = true
			}
		}
	}
	return strings.Trim(b.String(), "_-")
}

// ParseMap parses map.csv following firmware/src/media/station_artwork.cpp parseMapLine rules.
func ParseMap(data []byte) []MapEntry {
	s := string(data)
	s = strings.TrimPrefix(s, "\xef\xbb\xbf") // UTF-8 BOM
	lines := strings.Split(s, "\n")
	entries := make([]MapEntry, 0, len(lines))

	for _, rawLine := range lines {
		if len(entries) >= MaxMapEntries {
			break
		}
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 2 {
			continue
		}
		name := NormalizeStationKey(parts[0])
		second := strings.TrimSpace(parts[1])
		filename := ""
		if len(parts) >= 3 {
			filename = strings.TrimSpace(parts[2])
		} else if !isRemoteHTTPURL(second) {
			filename = second
		}
		if name == "" || len(name) > MaxStationNameBytes || filename == "" || filename == MapFilename || !IsValidLogoFilename(filename) {
			continue
		}
		entries = append(entries, MapEntry{
			StationName: name,
			Filename:    filename,
		})
	}
	return entries
}

// FormatMap serializes entries into firmware-compatible UTF-8 TSV map.csv format:
// station_name\tfilename.png\n
func FormatMap(entries []MapEntry) []byte {
	var b strings.Builder
	seen := make(map[string]bool, len(entries))
	count := 0
	for _, entry := range entries {
		if count >= MaxMapEntries {
			break
		}
		name := NormalizeStationKey(entry.StationName)
		filename := strings.TrimSpace(entry.Filename)
		if name == "" || len(name) > MaxStationNameBytes {
			continue
		}
		// Never emit tabs/newlines in map keys.
		if strings.ContainsAny(name, "\t\r\n") {
			continue
		}
		if filename == "" || filename == MapFilename || !IsValidLogoFilename(filename) {
			continue
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		b.WriteString(name)
		b.WriteByte('\t')
		b.WriteString(filename)
		b.WriteByte('\n')
		count++
	}
	return []byte(b.String())
}

// LookupFilename matches firmware StationArtworkService::findFilename:
// exact byte match first, then ASCII case-insensitive match.
func LookupFilename(entries []MapEntry, stationName string) (string, bool) {
	key := NormalizeStationKey(stationName)
	if key == "" {
		return "", false
	}
	for _, e := range entries {
		if e.StationName == key {
			return e.Filename, true
		}
	}
	for _, e := range entries {
		if strings.EqualFold(e.StationName, key) && isASCII(e.StationName) && isASCII(key) {
			return e.Filename, true
		}
	}
	return "", false
}

// UpsertMapEntry inserts or replaces the filename for stationName in entries.
func UpsertMapEntry(entries []MapEntry, stationName, filename string) []MapEntry {
	key := NormalizeStationKey(stationName)
	out := make([]MapEntry, 0, len(entries)+1)
	replaced := false
	for _, e := range entries {
		if e.StationName == key || (isASCII(e.StationName) && isASCII(key) && strings.EqualFold(e.StationName, key)) {
			if !replaced {
				out = append(out, MapEntry{StationName: key, Filename: filename})
				replaced = true
			}
			continue
		}
		out = append(out, e)
	}
	if !replaced {
		out = append(out, MapEntry{StationName: key, Filename: filename})
	}
	return out
}

// RemoveMapEntry removes stationName from entries and returns the removed filename (if any).
func RemoveMapEntry(entries []MapEntry, stationName string) ([]MapEntry, string, bool) {
	key := NormalizeStationKey(stationName)
	out := make([]MapEntry, 0, len(entries))
	removed := ""
	found := false
	for _, e := range entries {
		if e.StationName == key || (isASCII(e.StationName) && isASCII(key) && strings.EqualFold(e.StationName, key)) {
			if !found {
				removed = e.Filename
				found = true
			}
			continue
		}
		out = append(out, e)
	}
	return out, removed, found
}

// UsedFilenames returns a lowercase set of filenames currently referenced by entries.
func UsedFilenames(entries []MapEntry) map[string]bool {
	used := make(map[string]bool, len(entries))
	for _, e := range entries {
		used[strings.ToLower(e.Filename)] = true
	}
	return used
}

func isRemoteHTTPURL(s string) bool {
	return strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://")
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}
