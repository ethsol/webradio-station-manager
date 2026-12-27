package logo

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const maxHTMLBytes = 512 * 1024 // 512 KiB

var tuneInStationIDRe = regexp.MustCompile(`(?i)(?:^|/)s(\d+)(?:d|q|g|t)?(?:[./]|$)`)

// DownloadError describes a remote HTTP/content failure while fetching an image or page.
// It wraps ErrDownloadFailed or ErrUnsupportedFormat for errors.Is compatibility.
type DownloadError struct {
	Sentinel   error
	URL        string
	FinalURL   string
	FinalHost  string
	StatusCode int
	Reason     string
}

func (e *DownloadError) Error() string {
	base := ErrDownloadFailed
	if e.Sentinel != nil {
		base = e.Sentinel
	}
	host := e.FinalHost
	if host == "" {
		if u, err := url.Parse(e.FinalURL); err == nil && u.Host != "" {
			host = u.Host
		} else if u, err := url.Parse(e.URL); err == nil && u.Host != "" {
			host = u.Host
		}
	}
	if e.StatusCode > 0 && e.Reason == "" {
		if host != "" {
			return fmt.Sprintf("%s: HTTP %d response (%s)", base.Error(), e.StatusCode, host)
		}
		return fmt.Sprintf("%s: HTTP %d response", base.Error(), e.StatusCode)
	}
	if e.Reason != "" {
		if e.StatusCode > 0 && e.StatusCode != http.StatusOK {
			if host != "" {
				return fmt.Sprintf("%s: HTTP %d (%s, %s)", base.Error(), e.StatusCode, e.Reason, host)
			}
			return fmt.Sprintf("%s: HTTP %d (%s)", base.Error(), e.StatusCode, e.Reason)
		}
		if host != "" {
			return fmt.Sprintf("%s: %s (%s)", base.Error(), e.Reason, host)
		}
		return fmt.Sprintf("%s: %s", base.Error(), e.Reason)
	}
	return base.Error()
}

func (e *DownloadError) Unwrap() error {
	if e.Sentinel != nil {
		return e.Sentinel
	}
	return ErrDownloadFailed
}

// FetchImageResult holds the downloaded image bytes along with the resolved URL and host.
type FetchImageResult struct {
	Data      []byte
	Format    string
	FinalURL  string
	FinalHost string
}

// NormalizeTuneInImageURL converts https://*.tunein.com artwork URLs to plain http://
// matching FusionBeat Station Manager's TuneIn CDN handling.
func NormalizeTuneInImageURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil {
		return s
	}
	if strings.HasSuffix(strings.ToLower(u.Hostname()), "tunein.com") && strings.EqualFold(u.Scheme, "https") {
		u.Scheme = "http"
		return u.String()
	}
	return s
}

func extractTuneInStationID(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	if !strings.HasSuffix(strings.ToLower(u.Hostname()), "tunein.com") {
		return ""
	}
	m := tuneInStationIDRe.FindStringSubmatch(u.Path)
	if len(m) < 2 {
		return ""
	}
	return m[1]
}

// TuneInDownloadCandidates returns the normalized URL followed by TuneIn alternate CDN URLs
// for the same station ID (s<digits>), deduplicated case-insensitively.
func TuneInDownloadCandidates(raw string) []string {
	first := NormalizeTuneInImageURL(raw)
	if first == "" {
		return nil
	}
	candidates := []string{first}
	if sid := extractTuneInStationID(first); sid != "" {
		candidates = append(candidates,
			fmt.Sprintf("http://cdn-radiotime-logos.tunein.com/s%sd.png", sid),
			fmt.Sprintf("http://cdn-profiles.tunein.com/s%s/images/logod.png", sid),
			fmt.Sprintf("http://cdn-profiles.tunein.com/s%s/images/logod.jpg", sid),
		)
	}
	seen := make(map[string]bool, len(candidates))
	out := make([]string, 0, len(candidates))
	for _, c := range candidates {
		key := strings.ToLower(c)
		if c != "" && !seen[key] {
			seen[key] = true
			out = append(out, c)
		}
	}
	return out
}

// Downloader safely fetches images and HTML pages with strict timeout, redirect,
// payload size, Content-Type, and magic-bytes checks.
type Downloader struct {
	client    *http.Client
	userAgent string
	maxBytes  int64
}

// NewDownloader constructs a safe HTTP Downloader from cfg.
func NewDownloader(cfg Config) *Downloader {
	c := cfg.withDefaults()
	tr := &http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   c.DownloadTimeout,
			KeepAlive: 15 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout:   c.DownloadTimeout,
		ResponseHeaderTimeout: c.DownloadTimeout,
		MaxIdleConns:          16,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       30 * time.Second,
	}
	if c.InsecureSkipVerify {
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	}

	maxRedir := c.MaxRedirects
	client := &http.Client{
		Transport: tr,
		Timeout:   c.DownloadTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedir {
				return fmt.Errorf("%w: too many redirects (max %d)", ErrDownloadFailed, maxRedir)
			}
			if _, err := ValidateHTTPURL(req.URL.String()); err != nil {
				return err
			}
			req.Header.Set("User-Agent", c.UserAgent)
			if req.Header.Get("Referer") == "" {
				req.Header.Set("Referer", req.URL.Scheme+"://"+req.URL.Host+"/")
			}
			return nil
		},
	}

	return &Downloader{
		client:    client,
		userAgent: c.UserAgent,
		maxBytes:  c.MaxDownloadBytes,
	}
}

// ValidateHTTPURL ensures raw is an http or https URL without embedded credentials.
// Literal spaces in path/query are percent-encoded to tolerate slightly malformed catalog URLs.
func ValidateHTTPURL(raw string) (*url.URL, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, fmt.Errorf("%w: empty URL", ErrInvalidURL)
	}
	if strings.Contains(s, " ") {
		s = strings.ReplaceAll(s, " ", "%20")
	}
	u, err := url.Parse(s)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidURL, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("%w: only http:// and https:// URLs are allowed", ErrInvalidURL)
	}
	if u.Hostname() == "" {
		return nil, fmt.Errorf("%w: missing hostname", ErrInvalidURL)
	}
	if u.User != nil {
		return nil, fmt.Errorf("%w: URLs containing credentials are not allowed", ErrInvalidURL)
	}
	return u, nil
}

// FetchImage downloads an image from rawURL (trying TuneIn alternate CDN URLs when applicable)
// while verifying Content-Type and magic bytes.
func (d *Downloader) FetchImage(ctx context.Context, rawURL string) ([]byte, string, error) {
	res, err := d.FetchImageDetailed(ctx, rawURL, "")
	if err != nil {
		return nil, "", err
	}
	return res.Data, res.Format, nil
}

// FetchImageWithReferer downloads an image from rawURL, sending referer (or the target URL origin
// if referer is empty) as the HTTP Referer header.
func (d *Downloader) FetchImageWithReferer(ctx context.Context, rawURL, referer string) ([]byte, string, error) {
	res, err := d.fetchImageOnce(ctx, rawURL, referer, true)
	if err != nil {
		return nil, "", err
	}
	return res.Data, res.Format, nil
}

// FetchImageDetailed downloads an image from rawURL, trying TuneIn CDN fallbacks when the URL
// identifies a TuneIn station, and retrying once without a Referer header on HTTP 403.
func (d *Downloader) FetchImageDetailed(ctx context.Context, rawURL, referer string) (FetchImageResult, error) {
	candidates := TuneInDownloadCandidates(rawURL)
	if len(candidates) == 0 {
		return FetchImageResult{}, fmt.Errorf("%w: empty URL", ErrInvalidURL)
	}

	var lastErr error
	for _, cand := range candidates {
		isTuneIn := extractTuneInStationID(cand) != ""
		res, err := d.fetchImageOnce(ctx, cand, referer, !isTuneIn)
		if err == nil {
			return res, nil
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			return FetchImageResult{}, ctx.Err()
		}
		// Some hotlink/WAF rules block synthetic Referer headers on direct image fetches;
		// retry once without Referer before giving up on this URL.
		var dlErr *DownloadError
		if !isTuneIn && errors.As(err, &dlErr) && dlErr.StatusCode == http.StatusForbidden {
			if resNoRef, errNoRef := d.fetchImageOnce(ctx, cand, "", false); errNoRef == nil {
				return resNoRef, nil
			} else if errors.Is(ctx.Err(), context.Canceled) {
				return FetchImageResult{}, ctx.Err()
			} else {
				err = errNoRef
			}
		}
		lastErr = err
	}
	return FetchImageResult{}, lastErr
}

func (d *Downloader) fetchImageOnce(ctx context.Context, rawURL, referer string, sendReferer bool) (FetchImageResult, error) {
	u, err := ValidateHTTPURL(rawURL)
	if err != nil {
		return FetchImageResult{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return FetchImageResult{}, &DownloadError{
			Sentinel:  ErrDownloadFailed,
			URL:       u.String(),
			FinalHost: u.Host,
			Reason:    fmt.Sprintf("invalid request: %v", err),
		}
	}
	req.Header.Set("User-Agent", d.userAgent)
	req.Header.Set("Accept", "image/png,image/jpeg,image/gif,image/x-icon,image/vnd.microsoft.icon,image/webp,image/*;q=0.8")
	if sendReferer {
		if ref := strings.TrimSpace(referer); ref != "" {
			if refURL, refErr := ValidateHTTPURL(ref); refErr == nil {
				req.Header.Set("Referer", refURL.String())
			} else {
				req.Header.Set("Referer", u.Scheme+"://"+u.Host+"/")
			}
		} else {
			req.Header.Set("Referer", u.Scheme+"://"+u.Host+"/")
		}
	}

	resp, err := d.client.Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return FetchImageResult{}, ctx.Err()
		}
		return FetchImageResult{}, &DownloadError{
			Sentinel:  ErrDownloadFailed,
			URL:       u.String(),
			FinalHost: u.Host,
			Reason:    err.Error(),
		}
	}
	defer resp.Body.Close()

	finalURL := u.String()
	finalHost := u.Host
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
		finalHost = resp.Request.URL.Host
	}

	if resp.StatusCode != http.StatusOK {
		return FetchImageResult{}, &DownloadError{
			Sentinel:   ErrDownloadFailed,
			URL:        u.String(),
			FinalURL:   finalURL,
			FinalHost:  finalHost,
			StatusCode: resp.StatusCode,
		}
	}
	if resp.ContentLength > d.maxBytes {
		return FetchImageResult{}, &DownloadError{
			Sentinel:  ErrImageTooLarge,
			URL:       u.String(),
			FinalURL:  finalURL,
			FinalHost: finalHost,
			Reason:    fmt.Sprintf("remote file size (%d bytes) exceeds limit (%d bytes)", resp.ContentLength, d.maxBytes),
		}
	}

	rawCT := resp.Header.Get("Content-Type")
	mediaType := ""
	if rawCT != "" {
		if mt, _, err := mime.ParseMediaType(rawCT); err == nil {
			mediaType = strings.ToLower(strings.TrimSpace(mt))
		}
	}
	// Reject clearly non-image MIME types early before reading the full body.
	if mediaType != "" && !isAllowedImageContentType(mediaType) {
		return FetchImageResult{}, &DownloadError{
			Sentinel:   ErrUnsupportedFormat,
			URL:        u.String(),
			FinalURL:   finalURL,
			FinalHost:  finalHost,
			StatusCode: resp.StatusCode,
			Reason:     fmt.Sprintf("non-image Content-Type: %q", mediaType),
		}
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, d.maxBytes+1))
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return FetchImageResult{}, ctx.Err()
		}
		return FetchImageResult{}, &DownloadError{
			Sentinel:  ErrDownloadFailed,
			URL:       u.String(),
			FinalURL:  finalURL,
			FinalHost: finalHost,
			Reason:    fmt.Sprintf("read error: %v", err),
		}
	}
	if int64(len(data)) > d.maxBytes {
		return FetchImageResult{}, &DownloadError{
			Sentinel:  ErrImageTooLarge,
			URL:       u.String(),
			FinalURL:  finalURL,
			FinalHost: finalHost,
			Reason:    fmt.Sprintf("downloaded image exceeds the %d-byte limit", d.maxBytes),
		}
	}
	if len(data) == 0 {
		return FetchImageResult{}, &DownloadError{
			Sentinel:  ErrDownloadFailed,
			URL:       u.String(),
			FinalURL:  finalURL,
			FinalHost: finalHost,
			Reason:    "empty response received",
		}
	}

	format := DetectImageFormat(data)
	if format == "" {
		return FetchImageResult{}, &DownloadError{
			Sentinel:  ErrUnsupportedFormat,
			URL:       u.String(),
			FinalURL:  finalURL,
			FinalHost: finalHost,
			Reason:    "response body is not a valid image (magic bytes check failed)",
		}
	}
	return FetchImageResult{
		Data:      data,
		Format:    format,
		FinalURL:  finalURL,
		FinalHost: finalHost,
	}, nil
}

// FetchHTML fetches a small HTML document for icon meta-tag discovery.
func (d *Downloader) FetchHTML(ctx context.Context, rawURL string) (htmlBody string, finalURL string, err error) {
	u, err := ValidateHTTPURL(rawURL)
	if err != nil {
		return "", "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("User-Agent", d.userAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.1")
	req.Header.Set("Accept-Language", "hu,en;q=0.8")
	req.Header.Set("Referer", u.Scheme+"://"+u.Host+"/")

	resp, err := d.client.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("%w: HTTP %d", ErrDownloadFailed, resp.StatusCode)
	}

	rawCT := resp.Header.Get("Content-Type")
	if rawCT != "" {
		if mt, _, err := mime.ParseMediaType(rawCT); err == nil {
			mt = strings.ToLower(strings.TrimSpace(mt))
			if mt != "" && mt != "text/html" && mt != "application/xhtml+xml" {
				return "", "", fmt.Errorf("%w: nem HTML Content-Type: %q", ErrUnsupportedFormat, mt)
			}
		}
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxHTMLBytes))
	if err != nil {
		return "", "", err
	}
	resolved := u.String()
	if resp.Request != nil && resp.Request.URL != nil {
		resolved = resp.Request.URL.String()
	}
	return string(body), resolved, nil
}

// FetchJSON fetches a small JSON document (e.g. Radio Browser API search).
func (d *Downloader) FetchJSON(ctx context.Context, rawURL string, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = 2 << 20
	}
	u, err := ValidateHTTPURL(rawURL)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", d.userAgent)
	req.Header.Set("Accept", "application/json")

	resp, err := d.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: HTTP %d", ErrDownloadFailed, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: JSON response too large", ErrImageTooLarge)
	}
	return data, nil
}

func isAllowedImageContentType(mt string) bool {
	if strings.HasPrefix(mt, "image/") {
		// Reject SVG early (not raster) while allowing png/jpeg/gif/x-icon/vnd.microsoft.icon/webp/etc.
		if mt == "image/svg+xml" {
			return false
		}
		return true
	}
	// Many radio hosts serve icons/favicons as generic binary or without a proper image MIME header.
	switch mt {
	case "application/octet-stream", "binary/octet-stream":
		return true
	default:
		return false
	}
}
