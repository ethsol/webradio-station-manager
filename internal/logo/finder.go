package logo

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"webradio-station-manager/internal/meta"
)

type rbLogoStation struct {
	Name        string `json:"name"`
	URL         string `json:"url"`
	URLResolved string `json:"url_resolved"`
	Homepage    string `json:"homepage"`
	Favicon     string `json:"favicon"`
	Votes       int    `json:"votes"`
}

// Finder discovers candidate logo image URLs for a station in strict station-specific priority:
//  1. Radio Browser API (stream URL match first; if its favicon is empty/unusable, continues to
//     name and cleaned-name matches to collect non-empty favicons).
//  2. TuneIn OPML Search API (parallel discovery using station-name matching and CDN fallbacks).
//  3. MyOnlineRadio station-specific logo (always queried when a numeric MetaSource ID is given,
//     and whenever Radio Browser did not yield an exact favicon match).
//  4. Public image search fallback (Wikimedia Commons / MediaWiki API) when neither Radio Browser,
//     TuneIn, nor MyOnlineRadio returned a logo candidate.
//  5. Homepage and stream-host HTML scraping (apple-touch-icon, og:image, twitter:image, icon)
//     with lower scores, marking root/aggregator portal images as Generic fallbacks.
//  6. Blind origin icon paths (/apple-touch-icon.png, /favicon.png, /favicon.ico) as lowest fallback.
type Finder struct {
	radioBrowserURL    string
	tuneInSearchURL    string
	myOnlineRadio      *meta.MyOnlineRadioClient
	imageSearchURL     string
	imageSearchTimeout time.Duration
	downloader         *Downloader
}

// NewFinder constructs a logo candidate Finder.
func NewFinder(cfg Config, downloader *Downloader) *Finder {
	c := cfg.withDefaults()
	if downloader == nil {
		downloader = NewDownloader(c)
	}
	return &Finder{
		radioBrowserURL:    strings.TrimRight(c.RadioBrowserURL, "/"),
		tuneInSearchURL:    strings.TrimSpace(c.TuneInSearchURL),
		myOnlineRadio:      c.MyOnlineRadio,
		imageSearchURL:     strings.TrimSpace(c.ImageSearchURL),
		imageSearchTimeout: c.ImageSearchTimeout,
		downloader:         downloader,
	}
}

// FindCandidates collects and ranks logo candidates for the given station name and stream URL.
func (f *Finder) FindCandidates(ctx context.Context, stationName, streamURL string) []Candidate {
	return f.FindCandidatesWithMeta(ctx, stationName, streamURL, "")
}

// FindCandidatesWithMeta collects and ranks logo candidates using an optional MetaSource hint
// (for example a numeric MyOnlineRadio station ID such as "198").
func (f *Finder) FindCandidatesWithMeta(ctx context.Context, stationName, streamURL, metaSource string) []Candidate {
	var all []Candidate
	seen := make(map[string]bool)
	addCandidate := func(c Candidate) {
		u, err := ValidateHTTPURL(c.URL)
		if err != nil {
			return
		}
		if isLikelyUnsupportedURL(u.Path) {
			return
		}
		norm := normalizeCandidateURL(u)
		if seen[norm] {
			return
		}
		seen[norm] = true
		c.URL = u.String()
		all = append(all, c)
	}

	homepages := make([]string, 0, 3)
	seenPages := make(map[string]bool)
	addHomepage := func(raw string) {
		u, err := ValidateHTTPURL(raw)
		if err != nil {
			return
		}
		norm := normalizeCandidateURL(u)
		if seenPages[norm] {
			return
		}
		seenPages[norm] = true
		homepages = append(homepages, u.String())
	}

	metaID := ""
	if trimmed := strings.TrimSpace(metaSource); meta.IsValidMyOnlineRadioID(trimmed) {
		metaID = trimmed
	}

	// 1 & 2. Run Radio Browser, TuneIn, and (when a numeric MetaSource ID is explicitly configured)
	// MyOnlineRadio in parallel. Bounded sub-timeouts ensure slow external hosts cannot stall
	// candidate discovery past the 15s HTTP handler timeout.
	var (
		rbCands     []Candidate
		rbHomepages []string
		tiCands     []Candidate
		morCands    []Candidate
		wg          sync.WaitGroup
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		rbCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		rbCands, rbHomepages = f.searchRadioBrowser(rbCtx, stationName, streamURL)
	}()
	if f.tuneInSearchURL != "" && strings.TrimSpace(stationName) != "" && ctx.Err() == nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tiCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()
			tiCands = f.searchTuneIn(tiCtx, stationName)
		}()
	}
	if metaID != "" && f.myOnlineRadio != nil && ctx.Err() == nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			morCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()
			morCands = f.searchMyOnlineRadio(morCtx, stationName, metaID)
		}()
	}
	wg.Wait()

	hasExactRB := false
	for _, c := range rbCands {
		if c.MatchExact {
			hasExactRB = true
		}
		addCandidate(c)
	}
	for _, hp := range rbHomepages {
		addHomepage(hp)
	}
	for _, c := range tiCands {
		addCandidate(c)
	}

	if metaID == "" && !hasExactRB && f.myOnlineRadio != nil && ctx.Err() == nil {
		morCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		morCands = f.searchMyOnlineRadio(morCtx, stationName, "")
		cancel()
	}
	if metaID != "" || !hasExactRB {
		for _, c := range morCands {
			addCandidate(c)
		}
	}

	// 3. Public image search fallback when neither Radio Browser, TuneIn, nor MyOnlineRadio returned a logo.
	if len(rbCands) == 0 && len(tiCands) == 0 && len(morCands) == 0 && f.imageSearchURL != "" && ctx.Err() == nil {
		for _, c := range f.searchImageFallback(ctx, stationName) {
			addCandidate(c)
		}
	}

	// 4. Inspect stream host origin as a homepage source (lowest fallback tier).
	if origin := originURL(streamURL); origin != "" {
		addHomepage(origin)
	}

	// Fetch HTML pages (up to 2 homepages) concurrently with a short per-page timeout.
	fetchCount := len(homepages)
	if fetchCount > 2 {
		fetchCount = 2
	}
	if fetchCount > 0 && ctx.Err() == nil {
		pageIcons := make([][]Candidate, fetchCount)
		var htmlWG sync.WaitGroup
		for i := 0; i < fetchCount; i++ {
			htmlWG.Add(1)
			go func(idx int, hp string) {
				defer htmlWG.Done()
				hpCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
				defer cancel()
				body, finalURL, err := f.downloader.FetchHTML(hpCtx, hp)
				if err != nil {
					return
				}
				pageIcons[idx] = ExtractHTMLIconsWithContext(body, finalURL, stationName, hp)
			}(i, homepages[i])
		}
		htmlWG.Wait()
		for _, icons := range pageIcons {
			for _, c := range icons {
				addCandidate(c)
			}
		}
	}

	// 5. Blind origin fallback icon paths (always lowest priority and flagged Generic).
	for _, hp := range homepages {
		origin := originURL(hp)
		if origin == "" {
			continue
		}
		addCandidate(Candidate{
			URL:     origin + "/apple-touch-icon.png",
			Source:  SourceOriginIcon,
			Label:   "Hoszt apple-touch-icon.png",
			Score:   18,
			Generic: true,
		})
		addCandidate(Candidate{
			URL:     origin + "/favicon.png",
			Source:  SourceOriginIcon,
			Label:   "Hoszt favicon.png",
			Score:   14,
			Generic: true,
		})
		addCandidate(Candidate{
			URL:     origin + "/favicon.ico",
			Source:  SourceOriginIcon,
			Label:   "Hoszt favicon.ico",
			Score:   10,
			Generic: true,
		})
	}

	sort.SliceStable(all, func(i, j int) bool {
		if all[i].Score != all[j].Score {
			return all[i].Score > all[j].Score
		}
		if all[i].Generic != all[j].Generic {
			return !all[i].Generic
		}
		return all[i].SizeHint > all[j].SizeHint
	})
	return all
}

func (f *Finder) searchRadioBrowser(ctx context.Context, stationName, streamURL string) ([]Candidate, []string) {
	if f.radioBrowserURL == "" {
		return nil, nil
	}
	name := strings.TrimSpace(stationName)
	targetURL := strings.TrimSpace(streamURL)

	var candidates []Candidate
	var homepages []string
	byURLName := ""

	// 1a. Try exact stream URL lookup first (handles custom station names like "Bartók Rádió (Mock)").
	if targetURL != "" {
		if ctx.Err() != nil {
			return candidates, homepages
		}
		endpoint := fmt.Sprintf("%s/json/stations/byurl?url=%s", f.radioBrowserURL, url.QueryEscape(targetURL))
		items, err := f.fetchRadioBrowserItems(ctx, endpoint)
		if err == nil {
			if len(items) == 0 && strings.HasPrefix(strings.ToLower(targetURL), "https://") {
				altURL := "http://" + targetURL[len("https://"):]
				altEndpoint := fmt.Sprintf("%s/json/stations/byurl?url=%s", f.radioBrowserURL, url.QueryEscape(altURL))
				if altItems, altErr := f.fetchRadioBrowserItems(ctx, altEndpoint); altErr == nil {
					items = altItems
				}
			}
			if len(items) > 0 {
				for _, it := range items {
					if byURLName == "" && strings.TrimSpace(it.Name) != "" {
						byURLName = strings.TrimSpace(it.Name)
					}
				}
				cands, hps := scoreRadioBrowserItems(items, name, targetURL, true)
				candidates = append(candidates, cands...)
				homepages = append(homepages, hps...)
			}
		}
		// Only stop here if byurl actually produced at least one usable non-empty favicon!
		if len(candidates) > 0 {
			sort.SliceStable(candidates, func(i, j int) bool {
				return candidates[i].Score > candidates[j].Score
			})
			return candidates, homepages
		}
	}

	// 1b. Search by station name (also reached when byurl matched a record with an empty favicon!).
	if name != "" {
		nameCandidates, nameHomepages := f.searchRadioBrowserByName(ctx, name, targetURL)
		candidates = append(candidates, nameCandidates...)
		homepages = append(homepages, nameHomepages...)

		// 1c. Fallback: strip trailing parenthetical suffixes such as "(Mock)" when no favicon was found.
		if len(nameCandidates) == 0 && ctx.Err() == nil {
			cleaned := stripParentheticalSuffix(name)
			if cleaned != "" && !strings.EqualFold(cleaned, name) {
				fbCands, fbHomepages := f.searchRadioBrowserByName(ctx, cleaned, targetURL)
				candidates = append(candidates, fbCands...)
				homepages = append(homepages, fbHomepages...)
			}
		}
	}

	// 1d. If byurl gave us an official station name that differs from the user's custom label
	// and we still found no favicon, try searching Radio Browser by that official name too.
	if len(candidates) == 0 && byURLName != "" && ctx.Err() == nil &&
		foldMatchName(byURLName) != foldMatchName(name) {
		altCands, altHomepages := f.searchRadioBrowserByName(ctx, byURLName, targetURL)
		candidates = append(candidates, altCands...)
		homepages = append(homepages, altHomepages...)
	}

	sort.SliceStable(candidates, func(i, j int) bool {
		return candidates[i].Score > candidates[j].Score
	})
	return candidates, homepages
}

func (f *Finder) searchRadioBrowserByName(ctx context.Context, name, targetURL string) ([]Candidate, []string) {
	endpoint := fmt.Sprintf("%s/json/stations/search?name=%s&limit=20&hidebroken=false&order=votes&reverse=true",
		f.radioBrowserURL, url.QueryEscape(name))
	items, err := f.fetchRadioBrowserItems(ctx, endpoint)
	if err != nil || len(items) == 0 {
		return nil, nil
	}
	return scoreRadioBrowserItems(items, name, targetURL, false)
}

func (f *Finder) fetchRadioBrowserItems(ctx context.Context, endpoint string) ([]rbLogoStation, error) {
	body, err := f.downloader.FetchJSON(ctx, endpoint, 1<<20)
	if err != nil {
		return nil, err
	}
	var items []rbLogoStation
	if err := json.Unmarshal(body, &items); err != nil {
		return nil, err
	}
	return items, nil
}

func scoreRadioBrowserItems(items []rbLogoStation, targetName, targetURL string, fromByURL bool) ([]Candidate, []string) {
	normTargetName := foldMatchName(targetName)

	var candidates []Candidate
	var homepages []string
	for _, item := range items {
		urlMatch := false
		for _, u := range []string{item.URL, item.URLResolved} {
			if sameStreamURL(u, targetURL) {
				urlMatch = true
				break
			}
		}
		normItemName := foldMatchName(item.Name)
		nameMatch := normTargetName != "" && normItemName == normTargetName
		partialMatch := normTargetName != "" && strings.Contains(normItemName, normTargetName)

		fav := strings.TrimSpace(item.Favicon)
		if fav != "" && isUsableCandidateURL(fav) {
			score := 55
			label := "Radio Browser favicon"
			exact := false
			switch {
			case urlMatch:
				score = 98
				label = "Radio Browser (URL match)"
				exact = true
			case fromByURL:
				score = 94
				label = "Radio Browser (URL match)"
				exact = true
			case nameMatch:
				score = 90
				label = "Radio Browser (exact name match)"
				exact = true
			case partialMatch:
				score = 72
				label = "Radio Browser (partial name match)"
			}
			// Prefer PNG slightly over ICO when scores are close, without reordering priority tiers.
			lowerFav := strings.ToLower(fav)
			if strings.Contains(lowerFav, ".png") {
				score += 2
			} else if strings.Contains(lowerFav, ".ico") {
				score -= 4
			}
			candidates = append(candidates, Candidate{
				URL:        fav,
				Source:     SourceRadioBrowser,
				Label:      label,
				Score:      score,
				MatchExact: exact,
			})
		}

		if hp := strings.TrimSpace(item.Homepage); hp != "" && (urlMatch || fromByURL || nameMatch || len(homepages) == 0) {
			homepages = append(homepages, hp)
		}
	}
	return candidates, homepages
}

func (f *Finder) searchMyOnlineRadio(ctx context.Context, stationName, metaID string) []Candidate {
	query := stripParentheticalSuffix(stationName)
	if query == "" {
		query = strings.TrimSpace(stationName)
	}
	if query == "" && metaID == "" {
		return nil
	}

	var stations []meta.MyOnlineRadioStation
	seenIDs := make(map[string]bool)
	appendStations := func(items []meta.MyOnlineRadioStation) {
		for _, st := range items {
			if st.ID != "" && seenIDs[st.ID] {
				continue
			}
			if st.ID != "" {
				seenIDs[st.ID] = true
			}
			stations = append(stations, st)
		}
	}

	// Query by cleaned name first (fast search endpoint hit; also matches metaID when present in results).
	if query != "" && ctx.Err() == nil {
		if res, err := f.myOnlineRadio.Search(ctx, meta.MyOnlineRadioQuery{
			Query: query,
			Limit: 5,
		}); err == nil {
			appendStations(res.Stations)
		}
	}

	// If a numeric MetaSource ID was supplied and wasn't returned by the name query, search by ID directly.
	if metaID != "" && !seenIDs[metaID] && ctx.Err() == nil {
		if res, err := f.myOnlineRadio.Search(ctx, meta.MyOnlineRadioQuery{
			Query: metaID,
			Limit: 5,
		}); err == nil {
			appendStations(res.Stations)
		}
	}

	normQuery := foldMatchName(query)
	var out []Candidate
	for _, st := range stations {
		logoURL := strings.TrimSpace(st.LogoURL)
		if logoURL == "" || !isUsableCandidateURL(logoURL) {
			continue
		}
		idMatch := metaID != "" && st.ID == metaID
		nameExact := st.ExactMatch || (normQuery != "" && foldMatchName(st.Name) == normQuery)
		score := 68
		label := "MyOnlineRadio station logo"
		exact := false
		switch {
		case idMatch:
			score = 95
			label = fmt.Sprintf("MyOnlineRadio (MetaSource ID #%s)", metaID)
			exact = true
		case nameExact:
			score = 93
			label = "MyOnlineRadio (exact name match)"
			exact = true
		}
		out = append(out, Candidate{
			URL:        logoURL,
			Source:     SourceMyOnlineRadio,
			Label:      label,
			Score:      score,
			MatchExact: exact,
		})
	}
	return out
}

type mwQueryResponse struct {
	Query struct {
		Pages map[string]struct {
			Title     string `json:"title"`
			Index     int    `json:"index"`
			ImageInfo []struct {
				URL       string `json:"url"`
				ThumbURL  string `json:"thumburl"`
				Mime      string `json:"mime"`
				ThumbMime string `json:"thumbmime"`
				Width     int    `json:"width"`
				Height    int    `json:"height"`
			} `json:"imageinfo"`
			Original *struct {
				Source string `json:"source"`
				Width  int    `json:"width"`
				Height int    `json:"height"`
			} `json:"original"`
			Thumbnail *struct {
				Source string `json:"source"`
				Width  int    `json:"width"`
				Height int    `json:"height"`
			} `json:"thumbnail"`
		} `json:"pages"`
	} `json:"query"`
}

func (f *Finder) searchImageFallback(ctx context.Context, stationName string) []Candidate {
	if f.imageSearchURL == "" {
		return nil
	}
	cleaned := stripParentheticalSuffix(stationName)
	if cleaned == "" {
		cleaned = strings.TrimSpace(stationName)
	}
	if cleaned == "" {
		return nil
	}
	tokens := distinctiveStationTokens(cleaned)
	if len(tokens) == 0 {
		return nil
	}

	searchQuery := cleaned + " radio logo"
	if strings.Contains(foldMatchName(cleaned), "radio") {
		searchQuery = cleaned + " logo"
	}

	u, err := ValidateHTTPURL(f.imageSearchURL)
	if err != nil {
		return nil
	}
	params := u.Query()
	params.Set("action", "query")
	params.Set("format", "json")
	params.Set("generator", "search")
	params.Set("gsrlimit", "6")
	params.Set("gsrsearch", searchQuery)
	if params.Get("gsrnamespace") == "" {
		params.Set("gsrnamespace", "6")
	}
	if params.Get("gsrnamespace") == "6" {
		params.Set("prop", "imageinfo")
		params.Set("iiprop", "url|mime|size|thumbmime")
		params.Set("iiurlwidth", "256")
	} else {
		params.Set("prop", "pageimages")
		params.Set("piprop", "thumbnail|original")
		params.Set("pithumbsize", "256")
	}
	u.RawQuery = params.Encode()

	timeout := f.imageSearchTimeout
	if timeout <= 0 {
		timeout = DefaultImageSearchTimeout
	}
	searchCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	body, err := f.downloader.FetchJSON(searchCtx, u.String(), 512<<10)
	if err != nil {
		return nil
	}

	var parsed mwQueryResponse
	if err := json.Unmarshal(body, &parsed); err != nil || len(parsed.Query.Pages) == 0 {
		return nil
	}

	var out []Candidate
	for _, page := range parsed.Query.Pages {
		titleFold := foldMatchName(page.Title)
		if !containsAnyToken(titleFold, tokens) {
			continue
		}
		hasLogoWord := strings.Contains(titleFold, "logo") || strings.Contains(titleFold, "icon") || strings.Contains(titleFold, "emblem")
		if !hasLogoWord && looksLikeNonLogoTitle(titleFold) {
			continue
		}

		candURL := ""
		sizeHint := 0
		if len(page.ImageInfo) > 0 {
			ii := page.ImageInfo[0]
			if ii.ThumbURL != "" && isAllowedRasterMime(ii.ThumbMime) && isUsableCandidateURL(ii.ThumbURL) {
				candURL = strings.TrimSpace(ii.ThumbURL)
				sizeHint = 256
			} else if ii.URL != "" && isAllowedRasterMime(ii.Mime) && isUsableCandidateURL(ii.URL) {
				candURL = strings.TrimSpace(ii.URL)
				if ii.Width >= ii.Height {
					sizeHint = ii.Width
				} else {
					sizeHint = ii.Height
				}
			}
		} else {
			if page.Thumbnail != nil && isUsableCandidateURL(page.Thumbnail.Source) {
				candURL = strings.TrimSpace(page.Thumbnail.Source)
				if page.Thumbnail.Width >= page.Thumbnail.Height {
					sizeHint = page.Thumbnail.Width
				} else {
					sizeHint = page.Thumbnail.Height
				}
			} else if page.Original != nil && isUsableCandidateURL(page.Original.Source) {
				candURL = strings.TrimSpace(page.Original.Source)
				if page.Original.Width >= page.Original.Height {
					sizeHint = page.Original.Width
				} else {
					sizeHint = page.Original.Height
				}
			}
		}

		if candURL == "" {
			continue
		}
		score := 52
		label := "Image search (Wikimedia)"
		if hasLogoWord {
			score = 60
			label = "Image search (Wikimedia logo)"
		}
		out = append(out, Candidate{
			URL:      candURL,
			Source:   SourceImageSearch,
			Label:    label,
			Score:    score,
			SizeHint: sizeHint,
		})
	}

	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].SizeHint > out[j].SizeHint
	})
	if len(out) > 4 {
		out = out[:4]
	}
	return out
}

func isAllowedRasterMime(mimeType string) bool {
	mt := strings.ToLower(strings.TrimSpace(mimeType))
	if mt == "" {
		return true
	}
	switch mt {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return true
	default:
		return false
	}
}

func looksLikeNonLogoTitle(titleFold string) bool {
	bad := []string{"tower", "antenna", "building", "studio", "headquarters", "transmitter", "torony", "epulet", "studioja", "terkep", "map"}
	for _, w := range bad {
		if strings.Contains(titleFold, w) {
			return true
		}
	}
	return false
}

var (
	linkTagRe       = regexp.MustCompile(`(?is)<link\b[^>]*>`)
	metaTagRe       = regexp.MustCompile(`(?is)<meta\b[^>]*>`)
	attrRe          = regexp.MustCompile(`(?is)([a-zA-Z_:][-a-zA-Z0-9_:.]*)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>` + "`" + `]+))`)
	sizeRe          = regexp.MustCompile(`(?i)(\d+)\s*x\s*(\d+)`)
	trailingParenRe = regexp.MustCompile(`(?:\s*\([^()]*\))+\s*$`)
)

// ExtractHTMLIcons parses <link> and <meta> tags from HTML and resolves candidate icon URLs
// relative to baseURL.
func ExtractHTMLIcons(htmlBody, baseURL string) []Candidate {
	return ExtractHTMLIconsWithContext(htmlBody, baseURL, "", baseURL)
}

// ExtractHTMLIconsWithContext parses <link> and <meta> icon tags from HTML and scores them lower
// when the page is a root/aggregator portal homepage or when the image URL is not station-specific.
func ExtractHTMLIconsWithContext(htmlBody, baseURL, stationName, origHomepage string) []Candidate {
	base, err := url.Parse(baseURL)
	if err != nil {
		return nil
	}
	tokens := distinctiveStationTokens(stationName)
	pageGeneric := isGenericHomepage(baseURL) || (origHomepage != "" && origHomepage != baseURL && isGenericHomepage(origHomepage))
	portalHost := isKnownPortalHost(base.Hostname())
	hostMatches := !portalHost && len(tokens) > 0 && containsAnyToken(foldMatchName(base.Hostname()), tokens)

	classify := func(resolvedURL string) bool {
		urlMatches := len(tokens) > 0 && containsAnyToken(foldMatchName(resolvedURL), tokens)
		if urlMatches {
			return false
		}
		if looksLikeGenericImageURL(resolvedURL) {
			return true
		}
		if hostMatches {
			return false
		}
		return pageGeneric || portalHost
	}

	var out []Candidate

	for _, tag := range linkTagRe.FindAllString(htmlBody, -1) {
		attrs := parseAttrs(tag)
		rel := strings.ToLower(strings.TrimSpace(attrs["rel"]))
		href := strings.TrimSpace(attrs["href"])
		if rel == "" || href == "" {
			continue
		}
		// Skip SVG vector icons since the firmware decoder requires raster PNG.
		if strings.EqualFold(strings.TrimSpace(attrs["type"]), "image/svg+xml") {
			continue
		}
		if !isIconRel(rel) {
			continue
		}
		resolved := resolveCandidateURL(base, href)
		if resolved == "" || isLikelyUnsupportedURL(resolved) {
			continue
		}
		sizeHint := parseMaxSize(attrs["sizes"])
		generic := classify(resolved)

		score := 32
		label := "HTML icon"
		switch {
		case strings.Contains(rel, "apple-touch-icon"):
			if generic {
				score = 28
				label = "HTML apple-touch-icon (generic)"
			} else {
				score = 46
				label = "HTML apple-touch-icon"
				if sizeHint >= 120 {
					score = 50
				}
			}
		case strings.Contains(rel, "icon"):
			if generic {
				score = 20
				label = "HTML favicon (generic)"
				if strings.HasSuffix(strings.ToLower(resolved), ".ico") {
					score = 15
				}
			} else {
				score = 32
				label = "HTML favicon"
				if sizeHint >= 128 {
					score = 44
				} else if sizeHint >= 64 {
					score = 38
				} else if strings.HasSuffix(strings.ToLower(resolved), ".ico") {
					score = 20
				}
			}
		}
		out = append(out, Candidate{
			URL:      resolved,
			Source:   SourceHTMLMeta,
			Label:    label,
			Score:    score,
			SizeHint: sizeHint,
			Generic:  generic,
		})
	}

	for _, tag := range metaTagRe.FindAllString(htmlBody, -1) {
		attrs := parseAttrs(tag)
		prop := strings.ToLower(strings.TrimSpace(attrs["property"]))
		name := strings.ToLower(strings.TrimSpace(attrs["name"]))
		content := strings.TrimSpace(attrs["content"])
		if content == "" {
			continue
		}
		switch {
		case prop == "og:image" || prop == "og:image:url" || prop == "og:image:secure_url":
			resolved := resolveCandidateURL(base, content)
			if resolved != "" && !isLikelyUnsupportedURL(resolved) {
				generic := classify(resolved)
				score := 42
				label := "HTML og:image"
				if generic {
					score = 24
					label = "HTML og:image (generic portal image)"
				}
				out = append(out, Candidate{
					URL:     resolved,
					Source:  SourceHTMLMeta,
					Label:   label,
					Score:   score,
					Generic: generic,
				})
			}
		case name == "twitter:image" || prop == "twitter:image":
			resolved := resolveCandidateURL(base, content)
			if resolved != "" && !isLikelyUnsupportedURL(resolved) {
				generic := classify(resolved)
				score := 36
				label := "HTML twitter:image"
				if generic {
					score = 22
					label = "HTML twitter:image (generic portal image)"
				}
				out = append(out, Candidate{
					URL:     resolved,
					Source:  SourceHTMLMeta,
					Label:   label,
					Score:   score,
					Generic: generic,
				})
			}
		}
	}

	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].SizeHint > out[j].SizeHint
	})
	return out
}

var knownPortalHosts = []string{
	"mediaklikk.hu",
	"mtva.hu",
	"hirado.hu",
	"m4sport.hu",
	"myonlineradio.hu",
	"myonlineradio.de",
	"myonlineradio.at",
	"myonlineradio.sk",
	"myonlineradio.ro",
	"myonlineradio.pl",
	"myonlineradio.cz",
	"myonlineradio.co.uk",
	"online-radio.hu",
	"radio.garden",
	"tunein.com",
	"shoutcast.com",
	"icecast.org",
	"zeno.fm",
	"streamtheworld.com",
	"streamerr.co",
	"radionomy.com",
}

func isKnownPortalHost(hostname string) bool {
	h := strings.ToLower(strings.TrimSpace(hostname))
	h = strings.TrimPrefix(h, "www.")
	if h == "" {
		return false
	}
	for _, p := range knownPortalHosts {
		if h == p || strings.HasSuffix(h, "."+p) {
			return true
		}
	}
	return false
}

func isGenericHomepage(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Hostname() == "" {
		return true
	}
	if isKnownPortalHost(u.Hostname()) {
		return true
	}
	p := strings.ToLower(strings.Trim(u.Path, "/"))
	switch p {
	case "", "index.html", "index.htm", "index.php", "home", "kezdolap", "main", "hu", "en":
		return true
	}
	return false
}

func looksLikeGenericImageURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return true
	}
	lower := strings.ToLower(u.Path)
	genericMarkers := []string{
		"og-image", "og_image", "ogimage",
		"default-logo", "default_logo", "logo-default",
		"share-image", "share_image", "social-share",
		"site-icon", "placeholder", "fallback",
		"mediaklikk", "mtva",
	}
	for _, m := range genericMarkers {
		if strings.Contains(lower, m) {
			return true
		}
	}
	return false
}

func parseAttrs(tag string) map[string]string {
	attrs := make(map[string]string)
	for _, m := range attrRe.FindAllStringSubmatch(tag, -1) {
		key := strings.ToLower(m[1])
		val := m[2]
		if val == "" {
			val = m[3]
		}
		if val == "" {
			val = m[4]
		}
		attrs[key] = strings.TrimSpace(val)
	}
	return attrs
}

func isIconRel(rel string) bool {
	tokens := strings.Fields(rel)
	for _, t := range tokens {
		switch t {
		case "icon", "apple-touch-icon", "apple-touch-icon-precomposed":
			return true
		}
	}
	return false
}

func parseMaxSize(sizes string) int {
	best := 0
	for _, m := range sizeRe.FindAllStringSubmatch(sizes, -1) {
		w, _ := strconv.Atoi(m[1])
		h, _ := strconv.Atoi(m[2])
		if w > best {
			best = w
		}
		if h > best {
			best = h
		}
	}
	return best
}

func resolveCandidateURL(base *url.URL, rawRef string) string {
	ref, err := url.Parse(rawRef)
	if err != nil {
		return ""
	}
	resolved := base.ResolveReference(ref)
	if _, err := ValidateHTTPURL(resolved.String()); err != nil {
		return ""
	}
	return resolved.String()
}

func isUsableCandidateURL(raw string) bool {
	u, err := ValidateHTTPURL(raw)
	if err != nil {
		return false
	}
	if meta.IsPlaceholderImageURL(u.String()) {
		return false
	}
	return !isLikelyUnsupportedURL(u.Path)
}

func isLikelyUnsupportedURL(raw string) bool {
	lower := strings.ToLower(raw)
	if i := strings.IndexAny(lower, "?#"); i >= 0 {
		lower = lower[:i]
	}
	return strings.HasSuffix(lower, ".svg") || strings.HasSuffix(lower, ".svgz")
}

func originURL(raw string) string {
	u, err := ValidateHTTPURL(raw)
	if err != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func normalizeCandidateURL(u *url.URL) string {
	cp := *u
	cp.Scheme = strings.ToLower(cp.Scheme)
	cp.Host = strings.ToLower(cp.Host)
	cp.Fragment = ""
	return cp.String()
}

func batchDuplicateKey(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" {
		return strings.ToLower(strings.TrimSpace(raw))
	}
	host := strings.ToLower(u.Host)
	p := strings.TrimRight(u.Path, "/")
	if u.RawQuery != "" {
		return host + p + "?" + u.RawQuery
	}
	return host + p
}

var genericNameTokens = map[string]bool{
	"radio": true, "fm": true, "am": true, "online": true, "live": true,
	"stream": true, "audio": true, "hd": true, "hq": true, "mp3": true,
	"aac": true, "flac": true, "hu": true, "com": true, "org": true,
	"net": true, "www": true, "http": true, "https": true, "the": true,
	"and": true, "official": true, "music": true, "mock": true, "logo": true,
	"channel": true, "station": true,
}

func distinctiveStationTokens(name string) []string {
	cleaned := stripParentheticalSuffix(NormalizeStationKey(name))
	folded := foldMatchName(cleaned)
	if folded == "" {
		return nil
	}
	parts := strings.Fields(folded)
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if len(p) < 2 || genericNameTokens[p] {
			continue
		}
		out = append(out, p)
	}
	return out
}

func containsAnyToken(haystack string, tokens []string) bool {
	for _, tok := range tokens {
		if tok != "" && strings.Contains(haystack, tok) {
			return true
		}
	}
	return false
}

func foldMatchName(s string) string {
	cleaned := strings.ToLower(strings.TrimSpace(NormalizeStationKey(s)))
	if cleaned == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(cleaned))
	for _, r := range cleaned {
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
			if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
				b.WriteRune(r)
			} else {
				b.WriteByte(' ')
			}
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func stripParentheticalSuffix(s string) string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return ""
	}
	return strings.TrimSpace(trailingParenRe.ReplaceAllString(trimmed, ""))
}

func normalizeStreamURLMatch(raw string) string {
	return strings.TrimRight(strings.ToLower(strings.TrimSpace(raw)), "/")
}

var (
	tuneInTestPrefixRe    = regexp.MustCompile(`(?i)^teszt\s+`)
	tuneInCodecParenRe    = regexp.MustCompile(`(?i)\s*\([^)]*(?:hi[ -]?fi|vor|flac|opus|aac|mp3|\d+\s*k(?:bps)?)[^)]*\)\s*`)
	tuneInRadioParadiseRe = regexp.MustCompile(`(?i)^radioparadise\b`)
	tuneInTrailingFMRe    = regexp.MustCompile(`(?i)([A-Za-z])fm$`)
)

func buildTuneInQuery(name string) string {
	q := NormalizeStationKey(name)
	q = tuneInTestPrefixRe.ReplaceAllString(q, "")
	q = tuneInCodecParenRe.ReplaceAllString(q, " ")
	q = strings.Join(strings.Fields(q), " ")
	q = tuneInRadioParadiseRe.ReplaceAllString(q, "Radio Paradise")
	q = tuneInTrailingFMRe.ReplaceAllString(q, "$1 FM")
	return strings.TrimSpace(q)
}

type tuneInItem struct {
	Type     string       `json:"type"`
	GuideID  string       `json:"guide_id"`
	Text     string       `json:"text"`
	Subtext  string       `json:"subtext"`
	Image    string       `json:"image"`
	Children []tuneInItem `json:"children"`
}

func flattenTuneInItems(items []tuneInItem, out *[]tuneInItem) {
	for _, it := range items {
		*out = append(*out, it)
		if len(it.Children) > 0 {
			flattenTuneInItems(it.Children, out)
		}
	}
}

func tuneInMatchScore(query, candidateName string) float64 {
	q := foldMatchName(query)
	c := foldMatchName(candidateName)
	if q == "" || c == "" {
		return 0
	}
	if q == c {
		return 1.0
	}
	qToks := strings.Fields(q)
	cToks := strings.Fields(c)
	if len(qToks) == 0 || len(cToks) == 0 {
		return 0
	}
	qSet := make(map[string]bool, len(qToks))
	for _, t := range qToks {
		qSet[t] = true
	}
	cSet := make(map[string]bool, len(cToks))
	for _, t := range cToks {
		cSet[t] = true
	}
	shared := 0
	for t := range qSet {
		if cSet[t] {
			shared++
		}
	}
	recall := float64(shared) / float64(len(qSet))
	precision := float64(shared) / float64(len(cSet))
	ratio := stringSimilarity(q, c)
	return 0.5*ratio + 0.3*recall + 0.2*precision
}

func stringSimilarity(a, b string) float64 {
	ra, rb := []rune(a), []rune(b)
	la, lb := len(ra), len(rb)
	if la == 0 && lb == 0 {
		return 1
	}
	if la == 0 || lb == 0 {
		return 0
	}
	prev := make([]int, lb+1)
	curr := make([]int, lb+1)
	for j := 0; j <= lb; j++ {
		prev[j] = j
	}
	for i := 1; i <= la; i++ {
		curr[0] = i
		for j := 1; j <= lb; j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			del := prev[j] + 1
			ins := curr[j-1] + 1
			sub := prev[j-1] + cost
			m := del
			if ins < m {
				m = ins
			}
			if sub < m {
				m = sub
			}
			curr[j] = m
		}
		prev, curr = curr, prev
	}
	dist := prev[lb]
	maxLen := la
	if lb > maxLen {
		maxLen = lb
	}
	return 1.0 - float64(dist)/float64(maxLen)
}

func (f *Finder) searchTuneIn(ctx context.Context, stationName string) []Candidate {
	q := buildTuneInQuery(stationName)
	if q == "" || f.tuneInSearchURL == "" {
		return nil
	}
	sep := "?"
	if strings.Contains(f.tuneInSearchURL, "?") {
		sep = "&"
	}
	endpoint := fmt.Sprintf("%s%squery=%s&render=json", f.tuneInSearchURL, sep, url.QueryEscape(q))
	body, err := f.downloader.FetchJSON(ctx, endpoint, 1<<20)
	if err != nil {
		return nil
	}
	var payload struct {
		Body []tuneInItem `json:"body"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil
	}
	var flat []tuneInItem
	flattenTuneInItems(payload.Body, &flat)

	out := make([]Candidate, 0, 8)
	for _, it := range flat {
		gid := strings.TrimSpace(it.GuideID)
		if !strings.EqualFold(it.Type, "audio") || !strings.HasPrefix(strings.ToLower(gid), "s") {
			continue
		}
		img := NormalizeTuneInImageURL(it.Image)
		if img == "" || !isUsableCandidateURL(img) {
			continue
		}
		name := strings.TrimSpace(it.Text)
		if name == "" {
			continue
		}
		sim := tuneInMatchScore(q, name)
		if sim < 0.45 {
			continue
		}
		exact := sim >= 0.92
		score := int(sim*95 + 0.5)
		label := fmt.Sprintf("TuneIn (%d%%)", int(sim*100+0.5))
		if sim >= 0.99 {
			score = 96
			label = "TuneIn (exact)"
		} else if exact {
			label = fmt.Sprintf("TuneIn (exact %d%%)", int(sim*100+0.5))
		}
		out = append(out, Candidate{
			URL:        img,
			Source:     SourceTuneIn,
			Label:      label,
			Score:      score,
			MatchExact: exact,
			Generic:    sim < 0.70,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Score > out[j].Score
	})
	if len(out) > 6 {
		out = out[:6]
	}
	return out
}

func sameStreamURL(a, b string) bool {
	na := normalizeStreamURLMatch(a)
	nb := normalizeStreamURLMatch(b)
	if na == "" || nb == "" {
		return false
	}
	if na == nb {
		return true
	}
	// Treat http:// and https:// variants of the same stream path as equal.
	sa := strings.TrimPrefix(strings.TrimPrefix(na, "https://"), "http://")
	sb := strings.TrimPrefix(strings.TrimPrefix(nb, "https://"), "http://")
	return sa != "" && sa == sb
}
