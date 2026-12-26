package meta

import (
	"bytes"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"webradio-station-manager/internal/playlist"
	"webradio-station-manager/internal/radio"
)

var (
	streamTitleSingleRe = regexp.MustCompile(`(?is)StreamTitle\s*=\s*'(.*?)';`)
	streamTitleDoubleRe = regexp.MustCompile(`(?is)StreamTitle\s*=\s*"(.*?)";`)
	streamTitleLooseRe  = regexp.MustCompile(`(?is)StreamTitle\s*=\s*['"]([^'"]*)['"]`)
	multiSpaceRe        = regexp.MustCompile(`\s+`)
	urlInTextRe         = regexp.MustCompile(`(?i)\b(?:https?://|www\.)\S+`)
	domainOnlyRe        = regexp.MustCompile(`(?i)^[a-z0-9-]+(?:\.[a-z0-9-]+)+\.(?:hu|com|net|org|eu|fm|radio|io|co|uk|de|at|sk|ro)$`)
)

// suspiciousKeywords contains common advert, jingle, or placeholder phrases found in bad stream titles.
var suspiciousKeywords = []string{
	"reklám",
	"reklam",
	"commercial",
	"advert",
	"advertisement",
	"jingle",
	"spot",
	"promo",
	"unknown",
	"untitled",
	"no title",
	"stream title",
	"live stream",
	"online radio",
	"on air",
	"listen live",
	"buffering",
	"loading",
	"connecting",
	"n/a",
	"---",
}

// normalizeText decodes raw bytes as UTF-8 if valid, or falls back to ISO-8859-1 (Latin-1),
// repairs double-encoded UTF-8 relays (matching FusionBeat firmware behavior),
// and strips control characters and outer whitespace.
func normalizeText(raw []byte) string {
	raw = bytes.TrimRight(raw, "\x00")
	if len(raw) == 0 {
		return ""
	}
	var s string
	if utf8.Valid(raw) {
		s = repairRelayUTF8(string(raw))
	} else {
		s = repairRelayUTF8(decodeLatin1(raw))
	}
	return cleanWhitespace(s)
}

func decodeLatin1(raw []byte) string {
	var b strings.Builder
	b.Grow(len(raw) * 2)
	for _, c := range raw {
		b.WriteRune(rune(c))
	}
	return b.String()
}

// repairRelayUTF8 collapses double-encoded UTF-8 two-byte characters produced when an
// Icecast relay re-encodes UTF-8 bytes as Latin-1 (matches firmware station_metadata.cpp).
func repairRelayUTF8(s string) string {
	in := []byte(s)
	out := make([]byte, 0, len(in))
	for i := 0; i < len(in); {
		if i+3 < len(in) &&
			in[i] == 0xc3 && in[i+1] >= 0x82 && in[i+1] <= 0x9f &&
			in[i+2] == 0xc2 && in[i+3] >= 0x80 && in[i+3] <= 0xbf {
			out = append(out, in[i+1]+0x40, in[i+3])
			i += 4
			continue
		}
		out = append(out, in[i])
		i++
	}
	return string(out)
}

func cleanWhitespace(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r < 0x20 || r == 0x7f || !unicode.IsPrint(r) && r != ' ' {
			b.WriteByte(' ')
			continue
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(multiSpaceRe.ReplaceAllString(b.String(), " "))
}

// cleanStatusTitle mirrors firmware station_metadata.cpp cleanup (strips ">> " suffix and normalizes encoding/space).
func cleanStatusTitle(artist, title string) string {
	t := normalizeText([]byte(title))
	if idx := strings.Index(t, ">> "); idx >= 0 {
		if idx == 0 || t[idx-1] == ' ' {
			t = strings.TrimSpace(t[:idx])
		}
	}
	if t == "" {
		return ""
	}
	a := normalizeText([]byte(artist))
	if a != "" && !strings.HasPrefix(strings.ToLower(t), strings.ToLower(a)+" - ") {
		return a + " - " + t
	}
	return t
}

// parseICYStreamTitle extracts and normalizes StreamTitle from a raw ICY metadata block.
func parseICYStreamTitle(block []byte) string {
	trimmed := bytes.TrimRight(block, "\x00")
	if len(trimmed) == 0 {
		return ""
	}
	var text string
	if utf8.Valid(trimmed) {
		text = string(trimmed)
	} else {
		text = decodeLatin1(trimmed)
	}
	var raw string
	switch {
	case streamTitleSingleRe.MatchString(text):
		raw = streamTitleSingleRe.FindStringSubmatch(text)[1]
	case streamTitleDoubleRe.MatchString(text):
		raw = streamTitleDoubleRe.FindStringSubmatch(text)[1]
	case streamTitleLooseRe.MatchString(text):
		raw = streamTitleLooseRe.FindStringSubmatch(text)[1]
	default:
		return ""
	}
	return normalizeText([]byte(raw))
}

// classifyTitle evaluates whether a track title looks plausible or suspicious (station name, ad, incomplete).
func classifyTitle(title, stationName string) (suspicious bool, reason string) {
	susp, _, msg := classifyTitleWithCode(title, stationName)
	return susp, msg
}

func classifyTitleWithCode(title, stationName string) (suspicious bool, code string, reason string) {
	t := strings.TrimSpace(title)
	if t == "" {
		return false, "", ""
	}
	lower := strings.ToLower(t)
	lowerStation := normalizeName(stationName)
	lowerTitle := normalizeName(t)

	if lowerStation != "" && lowerTitle == lowerStation {
		return true, "suspicious_matches_station", "Text matches the station name."
	}
	if utf8.RuneCountInString(t) < 4 {
		return true, "suspicious_too_short", "Track title is too short or incomplete."
	}
	if strings.HasPrefix(t, "-") || strings.HasSuffix(t, "-") || strings.HasSuffix(t, " -") || strings.Trim(t, "- _./\\|:") == "" {
		return true, "suspicious_incomplete", "Incomplete track title (missing artist or title)."
	}
	if domainOnlyRe.MatchString(t) || urlInTextRe.MatchString(t) {
		return true, "suspicious_url", "Text contains a URL or domain name."
	}
	for _, kw := range suspiciousKeywords {
		if lower == kw || strings.Contains(lower, kw) {
			return true, "suspicious_ad_or_jingle", "Looks like an ad, jingle, or placeholder text."
		}
	}
	if lowerStation != "" && len(lowerStation) >= 4 && strings.Contains(lowerTitle, lowerStation) && !strings.Contains(t, " - ") {
		return true, "suspicious_station_slogan", "Contains only the station name or slogan."
	}
	return false, "", ""
}

func normalizeName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = multiSpaceRe.ReplaceAllString(s, " ")
	return s
}

// exactStationNameMatch reports whether two station names match after case/whitespace normalization.
func exactStationNameMatch(a, b string) bool {
	na := normalizeName(a)
	nb := normalizeName(b)
	return na != "" && na == nb
}

// sameTitle reports whether two sampled titles represent the same track text.
func sameTitle(a, b string) bool {
	return strings.EqualFold(cleanWhitespace(a), cleanWhitespace(b))
}

// validateMetaURL normalizes spaces to %20 and validates that the URL satisfies FusionBeat V3
// META ID / URL constraints (http/https, max 255 ASCII chars, no credentials, no fragment, no backslash).
func validateMetaURL(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}
	s = strings.ReplaceAll(s, " ", "%20")
	if !strings.HasPrefix(s, "http://") && !strings.HasPrefix(s, "https://") {
		return "", false
	}
	if len(s) > playlist.MaxMetaSourceBytes {
		return "", false
	}
	parsed, err := url.Parse(s)
	if err != nil || parsed.Hostname() == "" || parsed.User != nil || parsed.Fragment != "" {
		return "", false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 || c >= 0x7f || c == '\\' || c == '#' {
			return "", false
		}
	}
	issues := playlist.ValidateStation(0, radio.Station{
		Name:       "check",
		URL:        "https://example.org/stream",
		MetaSource: s,
	})
	for _, it := range issues {
		if it.Field == "metaSource" && it.Severity == playlist.SeverityError {
			return "", false
		}
	}
	return s, true
}

// validateStreamURL normalizes spaces to %20 and verifies the stream URL satisfies FusionBeat V3 rules.
func validateStreamURL(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}
	s = strings.ReplaceAll(s, " ", "%20")
	for _, it := range playlist.ValidateStation(0, radio.Station{
		Name: "check",
		URL:  s,
	}) {
		if it.Field == "url" && it.Severity == playlist.SeverityError {
			return "", false
		}
	}
	return s, true
}
