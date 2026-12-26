package meta

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

const (
	maxRadioBrowserSearchBytes = 2 << 20 // 2 MiB
	defaultRadioBrowserLimit   = 25
	maxRadioBrowserLimit       = 100
)

// ErrUpstreamUnavailable indicates that an external directory service could not be reached
// or returned an unusable HTTP response.
var ErrUpstreamUnavailable = errors.New("external search service is currently unavailable")

// ErrInvalidSearchRequest indicates invalid search parameters supplied by the caller.
var ErrInvalidSearchRequest = errors.New("invalid search parameters")

type rbStation struct {
	StationUUID string `json:"stationuuid"`
	Name        string `json:"name"`
	URL         string `json:"url"`
	URLResolved string `json:"url_resolved"`
	Homepage    string `json:"homepage"`
	Favicon     string `json:"favicon"`
	Tags        string `json:"tags"`
	Country     string `json:"country"`
	CountryCode string `json:"countrycode"`
	Language    string `json:"language"`
	Codec       string `json:"codec"`
	Bitrate     int    `json:"bitrate"`
	Votes       int    `json:"votes"`
	ClickCount  int    `json:"clickcount"`
	LastCheckOK int    `json:"lastcheckok"`
}

// RadioBrowserSearchQuery defines filters for searching the public Radio Browser directory.
type RadioBrowserSearchQuery struct {
	Name        string
	Country     string
	CountryCode string
	Language    string
	Tag         string
	Limit       int
	Order       string
	HideBroken  *bool
}

// RadioBrowserStation describes a normalized station entry returned by Radio Browser search.
type RadioBrowserStation struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	URL         string   `json:"url"`
	OriginalURL string   `json:"originalUrl,omitempty"`
	Bitrate     int      `json:"bitrate"`
	Codec       string   `json:"codec"`
	Country     string   `json:"country"`
	CountryCode string   `json:"countryCode"`
	Language    string   `json:"language"`
	Tags        []string `json:"tags"`
	Favicon     string   `json:"favicon"`
	Homepage    string   `json:"homepage,omitempty"`
	Votes       int      `json:"votes"`
	ClickCount  int      `json:"clickCount"`
	Valid       bool     `json:"valid"`
	Issue       string   `json:"issue,omitempty"`
}

// RadioBrowserSearchResult wraps the search hits and query metadata.
type RadioBrowserSearchResult struct {
	Stations []RadioBrowserStation `json:"stations"`
	Count    int                   `json:"count"`
	Limit    int                   `json:"limit"`
	Query    string                `json:"query,omitempty"`
}

// RadioBrowserClient queries the Radio Browser JSON API using the configured HTTP client.
type RadioBrowserClient struct {
	baseURL    string
	userAgent  string
	httpClient *http.Client
}

// NewRadioBrowserClient creates a standalone Radio Browser search client.
func NewRadioBrowserClient(cfg Config) *RadioBrowserClient {
	c := cfg.withDefaults()
	return &RadioBrowserClient{
		baseURL:    strings.TrimRight(c.RadioBrowserURL, "/"),
		userAgent:  c.UserAgent,
		httpClient: newHTTPClient(c),
	}
}

// SearchRadioBrowser searches Radio Browser using the Analyzer's configured endpoint and client.
func (a *Analyzer) SearchRadioBrowser(ctx context.Context, q RadioBrowserSearchQuery) (RadioBrowserSearchResult, error) {
	c := &RadioBrowserClient{
		baseURL:    strings.TrimRight(a.cfg.RadioBrowserURL, "/"),
		userAgent:  a.cfg.UserAgent,
		httpClient: a.httpClient,
	}
	return c.Search(ctx, q)
}

// Search queries /json/stations/search with the requested filters and returns normalized stations.
func (c *RadioBrowserClient) Search(ctx context.Context, q RadioBrowserSearchQuery) (RadioBrowserSearchResult, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = defaultRadioBrowserLimit
	}
	if limit > maxRadioBrowserLimit {
		limit = maxRadioBrowserLimit
	}

	hideBroken := true
	if q.HideBroken != nil {
		hideBroken = *q.HideBroken
	}

	order := normalizeRBOrder(q.Order)
	params := url.Values{}
	if v := strings.TrimSpace(q.Name); v != "" {
		params.Set("name", v)
	}
	country := strings.TrimSpace(q.Country)
	countryCode := strings.ToUpper(strings.TrimSpace(q.CountryCode))
	if countryCode != "" {
		params.Set("countrycode", countryCode)
	} else if country != "" {
		if isTwoASCIIUpper(strings.ToUpper(country)) {
			params.Set("countrycode", strings.ToUpper(country))
		} else {
			params.Set("country", country)
		}
	}
	if v := strings.TrimSpace(q.Language); v != "" {
		params.Set("language", v)
	}
	if v := strings.TrimSpace(q.Tag); v != "" {
		params.Set("tag", v)
	}
	params.Set("limit", strconv.Itoa(limit))
	params.Set("hidebroken", strconv.FormatBool(hideBroken))
	params.Set("order", order)
	if order != "name" {
		params.Set("reverse", "true")
	}

	endpoint := c.baseURL + "/json/stations/search?" + params.Encode()
	items, err := c.fetchStations(ctx, endpoint)
	if err != nil {
		return RadioBrowserSearchResult{}, err
	}

	stations := make([]RadioBrowserStation, 0, len(items))
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		name := cleanWhitespace(item.Name)
		if name == "" {
			continue
		}
		rawResolved := strings.TrimSpace(item.URLResolved)
		rawOriginal := strings.TrimSpace(item.URL)
		chosen := rawResolved
		if chosen == "" {
			chosen = rawOriginal
		}
		if chosen == "" {
			continue
		}

		normalizedURL, valid := validateStreamURL(chosen)
		issue := ""
		if !valid {
			normalizedURL = strings.ReplaceAll(chosen, " ", "%20")
			issue = "Stream URL does not satisfy FusionBeat V3 rules."
		}

		dedupeKey := normalizeURLCompare(normalizedURL)
		if seen[dedupeKey] {
			continue
		}
		seen[dedupeKey] = true

		orig := ""
		if rawOriginal != "" && normalizeURLCompare(rawOriginal) != dedupeKey {
			orig = rawOriginal
		}

		stations = append(stations, RadioBrowserStation{
			ID:          strings.TrimSpace(item.StationUUID),
			Name:        name,
			URL:         normalizedURL,
			OriginalURL: orig,
			Bitrate:     item.Bitrate,
			Codec:       strings.TrimSpace(item.Codec),
			Country:     strings.TrimSpace(item.Country),
			CountryCode: strings.ToUpper(strings.TrimSpace(item.CountryCode)),
			Language:    strings.TrimSpace(item.Language),
			Tags:        splitTags(item.Tags),
			Favicon:     sanitizeHTTPURL(item.Favicon),
			Homepage:    sanitizeHTTPURL(item.Homepage),
			Votes:       item.Votes,
			ClickCount:  item.ClickCount,
			Valid:       valid,
			Issue:       issue,
		})
		if len(stations) >= limit {
			break
		}
	}

	return RadioBrowserSearchResult{
		Stations: stations,
		Count:    len(stations),
		Limit:    limit,
		Query:    strings.TrimSpace(q.Name),
	}, nil
}

func (c *RadioBrowserClient) fetchStations(ctx context.Context, endpoint string) ([]rbStation, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid request", ErrUpstreamUnavailable)
	}
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, fmt.Errorf("%w: timed out querying Radio Browser", ErrUpstreamUnavailable)
		}
		if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: Radio Browser kapcsolat hiba: %v", ErrUpstreamUnavailable, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: Radio Browser HTTP %d response", ErrUpstreamUnavailable, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxRadioBrowserSearchBytes))
	if err != nil {
		return nil, fmt.Errorf("%w: failed to read Radio Browser response", ErrUpstreamUnavailable)
	}

	var items []rbStation
	if err := json.Unmarshal(body, &items); err != nil {
		return nil, fmt.Errorf("%w: invalid Radio Browser JSON response", ErrUpstreamUnavailable)
	}
	return items, nil
}

func normalizeRBOrder(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "clickcount", "clicks":
		return "clickcount"
	case "name":
		return "name"
	case "bitrate":
		return "bitrate"
	default:
		return "votes"
	}
}

func isTwoASCIIUpper(s string) bool {
	return len(s) == 2 && s[0] >= 'A' && s[0] <= 'Z' && s[1] >= 'A' && s[1] <= 'Z'
}

func splitTags(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return []string{}
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	seen := make(map[string]bool, len(parts))
	for _, p := range parts {
		t := strings.TrimSpace(p)
		if t == "" {
			continue
		}
		key := strings.ToLower(t)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, t)
		if len(out) >= 10 {
			break
		}
	}
	return out
}

func sanitizeHTTPURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" || u.Hostname() == "" || u.User != nil {
		return ""
	}
	return u.String()
}

// lookupRadioBrowser searches Radio Browser by station name and probes up to
// RadioBrowserMaxAlts (default 3) alternative stream versions.
func (a *Analyzer) lookupRadioBrowser(ctx context.Context, stationName, currentURL string) []Candidate {
	name := strings.TrimSpace(stationName)
	if name == "" {
		return nil
	}

	base := strings.TrimRight(a.cfg.RadioBrowserURL, "/")
	endpoint := fmt.Sprintf("%s/json/stations/search?name=%s&limit=12&hidebroken=true&order=votes&reverse=true",
		base, url.QueryEscape(name))

	client := &RadioBrowserClient{
		baseURL:    base,
		userAgent:  a.cfg.UserAgent,
		httpClient: a.httpClient,
	}
	items, err := client.fetchStations(ctx, endpoint)
	if err != nil || len(items) == 0 {
		return nil
	}

	// Prioritize exact name matches first, then higher votes.
	sort.SliceStable(items, func(i, j int) bool {
		ei := exactStationNameMatch(name, items[i].Name)
		ej := exactStationNameMatch(name, items[j].Name)
		if ei != ej {
			return ei
		}
		return items[i].Votes > items[j].Votes
	})

	normCurrent := normalizeURLCompare(currentURL)
	seenURLs := map[string]bool{normCurrent: true}
	var results []Candidate
	checked := 0

	for _, item := range items {
		if checked >= a.cfg.RadioBrowserMaxAlts {
			break
		}
		if ctx.Err() != nil {
			break
		}
		altRaw := strings.TrimSpace(item.URLResolved)
		if altRaw == "" {
			altRaw = strings.TrimSpace(item.URL)
		}
		altURL, ok := validateStreamURL(altRaw)
		if !ok {
			continue
		}
		normAlt := normalizeURLCompare(altURL)
		if seenURLs[normAlt] {
			continue
		}
		seenURLs[normAlt] = true
		checked++

		exact := exactStationNameMatch(name, item.Name)
		countryCode := strings.ToUpper(strings.TrimSpace(item.CountryCode))
		sample := a.sampleStream(ctx, altURL, item.Name)

		if sample.Title != "" && !sample.Suspicious {
			matchLabel := "Radio Browser alternative"
			labelCode := "rb_alt"
			if exact {
				matchLabel = "Radio Browser (exact name match)"
				labelCode = "rb_alt_exact"
			}
			// If the alternative stream gives embedded metadata directly, keep MetaSource empty
			// when switching to its URL. Also report the stream title so the user can verify it matches.
			note := "Alternative stream sends embedded metadata (MetaSource can stay empty after replacing URL)."
			noteCode := "rb_alt_embedded_icy"
			if sample.Source == SourceEmbeddedOgg {
				note = "Alternative Ogg stream sends embedded tags (MetaSource can stay empty after replacing URL)."
				noteCode = "rb_alt_embedded_ogg"
			}
			results = append(results, Candidate{
				MatchType:   MatchAlternative,
				SourceKind:  SourceRadioBrowser,
				Label:       matchLabel,
				LabelCode:   labelCode,
				URL:         altURL,
				MetaSource:  "",
				Title:       sample.Title,
				ExactName:   exact,
				Codec:       strings.TrimSpace(item.Codec),
				Bitrate:     item.Bitrate,
				CountryCode: countryCode,
				Compatible:  true,
				Note:        note,
				NoteCode:    noteCode,
			})
			continue
		}

		// Try Icecast/Shoutcast status page on the alternative host.
		statusCands := a.probeStatusPages(ctx, altURL)
		if len(statusCands) > 0 {
			sc := statusCands[0]
			matchLabel := "Radio Browser alternative + " + sc.Label
			labelCode := "rb_alt_plus_status"
			if exact {
				matchLabel = "Radio Browser (exact name) + " + sc.Label
				labelCode = "rb_alt_exact_plus_status"
			}
			results = append(results, Candidate{
				MatchType:   MatchAlternative,
				SourceKind:  SourceRadioBrowser,
				Label:       matchLabel,
				LabelCode:   labelCode,
				URL:         altURL,
				MetaSource:  sc.MetaSource,
				Title:       sc.Title,
				ExactName:   exact,
				Codec:       strings.TrimSpace(item.Codec),
				Bitrate:     item.Bitrate,
				CountryCode: countryCode,
				Compatible:  sc.Compatible,
				Note:        sc.Note,
				NoteCode:    sc.NoteCode,
				NoteParams:  cloneStringMap(sc.NoteParams),
			})
		}
	}

	return results
}

func normalizeURLCompare(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return strings.ToLower(trimmed)
	}
	parsed.Scheme = strings.ToLower(parsed.Scheme)
	parsed.Host = strings.ToLower(parsed.Host)
	return parsed.String()
}
