package playlist

import (
	"encoding/csv"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"webradio-station-manager/internal/radio"
)

const (
	// SchemaHeaderV3 is the FusionBeat V3 tab-separated playlist header.
	SchemaHeaderV3 = "#FUSIONBEAT_PLAYLIST_V3"
	// SchemaHeaderV2 is the legacy compatible 5-column header.
	SchemaHeaderV2 = "#FUSIONBEAT_PLAYLIST_V2"

	// MaxStations matches the firmware playlist row limit.
	MaxStations = 512
	// MaxFavorites matches firmware app::FavoritesStore::kMaximumFavorites.
	MaxFavorites = 96
	// MaxNameBytes matches net::Station::name capacity (96 bytes including NUL).
	MaxNameBytes = 95
	// MaxURLBytes matches net::Station::url capacity (256 bytes including NUL).
	MaxURLBytes = 255
	// MaxGenreBytes matches net::Station::kGenreCapacity (16 bytes including NUL).
	MaxGenreBytes = 15
	// MaxMetaSourceBytes matches net::Station::metadata_source capacity (256 bytes including NUL).
	MaxMetaSourceBytes = 255
	// MaxMyOnlineRadioIDDigits is the maximum length of a numeric MyOnlineRadio ID.
	MaxMyOnlineRadioIDDigits = 9
	// MinLearnedGainTenthsDB matches firmware loudness profile lower bound (-15.0 dB).
	MinLearnedGainTenthsDB = -150
	// MaxLearnedGainTenthsDB matches firmware loudness profile upper bound (+6.0 dB).
	MaxLearnedGainTenthsDB = 60
	// MaxGainFieldBytes matches firmware gain column buffer length limit (< 16).
	MaxGainFieldBytes = 15
	// MaxExtraFields matches FusionBeat Station Manager's limit of preserved extension columns.
	MaxExtraFields = 10
)

// EqualizerGenres lists the stable English EQ genre codes accepted by FusionBeat.
var EqualizerGenres = []string{
	"Custom",
	"Pop",
	"Blues",
	"Rock",
	"Metal",
	"Jazz",
	"Country",
	"Reggae",
	"Swing",
	"Voice",
	"Soul",
	"DrumAndBass",
	"Techno",
	"Disco",
}

// ValidationSeverity indicates whether an issue blocks serialization/export.
type ValidationSeverity string

const (
	SeverityError   ValidationSeverity = "error"
	SeverityWarning ValidationSeverity = "warning"
)

// ValidationIssue describes a single validation error or warning.
type ValidationIssue struct {
	Row      int                `json:"row"`            // 0-based station index, or -1 for file/header level
	Line     int                `json:"line,omitempty"` // 1-based source line number when parsed from text
	Field    string             `json:"field"`          // "row", "name", "url", "favorite", "genre", "metaSource", "learnedGainTenthsDb"
	Severity ValidationSeverity `json:"severity"`
	Code     string             `json:"code"`
	Message  string             `json:"message"`
}

// ParseResult contains the parsed stations and any validation issues discovered.
type ParseResult struct {
	Stations     []radio.Station   `json:"stations"`
	HasV3Header  bool              `json:"hasV3Header"`
	SchemaHeader string            `json:"schemaHeader,omitempty"`
	Issues       []ValidationIssue `json:"issues"`
	Valid        bool              `json:"valid"`
	RowCount     int               `json:"rowCount"`
}

// ValidationError is returned by Serialize when one or more stations fail validation.
type ValidationError struct {
	Issues []ValidationIssue
}

func (e *ValidationError) Error() string {
	errs := 0
	var first string
	for _, issue := range e.Issues {
		if issue.Severity == SeverityError {
			if first == "" {
				first = issue.Message
			}
			errs++
		}
	}
	if errs == 0 {
		return "validation failed"
	}
	if errs == 1 {
		return fmt.Sprintf("validation failed: %s", first)
	}
	return fmt.Sprintf("validation failed with %d errors (first: %s)", errs, first)
}

// MergeStrategy controls how duplicate stream URLs are handled during Merge.
type MergeStrategy string

const (
	// MergeSkip keeps the existing station untouched and skips the duplicate.
	MergeSkip MergeStrategy = "skip"
	// MergeFill keeps the existing station and fills only empty Genre/MetaSource fields (and ORs Favorite).
	MergeFill MergeStrategy = "fill"
	// MergeReplace replaces the existing station entry with the incoming one.
	MergeReplace MergeStrategy = "replace"
)

// DuplicateInfo describes a duplicate detected during Merge.
type DuplicateInfo struct {
	IncomingIndex int    `json:"incomingIndex"`
	ExistingIndex int    `json:"existingIndex"`
	Name          string `json:"name"`
	URL           string `json:"url"`
	Action        string `json:"action"` // "skipped" or "updated"
}

// MergeResult contains the merged list and summary counts.
type MergeResult struct {
	Stations   []radio.Station `json:"stations"`
	Added      int             `json:"added"`
	Skipped    int             `json:"skipped"`
	Updated    int             `json:"updated"`
	Duplicates []DuplicateInfo `json:"duplicates"`
}

// CanonicalGenre returns the canonical EQ genre code matching genre case-insensitively.
// Empty string is valid and returns ("", true).
func CanonicalGenre(genre string) (string, bool) {
	if genre == "" {
		return "", true
	}
	for _, g := range EqualizerGenres {
		if strings.EqualFold(genre, g) {
			return g, true
		}
	}
	return "", false
}

// ValidateStation validates a single FusionBeat V3 5-column station entry.
func ValidateStation(row int, s radio.Station) []ValidationIssue {
	var issues []ValidationIssue
	issues = append(issues, validateName(row, 0, s.Name)...)
	issues = append(issues, validateURL(row, 0, "url", s.URL, true)...)
	issues = append(issues, validateGenre(row, 0, s.Genre)...)
	issues = append(issues, validateMetaSource(row, 0, s.MetaSource)...)
	issues = append(issues, validateLearnedGain(row, 0, s.LearnedGainTenthsDB)...)
	return issues
}

// ValidateStations validates an entire station list including the max-row limit.
func ValidateStations(stations []radio.Station) ([]ValidationIssue, bool) {
	issues := make([]ValidationIssue, 0)
	if len(stations) > MaxStations {
		issues = append(issues, ValidationIssue{
			Row:      -1,
			Field:    "row",
			Severity: SeverityError,
			Code:     "too_many_stations",
			Message:  fmt.Sprintf("Playlist can contain at most %d stations (current: %d).", MaxStations, len(stations)),
		})
	}
	for i, st := range stations {
		issues = append(issues, ValidateStation(i, st)...)
	}
	issues = append(issues, validateFavoriteLimit(stations)...)
	return issues, !hasErrors(issues)
}

// Parse parses a FusionBeat V3 (or compatible V2/legacy) tab-separated playlist.
func Parse(raw string) (ParseResult, error) {
	if !utf8.ValidString(raw) {
		return ParseResult{}, fmt.Errorf("file is not valid UTF-8 text")
	}

	result := ParseResult{
		Stations: make([]radio.Station, 0),
		Issues:   make([]ValidationIssue, 0),
	}

	// Normalize CRLF and lone CR to LF for reliable line iteration.
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	lines := strings.Split(normalized, "\n")

	delim := detectDelimiter(lines)
	isDeclaredSchema := result.HasV3Header || hasDeclaredSchema(lines)

	for idx, rawLine := range lines {
		lineNum := idx + 1
		line := strings.TrimPrefix(rawLine, "\xef\xbb\xbf")
		if line == "" {
			continue
		}

		if strings.HasPrefix(line, "#") {
			if hasControlCharsExceptTab(line) {
				result.Issues = append(result.Issues, ValidationIssue{
					Row:      -1,
					Line:     lineNum,
					Field:    "row",
					Severity: SeverityError,
					Code:     "comment_control_chars",
					Message:  fmt.Sprintf("Line %d: control character in comment line.", lineNum),
				})
				continue
			}
			if line == SchemaHeaderV3 || line == SchemaHeaderV2 {
				if len(result.Stations) > 0 {
					result.Issues = append(result.Issues, ValidationIssue{
						Row:      -1,
						Line:     lineNum,
						Field:    "row",
						Severity: SeverityError,
						Code:     "schema_not_header",
						Message:  fmt.Sprintf("Line %d: %s header must appear before station rows.", lineNum, line),
					})
					continue
				}
				result.SchemaHeader = line
				if line == SchemaHeaderV3 {
					result.HasV3Header = true
				}
			}
			continue
		}

		rowIndex := len(result.Stations)
		cols := splitPlaylistRow(line, delim)
		if len(cols) < 2 {
			result.Issues = append(result.Issues, ValidationIssue{
				Row:      rowIndex,
				Line:     lineNum,
				Field:    "row",
				Severity: SeverityError,
				Code:     "too_few_columns",
				Message:  fmt.Sprintf("Line %d: at least 2 columns are required (Name, URL).", lineNum),
			})
			result.Stations = append(result.Stations, radio.Station{Name: cols[0]})
			continue
		}

		// Skip optional CSV/TSV header row when no stations have been parsed yet.
		if len(result.Stations) == 0 && !looksLikeStreamURL(cols[1]) {
			firstLower := strings.ToLower(strings.TrimSpace(cols[0]))
			if firstLower == "name" || firstLower == "station" || firstLower == "station name" {
				continue
			}
		}

		// Control character check across the row fields (already split).
		for _, c := range cols {
			if hasControlChars(c) {
				result.Issues = append(result.Issues, ValidationIssue{
					Row:      rowIndex,
					Line:     lineNum,
					Field:    "row",
					Severity: SeverityError,
					Code:     "control_chars",
					Message:  fmt.Sprintf("Line %d: forbidden control character in row.", lineNum),
				})
				break
			}
		}

		station := radio.Station{
			Name: cols[0],
			URL:  cols[1],
		}
		if delim != '\t' {
			station.Name = strings.TrimSpace(station.Name)
			station.URL = strings.TrimSpace(station.URL)
		}

		result.Issues = append(result.Issues, validateName(rowIndex, lineNum, station.Name)...)
		result.Issues = append(result.Issues, validateURL(rowIndex, lineNum, "url", station.URL, true)...)

		hasSchema := result.SchemaHeader != ""
		if len(cols) >= 3 {
			favRaw := strings.TrimSpace(cols[2])
			switch favRaw {
			case "1":
				station.Favorite = true
			case "0":
				station.Favorite = false
			case "":
				if result.HasV3Header {
					result.Issues = append(result.Issues, ValidationIssue{
						Row:      rowIndex,
						Line:     lineNum,
						Field:    "favorite",
						Severity: SeverityError,
						Code:     "invalid_favorite",
						Message:  fmt.Sprintf("Line %d: Favorite field must be '0' or '1'.", lineNum),
					})
				}
			default:
				if hasSchema || isDeclaredSchema {
					result.Issues = append(result.Issues, ValidationIssue{
						Row:      rowIndex,
						Line:     lineNum,
						Field:    "favorite",
						Severity: SeverityError,
						Code:     "invalid_favorite",
						Message:  fmt.Sprintf("Line %d: invalid Favorite value (%q); only '0' or '1' is allowed.", lineNum, favRaw),
					})
				} else {
					// Headerless foreign CSV/TSV: match Python's tolerant behavior with a warning.
					station.Favorite = false
					result.Issues = append(result.Issues, ValidationIssue{
						Row:      rowIndex,
						Line:     lineNum,
						Field:    "favorite",
						Severity: SeverityWarning,
						Code:     "headerless_favorite_ignored",
						Message:  fmt.Sprintf("Line %d: headerless column 3 (%q) treated as non-favorite ('0').", lineNum, favRaw),
					})
				}
			}
		} else if result.HasV3Header {
			result.Issues = append(result.Issues, ValidationIssue{
				Row:      rowIndex,
				Line:     lineNum,
				Field:    "favorite",
				Severity: SeverityError,
				Code:     "missing_favorite_column",
				Message:  fmt.Sprintf("Line %d: column 3 (Favorite) is required in FusionBeat V3 format.", lineNum),
			})
		}

		if len(cols) >= 4 {
			genreRaw := cols[3]
			if delim != '\t' {
				genreRaw = strings.TrimSpace(genreRaw)
			}
			genreIssues := validateGenre(rowIndex, lineNum, genreRaw)
			if len(genreIssues) == 0 {
				canonical, _ := CanonicalGenre(genreRaw)
				station.Genre = canonical
			} else {
				station.Genre = genreRaw
				result.Issues = append(result.Issues, genreIssues...)
			}
		}

		if len(cols) >= 5 {
			metaRaw := cols[4]
			if delim != '\t' {
				metaRaw = strings.TrimSpace(metaRaw)
			}
			station.MetaSource = metaRaw
			result.Issues = append(result.Issues, validateMetaSource(rowIndex, lineNum, station.MetaSource)...)
		}

		extraStart := 5
		if len(cols) >= 6 && result.HasV3Header {
			extraStart = 6
			gainRaw := cols[5]
			if delim != '\t' {
				gainRaw = strings.TrimSpace(gainRaw)
			}
			if gainRaw != "" {
				tenths, gainIssue := parseLearnedGain(rowIndex, lineNum, gainRaw)
				if gainIssue != nil {
					result.Issues = append(result.Issues, *gainIssue)
				} else {
					station.LearnedGainTenthsDB = &tenths
				}
			}
		}

		if len(cols) > extraStart {
			extras := cols[extraStart:]
			if len(extras) > MaxExtraFields {
				result.Issues = append(result.Issues, ValidationIssue{
					Row:      rowIndex,
					Line:     lineNum,
					Field:    "row",
					Severity: SeverityWarning,
					Code:     "extra_columns_ignored",
					Message:  fmt.Sprintf("Line %d: %d extra column(s) beyond the %d preserved extension fields ignored.", lineNum, len(extras)-MaxExtraFields, MaxExtraFields),
				})
				extras = extras[:MaxExtraFields]
			}
			hasNonEmpty := false
			copied := make([]string, len(extras))
			for i, val := range extras {
				if delim != '\t' {
					val = strings.TrimSpace(val)
				}
				copied[i] = val
				if val != "" {
					hasNonEmpty = true
				}
			}
			if hasNonEmpty {
				station.ExtraFields = copied
			}
		}

		result.Stations = append(result.Stations, station)
	}

	if len(result.Stations) > MaxStations {
		result.Issues = append(result.Issues, ValidationIssue{
			Row:      -1,
			Field:    "row",
			Severity: SeverityError,
			Code:     "too_many_stations",
			Message:  fmt.Sprintf("Playlist can contain at most %d stations (current: %d).", MaxStations, len(result.Stations)),
		})
	}
	result.Issues = append(result.Issues, validateFavoriteLimit(result.Stations)...)

	result.RowCount = len(result.Stations)
	result.Valid = !hasErrors(result.Issues)
	return result, nil
}

// Serialize validates stations and formats them as a FusionBeat V3
// tab-separated file prefixed with #FUSIONBEAT_PLAYLIST_V3.
// Entries without LearnedGainTenthsDB emit exactly 5 columns; entries with a
// LearnedGainTenthsDB value preserve it as the optional 6th column (%+.1f dB).
func Serialize(stations []radio.Station) (string, error) {
	issues, ok := ValidateStations(stations)
	if !ok {
		return "", &ValidationError{Issues: issues}
	}

	var b strings.Builder
	b.WriteString(SchemaHeaderV3)
	b.WriteByte('\n')

	for _, st := range stations {
		fav := "0"
		if st.Favorite {
			fav = "1"
		}
		genre, _ := CanonicalGenre(st.Genre)
		b.WriteString(st.Name)
		b.WriteByte('\t')
		b.WriteString(st.URL)
		b.WriteByte('\t')
		b.WriteString(fav)
		b.WriteByte('\t')
		b.WriteString(genre)
		b.WriteByte('\t')
		b.WriteString(st.MetaSource)
		if st.LearnedGainTenthsDB != nil || len(st.ExtraFields) > 0 {
			b.WriteByte('\t')
			if st.LearnedGainTenthsDB != nil {
				b.WriteString(fmt.Sprintf("%+.1f", float64(*st.LearnedGainTenthsDB)/10.0))
			}
			for i, val := range st.ExtraFields {
				if i >= MaxExtraFields {
					break
				}
				b.WriteByte('\t')
				clean := strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(val, "\t", " "), "\r", " "), "\n", " ")
				b.WriteString(clean)
			}
		}
		b.WriteByte('\n')
	}

	return b.String(), nil
}

func hasDeclaredSchema(lines []string) bool {
	for _, raw := range lines {
		line := strings.TrimSpace(strings.TrimPrefix(raw, "\xef\xbb\xbf"))
		if line == SchemaHeaderV3 || line == SchemaHeaderV2 {
			return true
		}
	}
	return false
}

func detectDelimiter(lines []string) rune {
	declared := hasDeclaredSchema(lines)
	sampleCount := 0
	counts := map[rune]int{'\t': 0, ';': 0, ',': 0}
	for _, raw := range lines {
		line := strings.TrimPrefix(raw, "\xef\xbb\xbf")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if declared && strings.ContainsRune(line, '\t') {
			return '\t'
		}
		counts['\t'] += strings.Count(line, "\t")
		counts[';'] += strings.Count(line, ";")
		counts[','] += strings.Count(line, ",")
		sampleCount++
		if sampleCount >= 20 {
			break
		}
	}
	if declared && counts['\t'] > 0 {
		return '\t'
	}
	best := '\t'
	bestCount := counts['\t']
	for _, cand := range []rune{';', ','} {
		if counts[cand] > bestCount {
			best = cand
			bestCount = counts[cand]
		}
	}
	return best
}

func splitPlaylistRow(line string, delim rune) []string {
	if delim == '\t' {
		return strings.Split(line, "\t")
	}
	r := csv.NewReader(strings.NewReader(line))
	r.Comma = delim
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	cols, err := r.Read()
	if err != nil {
		return strings.Split(line, string(delim))
	}
	return cols
}

func looksLikeStreamURL(val string) bool {
	lower := strings.ToLower(strings.TrimSpace(val))
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}

// Merge combines existing and incoming stations using normalized stream URLs
// (lowercased scheme + host, preserved path/query) to detect duplicates.
func Merge(existing, incoming []radio.Station, strategy MergeStrategy) MergeResult {
	if strategy != MergeFill && strategy != MergeReplace {
		strategy = MergeSkip
	}

	out := make([]radio.Station, len(existing))
	copy(out, existing)

	indexByKey := make(map[string]int, len(out))
	for i, st := range out {
		key := normalizeStationKey(st.URL)
		if key != "" {
			if _, exists := indexByKey[key]; !exists {
				indexByKey[key] = i
			}
		}
	}

	res := MergeResult{
		Duplicates: make([]DuplicateInfo, 0),
	}

	for inIdx, st := range incoming {
		key := normalizeStationKey(st.URL)
		existingIdx, dup := indexByKey[key]
		if !dup || key == "" {
			if key != "" {
				indexByKey[key] = len(out)
			}
			out = append(out, st)
			res.Added++
			continue
		}

		switch strategy {
		case MergeFill:
			changed := false
			cur := out[existingIdx]
			if cur.Genre == "" && st.Genre != "" {
				cur.Genre = st.Genre
				changed = true
			}
			if cur.MetaSource == "" && st.MetaSource != "" {
				cur.MetaSource = st.MetaSource
				changed = true
			}
			if !cur.Favorite && st.Favorite {
				cur.Favorite = true
				changed = true
			}
			if cur.LearnedGainTenthsDB == nil && st.LearnedGainTenthsDB != nil {
				v := *st.LearnedGainTenthsDB
				cur.LearnedGainTenthsDB = &v
				changed = true
			}
			if changed {
				out[existingIdx] = cur
				res.Updated++
				res.Duplicates = append(res.Duplicates, DuplicateInfo{
					IncomingIndex: inIdx,
					ExistingIndex: existingIdx,
					Name:          st.Name,
					URL:           st.URL,
					Action:        "updated",
				})
			} else {
				res.Skipped++
				res.Duplicates = append(res.Duplicates, DuplicateInfo{
					IncomingIndex: inIdx,
					ExistingIndex: existingIdx,
					Name:          st.Name,
					URL:           st.URL,
					Action:        "skipped",
				})
			}
		case MergeReplace:
			out[existingIdx] = st
			res.Updated++
			res.Duplicates = append(res.Duplicates, DuplicateInfo{
				IncomingIndex: inIdx,
				ExistingIndex: existingIdx,
				Name:          st.Name,
				URL:           st.URL,
				Action:        "updated",
			})
		default:
			res.Skipped++
			res.Duplicates = append(res.Duplicates, DuplicateInfo{
				IncomingIndex: inIdx,
				ExistingIndex: existingIdx,
				Name:          st.Name,
				URL:           st.URL,
				Action:        "skipped",
			})
		}
	}

	res.Stations = out
	return res
}

func validateName(row, line int, name string) []ValidationIssue {
	var issues []ValidationIssue
	if strings.TrimSpace(name) == "" {
		issues = append(issues, issue(row, line, "name", SeverityError, "name_required", "Station name is required."))
		return issues
	}
	if strings.Contains(name, "\t") || hasControlChars(name) {
		issues = append(issues, issue(row, line, "name", SeverityError, "name_control_chars", "Station name must not contain tabs or control characters."))
	}
	if len(name) > MaxNameBytes {
		issues = append(issues, issue(row, line, "name", SeverityError, "name_too_long", fmt.Sprintf("Station name is too long (%d bytes, max %d).", len(name), MaxNameBytes)))
	}
	return issues
}

func validateGenre(row, line int, genre string) []ValidationIssue {
	if genre == "" {
		return nil
	}
	if len(genre) > MaxGenreBytes {
		return []ValidationIssue{
			issue(row, line, "genre", SeverityError, "genre_too_long", fmt.Sprintf("Genre code is too long (%d bytes, max %d).", len(genre), MaxGenreBytes)),
		}
	}
	if _, ok := CanonicalGenre(genre); !ok {
		return []ValidationIssue{
			issue(row, line, "genre", SeverityError, "genre_invalid", fmt.Sprintf("Unknown EQ genre: %q. Allowed: %s.", genre, strings.Join(EqualizerGenres, ", "))),
		}
	}
	return nil
}

func validateMetaSource(row, line int, value string) []ValidationIssue {
	if value == "" {
		return nil
	}
	if len(value) > MaxMetaSourceBytes {
		return []ValidationIssue{
			issue(row, line, "metaSource", SeverityError, "meta_too_long", fmt.Sprintf("META ID / URL is too long (%d characters, max %d).", len(value), MaxMetaSourceBytes)),
		}
	}
	if isAllASCIIDigits(value) {
		if len(value) > MaxMyOnlineRadioIDDigits {
			return []ValidationIssue{
				issue(row, line, "metaSource", SeverityError, "meta_id_too_long", fmt.Sprintf("MyOnlineRadio ID can be at most %d digits.", MaxMyOnlineRadioIDDigits)),
			}
		}
		return nil
	}
	if !strings.HasPrefix(value, "http://") && !strings.HasPrefix(value, "https://") {
		return []ValidationIssue{
			issue(row, line, "metaSource", SeverityError, "meta_invalid_format", "META ID / URL must be empty, a 1-9 digit ID, or an http:// / https:// URL."),
		}
	}
	return validateURL(row, line, "metaSource", value, false)
}

func validateURL(row, line int, field, value string, isStream bool) []ValidationIssue {
	label := "META URL"
	if isStream {
		label = "Stream URL"
	}

	if value == "" {
		if isStream {
			return []ValidationIssue{issue(row, line, field, SeverityError, "url_required", "Stream URL is required.")}
		}
		return nil
	}

	if len(value) > MaxURLBytes {
		return []ValidationIssue{
			issue(row, line, field, SeverityError, "url_too_long", fmt.Sprintf("%s is too long (%d characters, max %d ASCII characters).", label, len(value), MaxURLBytes)),
		}
	}

	var schemeLen int
	switch {
	case strings.HasPrefix(value, "https://"):
		schemeLen = 8
	case strings.HasPrefix(value, "http://"):
		schemeLen = 7
	default:
		return []ValidationIssue{
			issue(row, line, field, SeverityError, "url_scheme", fmt.Sprintf("%s must start with http:// or https://.", label)),
		}
	}

	if len(value) == schemeLen {
		return []ValidationIssue{
			issue(row, line, field, SeverityError, "url_missing_host", fmt.Sprintf("%s is missing a hostname.", label)),
		}
	}

	first := value[schemeLen]
	if first == '/' || first == ':' || first == '?' || first == '#' || first == '@' {
		return []ValidationIssue{
			issue(row, line, field, SeverityError, "url_invalid_host", fmt.Sprintf("%s starts with an invalid hostname.", label)),
		}
	}

	var issues []ValidationIssue
	hasSpace := false
	hasNonASCII := false
	hasControl := false
	hasFragment := false
	hasBackslash := false
	hasCredentials := false
	inAuthority := true

	for i := schemeLen; i < len(value); i++ {
		c := value[i]
		if c == '/' || c == '?' {
			inAuthority = false
		}
		switch {
		case c == ' ':
			hasSpace = true
		case c == '#':
			hasFragment = true
		case c == '\\':
			hasBackslash = true
		case inAuthority && c == '@':
			hasCredentials = true
		case c < 0x20 || c == 0x7f:
			hasControl = true
		case c >= 0x80:
			hasNonASCII = true
		}
	}

	if hasSpace {
		issues = append(issues, issue(row, line, field, SeverityError, "url_space", fmt.Sprintf("%s must not contain spaces; use %%20 encoding.", label)))
	}
	if hasNonASCII {
		issues = append(issues, issue(row, line, field, SeverityError, "url_non_ascii", fmt.Sprintf("%s must contain only ASCII characters.", label)))
	}
	if hasControl {
		issues = append(issues, issue(row, line, field, SeverityError, "url_control_chars", fmt.Sprintf("%s must not contain control characters.", label)))
	}
	if hasFragment {
		issues = append(issues, issue(row, line, field, SeverityError, "url_fragment", fmt.Sprintf("%s must not contain a '#' fragment.", label)))
	}
	if hasBackslash {
		issues = append(issues, issue(row, line, field, SeverityError, "url_backslash", fmt.Sprintf("%s must not contain a '\\' character.", label)))
	}
	if hasCredentials {
		issues = append(issues, issue(row, line, field, SeverityError, "url_credentials", fmt.Sprintf("%s must not contain credentials (user:pass@).", label)))
	}

	if len(issues) == 0 {
		parsed, err := url.Parse(value)
		if err != nil || parsed.Hostname() == "" {
			issues = append(issues, issue(row, line, field, SeverityError, "url_parse", fmt.Sprintf("%s is not a valid URL.", label)))
		} else if portStr := parsed.Port(); portStr != "" {
			port, err := strconv.Atoi(portStr)
			if err != nil || port < 1 || port > 65535 {
				issues = append(issues, issue(row, line, field, SeverityError, "url_invalid_port", fmt.Sprintf("%s contains an invalid port number (%s).", label, portStr)))
			}
		}
	}

	return issues
}

func validateFavoriteLimit(stations []radio.Station) []ValidationIssue {
	seen := make(map[string]struct{})
	for _, st := range stations {
		if st.Favorite && st.URL != "" {
			seen[st.URL] = struct{}{}
		}
	}
	if len(seen) <= MaxFavorites {
		return nil
	}
	return []ValidationIssue{
		issue(-1, 0, "favorite", SeverityError, "too_many_favorites",
			fmt.Sprintf("At most %d unique favorite stations are allowed (current: %d).", MaxFavorites, len(seen))),
	}
}

func validateLearnedGain(row, line int, tenths *int16) []ValidationIssue {
	if tenths == nil {
		return nil
	}
	if *tenths < MinLearnedGainTenthsDB || *tenths > MaxLearnedGainTenthsDB {
		return []ValidationIssue{
			issue(row, line, "learnedGainTenthsDb", SeverityError, "gain_out_of_range",
				fmt.Sprintf("Learned gain (%.1f dB) is out of range (-15.0 .. +6.0 dB).", float64(*tenths)/10.0)),
		}
	}
	return nil
}

func parseLearnedGain(row, line int, raw string) (int16, *ValidationIssue) {
	if len(raw) > MaxGainFieldBytes {
		it := issue(row, line, "learnedGainTenthsDb", SeverityError, "gain_invalid",
			fmt.Sprintf("Line %d: learned gain value is too long (%q).", line, raw))
		return 0, &it
	}
	if strings.TrimSpace(raw) != raw {
		it := issue(row, line, "learnedGainTenthsDb", SeverityError, "gain_invalid",
			fmt.Sprintf("Line %d: invalid learned gain value (%q).", line, raw))
		return 0, &it
	}
	parsed, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) {
		it := issue(row, line, "learnedGainTenthsDb", SeverityError, "gain_invalid",
			fmt.Sprintf("Line %d: invalid learned gain value (%q).", line, raw))
		return 0, &it
	}
	tenths := math.Round(parsed * 10.0)
	if tenths < MinLearnedGainTenthsDB || tenths > MaxLearnedGainTenthsDB {
		it := issue(row, line, "learnedGainTenthsDb", SeverityError, "gain_out_of_range",
			fmt.Sprintf("Line %d: learned gain (%s dB) is out of range (-15.0 .. +6.0 dB).", line, raw))
		return 0, &it
	}
	return int16(tenths), nil
}

func normalizeStationKey(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return trimmed
	}
	parsed.Scheme = strings.ToLower(parsed.Scheme)
	parsed.Host = strings.ToLower(parsed.Host)
	return parsed.String()
}

func isAllASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func hasControlChars(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func hasControlCharsExceptTab(s string) bool {
	for i := 0; i < len(s); i++ {
		if (s[i] < 0x20 && s[i] != '\t') || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func hasErrors(issues []ValidationIssue) bool {
	for _, it := range issues {
		if it.Severity == SeverityError {
			return true
		}
	}
	return false
}

func issue(row, line int, field string, sev ValidationSeverity, code, msg string) ValidationIssue {
	return ValidationIssue{
		Row:      row,
		Line:     line,
		Field:    field,
		Severity: sev,
		Code:     code,
		Message:  msg,
	}
}
