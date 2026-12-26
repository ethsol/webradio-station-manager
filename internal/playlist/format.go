package playlist

import (
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"fusionbeat-web-manager/internal/radio"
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
			Message:  fmt.Sprintf("A lista legfeljebb %d állomást tartalmazhat (jelenleg: %d).", MaxStations, len(stations)),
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
		return ParseResult{}, fmt.Errorf("a fájl nem érvényes UTF-8 kódolású szöveg")
	}

	result := ParseResult{
		Stations: make([]radio.Station, 0),
		Issues:   make([]ValidationIssue, 0),
	}

	// Normalize CRLF and lone CR to LF for reliable line iteration.
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	lines := strings.Split(normalized, "\n")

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
					Message:  fmt.Sprintf("%d. sor: vezérlőkarakter a megjegyzéssorban.", lineNum),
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
						Message:  fmt.Sprintf("%d. sor: a %s fejlécnek az állomások előtt kell szerepelnie.", lineNum, line),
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
		cols := strings.Split(line, "\t")
		if len(cols) < 2 {
			result.Issues = append(result.Issues, ValidationIssue{
				Row:      rowIndex,
				Line:     lineNum,
				Field:    "row",
				Severity: SeverityError,
				Code:     "too_few_columns",
				Message:  fmt.Sprintf("%d. sor: legalább 2 tabulátorral elválasztott oszlop szükséges (Név, URL).", lineNum),
			})
			result.Stations = append(result.Stations, radio.Station{Name: cols[0]})
			continue
		}

		// Control character check across the row fields (already split on \t).
		for _, c := range cols {
			if hasControlChars(c) {
				result.Issues = append(result.Issues, ValidationIssue{
					Row:      rowIndex,
					Line:     lineNum,
					Field:    "row",
					Severity: SeverityError,
					Code:     "control_chars",
					Message:  fmt.Sprintf("%d. sor: tiltott vezérlőkarakter a sorban.", lineNum),
				})
				break
			}
		}

		station := radio.Station{
			Name: cols[0],
			URL:  cols[1],
		}

		result.Issues = append(result.Issues, validateName(rowIndex, lineNum, station.Name)...)
		result.Issues = append(result.Issues, validateURL(rowIndex, lineNum, "url", station.URL, true)...)

		if len(cols) >= 3 {
			favRaw := cols[2]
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
						Message:  fmt.Sprintf("%d. sor: a Kedvenc mező értéke csak '0' vagy '1' lehet.", lineNum),
					})
				}
			default:
				result.Issues = append(result.Issues, ValidationIssue{
					Row:      rowIndex,
					Line:     lineNum,
					Field:    "favorite",
					Severity: SeverityError,
					Code:     "invalid_favorite",
					Message:  fmt.Sprintf("%d. sor: érvénytelen Kedvenc érték (%q); csak '0' vagy '1' engedélyezett.", lineNum, favRaw),
				})
			}
		} else if result.HasV3Header {
			result.Issues = append(result.Issues, ValidationIssue{
				Row:      rowIndex,
				Line:     lineNum,
				Field:    "favorite",
				Severity: SeverityError,
				Code:     "missing_favorite_column",
				Message:  fmt.Sprintf("%d. sor: FusionBeat V3 formátumban a 3. (Kedvenc) oszlop kötelező.", lineNum),
			})
		}

		if len(cols) >= 4 {
			genreRaw := cols[3]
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
			station.MetaSource = cols[4]
			result.Issues = append(result.Issues, validateMetaSource(rowIndex, lineNum, station.MetaSource)...)
		}

		extraStart := 5
		if len(cols) >= 6 && result.HasV3Header {
			extraStart = 6
			gainRaw := cols[5]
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
			hasExtraData := false
			for _, extra := range cols[extraStart:] {
				if extra != "" {
					hasExtraData = true
					break
				}
			}
			if hasExtraData {
				result.Issues = append(result.Issues, ValidationIssue{
					Row:      rowIndex,
					Line:     lineNum,
					Field:    "row",
					Severity: SeverityWarning,
					Code:     "extra_columns_ignored",
					Message:  fmt.Sprintf("%d. sor: a %d. oszlopon túli (%d db) extra mező figyelmen kívül marad.", lineNum, extraStart, len(cols)-extraStart),
				})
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
			Message:  fmt.Sprintf("A lista legfeljebb %d állomást tartalmazhat (jelenleg: %d).", MaxStations, len(result.Stations)),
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
		if st.LearnedGainTenthsDB != nil {
			b.WriteByte('\t')
			b.WriteString(fmt.Sprintf("%+.1f", float64(*st.LearnedGainTenthsDB)/10.0))
		}
		b.WriteByte('\n')
	}

	return b.String(), nil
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
		issues = append(issues, issue(row, line, "name", SeverityError, "name_required", "Az állomás neve kötelező."))
		return issues
	}
	if strings.Contains(name, "\t") || hasControlChars(name) {
		issues = append(issues, issue(row, line, "name", SeverityError, "name_control_chars", "Az állomás neve nem tartalmazhat tabulátort vagy vezérlőkaraktert."))
	}
	if len(name) > MaxNameBytes {
		issues = append(issues, issue(row, line, "name", SeverityError, "name_too_long", fmt.Sprintf("Az állomás neve túl hosszú (%d bájt, max. %d).", len(name), MaxNameBytes)))
	}
	return issues
}

func validateGenre(row, line int, genre string) []ValidationIssue {
	if genre == "" {
		return nil
	}
	if len(genre) > MaxGenreBytes {
		return []ValidationIssue{
			issue(row, line, "genre", SeverityError, "genre_too_long", fmt.Sprintf("A műfaj kód túl hosszú (%d bájt, max. %d).", len(genre), MaxGenreBytes)),
		}
	}
	if _, ok := CanonicalGenre(genre); !ok {
		return []ValidationIssue{
			issue(row, line, "genre", SeverityError, "genre_invalid", fmt.Sprintf("Ismeretlen EQ műfaj: %q. Engedélyezett: %s.", genre, strings.Join(EqualizerGenres, ", "))),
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
			issue(row, line, "metaSource", SeverityError, "meta_too_long", fmt.Sprintf("A META ID / URL túl hosszú (%d karakter, max. %d).", len(value), MaxMetaSourceBytes)),
		}
	}
	if isAllASCIIDigits(value) {
		if len(value) > MaxMyOnlineRadioIDDigits {
			return []ValidationIssue{
				issue(row, line, "metaSource", SeverityError, "meta_id_too_long", fmt.Sprintf("A MyOnlineRadio ID legfeljebb %d számjegy lehet.", MaxMyOnlineRadioIDDigits)),
			}
		}
		return nil
	}
	if !strings.HasPrefix(value, "http://") && !strings.HasPrefix(value, "https://") {
		return []ValidationIssue{
			issue(row, line, "metaSource", SeverityError, "meta_invalid_format", "A META ID / URL csak üres, 1–9 számjegyű ID, vagy http:// / https:// URL lehet."),
		}
	}
	return validateURL(row, line, "metaSource", value, false)
}

func validateURL(row, line int, field, value string, isStream bool) []ValidationIssue {
	label := "A META URL"
	if isStream {
		label = "A stream URL"
	}

	if value == "" {
		if isStream {
			return []ValidationIssue{issue(row, line, field, SeverityError, "url_required", "A stream URL kötelező.")}
		}
		return nil
	}

	if len(value) > MaxURLBytes {
		return []ValidationIssue{
			issue(row, line, field, SeverityError, "url_too_long", fmt.Sprintf("%s túl hosszú (%d karakter, max. %d ASCII karakter).", label, len(value), MaxURLBytes)),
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
			issue(row, line, field, SeverityError, "url_scheme", fmt.Sprintf("%s csak http:// vagy https:// protokollal kezdődhet.", label)),
		}
	}

	if len(value) == schemeLen {
		return []ValidationIssue{
			issue(row, line, field, SeverityError, "url_missing_host", fmt.Sprintf("%s nem tartalmaz hosztnevet.", label)),
		}
	}

	first := value[schemeLen]
	if first == '/' || first == ':' || first == '?' || first == '#' || first == '@' {
		return []ValidationIssue{
			issue(row, line, field, SeverityError, "url_invalid_host", fmt.Sprintf("%s érvénytelen hosztnévvel kezdődik.", label)),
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
		issues = append(issues, issue(row, line, field, SeverityError, "url_space", fmt.Sprintf("%s nem tartalmazhat szóközt; használd a %%20 kódolást.", label)))
	}
	if hasNonASCII {
		issues = append(issues, issue(row, line, field, SeverityError, "url_non_ascii", fmt.Sprintf("%s kizárólag ASCII karaktereket tartalmazhat.", label)))
	}
	if hasControl {
		issues = append(issues, issue(row, line, field, SeverityError, "url_control_chars", fmt.Sprintf("%s nem tartalmazhat vezérlőkaraktert.", label)))
	}
	if hasFragment {
		issues = append(issues, issue(row, line, field, SeverityError, "url_fragment", fmt.Sprintf("%s nem tartalmazhat '#' fragment részt.", label)))
	}
	if hasBackslash {
		issues = append(issues, issue(row, line, field, SeverityError, "url_backslash", fmt.Sprintf("%s nem tartalmazhat '\\' karaktert.", label)))
	}
	if hasCredentials {
		issues = append(issues, issue(row, line, field, SeverityError, "url_credentials", fmt.Sprintf("%s nem tartalmazhat bejelentkezési adatokat (user:pass@).", label)))
	}

	if len(issues) == 0 {
		parsed, err := url.Parse(value)
		if err != nil || parsed.Hostname() == "" {
			issues = append(issues, issue(row, line, field, SeverityError, "url_parse", fmt.Sprintf("%s nem érvényes URL.", label)))
		} else if portStr := parsed.Port(); portStr != "" {
			port, err := strconv.Atoi(portStr)
			if err != nil || port < 1 || port > 65535 {
				issues = append(issues, issue(row, line, field, SeverityError, "url_invalid_port", fmt.Sprintf("%s érvénytelen portszámot tartalmaz (%s).", label, portStr)))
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
			fmt.Sprintf("Legfeljebb %d egyedi kedvenc állomás engedélyezett (jelenleg: %d).", MaxFavorites, len(seen))),
	}
}

func validateLearnedGain(row, line int, tenths *int16) []ValidationIssue {
	if tenths == nil {
		return nil
	}
	if *tenths < MinLearnedGainTenthsDB || *tenths > MaxLearnedGainTenthsDB {
		return []ValidationIssue{
			issue(row, line, "learnedGainTenthsDb", SeverityError, "gain_out_of_range",
				fmt.Sprintf("A tanult jelszint (%.1f dB) kívül esik a tartományon (-15.0 .. +6.0 dB).", float64(*tenths)/10.0)),
		}
	}
	return nil
}

func parseLearnedGain(row, line int, raw string) (int16, *ValidationIssue) {
	if len(raw) > MaxGainFieldBytes {
		it := issue(row, line, "learnedGainTenthsDb", SeverityError, "gain_invalid",
			fmt.Sprintf("%d. sor: túl hosszú jelszint-érték (%q).", line, raw))
		return 0, &it
	}
	if strings.TrimSpace(raw) != raw {
		it := issue(row, line, "learnedGainTenthsDb", SeverityError, "gain_invalid",
			fmt.Sprintf("%d. sor: érvénytelen jelszint-érték (%q).", line, raw))
		return 0, &it
	}
	parsed, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) {
		it := issue(row, line, "learnedGainTenthsDb", SeverityError, "gain_invalid",
			fmt.Sprintf("%d. sor: érvénytelen jelszint-érték (%q).", line, raw))
		return 0, &it
	}
	tenths := math.Round(parsed * 10.0)
	if tenths < MinLearnedGainTenthsDB || tenths > MaxLearnedGainTenthsDB {
		it := issue(row, line, "learnedGainTenthsDb", SeverityError, "gain_out_of_range",
			fmt.Sprintf("%d. sor: a jelszint (%s dB) kívül esik a tartományon (-15.0 .. +6.0 dB).", line, raw))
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
