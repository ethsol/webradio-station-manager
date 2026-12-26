package meta

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

type rbStation struct {
	Name        string `json:"name"`
	URL         string `json:"url"`
	URLResolved string `json:"url_resolved"`
	Codec       string `json:"codec"`
	Bitrate     int    `json:"bitrate"`
	Votes       int    `json:"votes"`
	LastCheckOK int    `json:"lastcheckok"`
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

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", a.cfg.UserAgent)
	req.Header.Set("Accept", "application/json")

	resp, err := a.httpClient.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil {
		return nil
	}

	var items []rbStation
	if err := json.Unmarshal(body, &items); err != nil {
		return nil
	}
	if len(items) == 0 {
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
		sample := a.sampleStream(ctx, altURL, item.Name)

		if sample.Title != "" && !sample.Suspicious {
			matchLabel := "Radio Browser alternatíva"
			if exact {
				matchLabel = "Radio Browser (pontos névegyezés)"
			}
			// If the alternative stream gives embedded metadata directly, keep MetaSource empty
			// when switching to its URL. Also report the stream title so the user can verify it matches.
			note := "Az alternatív stream beágyazott metaadatot küld (URL csere után a MetaSource üresen hagyható)."
			if sample.Source == SourceEmbeddedOgg {
				note = "Az alternatív Ogg stream beágyazott tageket küld (URL csere után a MetaSource üresen hagyható)."
			}
			results = append(results, Candidate{
				MatchType:  MatchAlternative,
				SourceKind: SourceRadioBrowser,
				Label:      matchLabel,
				URL:        altURL,
				MetaSource: "",
				Title:      sample.Title,
				ExactName:  exact,
				Codec:      strings.TrimSpace(item.Codec),
				Bitrate:    item.Bitrate,
				Compatible: true,
				Note:       note,
			})
			continue
		}

		// Try Icecast/Shoutcast status page on the alternative host.
		statusCands := a.probeStatusPages(ctx, altURL)
		if len(statusCands) > 0 {
			sc := statusCands[0]
			matchLabel := "Radio Browser alternatíva + " + sc.Label
			if exact {
				matchLabel = "Radio Browser (pontos név) + " + sc.Label
			}
			results = append(results, Candidate{
				MatchType:  MatchAlternative,
				SourceKind: SourceRadioBrowser,
				Label:      matchLabel,
				URL:        altURL,
				MetaSource: sc.MetaSource,
				Title:      sc.Title,
				ExactName:  exact,
				Codec:      strings.TrimSpace(item.Codec),
				Bitrate:    item.Bitrate,
				Compatible: sc.Compatible,
				Note:       sc.Note,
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
