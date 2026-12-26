package meta

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func startMockTCPServer(t *testing.T, handler func(conn net.Conn, reqLines []string)) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				br := bufio.NewReader(c)
				var lines []string
				for {
					line, err := br.ReadString('\n')
					if err != nil {
						return
					}
					trimmed := strings.TrimRight(line, "\r\n")
					if trimmed == "" {
						break
					}
					lines = append(lines, trimmed)
				}
				handler(c, lines)
			}(conn)
		}
	}()
	return "http://" + ln.Addr().String()
}

func makeICYBlock(title string) []byte {
	payload := fmt.Sprintf("StreamTitle='%s';", title)
	b := []byte(payload)
	pad := (16 - (len(b) % 16)) % 16
	if len(b) == 0 {
		return []byte{0}
	}
	out := make([]byte, 1+len(b)+pad)
	out[0] = byte((len(b) + pad) / 16)
	copy(out[1:], b)
	return out
}

func makeOggPage(headerType byte, serial, seq uint32, packet []byte, lacingOverride []byte) []byte {
	var segs []byte
	if lacingOverride != nil {
		segs = lacingOverride
	} else {
		rem := len(packet)
		for rem >= 255 {
			segs = append(segs, 255)
			rem -= 255
		}
		segs = append(segs, byte(rem))
	}
	var hdr [27]byte
	copy(hdr[0:4], "OggS")
	hdr[4] = 0 // version
	hdr[5] = headerType
	binary.LittleEndian.PutUint32(hdr[14:18], serial)
	binary.LittleEndian.PutUint32(hdr[18:22], seq)
	hdr[26] = byte(len(segs))

	var buf bytes.Buffer
	buf.Write(hdr[:])
	buf.Write(segs)
	buf.Write(packet)
	return buf.Bytes()
}

func makeVorbisCommentPayload(vendor string, comments ...string) []byte {
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(vendor)))
	buf.WriteString(vendor)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(comments)))
	for _, c := range comments {
		_ = binary.Write(&buf, binary.LittleEndian, uint32(len(c)))
		buf.WriteString(c)
	}
	return buf.Bytes()
}

func TestSampleStream_ICY200OKAndHeaders(t *testing.T) {
	var mu sync.Mutex
	var gotHeaders []string

	base := startMockTCPServer(t, func(conn net.Conn, reqLines []string) {
		mu.Lock()
		gotHeaders = append([]string(nil), reqLines...)
		mu.Unlock()

		_, _ = fmt.Fprintf(conn,
			"ICY 200 OK\r\n"+
				"Content-Type: audio/mpeg\r\n"+
				"icy-metaint: 8\r\n"+
				"icy-name: Mock FM\r\n\r\n")
		_, _ = conn.Write([]byte("12345678"))
		// First block empty, second block contains title.
		_, _ = conn.Write([]byte{0})
		_, _ = conn.Write([]byte("ABCDEFGH"))
		_, _ = conn.Write(makeICYBlock("Queen - Bohemian Rhapsody"))
	})

	a := NewAnalyzer(Config{
		UserAgent:   "FusionBeatTest/1.0",
		DialTimeout: 2 * time.Second,
		ReadTimeout: 2 * time.Second,
	})
	sample := a.SampleStream(context.Background(), base+"/live.mp3", "Mock FM")

	if sample.Error != "" {
		t.Fatalf("unexpected error: %s", sample.Error)
	}
	if sample.Source != SourceEmbeddedICY {
		t.Fatalf("source = %q, want %q", sample.Source, SourceEmbeddedICY)
	}
	if sample.Title != "Queen - Bohemian Rhapsody" {
		t.Fatalf("title = %q, want %q", sample.Title, "Queen - Bohemian Rhapsody")
	}
	if sample.IcyMetaInt != 8 {
		t.Fatalf("icyMetaInt = %d, want 8", sample.IcyMetaInt)
	}

	mu.Lock()
	joined := strings.Join(gotHeaders, "\n")
	mu.Unlock()
	if !strings.Contains(joined, "Icy-MetaData: 1") {
		t.Fatalf("missing Icy-MetaData: 1 header:\n%s", joined)
	}
	if !strings.Contains(joined, "User-Agent: FusionBeatTest/1.0") {
		t.Fatalf("missing non-browser User-Agent:\n%s", joined)
	}
	if strings.Contains(strings.ToLower(joined), "mozilla") {
		t.Fatalf("User-Agent must not be browser-like:\n%s", joined)
	}
}

func TestSampleStream_Latin1AndDoubleUTF8(t *testing.T) {
	// Latin-1 bytes for "Café - Árvíztűrő" (use ISO-8859-1 subset: é=0xe9, Á=0xc1, í=0xed)
	latin1Raw := append([]byte("StreamTitle='Caf\xe9 - \xc1l\xed';"), bytes.Repeat([]byte{0}, 11)...)
	if got := parseICYStreamTitle(latin1Raw); got != "Café - Álí" {
		t.Fatalf("latin1 parseICYStreamTitle = %q, want %q", got, "Café - Álí")
	}

	// Double-encoded UTF-8: "é" (0xc3 0xa9) re-encoded as Latin-1 -> 0xc3 0x83 0xc2 0xa9
	doubleUTF8 := []byte{0x43, 0x61, 0x66, 0xc3, 0x83, 0xc2, 0xa9}
	if got := normalizeText(doubleUTF8); got != "Café" {
		t.Fatalf("doubleUTF8 normalizeText = %q, want %q", got, "Café")
	}
}

func TestSampleStream_Redirects(t *testing.T) {
	final := startMockTCPServer(t, func(conn net.Conn, _ []string) {
		_, _ = fmt.Fprintf(conn, "HTTP/1.1 200 OK\r\nContent-Type: audio/mpeg\r\nicy-metaint: 4\r\n\r\n")
		_, _ = conn.Write([]byte("1234"))
		_, _ = conn.Write(makeICYBlock("Artist A - Track One"))
	})

	codes := []int{301, 302, 307, 308}
	for _, code := range codes {
		t.Run(fmt.Sprintf("redirect_%d", code), func(t *testing.T) {
			redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/start" {
					w.Header().Set("Location", "/mid")
					w.WriteHeader(code)
					return
				}
				w.Header().Set("Location", final+"/stream.mp3")
				w.WriteHeader(302)
			}))
			defer redir.Close()

			a := NewAnalyzer(Config{DialTimeout: 2 * time.Second, ReadTimeout: 2 * time.Second, MaxRedirects: 5})
			res := a.SampleStream(context.Background(), redir.URL+"/start", "Redir FM")
			if res.Error != "" {
				t.Fatalf("unexpected error: %s", res.Error)
			}
			if res.Title != "Artist A - Track One" {
				t.Fatalf("title = %q, want %q", res.Title, "Artist A - Track One")
			}
			if res.RedirectedURL != final+"/stream.mp3" {
				t.Fatalf("redirectedURL = %q, want %q", res.RedirectedURL, final+"/stream.mp3")
			}
		})
	}

	// Exceeding max 5 redirects fails cleanly.
	var hopCount int
	tooMany := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hopCount++
		w.Header().Set("Location", fmt.Sprintf("/hop/%d", hopCount))
		w.WriteHeader(302)
	}))
	defer tooMany.Close()

	a := NewAnalyzer(Config{DialTimeout: 2 * time.Second, ReadTimeout: 2 * time.Second, MaxRedirects: 5})
	res := a.SampleStream(context.Background(), tooMany.URL+"/hop/0", "Loop FM")
	if res.Error == "" || !strings.Contains(strings.ToLower(res.Error), "too many redirects") {
		t.Fatalf("expected max redirects error, got: %+v", res)
	}
}

func TestSampleStream_HTTPS(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/mpeg")
		w.Header().Set("icy-metaint", "4")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data"))
		_, _ = w.Write(makeICYBlock("TLS Band - Secure Song"))
	}))
	defer srv.Close()

	a := NewAnalyzer(Config{
		DialTimeout:        2 * time.Second,
		ReadTimeout:        2 * time.Second,
		InsecureSkipVerify: true,
	})
	res := a.SampleStream(context.Background(), srv.URL+"/secure.mp3", "TLS FM")
	if res.Error != "" {
		t.Fatalf("unexpected error: %s", res.Error)
	}
	if res.Title != "TLS Band - Secure Song" || res.Source != SourceEmbeddedICY {
		t.Fatalf("unexpected HTTPS sample: %+v", res)
	}
}

func TestSampleStream_OggVorbisMultiPage(t *testing.T) {
	// Build a Vorbis comment packet large enough to split across two Ogg pages (>255 bytes).
	longComment := "DESCRIPTION=" + strings.Repeat("x", 300)
	var pkt bytes.Buffer
	pkt.WriteByte(0x03)
	pkt.WriteString("vorbis")
	pkt.Write(makeVorbisCommentPayload("MockEncoder", "ARTIST=Kraftwerk", "TITLE=Autobahn", longComment))

	full := pkt.Bytes()
	split := 255
	page1 := makeOggPage(0x02, 1, 0, full[:split], []byte{255})
	page2 := makeOggPage(0x01, 1, 1, full[split:], nil)

	stream := append(page1, page2...)

	base := startMockTCPServer(t, func(conn net.Conn, _ []string) {
		// Intentionally omit Content-Type: audio/ogg to test OggS magic auto-detection!
		_, _ = fmt.Fprintf(conn, "HTTP/1.1 200 OK\r\nContent-Type: application/octet-stream\r\n\r\n")
		_, _ = conn.Write(stream)
	})

	a := NewAnalyzer(Config{DialTimeout: 2 * time.Second, ReadTimeout: 2 * time.Second})
	res := a.SampleStream(context.Background(), base+"/stream", "Ogg FM")
	if res.Error != "" {
		t.Fatalf("unexpected error: %s", res.Error)
	}
	if res.Source != SourceEmbeddedOgg {
		t.Fatalf("source = %q, want %q", res.Source, SourceEmbeddedOgg)
	}
	if res.Title != "Kraftwerk - Autobahn" {
		t.Fatalf("title = %q, want %q", res.Title, "Kraftwerk - Autobahn")
	}
}

func TestReadOggMetadata_FLAC(t *testing.T) {
	vc := makeVorbisCommentPayload("FLAC", "ARTIST=Daft Punk", "TITLE=Around The World")
	// Build Ogg FLAC BOS page (header packet without comment) + second page with FLAC VORBIS_COMMENT block (type 4).
	bos := makeOggPage(0x02, 7, 0, []byte("\x7fFLAC\x01\x00\x00\x02fLaC"), nil)

	var block bytes.Buffer
	block.WriteByte(0x84) // last=1, type=4 (VORBIS_COMMENT)
	block.WriteByte(byte((len(vc) >> 16) & 0xff))
	block.WriteByte(byte((len(vc) >> 8) & 0xff))
	block.WriteByte(byte(len(vc) & 0xff))
	block.Write(vc)
	commentPage := makeOggPage(0x00, 7, 1, block.Bytes(), nil)

	title, err := readOggMetadata(bytes.NewReader(append(bos, commentPage...)), 64*1024)
	if err != nil {
		t.Fatalf("readOggMetadata FLAC error: %v", err)
	}
	if title != "Daft Punk - Around The World" {
		t.Fatalf("title = %q, want %q", title, "Daft Punk - Around The World")
	}
}
