package stream

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"gosonic/internal/music"
)

const transcodeJobTimeout = 5 * time.Minute

type transcodeSpec struct {
	codec       string
	muxer       string
	fileMuxer   string
	fileArgs    []string
	contentType string
	defaultKbps int
	extraArgs   []string
	lossless    bool
}

var transcodeSpecs = map[string]transcodeSpec{
	"mp3":    {codec: "libmp3lame", muxer: "mp3", contentType: "audio/mpeg", defaultKbps: 192},
	"opus":   {codec: "libopus", muxer: "ogg", contentType: "audio/ogg", defaultKbps: 128},
	"ogg":    {codec: "libvorbis", muxer: "ogg", contentType: "audio/ogg", defaultKbps: 192},
	"vorbis": {codec: "libvorbis", muxer: "ogg", contentType: "audio/ogg", defaultKbps: 192},
	"aac":    {codec: "aac", muxer: "adts", contentType: "audio/aac", defaultKbps: 192},
	"m4a": {
		codec:       "aac",
		muxer:       "mp4",
		fileMuxer:   "ipod",
		contentType: "audio/mp4",
		defaultKbps: 256,
		extraArgs:   []string{"-movflags", "frag_keyframe+empty_moov"},
		fileArgs:    []string{"-movflags", "+faststart"},
	},
	"mp4": {
		codec:       "aac",
		muxer:       "mp4",
		fileMuxer:   "ipod",
		contentType: "audio/mp4",
		defaultKbps: 256,
		extraArgs:   []string{"-movflags", "frag_keyframe+empty_moov"},
		fileArgs:    []string{"-movflags", "+faststart"},
	},
	"flac": {codec: "flac", muxer: "flac", contentType: "audio/flac", lossless: true},
	"wav":  {codec: "pcm_s16le", muxer: "wav", contentType: "audio/wav", lossless: true},
}

func lookupTranscodeSpec(targetFormat string) transcodeSpec {
	if spec, ok := transcodeSpecs[normalizeFormat(targetFormat)]; ok {
		return spec
	}
	return transcodeSpecs["mp3"]
}

func (p *Proxy) acquireTranscode(ctx context.Context) (func(), error) {
	select {
	case p.transcodeSem <- struct{}{}:
		return func() { <-p.transcodeSem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// openTranscodeInput builds FFmpeg input arguments and returns an optional HTTP body to pipe into stdin.
// Remote streams are always fetched in Go so sensitive cookies/tokens never appear in OS process arguments.
func (p *Proxy) openTranscodeInput(ctx context.Context, st *music.Stream, timeOffset int, streamCacheKey string) ([]string, io.ReadCloser, error) {
	args := []string{"-hide_banner", "-loglevel", "error"}
	if localPath, isFile := music.PathOf(st.URL); isFile {
		if timeOffset > 0 {
			args = append(args, "-ss", strconv.Itoa(timeOffset))
		}
		args = append(args, "-i", localPath)
		return args, nil, nil
	}

	upReq, err := p.newUpstreamRequest(ctx, http.MethodGet, st.URL, st.Headers)
	if err != nil {
		return nil, nil, err
	}
	resp, err := music.HeadersStay(p.audioClient, upReq.URL.Hostname(), st.Headers).Do(upReq)
	if err != nil {
		if isLoopbackURL(st.URL) && ctx.Err() == nil {
			return nil, nil, errUpstreamExpired{status: err.Error()}
		}
		return nil, nil, err
	}
	if isExpiredStatus(resp.StatusCode) {
		resp.Body.Close()
		return nil, nil, errUpstreamExpired{status: resp.Status}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		resp.Body.Close()
		return nil, nil, fmt.Errorf("upstream audio returned %s", resp.Status)
	}
	if isLoopbackURL(st.URL) && resp.ContentLength < 0 {
		p.streams.Delete(streamCacheKey)
	}

	args = append(args, "-i", "pipe:0")
	if timeOffset > 0 {
		args = append(args, "-ss", strconv.Itoa(timeOffset))
	}
	return args, resp.Body, nil
}

func appendAudioCodecArgs(args []string, spec transcodeSpec, maxBitRate int) []string {
	args = append(args, "-vn", "-c:a", spec.codec)
	if !spec.lossless {
		br := maxBitRate
		if br <= 0 {
			br = spec.defaultKbps
		}
		br = min(max(br, 32), 512)
		args = append(args, "-b:a", strconv.Itoa(br)+"k")
	}
	return args
}

func (p *Proxy) serveTranscoded(w http.ResponseWriter, r *http.Request, st *music.Stream, plan DeliveryPlan, streamCacheKey string) error {
	spec := lookupTranscodeSpec(plan.TargetFormat)
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Type", spec.contentType)
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		return nil
	}

	release, err := p.acquireTranscode(r.Context())
	if err != nil {
		return err
	}
	defer release()

	args, upstreamBody, err := p.openTranscodeInput(r.Context(), st, plan.TimeOffset, streamCacheKey)
	if err != nil {
		return err
	}
	if upstreamBody != nil {
		defer upstreamBody.Close()
	}

	args = appendAudioCodecArgs(args, spec, plan.MaxBitRate)
	args = append(args, spec.extraArgs...)
	args = append(args, "-f", spec.muxer, "pipe:1")

	cmd := exec.CommandContext(r.Context(), p.ffmpegPath, args...)
	if upstreamBody != nil {
		cmd.Stdin = upstreamBody
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("starting ffmpeg: %w", err)
	}

	// Probe a small 8KB first chunk so startup errors report cleanly while minimizing TTFB.
	first := make([]byte, 8*1024)
	n, readErr := stdout.Read(first)
	if n == 0 && readErr != nil {
		_ = cmd.Wait()
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = readErr.Error()
		}
		return fmt.Errorf("ffmpeg transcode failed: %s", msg)
	}

	w.Header().Set("Content-Type", spec.contentType)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	rc := http.NewResponseController(w)
	if _, err := w.Write(first[:n]); err == nil {
		_ = rc.Flush()
		if readErr == nil {
			_, _ = copyWithPool(w, stdout)
		}
	}
	_ = stdout.Close()
	_ = cmd.Wait()
	return nil
}

func transcodeCacheKey(req AudioRequest, quality string, plan DeliveryPlan, ext string) string {
	raw := fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%d\x00%d",
		req.PluginID, req.RawTrackID, quality, ext, plan.MaxBitRate, plan.TimeOffset)
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:16]) + "." + ext
}

// serveTranscodedFile produces a complete seekable audio file (e.g. +faststart M4A for MuseAmp),
// caching it in a bounded disk LRU with singleflight deduplication so segmented Range probes
// and seeking reuse the transcoded file immediately without re-downloading or re-encoding.
func (p *Proxy) serveTranscodedFile(w http.ResponseWriter, r *http.Request, st *music.Stream, plan DeliveryPlan, req AudioRequest, quality, streamCacheKey string) error {
	spec := lookupTranscodeSpec(plan.TargetFormat)
	ext := normalizeFormat(plan.TargetFormat)
	if ext == "" || ext == "raw" {
		ext = "m4a"
	}
	cacheKey := transcodeCacheKey(req, quality, plan, ext)

	var filePath string
	var cleanupTemp bool
	if cachedPath, ok := p.transcodes.Lookup(cacheKey); ok {
		filePath = cachedPath
	} else {
		ch := p.transcodeGroup.DoChan(cacheKey, func() (any, error) {
			if cachedPath, ok := p.transcodes.Lookup(cacheKey); ok {
				return cachedPath, nil
			}
			jobCtx, cancel := context.WithTimeout(context.Background(), transcodeJobTimeout)
			defer cancel()
			return p.runTranscodeFile(jobCtx, st, spec, plan, cacheKey, streamCacheKey)
		})
		select {
		case <-r.Context().Done():
			return r.Context().Err()
		case res := <-ch:
			if res.Err != nil {
				return res.Err
			}
			filePath = res.Val.(string)
			cleanupTemp = p.transcodes == nil
		}
	}
	if cleanupTemp {
		defer os.Remove(filePath)
	}

	f, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}

	w.Header().Set("Content-Type", spec.contentType)
	w.Header().Set("Cache-Control", "private, max-age=300")
	http.ServeContent(w, r, safeFilename(req.RawTrackID, ext), info.ModTime(), f)
	return nil
}

func (p *Proxy) runTranscodeFile(ctx context.Context, st *music.Stream, spec transcodeSpec, plan DeliveryPlan, cacheKey, streamCacheKey string) (string, error) {
	release, err := p.acquireTranscode(ctx)
	if err != nil {
		return "", err
	}
	defer release()

	args, upstreamBody, err := p.openTranscodeInput(ctx, st, plan.TimeOffset, streamCacheKey)
	if err != nil {
		return "", err
	}
	if upstreamBody != nil {
		defer upstreamBody.Close()
	}

	tmp, err := p.transcodes.TempFile(cacheKey)
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()

	muxer := spec.fileMuxer
	if muxer == "" {
		muxer = spec.muxer
	}
	args = appendAudioCodecArgs(args, spec, plan.MaxBitRate)
	args = append(args, spec.fileArgs...)
	args = append(args, "-y", "-f", muxer, tmpPath)

	cmd := exec.CommandContext(ctx, p.ffmpegPath, args...)
	if upstreamBody != nil {
		cmd.Stdin = upstreamBody
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		_ = os.Remove(tmpPath)
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("ffmpeg transcode failed: %s", msg)
	}

	finalPath, err := p.transcodes.Commit(cacheKey, tmpPath)
	if err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	return finalPath, nil
}
