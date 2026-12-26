package meta

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	maxMyOnlineRadioBytes  = 2 << 20 // 2 MiB
	maxMyOnlineRadioSongs  = 1 << 20 // 1 MiB
	defaultMyOnlineLimit   = 20
	maxMyOnlineLimit       = 50
	defaultMyOnlineCountry = "HU"
)

// myOnlineRadioDomains maps ISO country codes to known public MyOnlineRadio domains.
// Note: FusionBeat firmware (firmware/src/net/station_metadata.cpp) currently reads
// numeric IDs exclusively from https://myonlineradio.hu/get-radio-list-songs.
var myOnlineRadioDomains = map[string]string{
	"HU": "https://myonlineradio.hu",
	"DE": "https://myonlineradio.de",
	"AT": "https://myonlineradio.at",
	"SK": "https://myonlineradio.sk",
	"RO": "https://myonlineradio.ro",
	"PL": "https://myonlineradio.pl",
	"CZ": "https://myonlineradio.cz",
	"GB": "https://myonlineradio.co.uk",
	"UK": "https://myonlineradio.co.uk",
	"FR": "https://myonlineradio.fr",
	"IT": "https://myonlineradio.it",
	"NL": "https://myonlineradio.nl",
	"ES": "https://myonlineradio.es",
}

var (
	morNumericIDRe   = regexp.MustCompile(`^\d{1,9}$`)
	morOpenTagRe     = regexp.MustCompile(`(?is)<(a|div|li|article|button|option|span|tr)\b([^>]*)>`)
	morSelfCloseRe   = regexp.MustCompile(`(?is)<(img|input|meta|source)\b([^>]*)/?>`)
	morImgTagRe      = regexp.MustCompile(`(?is)<img\b([^>]*)>`)
	morAttrPairRe    = regexp.MustCompile(`(?is)([a-zA-Z_:][-a-zA-Z0-9_:.]*)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>` + "`" + `]+))`)
	morAttrIDRe      = regexp.MustCompile(`(?is)\b(data-rid|data-radio-id|data-radio|data-id)\s*=\s*["']?(\d{1,9})["']?(?:\s|/?>|$)`)
	morAttrHrefRe    = regexp.MustCompile(`(?is)\bhref\s*=\s*["']([^"']+)["']`)
	morAttrTitleRe   = regexp.MustCompile(`(?is)\b(?:title|aria-label|data-name|data-title|alt)\s*=\s*["']([^"']+)["']`)
	morOnErrorSrcRe  = regexp.MustCompile(`(?is)\.src\s*=\s*["']([^"']+)["']`)
	morStripTagsRe   = regexp.MustCompile(`(?s)<[^>]+>`)
	morScriptObjRe   = regexp.MustCompile(`(?is)\{[^{}]{0,400}?"(?:rid|radio_id|id)"\s*:\s*"?(\d{1,9})"?[^{}]{0,400}?\}`)
	morJSONNameRe    = regexp.MustCompile(`(?is)"(?:name|radio_name|radioName|title)"\s*:\s*"((?:\\.|[^"\\])*)"`)
	morJSONSlugRe    = regexp.MustCompile(`(?is)"(?:slug|url|link)"\s*:\s*"((?:\\.|[^"\\])*)"`)
	morJSONLogoRe    = regexp.MustCompile(`(?is)"(?:logo|img|image|icon)"\s*:\s*"((?:\\.|[^"\\])*)"`)
	morPageIDRe      = regexp.MustCompile(`(?is)(?:\b(?:rid|radio_id|radioId)\s*[:=]\s*["']?(\d{1,9})["']?|data-(?:rid|radio-id|radio)\s*=\s*["']?(\d{1,9})["']?)`)
	morHeadingRe     = regexp.MustCompile(`(?is)<h1[^>]*>(.*?)</h1>`)
	morTitleTagRe    = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	morPlaceholderRe = regexp.MustCompile(`(?i)(?:^|[/_\-.])(?:1x1|0x0|spacer|blank|transparent|pixel|placeholder|dummy|empty|noimage|no-image|no_image|lazyload|lazy-load)(?:$|[/_\-.])`)
	morTrackerHostRe = regexp.MustCompile(`(?i)(?:^|\.)(?:pixel\.barion\.com|google-analytics\.com|googletagmanager\.com|doubleclick\.net)$`)
)

// MyOnlineRadioCountry describes a supported country/domain option for the lookup UI.
type MyOnlineRadioCountry struct {
	Code               string `json:"code"`
	Domain             string `json:"domain"`
	FirmwareCompatible bool   `json:"firmwareCompatible"`
}

// MyOnlineRadioQuery configures a station ID lookup request.
type MyOnlineRadioQuery struct {
	Query   string
	Country string
	Limit   int
}

// MyOnlineRadioStation represents a discovered station and its numeric MetaSource ID.
type MyOnlineRadioStation struct {
	ID                 string `json:"id"`
	Name               string `json:"name"`
	Country            string `json:"country"`
	Domain             string `json:"domain"`
	PageURL            string `json:"pageUrl,omitempty"`
	LogoURL            string `json:"logoUrl,omitempty"`
	CurrentTitle       string `json:"currentTitle,omitempty"`
	ExactMatch         bool   `json:"exactMatch"`
	FirmwareCompatible bool   `json:"firmwareCompatible"`
	Source             string `json:"source"`
	score              int
}

// MyOnlineRadioSearchResult wraps MyOnlineRadio lookup hits and domain metadata.
type MyOnlineRadioSearchResult struct {
	Stations           []MyOnlineRadioStation `json:"stations"`
	Count              int                    `json:"count"`
	Query              string                 `json:"query"`
	Country            string                 `json:"country"`
	Domain             string                 `json:"domain"`
	FirmwareCompatible bool                   `json:"firmwareCompatible"`
	Warning            string                 `json:"warning,omitempty"`
}

// MyOnlineRadioClient queries public MyOnlineRadio search/directory pages to resolve
// numeric station IDs used in FusionBeat V3's 5th column (META ID / URL).
type MyOnlineRadioClient struct {
	defaultBaseURL string
	customBaseURL  bool
	userAgent      string
	httpClient     *http.Client
	now            func() time.Time
}

// NewMyOnlineRadioClient creates a MyOnlineRadio ID lookup client.
// When cfg.MyOnlineRadioURL is set to a non-default URL (for example an httptest server),
// it is used directly instead of selecting a public country domain.
func NewMyOnlineRadioClient(cfg Config) *MyOnlineRadioClient {
	c := cfg.withDefaults()
	defaultURL := DefaultConfig().MyOnlineRadioURL
	base := strings.TrimRight(c.MyOnlineRadioURL, "/")
	custom := base != "" && !strings.EqualFold(base, strings.TrimRight(defaultURL, "/"))
	return &MyOnlineRadioClient{
		defaultBaseURL: base,
		customBaseURL:  custom,
		userAgent:      c.UserAgent,
		httpClient:     newHTTPClient(c),
		now:            c.Now,
	}
}

// SupportedMyOnlineRadioCountries lists the known public domains in deterministic order.
func SupportedMyOnlineRadioCountries() []MyOnlineRadioCountry {
	order := []string{"HU", "DE", "AT", "SK", "RO", "PL", "CZ", "GB", "FR", "IT", "NL", "ES"}
	out := make([]MyOnlineRadioCountry, 0, len(order))
	for _, code := range order {
		dom := myOnlineRadioDomains[code]
		out = append(out, MyOnlineRadioCountry{
			Code:               code,
			Domain:             dom,
			FirmwareCompatible: code == "HU",
		})
	}
	return out
}

// Search searches MyOnlineRadio by station name (or direct station URL) and returns matching
// stations with their validated 1–9 digit numeric MetaSource IDs.
func (c *MyOnlineRadioClient) Search(ctx context.Context, q MyOnlineRadioQuery) (MyOnlineRadioSearchResult, error) {
	query := strings.TrimSpace(q.Query)
	if query == "" {
		return MyOnlineRadioSearchResult{}, fmt.Errorf("%w: az állomásnév megadása kötelező", ErrInvalidSearchRequest)
	}

	limit := q.Limit
	if limit <= 0 {
		limit = defaultMyOnlineLimit
	}
	if limit > maxMyOnlineLimit {
		limit = maxMyOnlineLimit
	}

	country := normalizeCountryCode(q.Country)
	baseURL, firmwareCompat, warning := c.resolveBaseURL(country)

	var (
		candidates     []MyOnlineRadioStation
		lastErr        error
		gotOK          bool
		fromDirectPage bool
	)

	// If user pasted a direct MyOnlineRadio station URL, fetch and inspect that page first.
	if pageURL, ok := c.matchStationPageURL(query, baseURL); ok {
		body, contentType, err := c.fetchBody(ctx, pageURL, baseURL+"/", false)
		if err != nil {
			lastErr = err
		} else {
			gotOK = true
			candidates = append(candidates, ParseMyOnlineRadioPage(body, contentType, baseURL, pageURL, country, firmwareCompat)...)
			if len(candidates) > 0 {
				fromDirectPage = true
			}
		}
	}

	if len(candidates) == 0 {
		searchLogosBySlug := make(map[string]string)
		searchPaths := buildSearchPaths(country, baseURL, query)
		for _, ep := range searchPaths {
			body, contentType, err := c.fetchBody(ctx, ep, baseURL+"/", false)
			if err != nil {
				lastErr = err
				// Do not retry other endpoints on context cancellation or explicit anti-bot blocks.
				if errors.Is(err, context.Canceled) || isHardHTTPBlock(err) {
					break
				}
				continue
			}
			gotOK = true
			isDirectory := strings.HasSuffix(ep, "/") || strings.EqualFold(ep, baseURL)
			if !isDirectory && !strings.Contains(strings.ToLower(contentType), "json") {
				for slug, logo := range extractSearchResultLogos(string(body), baseURL) {
					if searchLogosBySlug[slug] == "" || logoQualityRank(logo) > logoQualityRank(searchLogosBySlug[slug]) {
						searchLogosBySlug[slug] = logo
					}
				}
			}
			parsed := ParseMyOnlineRadioContent(body, contentType, baseURL, country, firmwareCompat, "myonlineradio_search")
			if isDirectory {
				for i := range parsed {
					parsed[i].Source = "myonlineradio_directory"
				}
			}
			candidates = append(candidates, parsed...)
			if len(filterAndRankMOR(candidates, query, limit)) > 0 {
				break
			}
		}
		if len(searchLogosBySlug) > 0 {
			for i := range candidates {
				slug := stationPageSlug(candidates[i].PageURL)
				if slug == "" {
					continue
				}
				if better, ok := searchLogosBySlug[slug]; ok && better != "" {
					if candidates[i].LogoURL == "" || logoQualityRank(better) > logoQualityRank(candidates[i].LogoURL) {
						candidates[i].LogoURL = better
					}
				}
			}
		}
	}

	if !gotOK && lastErr != nil {
		return MyOnlineRadioSearchResult{}, lastErr
	}

	var ranked []MyOnlineRadioStation
	if fromDirectPage {
		ranked = candidates
		for i := range ranked {
			ranked[i].ExactMatch = i == 0
		}
		if len(ranked) > limit {
			ranked = ranked[:limit]
		}
	} else {
		ranked = filterAndRankMOR(candidates, query, limit)
	}

	// Best-effort enrichment using the exact same /get-radio-list-songs endpoint as FusionBeat firmware.
	if len(ranked) > 0 && ctx.Err() == nil {
		if titles, err := c.fetchSongTitles(ctx, baseURL); err == nil && len(titles) > 0 {
			for i := range ranked {
				if title, ok := titles[ranked[i].ID]; ok && title != "" {
					ranked[i].CurrentTitle = title
				}
			}
		}
	}

	return MyOnlineRadioSearchResult{
		Stations:           ranked,
		Count:              len(ranked),
		Query:              query,
		Country:            country,
		Domain:             baseURL,
		FirmwareCompatible: firmwareCompat,
		Warning:            warning,
	}, nil
}

func (c *MyOnlineRadioClient) resolveBaseURL(country string) (baseURL string, firmwareCompat bool, warning string) {
	if c.customBaseURL {
		return c.defaultBaseURL, true, ""
	}
	if dom, ok := myOnlineRadioDomains[country]; ok {
		if country == "HU" {
			return dom, true, ""
		}
		return dom, false, fmt.Sprintf(
			"A FusionBeat firmware jelenleg a myonlineradio.hu/get-radio-list-songs végpontot használja; a(z) %s domain ID-jai nem biztos, hogy szerepelnek benne.",
			strings.TrimPrefix(dom, "https://"),
		)
	}
	return c.defaultBaseURL, true, fmt.Sprintf(
		"Ismeretlen országkód (%s), alapértelmezett myonlineradio.hu keresés indult.",
		country,
	)
}

func normalizeCountryCode(raw string) string {
	s := strings.ToUpper(strings.TrimSpace(raw))
	if s == "" {
		return defaultMyOnlineCountry
	}
	if s == "UK" {
		return "GB"
	}
	if s == "HUNGARY" || s == "MAGYARORSZÁG" || s == "MAGYARORSZAG" {
		return "HU"
	}
	if s == "GERMANY" || s == "NÉMETORSZÁG" {
		return "DE"
	}
	if s == "AUSTRIA" || s == "AUSZTRIA" {
		return "AT"
	}
	if s == "SLOVAKIA" || s == "SZLOVÁKIA" {
		return "SK"
	}
	if s == "ROMANIA" || s == "ROMÁNIA" {
		return "RO"
	}
	if s == "POLAND" || s == "LENGYELORSZÁG" {
		return "PL"
	}
	if s == "CZECHIA" || s == "CSEHORSZÁG" {
		return "CZ"
	}
	return s
}

func buildSearchPaths(country, baseURL, query string) []string {
	q := url.QueryEscape(query)
	if country == "HU" || strings.Contains(strings.ToLower(baseURL), "myonlineradio.hu") {
		return []string{
			baseURL + "/kereses?q=" + q,
			baseURL + "/search?q=" + q,
			baseURL + "/",
		}
	}
	return []string{
		baseURL + "/search?q=" + q,
		baseURL + "/",
	}
}

func (c *MyOnlineRadioClient) matchStationPageURL(query, baseURL string) (string, bool) {
	if !strings.HasPrefix(query, "http://") && !strings.HasPrefix(query, "https://") {
		return "", false
	}
	u, err := url.Parse(query)
	if err != nil || u.Hostname() == "" {
		return "", false
	}
	baseParsed, err := url.Parse(baseURL)
	if err == nil && strings.EqualFold(u.Host, baseParsed.Host) {
		return u.String(), true
	}
	if strings.Contains(strings.ToLower(u.Hostname()), "myonlineradio.") {
		return u.String(), true
	}
	return "", false
}

func (c *MyOnlineRadioClient) fetchSongTitles(ctx context.Context, baseURL string) (map[string]string, error) {
	ts := c.now().UnixMilli()
	endpoint := fmt.Sprintf("%s/get-radio-list-songs?_=%d", baseURL, ts)
	body, _, err := c.fetchBody(ctx, endpoint, baseURL+"/", true)
	if err != nil {
		return nil, err
	}
	return ParseMyOnlineRadioSongsJSON(body)
}

func (c *MyOnlineRadioClient) fetchBody(ctx context.Context, endpoint, referer string, ajax bool) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, "", fmt.Errorf("%w: hibás MyOnlineRadio URL", ErrUpstreamUnavailable)
	}
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("Referer", referer)
	if ajax {
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Accept-Encoding", "identity")
		req.Header.Set("X-Requested-With", "XMLHttpRequest")
	} else {
		req.Header.Set("Accept", "text/html,application/json;q=0.9,*/*;q=0.5")
		req.Header.Set("Accept-Language", "hu,en;q=0.8")
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, "", fmt.Errorf("%w: időtúllépés a MyOnlineRadio lekérdezése közben", ErrUpstreamUnavailable)
		}
		if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			return nil, "", ctx.Err()
		}
		return nil, "", fmt.Errorf("%w: a MyOnlineRadio nem érhető el (%v)", ErrUpstreamUnavailable, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
		return nil, "", fmt.Errorf("%w: a MyOnlineRadio visszautasította a kérést (HTTP %d – védelem vagy túl sok kérés); az ID-t a böngészőből kézzel is megadhatod", ErrUpstreamUnavailable, resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("%w: MyOnlineRadio HTTP %d válasz", ErrUpstreamUnavailable, resp.StatusCode)
	}

	limit := int64(maxMyOnlineRadioBytes)
	if ajax {
		limit = maxMyOnlineRadioSongs
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, "", fmt.Errorf("%w: MyOnlineRadio válasz olvasása sikertelen", ErrUpstreamUnavailable)
	}
	return body, resp.Header.Get("Content-Type"), nil
}

func isHardHTTPBlock(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "HTTP 403") || strings.Contains(msg, "HTTP 429")
}

// IsValidMyOnlineRadioID reports whether id is a valid FusionBeat numeric MetaSource ID (1–9 digits, non-zero).
func IsValidMyOnlineRadioID(id string) bool {
	s := strings.TrimSpace(id)
	if !morNumericIDRe.MatchString(s) {
		return false
	}
	n, err := strconv.Atoi(s)
	return err == nil && n > 0
}

// ParseMyOnlineRadioSongsJSON parses the firmware's /get-radio-list-songs response into id -> title.
func ParseMyOnlineRadioSongsJSON(body []byte) (map[string]string, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, err
	}
	out := make(map[string]string, len(raw))
	for k, v := range raw {
		if !IsValidMyOnlineRadioID(k) {
			continue
		}
		var entry struct {
			Title string `json:"title"`
		}
		if err := json.Unmarshal(v, &entry); err != nil {
			continue
		}
		if t := cleanWhitespace(entry.Title); t != "" {
			out[k] = t
		}
	}
	return out, nil
}

// ParseMyOnlineRadioContent parses either JSON or HTML responses from MyOnlineRadio endpoints.
func ParseMyOnlineRadioContent(
	body []byte,
	contentType string,
	baseURL string,
	country string,
	firmwareCompat bool,
	source string,
) []MyOnlineRadioStation {
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return nil
	}
	ct := strings.ToLower(contentType)
	if strings.Contains(ct, "json") || strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		if stations := parseMyOnlineRadioJSON([]byte(trimmed), baseURL, country, firmwareCompat, source); len(stations) > 0 {
			return stations
		}
	}
	return parseMyOnlineRadioHTML(trimmed, baseURL, country, firmwareCompat, source)
}

// ParseMyOnlineRadioPage extracts the primary numeric station ID from an individual station HTML page.
func ParseMyOnlineRadioPage(
	body []byte,
	contentType string,
	baseURL string,
	pageURL string,
	country string,
	firmwareCompat bool,
) []MyOnlineRadioStation {
	stations := ParseMyOnlineRadioContent(body, contentType, baseURL, country, firmwareCompat, "myonlineradio_page")
	if len(stations) > 0 {
		for i := range stations {
			if stations[i].PageURL == "" {
				stations[i].PageURL = pageURL
			}
		}
		return stations
	}

	raw := string(body)
	matches := morPageIDRe.FindAllStringSubmatch(raw, 8)
	name := extractPageTitle(raw)
	if name == "" {
		if u, err := url.Parse(pageURL); err == nil {
			name = strings.ReplaceAll(strings.Trim(u.Path, "/"), "-", " ")
		}
	}
	seen := map[string]bool{}
	pageLogo := extractStationLogoURL(baseURL, raw)
	var out []MyOnlineRadioStation
	for _, m := range matches {
		id := m[1]
		if id == "" {
			id = m[2]
		}
		if !IsValidMyOnlineRadioID(id) || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, MyOnlineRadioStation{
			ID:                 id,
			Name:               cleanWhitespace(name),
			Country:            country,
			Domain:             baseURL,
			PageURL:            pageURL,
			LogoURL:            pageLogo,
			FirmwareCompatible: firmwareCompat,
			Source:             "myonlineradio_page",
		})
	}
	return out
}

func parseMyOnlineRadioJSON(
	body []byte,
	baseURL string,
	country string,
	firmwareCompat bool,
	source string,
) []MyOnlineRadioStation {
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(body, &rawMap); err == nil && len(rawMap) > 0 {
		// Check common envelope arrays first (radios, stations, results, items, data).
		for _, key := range []string{"radios", "stations", "results", "items", "data"} {
			if arrRaw, ok := rawMap[key]; ok {
				if parsed := parseMORArray(arrRaw, baseURL, country, firmwareCompat, source); len(parsed) > 0 {
					return parsed
				}
			}
		}

		// Otherwise treat as ID-keyed map (like /get-radio-list-songs or directory map).
		var out []MyOnlineRadioStation
		for k, v := range rawMap {
			if !IsValidMyOnlineRadioID(k) {
				continue
			}
			st, ok := decodeMORObject(v, k, baseURL, country, firmwareCompat, source)
			if ok {
				out = append(out, st)
			}
		}
		if len(out) > 0 {
			return out
		}
	}

	return parseMORArray(body, baseURL, country, firmwareCompat, source)
}

func parseMORArray(
	raw []byte,
	baseURL string,
	country string,
	firmwareCompat bool,
	source string,
) []MyOnlineRadioStation {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil
	}
	out := make([]MyOnlineRadioStation, 0, len(items))
	for _, it := range items {
		if st, ok := decodeMORObject(it, "", baseURL, country, firmwareCompat, source); ok {
			out = append(out, st)
		}
	}
	return out
}

func decodeMORObject(
	raw json.RawMessage,
	fallbackID string,
	baseURL string,
	country string,
	firmwareCompat bool,
	source string,
) (MyOnlineRadioStation, bool) {
	var obj struct {
		ID           any    `json:"id"`
		RID          any    `json:"rid"`
		RadioID      any    `json:"radio_id"`
		RadioIDCamel any    `json:"radioId"`
		Name         string `json:"name"`
		RadioName    string `json:"radio_name"`
		Radio        string `json:"radio"`
		Title        string `json:"title"`
		Slug         string `json:"slug"`
		URL          string `json:"url"`
		Link         string `json:"link"`
		Logo         string `json:"logo"`
		Img          string `json:"img"`
		Image        string `json:"image"`
		Song         string `json:"song"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return MyOnlineRadioStation{}, false
	}
	id := firstValidMORID(obj.ID, obj.RID, obj.RadioID, obj.RadioIDCamel, fallbackID)
	if id == "" {
		return MyOnlineRadioStation{}, false
	}

	name := firstNonEmpty(obj.Name, obj.RadioName, obj.Radio)
	currentTitle := cleanWhitespace(obj.Song)
	if name == "" {
		// In /get-radio-list-songs, "title" is the current song rather than station name.
		if currentTitle == "" && obj.Title != "" && fallbackID != "" {
			currentTitle = cleanWhitespace(obj.Title)
		} else {
			name = cleanWhitespace(obj.Title)
		}
	}

	slugOrURL := firstNonEmpty(obj.URL, obj.Link, obj.Slug)
	pageURL := resolveAbsoluteURL(baseURL, slugOrURL)
	if name == "" && obj.Slug != "" {
		name = strings.ReplaceAll(strings.Trim(obj.Slug, "/"), "-", " ")
	}
	if name == "" && currentTitle == "" {
		return MyOnlineRadioStation{}, false
	}

	logoURL := sanitizeStationLogoURL(baseURL, firstNonEmpty(obj.Logo, obj.Img, obj.Image))
	return MyOnlineRadioStation{
		ID:                 id,
		Name:               cleanWhitespace(name),
		Country:            country,
		Domain:             baseURL,
		PageURL:            pageURL,
		LogoURL:            logoURL,
		CurrentTitle:       currentTitle,
		FirmwareCompatible: firmwareCompat,
		Source:             source,
	}, true
}

func parseMyOnlineRadioHTML(
	doc string,
	baseURL string,
	country string,
	firmwareCompat bool,
	source string,
) []MyOnlineRadioStation {
	byID := make(map[string]MyOnlineRadioStation)
	upsert := func(cand MyOnlineRadioStation) {
		if !IsValidMyOnlineRadioID(cand.ID) {
			return
		}
		existing, exists := byID[cand.ID]
		if !exists {
			byID[cand.ID] = cand
			return
		}
		if existing.Name == "" && cand.Name != "" {
			existing.Name = cand.Name
		} else if len(cand.Name) > 0 && len(cand.Name) < len(existing.Name) && !strings.Contains(cand.Name, "...") {
			// Prefer tighter anchor/label text over long card descriptions.
			existing.Name = cand.Name
		}
		if existing.PageURL == "" && cand.PageURL != "" {
			existing.PageURL = cand.PageURL
		}
		if existing.LogoURL == "" && cand.LogoURL != "" {
			existing.LogoURL = cand.LogoURL
		} else if cand.LogoURL != "" && logoQualityRank(cand.LogoURL) > logoQualityRank(existing.LogoURL) {
			existing.LogoURL = cand.LogoURL
		}
		if existing.CurrentTitle == "" && cand.CurrentTitle != "" {
			existing.CurrentTitle = cand.CurrentTitle
		}
		byID[cand.ID] = existing
	}

	// 1. HTML elements with explicit data-rid / data-radio-id / data-radio / data-id attributes.
	// Find opening tags that carry a numeric ID and extract up to the balanced matching close tag
	// so wrapper containers (like <div class="radio-list">) never swallow inner station anchors.
	for _, loc := range morOpenTagRe.FindAllStringSubmatchIndex(doc, -1) {
		tagName := strings.ToLower(doc[loc[2]:loc[3]])
		attrs := doc[loc[4]:loc[5]]
		idMatch := morAttrIDRe.FindStringSubmatch(attrs)
		if idMatch == nil {
			continue
		}
		idAttr := strings.ToLower(idMatch[1])
		id := idMatch[2]
		inner := extractBalancedInner(doc, loc[1], tagName)

		// Skip MyOnlineRadio search archive/news rows (e.g. <div class="radio-result-row fullw" data-id="3">
		// containing SoundCloud/YouTube iframes instead of radio stations).
		if idAttr == "data-id" && isArchiveOrNewsRow(attrs, inner) {
			continue
		}

		name := ""
		if tm := morAttrTitleRe.FindStringSubmatch(attrs); tm != nil {
			name = html.UnescapeString(tm[1])
		}
		if name == "" {
			text := html.UnescapeString(morStripTagsRe.ReplaceAllString(inner, " "))
			name = cleanWhitespace(text)
		}
		if name == "" {
			if innerTitle := morAttrTitleRe.FindStringSubmatch(inner); innerTitle != nil {
				name = html.UnescapeString(innerTitle[1])
			}
		}

		pageURL := ""
		if hm := morAttrHrefRe.FindStringSubmatch(attrs); hm != nil {
			pageURL = resolveAbsoluteURL(baseURL, html.UnescapeString(hm[1]))
		} else if hm := morAttrHrefRe.FindStringSubmatch(inner); hm != nil {
			pageURL = resolveAbsoluteURL(baseURL, html.UnescapeString(hm[1]))
		}

		logoURL := extractStationLogoURL(baseURL, inner)

		if name == "" && pageURL != "" {
			if u, err := url.Parse(pageURL); err == nil {
				name = strings.ReplaceAll(strings.Trim(u.Path, "/"), "-", " ")
			}
		}
		if name == "" {
			continue
		}
		upsert(MyOnlineRadioStation{
			ID:                 id,
			Name:               cleanWhitespace(name),
			Country:            country,
			Domain:             baseURL,
			PageURL:            pageURL,
			LogoURL:            logoURL,
			FirmwareCompatible: firmwareCompat,
			Source:             source,
		})
	}

	// 2. Self-closing tags carrying data-rid (e.g. <img data-rid="198" alt="Petőfi Rádió" src="...">).
	for _, m := range morSelfCloseRe.FindAllStringSubmatch(doc, -1) {
		tagName := strings.ToLower(m[1])
		attrs := m[2]
		idMatch := morAttrIDRe.FindStringSubmatch(attrs)
		if idMatch == nil {
			continue
		}
		name := ""
		if tm := morAttrTitleRe.FindStringSubmatch(attrs); tm != nil {
			name = cleanWhitespace(html.UnescapeString(tm[1]))
		}
		logoURL := ""
		if tagName == "img" {
			logoURL = extractImgTagLogoURL(baseURL, attrs)
		}
		if name == "" {
			continue
		}
		upsert(MyOnlineRadioStation{
			ID:                 idMatch[2],
			Name:               name,
			Country:            country,
			Domain:             baseURL,
			LogoURL:            logoURL,
			FirmwareCompatible: firmwareCompat,
			Source:             source,
		})
	}

	// 3. Embedded JSON objects inside <script> blocks or inline data payloads.
	for _, m := range morScriptObjRe.FindAllStringSubmatch(doc, -1) {
		objStr := m[0]
		id := m[1]
		if !IsValidMyOnlineRadioID(id) {
			continue
		}
		name := ""
		if nm := morJSONNameRe.FindStringSubmatch(objStr); nm != nil {
			name = unescapeJSONString(nm[1])
		}
		if name == "" {
			continue
		}
		pageURL := ""
		if sm := morJSONSlugRe.FindStringSubmatch(objStr); sm != nil {
			pageURL = resolveAbsoluteURL(baseURL, unescapeJSONString(sm[1]))
		}
		logoURL := ""
		if lm := morJSONLogoRe.FindStringSubmatch(objStr); lm != nil {
			logoURL = sanitizeStationLogoURL(baseURL, unescapeJSONString(lm[1]))
		}
		upsert(MyOnlineRadioStation{
			ID:                 id,
			Name:               cleanWhitespace(name),
			Country:            country,
			Domain:             baseURL,
			PageURL:            pageURL,
			LogoURL:            logoURL,
			FirmwareCompatible: firmwareCompat,
			Source:             source,
		})
	}

	out := make([]MyOnlineRadioStation, 0, len(byID))
	for _, st := range byID {
		out = append(out, st)
	}
	return out
}

func extractBalancedInner(doc string, start int, tagName string) string {
	lower := strings.ToLower(doc[start:])
	openNeedle := "<" + tagName
	closeNeedle := "</" + tagName
	depth := 1
	pos := 0
	const maxScan = 4096
	for depth > 0 && pos < len(lower) && pos < maxScan {
		nextOpen := strings.Index(lower[pos:], openNeedle)
		nextClose := strings.Index(lower[pos:], closeNeedle)
		if nextClose < 0 {
			break
		}
		if nextOpen >= 0 && nextOpen < nextClose {
			absOpen := pos + nextOpen + len(openNeedle)
			if absOpen < len(lower) && isTagBoundary(lower[absOpen]) {
				depth++
			}
			pos = absOpen
			continue
		}
		absClose := pos + nextClose + len(closeNeedle)
		if absClose < len(lower) && isTagBoundary(lower[absClose]) {
			depth--
			if depth == 0 {
				return doc[start : start+pos+nextClose]
			}
		}
		pos = absClose
	}
	end := start + 512
	if end > len(doc) {
		end = len(doc)
	}
	return doc[start:end]
}

func isTagBoundary(c byte) bool {
	return c == '>' || c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '/'
}

// IsPlaceholderImageURL reports whether rawURL looks like a 1x1 tracking pixel,
// lazy-load spacer, blank/transparent placeholder, or generic MyOnlineRadio site banner.
func IsPlaceholderImageURL(rawURL string) bool {
	s := strings.ToLower(strings.TrimSpace(rawURL))
	if s == "" || strings.HasPrefix(s, "data:") || strings.HasPrefix(s, "javascript:") || strings.HasPrefix(s, "#") {
		return true
	}
	u, err := url.Parse(s)
	if err != nil {
		return true
	}
	if u.Hostname() != "" && morTrackerHostRe.MatchString(u.Hostname()) {
		return true
	}
	if strings.Contains(u.Path, "/public/img/logo/myonlineradio") {
		return true
	}
	if strings.Contains(u.Path, "/tr") && strings.Contains(u.Hostname(), "facebook.") {
		return true
	}
	if morPlaceholderRe.MatchString(u.Path) {
		return true
	}
	if strings.HasSuffix(u.Path, "/a.gif") {
		return true
	}
	if u.RawQuery != "" && strings.Contains(u.RawQuery, "ba_pixel_id") {
		return true
	}
	return false
}

func isUnsupportedRasterURL(rawURL string) bool {
	lower := strings.ToLower(strings.TrimSpace(rawURL))
	if i := strings.IndexAny(lower, "?#"); i >= 0 {
		lower = lower[:i]
	}
	return strings.HasSuffix(lower, ".svg") || strings.HasSuffix(lower, ".svgz")
}

func sanitizeStationLogoURL(baseURL, raw string) string {
	resolved := resolveAbsoluteURL(baseURL, strings.TrimSpace(raw))
	if resolved == "" || IsPlaceholderImageURL(resolved) || isUnsupportedRasterURL(resolved) {
		return ""
	}
	return resolved
}

func parseHTMLAttrs(attrs string) map[string]string {
	out := make(map[string]string)
	for _, m := range morAttrPairRe.FindAllStringSubmatch(attrs, -1) {
		key := strings.ToLower(m[1])
		val := m[2]
		if val == "" {
			val = m[3]
		}
		if val == "" {
			val = m[4]
		}
		out[key] = strings.TrimSpace(html.UnescapeString(val))
	}
	return out
}

func isArchiveOrNewsRow(tagAttrs, inner string) bool {
	attrs := parseHTMLAttrs(tagAttrs)
	cls := strings.ToLower(attrs["class"])
	if strings.Contains(cls, "newlistcontlink") {
		return true
	}
	if strings.Contains(cls, "radio-result-row") && strings.Contains(cls, "fullw") {
		return true
	}
	lowerInner := strings.ToLower(inner)
	if strings.Contains(lowerInner, "<iframe") || strings.Contains(lowerInner, "feltöltve:") || strings.Contains(lowerInner, "feltoltve:") {
		return true
	}
	return false
}

func pickBestSrcsetURL(srcset string) string {
	bestURL := ""
	bestWeight := -1.0
	for _, part := range strings.Split(srcset, ",") {
		fields := strings.Fields(strings.TrimSpace(part))
		if len(fields) == 0 {
			continue
		}
		candURL := fields[0]
		weight := 1.0
		if len(fields) >= 2 {
			desc := strings.ToLower(fields[1])
			if strings.HasSuffix(desc, "w") || strings.HasSuffix(desc, "x") {
				if v, err := strconv.ParseFloat(desc[:len(desc)-1], 64); err == nil && v > 0 {
					weight = v
				}
			}
		}
		if weight > bestWeight {
			bestWeight = weight
			bestURL = candURL
		}
	}
	return bestURL
}

func extractImgTagLogoURL(baseURL, attrsStr string) string {
	attrs := parseHTMLAttrs(attrsStr)
	if attrs["width"] == "1" || attrs["height"] == "1" {
		return ""
	}
	candidates := []string{
		attrs["data-lazy-load"],
		attrs["data-original"],
		attrs["data-src"],
		attrs["data-lazy-src"],
		pickBestSrcsetURL(attrs["data-srcset"]),
		pickBestSrcsetURL(attrs["srcset"]),
		attrs["src"],
	}
	bestWebp := ""
	for _, raw := range candidates {
		resolved := sanitizeStationLogoURL(baseURL, raw)
		if resolved == "" {
			continue
		}
		lowerPath := resolved
		if i := strings.IndexAny(lowerPath, "?#"); i >= 0 {
			lowerPath = lowerPath[:i]
		}
		if strings.HasSuffix(strings.ToLower(lowerPath), ".webp") {
			if bestWebp == "" {
				bestWebp = resolved
			}
			continue
		}
		return resolved
	}
	// Individual MyOnlineRadio station pages serve WebP in src and provide a JPEG fallback in onerror.
	if onErr := attrs["onerror"]; onErr != "" {
		if m := morOnErrorSrcRe.FindStringSubmatch(onErr); m != nil {
			if fb := sanitizeStationLogoURL(baseURL, m[1]); fb != "" {
				return fb
			}
		}
	}
	return bestWebp
}

func extractStationLogoURL(baseURL, htmlFragment string) string {
	best := ""
	bestRank := -1
	for _, m := range morImgTagRe.FindAllStringSubmatch(htmlFragment, -1) {
		cand := extractImgTagLogoURL(baseURL, m[1])
		if cand == "" {
			continue
		}
		rank := logoQualityRank(cand)
		if rank > bestRank {
			bestRank = rank
			best = cand
		}
	}
	return best
}

// extractSearchResultLogos extracts slug -> logo URL mappings from MyOnlineRadio /kereses
// station result cards (<a class="radio-result-row" href="mr3-bartok-radio">...<img src=".../play_250_250.jpg">).
func extractSearchResultLogos(doc, baseURL string) map[string]string {
	out := make(map[string]string)
	for _, loc := range morOpenTagRe.FindAllStringSubmatchIndex(doc, -1) {
		tagName := strings.ToLower(doc[loc[2]:loc[3]])
		if tagName != "a" {
			continue
		}
		attrsStr := doc[loc[4]:loc[5]]
		attrs := parseHTMLAttrs(attrsStr)
		cls := strings.ToLower(attrs["class"])
		if !strings.Contains(cls, "radio-result-row") || strings.Contains(cls, "newlistcontlink") {
			continue
		}
		href := strings.TrimSpace(attrs["href"])
		if href == "" {
			continue
		}
		pageURL := resolveAbsoluteURL(baseURL, href)
		slug := stationPageSlug(pageURL)
		if slug == "" {
			continue
		}
		inner := extractBalancedInner(doc, loc[1], tagName)
		logo := extractStationLogoURL(baseURL, inner)
		if logo == "" {
			continue
		}
		if prev := out[slug]; prev == "" || logoQualityRank(logo) > logoQualityRank(prev) {
			out[slug] = logo
		}
	}
	return out
}

func stationPageSlug(pageURL string) string {
	if pageURL == "" {
		return ""
	}
	u, err := url.Parse(pageURL)
	if err != nil {
		return ""
	}
	slug := strings.Trim(strings.ToLower(u.Path), "/")
	if slug == "" || strings.Contains(slug, "/") {
		return ""
	}
	return slug
}

func logoQualityRank(logoURL string) int {
	lower := strings.ToLower(logoURL)
	if lower == "" {
		return -1
	}
	rank := 10
	if strings.Contains(lower, "/radio_img/") {
		rank += 20
	}
	if strings.Contains(lower, "play_512") {
		rank += 30
	} else if strings.Contains(lower, "play_300") {
		rank += 25
	} else if strings.Contains(lower, "play_250") {
		rank += 20
	} else if strings.Contains(lower, "list_45") {
		rank += 1
	}
	if strings.Contains(lower, ".png") || strings.Contains(lower, ".jpg") || strings.Contains(lower, ".jpeg") {
		rank += 5
	} else if strings.Contains(lower, ".webp") {
		rank -= 8
	}
	return rank
}

var genericRadioTokens = map[string]bool{
	"radio": true, "fm": true, "am": true, "online": true, "live": true, "stream": true, "hu": true,
}

func filterAndRankMOR(items []MyOnlineRadioStation, query string, limit int) []MyOnlineRadioStation {
	normQuery := foldAccents(query)
	if normQuery == "" {
		return []MyOnlineRadioStation{}
	}
	tokens := strings.Fields(normQuery)
	distinctiveTokens := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		if !genericRadioTokens[tok] {
			distinctiveTokens = append(distinctiveTokens, tok)
		}
	}
	if len(distinctiveTokens) == 0 {
		distinctiveTokens = tokens
	}

	byID := make(map[string]MyOnlineRadioStation, len(items))
	for _, it := range items {
		if !IsValidMyOnlineRadioID(it.ID) {
			continue
		}
		nameFold := foldAccents(it.Name)
		slugFold := ""
		if it.PageURL != "" {
			if u, err := url.Parse(it.PageURL); err == nil {
				slugFold = foldAccents(strings.ReplaceAll(strings.Trim(u.Path, "/"), "-", " "))
			}
		}

		score := 0
		exact := false
		switch {
		case it.ID == strings.TrimSpace(query):
			score = 120
			exact = true
		case nameFold != "" && nameFold == normQuery:
			score = 100
			exact = true
		case slugFold != "" && slugFold == normQuery:
			score = 95
			exact = true
		case strings.HasPrefix(nameFold, normQuery):
			score = 80
		case strings.Contains(nameFold, normQuery):
			score = 65
		case slugFold != "" && strings.Contains(slugFold, normQuery):
			score = 55
		default:
			matchedAll := 0
			for _, tok := range tokens {
				if strings.Contains(nameFold, tok) || (slugFold != "" && strings.Contains(slugFold, tok)) {
					matchedAll++
				}
			}
			matchedDistinct := 0
			for _, tok := range distinctiveTokens {
				if strings.Contains(nameFold, tok) || (slugFold != "" && strings.Contains(slugFold, tok)) {
					matchedDistinct++
				}
			}
			if matchedAll == len(tokens) && matchedAll > 0 {
				score = 50
			} else if matchedDistinct == len(distinctiveTokens) && matchedDistinct > 0 {
				score = 35
			}
		}

		if score == 0 {
			continue
		}
		it.score = score
		it.ExactMatch = exact

		if prev, exists := byID[it.ID]; !exists || it.score > prev.score {
			if exists {
				if it.Name == "" {
					it.Name = prev.Name
				}
				if it.PageURL == "" {
					it.PageURL = prev.PageURL
				}
				if it.LogoURL == "" {
					it.LogoURL = prev.LogoURL
				}
				if it.CurrentTitle == "" {
					it.CurrentTitle = prev.CurrentTitle
				}
			}
			byID[it.ID] = it
		}
	}

	out := make([]MyOnlineRadioStation, 0, len(byID))
	for _, st := range byID {
		out = append(out, st)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].score != out[j].score {
			return out[i].score > out[j].score
		}
		if len(out[i].Name) != len(out[j].Name) {
			return len(out[i].Name) < len(out[j].Name)
		}
		return out[i].ID < out[j].ID
	})

	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func extractPageTitle(doc string) string {
	if m := morHeadingRe.FindStringSubmatch(doc); m != nil {
		if t := cleanWhitespace(html.UnescapeString(morStripTagsRe.ReplaceAllString(m[1], " "))); t != "" {
			return t
		}
	}
	if m := morTitleTagRe.FindStringSubmatch(doc); m != nil {
		t := cleanWhitespace(html.UnescapeString(morStripTagsRe.ReplaceAllString(m[1], " ")))
		if idx := strings.Index(t, " - "); idx > 0 {
			t = strings.TrimSpace(t[:idx])
		}
		if idx := strings.Index(t, " | "); idx > 0 {
			t = strings.TrimSpace(t[:idx])
		}
		return t
	}
	return ""
}

func firstValidMORID(values ...any) string {
	for _, v := range values {
		switch x := v.(type) {
		case string:
			s := strings.TrimSpace(x)
			if IsValidMyOnlineRadioID(s) {
				return s
			}
		case float64:
			if x > 0 && x == float64(int64(x)) {
				s := strconv.FormatInt(int64(x), 10)
				if IsValidMyOnlineRadioID(s) {
					return s
				}
			}
		case int:
			if x > 0 {
				s := strconv.Itoa(x)
				if IsValidMyOnlineRadioID(s) {
					return s
				}
			}
		case json.Number:
			s := strings.TrimSpace(x.String())
			if IsValidMyOnlineRadioID(s) {
				return s
			}
		}
	}
	return ""
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func resolveAbsoluteURL(baseURL, raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.HasPrefix(s, "javascript:") || strings.HasPrefix(s, "#") {
		return ""
	}
	if strings.HasPrefix(s, "//") {
		return "https:" + s
	}
	base, err := url.Parse(baseURL)
	if err != nil {
		return sanitizeHTTPURL(s)
	}
	ref, err := url.Parse(s)
	if err != nil {
		return ""
	}
	resolved := base.ResolveReference(ref)
	return sanitizeHTTPURL(resolved.String())
}

func unescapeJSONString(raw string) string {
	var s string
	if err := json.Unmarshal([]byte(`"`+raw+`"`), &s); err == nil {
		return s
	}
	return strings.ReplaceAll(raw, `\/`, `/`)
}

// foldAccents converts common Hungarian and European diacritics to lowercase ASCII equivalents
// for accent-insensitive station name matching (e.g. "petofi" matches "Petőfi Rádió").
func foldAccents(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case 'á', 'à', 'â', 'ä', 'ã', 'å', 'ā', 'ă', 'ą':
			b.WriteByte('a')
		case 'é', 'è', 'ê', 'ë', 'ē', 'ĕ', 'ė', 'ę', 'ě':
			b.WriteByte('e')
		case 'í', 'ì', 'î', 'ï', 'ī', 'ĭ', 'į':
			b.WriteByte('i')
		case 'ó', 'ò', 'ô', 'ö', 'ő', 'õ', 'ō', 'ŏ', 'ø':
			b.WriteByte('o')
		case 'ú', 'ù', 'û', 'ü', 'ű', 'ũ', 'ū', 'ŭ', 'ů', 'ų':
			b.WriteByte('u')
		case 'ý', 'ÿ':
			b.WriteByte('y')
		case 'ñ', 'ń', 'ň':
			b.WriteByte('n')
		case 'ç', 'ć', 'č':
			b.WriteByte('c')
		case 'ß':
			b.WriteString("ss")
		case 'ş', 'ș', 'ś', 'š':
			b.WriteByte('s')
		case 'ţ', 'ț', 'ť':
			b.WriteByte('t')
		case 'ž', 'ź', 'ż':
			b.WriteByte('z')
		case 'ř':
			b.WriteByte('r')
		case 'ď':
			b.WriteByte('d')
		case 'ľ', 'ĺ', 'ł':
			b.WriteByte('l')
		default:
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				b.WriteRune(r)
			} else {
				b.WriteByte(' ')
			}
		}
	}
	return strings.TrimSpace(multiSpaceRe.ReplaceAllString(b.String(), " "))
}
