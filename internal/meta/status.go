package meta

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const firmwareMaxStatusBytes = 24 * 1024

var (
	htmlTagRe       = regexp.MustCompile(`(?s)<[^>]+>`)
	htmlRoundboxRe  = regexp.MustCompile(`(?is)<div[^>]*class=["'][^"']*roundbox[^"']*["'][^>]*>(.*?)</div>`)
	htmlMountRe     = regexp.MustCompile(`(?is)Mount\s*Point\s*([^<\s]+)`)
	htmlSongRe      = regexp.MustCompile(`(?is)(?:Current\s*Song|Currently\s*playing)\s*:?\s*</td>\s*<td[^>]*>(.*?)</td>`)
	shoutcastBodyRe = regexp.MustCompile(`(?is)<body[^>]*>(.*?)</body>`)
)

// probeStatusPages checks Icecast (status-json.xsl, status.xsl) and Shoutcast
// (stats?json=1, 7.html) status endpoints on the stream's host and matches the mountpoint.
func (a *Analyzer) probeStatusPages(ctx context.Context, streamURL string) []Candidate {
	parsed, err := url.Parse(strings.TrimSpace(streamURL))
	if err != nil || parsed.Hostname() == "" {
		return nil
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil
	}
	origin := scheme + "://" + parsed.Host
	mount := cleanMountPath(parsed.Path)

	var candidates []Candidate

	// 1. Icecast JSON: status-json.xsl (preferred, natively supported by FusionBeat firmware!)
	iceJSONURL := origin + "/status-json.xsl"
	if body, status, err := a.fetchStatusBody(ctx, iceJSONURL); err == nil && status == http.StatusOK {
		if cand, ok := parseIcecastJSON(body, iceJSONURL, mount); ok {
			candidates = append(candidates, cand)
			return candidates
		}
		// Some Icecast servers return a filtered response only when ?mount=/... is passed.
		if mount != "" && mount != "/" {
			withMount := iceJSONURL + "?mount=" + escapeMountQuery(mount)
			if body2, status2, err2 := a.fetchStatusBody(ctx, withMount); err2 == nil && status2 == http.StatusOK {
				if cand, ok := parseIcecastJSON(body2, iceJSONURL, mount); ok {
					candidates = append(candidates, cand)
					return candidates
				}
			}
		}
	}

	// 2. Icecast HTML: status.xsl
	iceXSLURL := origin + "/status.xsl"
	if body, status, err := a.fetchStatusBody(ctx, iceXSLURL); err == nil && status == http.StatusOK {
		if cand, ok := parseIcecastXSL(body, iceXSLURL, mount); ok {
			candidates = append(candidates, cand)
			return candidates
		}
	}

	// 3. Shoutcast v2 JSON: stats?json=1 (and stats?sid=1&json=1 fallback)
	for _, scURL := range []string{origin + "/stats?json=1", origin + "/stats?sid=1&json=1"} {
		if body, status, err := a.fetchStatusBody(ctx, scURL); err == nil && status == http.StatusOK {
			if cand, ok := parseShoutcastJSON(body, scURL); ok {
				candidates = append(candidates, cand)
				return candidates
			}
		}
	}

	// 4. Shoutcast v1 CSV/HTML: 7.html
	sc7URL := origin + "/7.html"
	if body, status, err := a.fetchStatusBody(ctx, sc7URL); err == nil && status == http.StatusOK {
		if cand, ok := parseShoutcast7HTML(body, sc7URL); ok {
			candidates = append(candidates, cand)
			return candidates
		}
	}

	return candidates
}

func (a *Analyzer) fetchStatusBody(ctx context.Context, targetURL string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", a.cfg.UserAgent)
	req.Header.Set("Accept", "application/json, text/html, text/plain;q=0.9, */*;q=0.5")
	req.Header.Set("Accept-Encoding", "identity")

	resp, err := a.httpClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, int64(a.cfg.MaxStatusBytes)+1))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	if len(body) > a.cfg.MaxStatusBytes {
		return nil, resp.StatusCode, fmt.Errorf("status page too large (%d+ bytes)", a.cfg.MaxStatusBytes)
	}
	return body, resp.StatusCode, nil
}

type icecastResponse struct {
	IceStats struct {
		Source json.RawMessage `json:"source"`
	} `json:"icestats"`
}

type icecastSource struct {
	ListenURL string `json:"listenurl"`
	Title     string `json:"title"`
	Artist    string `json:"artist"`
	Bitrate   any    `json:"bitrate"`
	ServerType string `json:"server_type"`
}

// parseIcecastJSON parses an Icecast status-json.xsl payload and matches the stream mountpoint.
func parseIcecastJSON(body []byte, baseURL, mount string) (Candidate, bool) {
	var parsed icecastResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return Candidate{}, false
	}
	raw := strings.TrimSpace(string(parsed.IceStats.Source))
	if raw == "" || raw == "null" {
		return Candidate{}, false
	}

	var sources []icecastSource
	isArray := false
	if strings.HasPrefix(raw, "[") {
		isArray = true
		if err := json.Unmarshal(parsed.IceStats.Source, &sources); err != nil {
			return Candidate{}, false
		}
	} else if strings.HasPrefix(raw, "{") {
		var single icecastSource
		if err := json.Unmarshal(parsed.IceStats.Source, &single); err != nil {
			return Candidate{}, false
		}
		sources = []icecastSource{single}
	} else {
		return Candidate{}, false
	}

	if len(sources) == 0 {
		return Candidate{}, false
	}

	var matched *icecastSource
	targetMount := cleanMountPath(mount)
	if isArray || len(sources) > 1 {
		if targetMount == "" {
			return Candidate{}, false
		}
		for i := range sources {
			srcMount := extractListenMount(sources[i].ListenURL)
			if srcMount != "" && srcMount == targetMount {
				if matched != nil {
					// Ambiguous duplicate mountpoint (firmware rejects ambiguous matches).
					return Candidate{}, false
				}
				matched = &sources[i]
			}
		}
		if matched == nil {
			return Candidate{}, false
		}
	} else {
		// Single source: verify mountpoint matches if both are present.
		srcMount := extractListenMount(sources[0].ListenURL)
		if targetMount != "" && targetMount != "/" && srcMount != "" && srcMount != targetMount {
			return Candidate{}, false
		}
		matched = &sources[0]
	}

	title := cleanStatusTitle(matched.Artist, matched.Title)
	if title == "" {
		return Candidate{}, false
	}

	metaURL := baseURL
	if isArray && targetMount != "" {
		metaURL = baseURL + "?mount=" + escapeMountQuery(targetMount)
	}
	validatedURL, ok := validateMetaURL(metaURL)
	if !ok {
		return Candidate{}, false
	}

	note := "Icecast status-json.xsl (FusionBeat compatible)"
	noteCode := "icecast_json_compatible"
	var noteParams map[string]string
	compatible := true
	if len(body) > firmwareMaxStatusBytes {
		sizeKB := (len(body) + 1023) / 1024
		note = fmt.Sprintf("Icecast JSON (%d KB > 24 KB firmware limit)", sizeKB)
		noteCode = "icecast_json_too_large"
		noteParams = map[string]string{"sizeKB": fmt.Sprintf("%d", sizeKB)}
		compatible = false
	}

	return Candidate{
		MatchType:  MatchExact,
		SourceKind: SourceIcecast,
		Label:      "Icecast JSON (exact mount)",
		LabelCode:  "icecast_json_exact",
		MetaSource: validatedURL,
		Title:      title,
		Bitrate:    parseAnyInt(matched.Bitrate),
		Compatible: compatible,
		Note:       note,
		NoteCode:   noteCode,
		NoteParams: noteParams,
	}, true
}

// parseIcecastXSL parses Icecast status.xsl HTML pages and matches mountpoint blocks.
func parseIcecastXSL(body []byte, statusURL, mount string) (Candidate, bool) {
	text := normalizeText(body)
	if text == "" {
		return Candidate{}, false
	}
	rawStr := string(body)
	targetMount := cleanMountPath(mount)
	blocks := htmlRoundboxRe.FindAllStringSubmatch(rawStr, -1)
	if len(blocks) == 0 {
		blocks = [][]string{{rawStr, rawStr}}
	}

	for _, blk := range blocks {
		content := blk[1]
		if targetMount != "" && targetMount != "/" {
			m := htmlMountRe.FindStringSubmatch(content)
			if len(m) < 2 {
				continue
			}
			blockMount := cleanMountPath(html.UnescapeString(strings.TrimSpace(m[1])))
			if blockMount != targetMount {
				continue
			}
		}
		songMatch := htmlSongRe.FindStringSubmatch(content)
		if len(songMatch) < 2 {
			continue
		}
		stripped := htmlTagRe.ReplaceAllString(songMatch[1], " ")
		title := cleanStatusTitle("", html.UnescapeString(stripped))
		if title == "" {
			continue
		}
		metaURL := statusURL
		if targetMount != "" && targetMount != "/" {
			metaURL = statusURL + "?mount=" + escapeMountQuery(targetMount)
		}
		validatedURL, ok := validateMetaURL(metaURL)
		if !ok {
			return Candidate{}, false
		}
		return Candidate{
			MatchType:  MatchExact,
			SourceKind: SourceIcecast,
			Label:      "Icecast status.xsl (HTML)",
			LabelCode:  "icecast_xsl_html",
			MetaSource: validatedURL,
			Title:      title,
			Compatible: false,
			Note:       "HTML status page match (firmware prefers status-json.xsl directly).",
			NoteCode:   "icecast_html_note",
		}, true
	}

	return Candidate{}, false
}

// parseShoutcastJSON parses Shoutcast v2 /stats?json=1 responses.
func parseShoutcastJSON(body []byte, statusURL string) (Candidate, bool) {
	var payload struct {
		SongTitle    string `json:"songtitle"`
		Bitrate      any    `json:"bitrate"`
		StreamStatus any    `json:"streamstatus"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return Candidate{}, false
	}
	title := cleanStatusTitle("", payload.SongTitle)
	if title == "" {
		return Candidate{}, false
	}
	validatedURL, ok := validateMetaURL(statusURL)
	if !ok {
		return Candidate{}, false
	}
	return Candidate{
		MatchType:  MatchExact,
		SourceKind: SourceShoutcast,
		Label:      "Shoutcast stats?json=1",
		LabelCode:  "shoutcast_json",
		MetaSource: validatedURL,
		Title:      title,
		Bitrate:    parseAnyInt(payload.Bitrate),
		Compatible: false,
		Note:       "Shoutcast JSON match (verify firmware compatibility).",
		NoteCode:   "shoutcast_json_note",
	}, true
}

// parseShoutcast7HTML parses Shoutcast v1 /7.html responses:
// listeners,status,peak,max,unique,bitrate,songtitle
func parseShoutcast7HTML(body []byte, statusURL string) (Candidate, bool) {
	raw := string(body)
	if m := shoutcastBodyRe.FindStringSubmatch(raw); len(m) >= 2 {
		raw = m[1]
	}
	raw = html.UnescapeString(htmlTagRe.ReplaceAllString(raw, ""))
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return Candidate{}, false
	}
	parts := strings.SplitN(raw, ",", 7)
	if len(parts) < 7 {
		return Candidate{}, false
	}
	title := cleanStatusTitle("", parts[6])
	if title == "" {
		return Candidate{}, false
	}
	validatedURL, ok := validateMetaURL(statusURL)
	if !ok {
		return Candidate{}, false
	}
	bitrate, _ := strconv.Atoi(strings.TrimSpace(parts[5]))
	return Candidate{
		MatchType:  MatchExact,
		SourceKind: SourceShoutcast,
		Label:      "Shoutcast 7.html",
		LabelCode:  "shoutcast_7html",
		MetaSource: validatedURL,
		Title:      title,
		Bitrate:    bitrate,
		Compatible: false,
		Note:       "Shoutcast 7.html match (firmware supports Icecast status-json.xsl directly).",
		NoteCode:   "shoutcast_7html_note",
	}, true
}

func cleanMountPath(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if idx := strings.IndexAny(s, "?#"); idx >= 0 {
		s = s[:idx]
	}
	if !strings.HasPrefix(s, "/") {
		s = "/" + s
	}
	return s
}

func extractListenMount(listenURL string) string {
	s := strings.TrimSpace(listenURL)
	if s == "" {
		return ""
	}
	parsed, err := url.Parse(s)
	if err != nil {
		return ""
	}
	return cleanMountPath(parsed.Path)
}

func escapeMountQuery(mount string) string {
	// Preserve '/' in mount path for readability and firmware query matching, while encoding spaces as %20.
	escaped := url.QueryEscape(mount)
	escaped = strings.ReplaceAll(escaped, "+", "%20")
	return strings.ReplaceAll(escaped, "%2F", "/")
}

func parseAnyInt(v any) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case int:
		return x
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(x))
		return n
	default:
		return 0
	}
}
