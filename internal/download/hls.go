package download

import (
	"bufio"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

type hlsSegment struct {
	URL     string
	Seq     uint64
	KeyURL  string
	KeyIV   []byte
	KeyMeth string
}

type hlsPlaylist struct {
	InitURL  string
	Segments []hlsSegment
}

// isHLSURL reports whether the URL or Content-Type looks like an HLS .m3u8 playlist.
func isHLSURL(rawURL, contentType string) bool {
	ct := strings.ToLower(contentType)
	if strings.Contains(ct, "mpegurl") || strings.Contains(ct, "x-mpegurl") {
		return true
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	return strings.HasSuffix(strings.ToLower(u.Path), ".m3u8")
}

// downloadHLS fetches an HLS master/media playlist natively in pure Go, decrypting AES-128 segments
// if present, concatenating into staging, and optionally remuxing to .mp4 if ffmpeg is installed.
func (m *Manager) downloadHLS(ctx context.Context, job *Job, client *http.Client, stageDir string) (finalStageFile string, finalExt string, err error) {
	mediaURL, body, err := m.fetchText(ctx, client, job.URL, job.Headers)
	if err != nil {
		return "", "", err
	}

	// If Master Playlist, select highest BANDWIDTH variant
	if strings.Contains(body, "#EXT-X-STREAM-INF") {
		variantURL := pickBestHLSVariant(mediaURL, body)
		if variantURL == "" {
			return "", "", errors.New("no playable variant found in HLS master playlist")
		}
		if err := m.checkURLAllowed(variantURL); err != nil {
			return "", "", err
		}
		mediaURL, body, err = m.fetchText(ctx, client, variantURL, job.Headers)
		if err != nil {
			return "", "", err
		}
	}

	pl, err := parseHLSMediaPlaylist(mediaURL, body)
	if err != nil {
		return "", "", err
	}
	if len(pl.Segments) == 0 {
		return "", "", errors.New("HLS playlist contains no segments")
	}

	// Cache encryption keys by URI
	keyCache := make(map[string][]byte)
	var keyMu sync.Mutex
	getKey := func(uri string) ([]byte, error) {
		keyMu.Lock()
		if k, ok := keyCache[uri]; ok {
			keyMu.Unlock()
			return k, nil
		}
		keyMu.Unlock()
		if err := m.checkURLAllowed(uri); err != nil {
			return nil, err
		}
		k, err := m.fetchBytes(ctx, client, uri, job.Headers, 1024)
		if err != nil {
			return nil, err
		}
		if len(k) != 16 {
			return nil, fmt.Errorf("unexpected AES-128 key length %d", len(k))
		}
		keyMu.Lock()
		keyCache[uri] = k
		keyMu.Unlock()
		return k, nil
	}

	segDir := filepath.Join(stageDir, "hls_segs")
	if err := os.MkdirAll(segDir, 0o755); err != nil {
		return "", "", err
	}

	totalSegs := len(pl.Segments)
	m.updateJob(job, func(j *Job) {
		j.Mode = "hls"
		j.Progress = 0
	})

	// Optional fMP4 init segment
	var initPath string
	if pl.InitURL != "" {
		if err := m.checkURLAllowed(pl.InitURL); err != nil {
			return "", "", err
		}
		initData, ierr := m.fetchBytes(ctx, client, pl.InitURL, job.Headers, 64*1024*1024)
		if ierr != nil {
			return "", "", fmt.Errorf("fetch HLS init segment: %w", ierr)
		}
		initPath = filepath.Join(segDir, "init.bin")
		if err := os.WriteFile(initPath, initData, 0o644); err != nil {
			return "", "", err
		}
	}

	// Download segments concurrently (4 workers)
	const workers = 4
	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup
	var firstErr error
	var errOnce sync.Once
	var doneCount atomic.Int64
	var bytesTotal atomic.Int64

	segCtx, cancelSegs := context.WithCancel(ctx)
	defer cancelSegs()

	for i, seg := range pl.Segments {
		if segCtx.Err() != nil {
			break
		}
		sem <- struct{}{}
		wg.Add(1)
		go func(idx int, s hlsSegment) {
			defer wg.Done()
			defer func() { <-sem }()

			outPath := filepath.Join(segDir, fmt.Sprintf("seg_%06d.bin", idx))
			// Resume skip if segment already staged on disk
			if fi, statErr := os.Stat(outPath); statErr == nil && fi.Size() > 0 {
				bytesTotal.Add(fi.Size())
				cur := doneCount.Add(1)
				m.updateHLSProgress(job, cur, int64(totalSegs), bytesTotal.Load())
				return
			}

			if err := m.checkURLAllowed(s.URL); err != nil {
				errOnce.Do(func() { firstErr = err; cancelSegs() })
				return
			}
			data, derr := m.fetchBytes(segCtx, client, s.URL, job.Headers, 128*1024*1024)
			if derr != nil {
				errOnce.Do(func() { firstErr = fmt.Errorf("segment %d: %w", idx, derr); cancelSegs() })
				return
			}

			if s.KeyMeth == "AES-128" && s.KeyURL != "" {
				key, kerr := getKey(s.KeyURL)
				if kerr != nil {
					errOnce.Do(func() { firstErr = fmt.Errorf("segment %d key: %w", idx, kerr); cancelSegs() })
					return
				}
				iv := s.KeyIV
				if len(iv) != 16 {
					iv = make([]byte, 16)
					binary.BigEndian.PutUint64(iv[8:], s.Seq)
				}
				plain, perr := decryptAES128CBC(data, key, iv)
				if perr != nil {
					errOnce.Do(func() { firstErr = fmt.Errorf("segment %d decrypt: %w", idx, perr); cancelSegs() })
					return
				}
				data = plain
			}

			if werr := os.WriteFile(outPath, data, 0o644); werr != nil {
				errOnce.Do(func() { firstErr = werr; cancelSegs() })
				return
			}

			bytesTotal.Add(int64(len(data)))
			cur := doneCount.Add(1)
			m.updateHLSProgress(job, cur, int64(totalSegs), bytesTotal.Load())
		}(i, seg)
	}
	wg.Wait()

	if firstErr != nil {
		return "", "", firstErr
	}
	if ctx.Err() != nil {
		return "", "", ctx.Err()
	}

	// Concatenate segments sequentially into one staging file
	ext := ".ts"
	if initPath != "" {
		ext = ".mp4"
	}
	joinedPath := filepath.Join(stageDir, "joined"+ext)
	out, err := os.OpenFile(joinedPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return "", "", err
	}
	buf := make([]byte, 256*1024)
	if initPath != "" {
		if err := appendFile(out, initPath, buf); err != nil {
			_ = out.Close()
			return "", "", err
		}
	}
	for i := 0; i < totalSegs; i++ {
		p := filepath.Join(segDir, fmt.Sprintf("seg_%06d.bin", i))
		if err := appendFile(out, p, buf); err != nil {
			_ = out.Close()
			return "", "", err
		}
	}
	if err := out.Close(); err != nil {
		return "", "", err
	}

	// Optional zero-reencode ffmpeg remux (.ts -> .mp4) if ffmpeg is available on VPS
	if ext == ".ts" && m.ffmpegPath != "" {
		mp4Path := filepath.Join(stageDir, "remuxed.mp4")
		cmd := exec.CommandContext(ctx, m.ffmpegPath, "-y", "-i", joinedPath, "-c", "copy", "-movflags", "+faststart", mp4Path)
		if cmd.Run() == nil {
			if fi, serr := os.Stat(mp4Path); serr == nil && fi.Size() > 0 {
				return mp4Path, ".mp4", nil
			}
		}
	}

	return joinedPath, ext, nil
}

func (m *Manager) updateHLSProgress(job *Job, done, total, bytes int64) {
	pct := 0
	if total > 0 {
		pct = int((done * 100) / total)
	}
	m.updateJob(job, func(j *Job) {
		j.Downloaded = bytes
		j.TotalSize = bytes
		j.Progress = pct
	})
}

func (m *Manager) fetchText(ctx context.Context, client *http.Client, rawURL string, headers map[string]string) (finalURL string, body string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", "", err
	}
	applyHeaders(req, headers)
	resp, err := client.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", "", fmt.Errorf("HTTP %s", resp.Status)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024))
	if err != nil {
		return "", "", err
	}
	return resp.Request.URL.String(), string(raw), nil
}

func (m *Manager) fetchBytes(ctx context.Context, client *http.Client, rawURL string, headers map[string]string, maxBytes int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	applyHeaders(req, headers)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %s", resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxBytes))
}

func pickBestHLSVariant(baseURL, content string) string {
	base, _ := url.Parse(baseURL)
	sc := bufio.NewScanner(strings.NewReader(content))
	var bestBW int64 = -1
	var bestURL string
	var pendingBW int64 = -1

	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#EXT-X-STREAM-INF:") {
			pendingBW = 0
			attrs := parseM3U8Attrs(strings.TrimPrefix(line, "#EXT-X-STREAM-INF:"))
			if bwStr, ok := attrs["BANDWIDTH"]; ok {
				if bw, err := strconv.ParseInt(bwStr, 10, 64); err == nil {
					pendingBW = bw
				}
			}
			continue
		}
		if strings.HasPrefix(line, "#") {
			continue
		}
		if pendingBW >= 0 {
			resolved := resolveRelURL(base, line)
			if pendingBW > bestBW {
				bestBW = pendingBW
				bestURL = resolved
			}
			pendingBW = -1
		}
	}
	return bestURL
}

func parseHLSMediaPlaylist(baseURL, content string) (hlsPlaylist, error) {
	base, err := url.Parse(baseURL)
	if err != nil {
		return hlsPlaylist{}, err
	}
	var pl hlsPlaylist
	var seq uint64
	var keyMeth, keyURL string
	var keyIV []byte

	sc := bufio.NewScanner(strings.NewReader(content))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		switch {
		case strings.HasPrefix(line, "#EXT-X-MEDIA-SEQUENCE:"):
			if n, err := strconv.ParseUint(strings.TrimPrefix(line, "#EXT-X-MEDIA-SEQUENCE:"), 10, 64); err == nil {
				seq = n
			}
		case strings.HasPrefix(line, "#EXT-X-MAP:"):
			attrs := parseM3U8Attrs(strings.TrimPrefix(line, "#EXT-X-MAP:"))
			if uri := attrs["URI"]; uri != "" {
				pl.InitURL = resolveRelURL(base, uri)
			}
		case strings.HasPrefix(line, "#EXT-X-KEY:"):
			attrs := parseM3U8Attrs(strings.TrimPrefix(line, "#EXT-X-KEY:"))
			keyMeth = strings.ToUpper(attrs["METHOD"])
			if keyMeth == "NONE" {
				keyMeth = ""
				keyURL = ""
				keyIV = nil
			} else if keyMeth == "AES-128" {
				keyURL = resolveRelURL(base, attrs["URI"])
				keyIV = parseHexIV(attrs["IV"])
			}
		case strings.HasPrefix(line, "#"):
			continue
		default:
			pl.Segments = append(pl.Segments, hlsSegment{
				URL:     resolveRelURL(base, line),
				Seq:     seq,
				KeyMeth: keyMeth,
				KeyURL:  keyURL,
				KeyIV:   keyIV,
			})
			seq++
		}
	}
	return pl, nil
}

func parseM3U8Attrs(s string) map[string]string {
	out := make(map[string]string)
	for len(s) > 0 {
		s = strings.TrimLeft(s, ", ")
		eq := strings.IndexByte(s, '=')
		if eq < 0 {
			break
		}
		k := strings.TrimSpace(s[:eq])
		s = s[eq+1:]
		var v string
		if len(s) > 0 && s[0] == '"' {
			s = s[1:]
			end := strings.IndexByte(s, '"')
			if end < 0 {
				v = s
				s = ""
			} else {
				v = s[:end]
				s = s[end+1:]
			}
		} else {
			comma := strings.IndexByte(s, ',')
			if comma < 0 {
				v = strings.TrimSpace(s)
				s = ""
			} else {
				v = strings.TrimSpace(s[:comma])
				s = s[comma+1:]
			}
		}
		out[strings.ToUpper(k)] = v
	}
	return out
}

func resolveRelURL(base *url.URL, ref string) string {
	u, err := url.Parse(strings.TrimSpace(ref))
	if err != nil {
		return ref
	}
	if base == nil {
		return u.String()
	}
	return base.ResolveReference(u).String()
}

func parseHexIV(raw string) []byte {
	raw = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(raw)), "0x")
	if raw == "" {
		return nil
	}
	b, err := hex.DecodeString(raw)
	if err != nil || len(b) != 16 {
		return nil
	}
	return b
}

func decryptAES128CBC(ciphertext, key, iv []byte) ([]byte, error) {
	if len(ciphertext) == 0 || len(ciphertext)%aes.BlockSize != 0 {
		return nil, errors.New("invalid AES-128 block length")
	}
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	plain := make([]byte, len(ciphertext))
	cipher.NewCBCDecrypter(blk, iv).CryptBlocks(plain, ciphertext)
	// Strip PKCS7 padding
	pad := int(plain[len(plain)-1])
	if pad > 0 && pad <= aes.BlockSize && pad <= len(plain) {
		valid := true
		for i := 0; i < pad; i++ {
			if plain[len(plain)-1-i] != byte(pad) {
				valid = false
				break
			}
		}
		if valid {
			plain = plain[:len(plain)-pad]
		}
	}
	return plain, nil
}

func appendFile(dst *os.File, srcPath string, buf []byte) error {
	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer src.Close()
	_, err = io.CopyBuffer(dst, src, buf)
	return err
}
