package meta

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
)

const (
	maxHeaderLines = 128
	maxHeaderBytes = 16 << 10
	maxICYBlocks   = 3
	maxOggReadCap  = 512 << 10
	maxOggPages    = 128
)

// streamResponse represents an opened raw TCP/TLS HTTP or ICY stream connection.
type streamResponse struct {
	statusCode    int
	statusLine    string
	headers       map[string]string
	reader        *bufio.Reader
	conn          net.Conn
	redirectedURL string
}

func (sr *streamResponse) close() {
	if sr != nil && sr.conn != nil {
		_ = sr.conn.Close()
	}
}

func (a *Analyzer) sampleStream(ctx context.Context, rawURL, stationName string) SampleResult {
	res := SampleResult{
		Source:    SourceNone,
		Timestamp: a.cfg.Now().UTC(),
	}

	sr, err := a.openRawStream(ctx, rawURL)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	defer sr.close()

	res.StatusCode = sr.statusCode
	if sr.redirectedURL != "" && sr.redirectedURL != rawURL {
		res.RedirectedURL = sr.redirectedURL
	}
	res.ContentType = sr.headers["content-type"]

	if sr.statusCode < 200 || sr.statusCode >= 300 {
		res.Error = fmt.Sprintf("unexpected stream response: %s", sr.statusLine)
		return res
	}

	metaInt := 0
	if rawInt := strings.TrimSpace(sr.headers["icy-metaint"]); rawInt != "" {
		if n, err := strconv.Atoi(rawInt); err == nil && n > 0 {
			metaInt = n
		}
	}
	res.IcyMetaInt = metaInt

	// Peek initial bytes to detect OggS container even if content-type or icy-metaint is misleading.
	isOggContent := strings.Contains(strings.ToLower(res.ContentType), "ogg") ||
		strings.Contains(strings.ToLower(res.ContentType), "flac")

	deadline := a.cfg.Now().Add(a.cfg.ReadTimeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	_ = sr.conn.SetReadDeadline(deadline)

	stopCancel := context.AfterFunc(ctx, func() {
		_ = sr.conn.SetReadDeadline(a.cfg.Now())
	})
	defer stopCancel()

	if metaInt > 0 {
		res.Source = SourceEmbeddedICY
		title, err := readICYMetadata(sr.reader, metaInt, a.cfg.MaxStreamBytes)
		if title != "" {
			res.RawTitle = title
			res.Title = title
			susp, code, note := classifyTitleWithCode(title, stationName)
			res.Suspicious = susp
			res.SuspicionCode = code
			res.SuspicionNote = note
			return res
		}
		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			res.Error = err.Error()
		}
		return res
	}

	// Peek first 4 bytes to check for Ogg container magic "OggS".
	peek, peekErr := sr.reader.Peek(4)
	if isOggContent || (len(peek) == 4 && string(peek) == "OggS") {
		res.Source = SourceEmbeddedOgg
		title, err := readOggMetadata(sr.reader, min(a.cfg.MaxStreamBytes, maxOggReadCap))
		if title != "" {
			res.RawTitle = title
			res.Title = title
			susp, code, note := classifyTitleWithCode(title, stationName)
			res.Suspicious = susp
			res.SuspicionCode = code
			res.SuspicionNote = note
			return res
		}
		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			res.Error = err.Error()
		}
		return res
	}
	if peekErr != nil && !errors.Is(peekErr, io.EOF) {
		res.Error = peekErr.Error()
	}
	return res
}

// openRawStream opens a TCP or TLS connection and performs a raw HTTP/1.1 GET with
// Icy-MetaData: 1 and a non-browser User-Agent. Handles HTTP/1.x and non-standard
// "ICY 200 OK" responses and follows 301/302/307/308 redirects up to MaxRedirects hops.
func (a *Analyzer) openRawStream(ctx context.Context, rawURL string) (*streamResponse, error) {
	currentURL := strings.TrimSpace(rawURL)
	visited := make(map[string]bool, a.cfg.MaxRedirects+1)

	for hop := 0; hop <= a.cfg.MaxRedirects; hop++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if visited[currentURL] {
			return nil, fmt.Errorf("redirect loop detected: %s", currentURL)
		}
		visited[currentURL] = true

		parsed, err := url.Parse(currentURL)
		if err != nil || parsed.Hostname() == "" {
			return nil, fmt.Errorf("invalid stream URL: %s", currentURL)
		}
		scheme := strings.ToLower(parsed.Scheme)
		if scheme != "http" && scheme != "https" {
			return nil, fmt.Errorf("unsupported protocol: %s", parsed.Scheme)
		}

		host := parsed.Hostname()
		port := parsed.Port()
		if port == "" {
			if scheme == "https" {
				port = "443"
			} else {
				port = "80"
			}
		}
		addr := net.JoinHostPort(host, port)

		dialer := &net.Dialer{Timeout: a.cfg.DialTimeout}
		var conn net.Conn
		if scheme == "https" {
			tlsDialer := &tls.Dialer{
				NetDialer: dialer,
				Config: &tls.Config{
					ServerName:         host,
					InsecureSkipVerify: a.cfg.InsecureSkipVerify,
					MinVersion:         tls.VersionTLS12,
				},
			}
			conn, err = tlsDialer.DialContext(ctx, "tcp", addr)
		} else {
			conn, err = dialer.DialContext(ctx, "tcp", addr)
		}
		if err != nil {
			return nil, fmt.Errorf("connection failed (%s): %w", addr, err)
		}

		deadline := a.cfg.Now().Add(a.cfg.ReadTimeout)
		if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
			deadline = ctxDeadline
		}
		_ = conn.SetDeadline(deadline)

		reqTarget := parsed.RequestURI()
		if reqTarget == "" {
			reqTarget = "/"
		}
		hostHeader := host
		if parsed.Port() != "" && !((scheme == "http" && port == "80") || (scheme == "https" && port == "443")) {
			hostHeader = net.JoinHostPort(host, port)
		}

		var req strings.Builder
		fmt.Fprintf(&req, "GET %s HTTP/1.1\r\n", reqTarget)
		fmt.Fprintf(&req, "Host: %s\r\n", hostHeader)
		fmt.Fprintf(&req, "User-Agent: %s\r\n", a.cfg.UserAgent)
		req.WriteString("Icy-MetaData: 1\r\n")
		req.WriteString("Accept: */*\r\n")
		req.WriteString("Connection: close\r\n\r\n")

		if _, err := io.WriteString(conn, req.String()); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("failed to send HTTP request: %w", err)
		}

		br := bufio.NewReaderSize(conn, 16*1024)
		statusLine, statusCode, headers, err := readRawHTTPHeaders(br)
		if err != nil {
			_ = conn.Close()
			return nil, err
		}

		if isRedirectStatus(statusCode) {
			loc := strings.TrimSpace(headers["location"])
			_ = conn.Close()
			if loc == "" {
				return nil, fmt.Errorf("redirect (%d) without Location header", statusCode)
			}
			if hop == a.cfg.MaxRedirects {
				return nil, fmt.Errorf("too many redirects (max %d)", a.cfg.MaxRedirects)
			}
			locURL, err := url.Parse(loc)
			if err != nil {
				return nil, fmt.Errorf("invalid Location header: %s", loc)
			}
			currentURL = parsed.ResolveReference(locURL).String()
			continue
		}

		return &streamResponse{
			statusCode:    statusCode,
			statusLine:    statusLine,
			headers:       headers,
			reader:        br,
			conn:          conn,
			redirectedURL: currentURL,
		}, nil
	}

	return nil, fmt.Errorf("too many redirects (max %d)", a.cfg.MaxRedirects)
}

func isRedirectStatus(code int) bool {
	switch code {
	case 301, 302, 307, 308:
		return true
	default:
		return false
	}
}

// readRawHTTPHeaders parses both standard "HTTP/1.x <code> <reason>" and
// non-standard Shoutcast "ICY <code> <reason>" response headers.
func readRawHTTPHeaders(r *bufio.Reader) (statusLine string, statusCode int, headers map[string]string, err error) {
	totalBytes := 0
	line, err := readLineCRLF(r, 4096)
	if err != nil {
		return "", 0, nil, fmt.Errorf("failed to read status line: %w", err)
	}
	totalBytes += len(line)
	statusLine = strings.TrimSpace(line)
	if statusLine == "" {
		return "", 0, nil, errors.New("empty server response")
	}

	statusCode, err = parseStatusLine(statusLine)
	if err != nil {
		return statusLine, 0, nil, err
	}

	headers = make(map[string]string, 16)
	for i := 0; i < maxHeaderLines; i++ {
		hLine, err := readLineCRLF(r, 8192)
		if err != nil {
			return statusLine, statusCode, headers, fmt.Errorf("failed to read response headers: %w", err)
		}
		totalBytes += len(hLine)
		if totalBytes > maxHeaderBytes {
			return statusLine, statusCode, headers, errors.New("response headers too large")
		}
		trimmed := strings.TrimRight(hLine, "\r\n")
		if trimmed == "" {
			return statusLine, statusCode, headers, nil
		}
		colon := strings.IndexByte(trimmed, ':')
		if colon <= 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(trimmed[:colon]))
		val := strings.TrimSpace(trimmed[colon+1:])
		if _, exists := headers[key]; !exists {
			headers[key] = val
		}
	}
	return statusLine, statusCode, headers, errors.New("too many HTTP/ICY response headers")
}

func parseStatusLine(line string) (int, error) {
	parts := strings.Fields(line)
	if len(parts) < 2 {
		return 0, fmt.Errorf("invalid status line: %q", line)
	}
	proto := strings.ToUpper(parts[0])
	if proto != "ICY" && !strings.HasPrefix(proto, "HTTP/1.") {
		return 0, fmt.Errorf("unsupported protocol response: %q", line)
	}
	code, err := strconv.Atoi(parts[1])
	if err != nil || code < 100 || code > 599 {
		return 0, fmt.Errorf("invalid status code: %q", line)
	}
	return code, nil
}

func readLineCRLF(r *bufio.Reader, maxLen int) (string, error) {
	var buf []byte
	for {
		frag, isPrefix, err := r.ReadLine()
		buf = append(buf, frag...)
		if len(buf) > maxLen {
			return "", errors.New("header line too long")
		}
		if err != nil {
			if errors.Is(err, io.EOF) && len(buf) > 0 {
				return string(buf), nil
			}
			return "", err
		}
		if !isPrefix {
			return string(buf), nil
		}
	}
}

// readICYMetadata skips icy-metaint audio bytes and reads embedded StreamTitle blocks.
// Tries up to maxICYBlocks metadata intervals within maxBytes to skip an initial empty block.
func readICYMetadata(r io.Reader, metaInt, maxBytes int) (string, error) {
	if metaInt <= 0 {
		return "", nil
	}
	if maxBytes <= 0 {
		maxBytes = 1 << 20
	}
	readSoFar := 0
	var lastErr error

	for block := 0; block < maxICYBlocks; block++ {
		if readSoFar+metaInt+1 > maxBytes {
			break
		}
		n, err := io.CopyN(io.Discard, r, int64(metaInt))
		readSoFar += int(n)
		if err != nil {
			lastErr = err
			break
		}

		var lenBuf [1]byte
		if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
			lastErr = err
			break
		}
		readSoFar++
		metaLen := int(lenBuf[0]) * 16
		if metaLen == 0 {
			continue
		}
		if readSoFar+metaLen > maxBytes {
			break
		}
		metaBuf := make([]byte, metaLen)
		if _, err := io.ReadFull(r, metaBuf); err != nil {
			lastErr = err
			break
		}
		readSoFar += metaLen

		if title := parseICYStreamTitle(metaBuf); title != "" {
			return title, nil
		}
	}
	return "", lastErr
}

// readOggMetadata parses Ogg pages ("OggS") and extracts Artist/Title from
// VorbisComment headers ("\x03vorbis") or Ogg FLAC metadata blocks ("\x7fFLAC" type 4).
// Handles multi-segment and multi-page packets.
func readOggMetadata(r io.Reader, maxBytes int) (string, error) {
	if maxBytes <= 0 {
		maxBytes = maxOggReadCap
	}
	lr := io.LimitReader(r, int64(maxBytes))
	var (
		packetBuf  bytes.Buffer
		latestTitle string
		header     [27]byte
		segTable   [255]byte
	)

	for page := 0; page < maxOggPages; page++ {
		if _, err := io.ReadFull(lr, header[:]); err != nil {
			return latestTitle, err
		}
		if string(header[0:4]) != "OggS" {
			return latestTitle, nil
		}
		// header[4] is stream_structure_version (must be 0).
		if header[4] != 0 {
			return latestTitle, nil
		}
		headerType := header[5]
		isContinuation := (headerType & 0x01) != 0
		if !isContinuation {
			packetBuf.Reset()
		}

		numSegs := int(header[26])
		if numSegs > 0 {
			if _, err := io.ReadFull(lr, segTable[:numSegs]); err != nil {
				return latestTitle, err
			}
		}

		for i := 0; i < numSegs; i++ {
			segLen := int(segTable[i])
			if segLen > 0 {
				if packetBuf.Len()+segLen > maxOggReadCap {
					return latestTitle, nil
				}
				if _, err := io.CopyN(&packetBuf, lr, int64(segLen)); err != nil {
					return latestTitle, err
				}
			}
			// A lacing value < 255 terminates the current packet.
			if segLen < 255 {
				if title := extractOggPacketTitle(packetBuf.Bytes()); title != "" {
					latestTitle = title
					// Once we have a title from the metadata packet we can return promptly
					// instead of blocking on live audio bytes waiting for a future track change.
					return latestTitle, nil
				}
				packetBuf.Reset()
			}
		}
	}

	return latestTitle, nil
}

func extractOggPacketTitle(pkt []byte) string {
	// Vorbis comment header: 0x03 + "vorbis"
	if len(pkt) > 7 && pkt[0] == 0x03 && string(pkt[1:7]) == "vorbis" {
		return parseVorbisComment(pkt[7:])
	}
	// Ogg FLAC metadata packet: 0x7f + "FLAC" ... OR standalone FLAC metadata block type 4 (VORBIS_COMMENT)
	if len(pkt) > 9 && pkt[0] == 0x7f && string(pkt[1:5]) == "FLAC" {
		// Standard Ogg FLAC mapping header contains identification streaminfo directly after 9 bytes:
		// 0x7f "FLAC" major(1) minor(1) num_headers(2) "fLaC"(4) metadata_block_header(4) ...
		if len(pkt) >= 17 && string(pkt[9:13]) == "fLaC" {
			blockType := pkt[13] & 0x7f
			blockLen := int(pkt[14])<<16 | int(pkt[15])<<8 | int(pkt[16])
			if blockType == 4 && len(pkt) >= 17+blockLen {
				return parseVorbisComment(pkt[17 : 17+blockLen])
			}
		}
		return ""
	}
	// Subsequent FLAC metadata packets in Ogg begin with 1-byte (last<<7 | block_type) + 3-byte big-endian length.
	if len(pkt) >= 4 {
		blockType := pkt[0] & 0x7f
		if blockType == 4 {
			blockLen := int(pkt[1])<<16 | int(pkt[2])<<8 | int(pkt[3])
			if blockLen > 0 && 4+blockLen <= len(pkt) {
				return parseVorbisComment(pkt[4 : 4+blockLen])
			}
		}
	}
	return ""
}

// parseVorbisComment parses a Vorbis comment vector (used by both Ogg Vorbis and Ogg FLAC):
// vendor_length (uint32 LE), vendor_string, user_comment_list_length (uint32 LE),
// followed by repeated length (uint32 LE) + "KEY=VALUE" entries.
func parseVorbisComment(data []byte) string {
	pos := 0
	if len(data) < 4 {
		return ""
	}
	vendorLen := int(binary.LittleEndian.Uint32(data[pos : pos+4]))
	pos += 4
	if vendorLen < 0 || pos+vendorLen+4 > len(data) {
		return ""
	}
	pos += vendorLen

	count := int(binary.LittleEndian.Uint32(data[pos : pos+4]))
	pos += 4
	if count < 0 || count > 1024 {
		return ""
	}

	var artist, title string
	for i := 0; i < count; i++ {
		if pos+4 > len(data) {
			break
		}
		cLen := int(binary.LittleEndian.Uint32(data[pos : pos+4]))
		pos += 4
		if cLen < 0 || pos+cLen > len(data) {
			break
		}
		entry := string(data[pos : pos+cLen])
		pos += cLen

		eq := strings.IndexByte(entry, '=')
		if eq <= 0 {
			continue
		}
		key := strings.ToUpper(strings.TrimSpace(entry[:eq]))
		val := normalizeText([]byte(entry[eq+1:]))
		if val == "" {
			continue
		}
		switch key {
		case "TITLE":
			if title == "" {
				title = val
			}
		case "ARTIST":
			if artist == "" {
				artist = val
			}
		}
	}

	if artist != "" && title != "" {
		return artist + " - " + title
	}
	if title != "" {
		return title
	}
	return ""
}
