package meta

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"strings"
)

// Analyzer performs stream metadata sampling and external source discovery.
type Analyzer struct {
	cfg        Config
	httpClient *http.Client
}

func newHTTPClient(c Config) *http.Client {
	transport := &http.Transport{
		DialContext: (&net.Dialer{
			Timeout: c.DialTimeout,
		}).DialContext,
		TLSClientConfig: &tls.Config{
			InsecureSkipVerify: c.InsecureSkipVerify,
			MinVersion:         tls.VersionTLS12,
		},
		TLSHandshakeTimeout:   c.DialTimeout,
		ResponseHeaderTimeout: c.HTTPTimeout,
		DisableKeepAlives:     true,
	}
	return &http.Client{
		Timeout:   c.HTTPTimeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= c.MaxRedirects {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}
}

// NewAnalyzer creates a new Analyzer configured with the provided options.
func NewAnalyzer(cfg Config) *Analyzer {
	c := cfg.withDefaults()
	return &Analyzer{
		cfg:        c,
		httpClient: newHTTPClient(c),
	}
}

// SampleStream performs a single direct TCP/TLS read of embedded ICY or Ogg metadata.
func (a *Analyzer) SampleStream(ctx context.Context, rawURL, stationName string) SampleResult {
	return a.sampleStream(ctx, rawURL, stationName)
}

// ProbeStatus searches Icecast/Shoutcast status pages on the stream host.
func (a *Analyzer) ProbeStatus(ctx context.Context, rawURL string) []Candidate {
	return a.probeStatusPages(ctx, rawURL)
}

// LookupRadioBrowser searches Radio Browser by name and probes up to 3 alternative streams.
func (a *Analyzer) LookupRadioBrowser(ctx context.Context, name, currentURL string) []Candidate {
	return a.lookupRadioBrowser(ctx, name, currentURL)
}

// evaluateStation computes the StationResult from one or two samples and, when eligible,
// executes Icecast/Shoutcast status probing followed by Radio Browser fallback.
//
// FusionBeat MetaSource rule:
//   - If a station's own stream supplies changing embedded ICY/Ogg metadata (verified),
//     or a plausible embedded title in single-sample mode, SuggestedMetaSource stays "".
//   - Protected stations (already having a non-empty MetaSource) are sampled for visibility
//     but skipped for external fallback lookups.
func (a *Analyzer) evaluateStation(
	ctx context.Context,
	st StationInput,
	s1 *SampleResult,
	s2 *SampleResult,
	waited bool,
) StationResult {
	protected := strings.TrimSpace(st.MetaSource) != ""
	res := StationResult{
		RowID:               st.RowID,
		Index:               st.Index,
		Name:                st.Name,
		CurrentURL:          st.URL,
		CurrentMetaSource:   st.MetaSource,
		Protected:           protected,
		Status:              StatusMissing,
		Source:              SourceNone,
		FirstSample:         s1,
		SecondSample:        s2,
		SuggestedMetaSource: "",
		MatchType:           MatchNone,
		Completed:           true,
	}

	// Collect unique observed titles.
	var titles []string
	if s1 != nil && s1.Title != "" {
		titles = append(titles, s1.Title)
	}
	if s2 != nil && s2.Title != "" && (len(titles) == 0 || !sameTitle(titles[0], s2.Title)) {
		titles = append(titles, s2.Title)
	}
	res.Titles = titles

	// Determine embedded source if observed.
	if s2 != nil && s2.Source != SourceNone {
		res.Source = s2.Source
	} else if s1 != nil && s1.Source != SourceNone {
		res.Source = s1.Source
	}

	s1Offline := s1 != nil && s1.Error != "" && s1.Title == ""
	s2Offline := s2 != nil && s2.Error != "" && s2.Title == ""

	s1Plausible := s1 != nil && s1.Title != "" && !s1.Suspicious
	s2Plausible := s2 != nil && s2.Title != "" && !s2.Suspicious
	s1Susp := s1 != nil && s1.Title != "" && s1.Suspicious
	s2Susp := s2 != nil && s2.Title != "" && s2.Suspicious

	switch {
	case !waited:
		switch {
		case s1Offline:
			res.Status = StatusOffline
			res.Error = s1.Error
			res.MessageCode = "stream_unreachable"
			res.Message = "Stream is unreachable."
		case s1Plausible:
			res.Status = StatusUnverified
			res.MatchType = MatchStreamOnly
			res.SuggestedMetaSource = ""
			res.MessageCode = "embedded_single_sample"
			res.Message = "Embedded title received (1 sample). Leave MetaSource empty if it updates on track change."
		case s1Susp:
			res.Status = StatusSuspicious
			res.MessageCode = s1.SuspicionCode
			res.Message = s1.SuspicionNote
		default:
			res.Status = StatusMissing
			res.MessageCode = "embedded_missing"
			res.Message = "Stream did not send an embedded track title."
		}

	default:
		switch {
		case s1Offline && s2Offline:
			res.Status = StatusOffline
			res.Error = s2.Error
			res.MessageCode = "stream_unreachable_both"
			res.Message = "Stream was unreachable on both samples."
		case s1Plausible && s2Plausible && !sameTitle(s1.Title, s2.Title):
			res.Status = StatusVerified
			res.MatchType = MatchStreamOnly
			// CRITICAL FusionBeat rule: embedded works and changes -> MetaSource stays empty!
			res.SuggestedMetaSource = ""
			res.MessageCode = "embedded_verified"
			res.Message = "Verified changing embedded track title. Leave MetaSource empty!"
		case s1Plausible && s2Plausible && sameTitle(s1.Title, s2.Title):
			res.Status = StatusUnverified
			res.MessageCode = "embedded_same_title"
			res.Message = "Both samples returned the same title (same track may be playing or title may be stuck)."
		case s1Plausible || s2Plausible:
			res.Status = StatusUnverified
			res.MessageCode = "embedded_one_sample"
			res.Message = "Only one sample returned a valid track title."
		case s1Susp || s2Susp:
			res.Status = StatusSuspicious
			if s2Susp {
				res.MessageCode = s2.SuspicionCode
				res.Message = s2.SuspicionNote
			} else {
				res.MessageCode = s1.SuspicionCode
				res.Message = s1.SuspicionNote
			}
		default:
			res.Status = StatusMissing
			res.MessageCode = "embedded_missing_both"
			res.Message = "Neither sample returned a track title."
		}
	}

	// Protected stations: do not search external fallbacks.
	if protected {
		if res.Message != "" {
			res.Message += " "
		}
		if res.MessageParams == nil {
			res.MessageParams = make(map[string]string)
		}
		res.MessageParams["protected"] = "1"
		res.Message += "Existing META ID/URL is protected (external lookup skipped)."
		return res
	}

	// If embedded metadata is verified (two changing plausible titles), do NOT overwrite or add fallbacks.
	if res.Status == StatusVerified {
		return res
	}

	// In single-sample mode, if own stream already delivered a plausible embedded title,
	// follow the FusionBeat rule: keep SuggestedMetaSource empty and skip fallbacks.
	if !waited && s1Plausible {
		return res
	}

	if ctx.Err() != nil {
		return res
	}

	// Fallback 1: Icecast / Shoutcast status page on the stream host.
	statusCands := a.probeStatusPages(ctx, st.URL)
	if len(statusCands) > 0 {
		res.Candidates = append(res.Candidates, statusCands...)
		best := statusCands[0]
		res.Source = best.SourceKind
		res.MatchType = best.MatchType
		res.SuggestedMetaSource = best.MetaSource
		if best.Title != "" && len(res.Titles) == 0 {
			res.Titles = append(res.Titles, best.Title)
		}
		res.Message = best.Note
		res.MessageCode = best.NoteCode
		if len(best.NoteParams) > 0 {
			res.MessageParams = cloneStringMap(best.NoteParams)
		}
		// If we got a firmware-compatible exact Icecast JSON hit, we're done!
		if best.MatchType == MatchExact && best.Compatible {
			return res
		}
	}

	if ctx.Err() != nil {
		return res
	}

	// Fallback 2: Radio Browser search by station name (up to 3 alternatives).
	rbCands := a.lookupRadioBrowser(ctx, st.Name, st.URL)
	if len(rbCands) > 0 {
		res.Candidates = append(res.Candidates, rbCands...)
		// Only auto-select a Radio Browser alternative as the primary suggestion if no status page hit existed.
		if res.SuggestedMetaSource == "" && res.SuggestedURL == "" {
			best := rbCands[0]
			res.Source = best.SourceKind
			res.MatchType = best.MatchType
			res.SuggestedURL = best.URL
			res.SuggestedMetaSource = best.MetaSource
			if best.Title != "" && len(res.Titles) == 0 {
				res.Titles = append(res.Titles, best.Title)
			}
			if best.ExactName {
				res.MessageCode = "rb_alt_exact"
				res.Message = "Radio Browser alternative found (exact name match)."
			} else {
				res.MessageCode = "rb_alt_verify"
				res.Message = "Radio Browser alternative stream found (verify broadcast)."
			}
		}
	}

	return res
}
