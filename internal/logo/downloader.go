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
	"strings"
	"time"
)

const maxHTMLBytes = 512 * 1024 // 512 KiB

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
				return fmt.Errorf("%w: túl sok átirányítás (max. %d)", ErrDownloadFailed, maxRedir)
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
func ValidateHTTPURL(raw string) (*url.URL, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, fmt.Errorf("%w: üres URL", ErrInvalidURL)
	}
	u, err := url.Parse(s)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidURL, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("%w: csak http:// és https:// címek engedélyezettek", ErrInvalidURL)
	}
	if u.Hostname() == "" {
		return nil, fmt.Errorf("%w: hiányzó hosztnév", ErrInvalidURL)
	}
	if u.User != nil {
		return nil, fmt.Errorf("%w: bejelentkezési adatokat tartalmazó URL nem engedélyezett", ErrInvalidURL)
	}
	return u, nil
}

// FetchImage downloads an image from rawURL while verifying Content-Type and magic bytes.
// It sends the target URL's origin as the Referer header to satisfy basic hotlink protection.
func (d *Downloader) FetchImage(ctx context.Context, rawURL string) ([]byte, string, error) {
	return d.FetchImageWithReferer(ctx, rawURL, "")
}

// FetchImageWithReferer downloads an image from rawURL, sending referer (or the target URL origin
// if referer is empty) as the HTTP Referer header.
func (d *Downloader) FetchImageWithReferer(ctx context.Context, rawURL, referer string) ([]byte, string, error) {
	u, err := ValidateHTTPURL(rawURL)
	if err != nil {
		return nil, "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "", fmt.Errorf("%w: hibás kérés: %v", ErrDownloadFailed, err)
	}
	req.Header.Set("User-Agent", d.userAgent)
	req.Header.Set("Accept", "image/png,image/jpeg,image/gif,image/x-icon,image/vnd.microsoft.icon,image/*;q=0.8")
	if ref := strings.TrimSpace(referer); ref != "" {
		if refURL, refErr := ValidateHTTPURL(ref); refErr == nil {
			req.Header.Set("Referer", refURL.String())
		} else {
			req.Header.Set("Referer", u.Scheme+"://"+u.Host+"/")
		}
	} else {
		req.Header.Set("Referer", u.Scheme+"://"+u.Host+"/")
	}

	resp, err := d.client.Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil, "", ctx.Err()
		}
		return nil, "", fmt.Errorf("%w: %v", ErrDownloadFailed, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("%w: HTTP %d válasz (%s)", ErrDownloadFailed, resp.StatusCode, u.Host)
	}
	if resp.ContentLength > d.maxBytes {
		return nil, "", fmt.Errorf("%w: a letöltendő fájl (%d bájt) meghaladja a limitet (%d bájt)", ErrImageTooLarge, resp.ContentLength, d.maxBytes)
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
		return nil, "", fmt.Errorf("%w: nem kép Content-Type: %q", ErrUnsupportedFormat, mediaType)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, d.maxBytes+1))
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil, "", ctx.Err()
		}
		return nil, "", fmt.Errorf("%w: olvasási hiba: %v", ErrDownloadFailed, err)
	}
	if int64(len(data)) > d.maxBytes {
		return nil, "", fmt.Errorf("%w: a letöltött kép meghaladja a megengedett %d bájtos limitet", ErrImageTooLarge, d.maxBytes)
	}
	if len(data) == 0 {
		return nil, "", fmt.Errorf("%w: üres válasz érkezett", ErrDownloadFailed)
	}

	format := DetectImageFormat(data)
	if format == "" {
		return nil, "", fmt.Errorf("%w: a válasz tartalma nem érvényes kép (magic bytes ellenőrzés sikertelen)", ErrUnsupportedFormat)
	}
	return data, format, nil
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
		return nil, fmt.Errorf("%w: JSON válasz túl nagy", ErrImageTooLarge)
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
