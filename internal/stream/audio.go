// Package stream handles audio streaming, range proxying, FFmpeg transcoding,
// and singleflight-deduplicated cover art proxying on behalf of MyGo Music plugins.
package stream

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"gosonic/internal/catalog"
	"gosonic/internal/music"
	"gosonic/internal/netutil"
	"gosonic/internal/plugin"
)

// DeliveryMode makes the stream delivery decision explicit.
type DeliveryMode string

const (
	ModeDirect        DeliveryMode = "direct"
	ModeTranscode     DeliveryMode = "transcode"
	ModeTranscodeFile DeliveryMode = "transcode_file"
)

// DeliveryPlan is the pure decision produced by PlanDelivery before any I/O begins.
type DeliveryPlan struct {
	Mode           DeliveryMode
	SourceFormat   string
	TargetFormat   string
	MaxBitRate     int
	TimeOffset     int
	FallbackReason string
}

// errUpstreamExpired signals that a cached upstream stream URL is no longer valid
// (401/403/404/410) and should be refreshed transparently from the plugin.
type errUpstreamExpired struct{ status string }

func (e errUpstreamExpired) Error() string { return "upstream audio returned " + e.status }

var copyBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 64*1024)
		return &b
	},
}

func copyWithPool(dst io.Writer, src io.Reader) (int64, error) {
	bp := copyBufPool.Get().(*[]byte)
	defer copyBufPool.Put(bp)
	return io.CopyBuffer(dst, src, *bp)
}

// Proxy serves audio streams (direct or FFmpeg-transcoded) and cached cover art.
type Proxy struct {
	ffmpegPath     string
	ffmpegOnce     sync.Once
	ffmpegAvail    bool
	defaultQuality string
	cacheDir       string
	catalog        *catalog.Store
	audioClient    *http.Client
	coverClient    *http.Client

	streams        *streamCache
	streamGroup    singleflight.Group
	transcodes     *transcodeCache
	transcodeGroup singleflight.Group
	transcodeSem   chan struct{}
	coverGroup     singleflight.Group
}

func NewProxy(ffmpegPath, defaultQuality, cacheDir string, cat *catalog.Store) *Proxy {
	transport := netutil.NewTransport()
	return &Proxy{
		ffmpegPath:     cmp.Or(ffmpegPath, "ffmpeg"),
		defaultQuality: cmp.Or(defaultQuality, "lossless"),
		cacheDir:       cacheDir,
		catalog:        cat,
		// No total timeout on audioClient so long tracks/podcasts are never cut off mid-play.
		audioClient:  &http.Client{Transport: transport},
		coverClient:  &http.Client{Transport: transport, Timeout: 30 * time.Second},
		streams:      newStreamCache(),
		transcodes:   newTranscodeCache(cacheDir),
		transcodeSem: make(chan struct{}, max(2, runtime.NumCPU())),
	}
}

func (p *Proxy) hasFFmpeg() bool {
	p.ffmpegOnce.Do(func() {
		_, err := exec.LookPath(p.ffmpegPath)
		p.ffmpegAvail = err == nil
	})
	return p.ffmpegAvail
}

// AudioRequest captures Subsonic stream/download parameters.
type AudioRequest struct {
	Plugin     *plugin.Plugin
	PluginID   string
	RawTrackID string
	Format     string // raw, mp3, opus, ogg, aac, m4a, flac, wav
	MaxBitRate int    // kbps; 0 means unlimited
	TimeOffset int    // seconds (OpenSubsonic transcodeOffset)
	Download   bool
	Seekable   bool // require a complete seekable file with Content-Length when transcoding (e.g. MuseAmp M4A)
}

// PlanDelivery determines whether to proxy directly or transcode via FFmpeg.
func PlanDelivery(srcType string, srcKbps int, req AudioRequest, hasFFmpeg bool) DeliveryPlan {
	srcType = normalizeFormat(srcType)
	targetFmt := normalizeFormat(req.Format)

	plan := DeliveryPlan{
		Mode:         ModeDirect,
		SourceFormat: srcType,
		TargetFormat: srcType,
		MaxBitRate:   req.MaxBitRate,
		TimeOffset:   req.TimeOffset,
	}
	if req.Download && !req.Seekable {
		return plan
	}

	needsTranscode := req.TimeOffset > 0 ||
		(targetFmt != "" && targetFmt != "raw" && !isSameContainer(srcType, targetFmt)) ||
		(req.MaxBitRate > 0 && targetFmt != "raw" && (srcKbps == 0 || srcKbps > req.MaxBitRate))
	if !needsTranscode {
		return plan
	}
	if !hasFFmpeg {
		plan.FallbackReason = "ffmpeg unavailable"
		return plan
	}

	if req.Seekable {
		plan.Mode = ModeTranscodeFile
	} else {
		plan.Mode = ModeTranscode
	}
	if targetFmt == "" || targetFmt == "raw" {
		plan.TargetFormat = "mp3"
	} else {
		plan.TargetFormat = targetFmt
	}
	return plan
}

// ServeAudio resolves the track stream from req.Plugin and writes audio bytes to w.
func (p *Proxy) ServeAudio(w http.ResponseWriter, r *http.Request, req AudioRequest) error {
	quality := p.pickQuality(req)
	st, fromCache, err := p.resolveStream(r.Context(), req, quality, false)
	if err != nil {
		return err
	}
	err = p.deliver(w, r, req, quality, st)
	var expired errUpstreamExpired
	if fromCache && errors.As(err, &expired) {
		p.streams.Delete(streamKey(req.PluginID, req.RawTrackID, quality))
		st, _, err = p.resolveStream(r.Context(), req, quality, true)
		if err != nil {
			return err
		}
		return p.deliver(w, r, req, quality, st)
	}
	return err
}

func streamKey(pluginID, rawTrackID, quality string) string {
	return pluginID + "\x00" + rawTrackID + "\x00" + quality
}

func (p *Proxy) resolveStream(ctx context.Context, req AudioRequest, quality string, forceFresh bool) (*music.Stream, bool, error) {
	key := streamKey(req.PluginID, req.RawTrackID, quality)
	if !forceFresh {
		if cached, ok := p.streams.Get(key); ok {
			return cached, true, nil
		}
	}

	ch := p.streamGroup.DoChan(key, func() (any, error) {
		if !forceFresh {
			if cached, ok := p.streams.Get(key); ok {
				return cached, nil
			}
		}
		st, err := req.Plugin.Stream(req.RawTrackID, quality)
		if err != nil {
			return nil, err
		}
		if st == nil || strings.TrimSpace(st.URL) == "" {
			return nil, music.ErrUnavailable
		}
		p.streams.Put(key, st)
		return st, nil
	})
	select {
	case <-ctx.Done():
		return nil, false, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return nil, false, res.Err
		}
		st := res.Val.(*music.Stream)
		// Single-use loopback listeners (e.g. ffmpeg -listen 1) only accept one connection,
		// so a shared waiter must be allowed to refresh if its peer claims the port first.
		return st, res.Shared && isLoopbackURL(st.URL), nil
	}
}

func (p *Proxy) deliver(w http.ResponseWriter, r *http.Request, req AudioRequest, quality string, st *music.Stream) error {
	srcType := cmp.Or(normalizeFormat(st.Type), inferFormatFromURL(st.URL))
	srcKbps := NormalizeBitRateKbps(st.BitRate)
	if p.catalog != nil {
		p.catalog.PutTrackStreamHint(req.PluginID, req.RawTrackID, srcType, srcKbps, st.Size)
	}

	plan := PlanDelivery(srcType, srcKbps, req, p.hasFFmpeg())
	if plan.FallbackReason != "" {
		slog.Warn("falling back to direct stream", "reason", plan.FallbackReason, "ffmpeg", p.ffmpegPath)
	}

	if req.Download {
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", safeFilename(req.RawTrackID, plan.TargetFormat)))
	}
	cacheKey := streamKey(req.PluginID, req.RawTrackID, quality)
	switch plan.Mode {
	case ModeTranscode:
		return p.serveTranscoded(w, r, st, plan, cacheKey)
	case ModeTranscodeFile:
		return p.serveTranscodedFile(w, r, st, plan, req, quality, cacheKey)
	default:
		return p.serveDirect(w, r, st, plan.SourceFormat, cacheKey)
	}
}

func (p *Proxy) pickQuality(req AudioRequest) string {
	if req.Download || strings.EqualFold(req.Format, "raw") {
		return p.defaultQuality
	}
	switch {
	case req.MaxBitRate > 0 && req.MaxBitRate <= 128:
		return "standard"
	case req.MaxBitRate > 128 && req.MaxBitRate <= 320:
		return "high"
	default:
		return p.defaultQuality
	}
}

func (p *Proxy) serveDirect(w http.ResponseWriter, r *http.Request, st *music.Stream, srcType, cacheKey string) error {
	if path, ok := music.PathOf(st.URL); ok {
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return err
		}
		w.Header().Set("Content-Type", ContentTypeForFormat(srcType))
		http.ServeContent(w, r, filepath.Base(path), info.ModTime(), f)
		return nil
	}

	method := http.MethodGet
	if r.Method == http.MethodHead {
		method = http.MethodHead
	}
	resp, err := p.doUpstreamDirect(r, method, st)
	if err != nil {
		if isLoopbackURL(st.URL) && r.Context().Err() == nil {
			return errUpstreamExpired{status: err.Error()}
		}
		return err
	}
	if method == http.MethodHead && resp.StatusCode == http.StatusMethodNotAllowed {
		resp.Body.Close()
		resp, err = p.doUpstreamDirect(r, http.MethodGet, st)
		if err != nil {
			if isLoopbackURL(st.URL) && r.Context().Err() == nil {
				return errUpstreamExpired{status: err.Error()}
			}
			return err
		}
	}
	defer resp.Body.Close()

	if isExpiredStatus(resp.StatusCode) {
		return errUpstreamExpired{status: resp.Status}
	}
	if resp.StatusCode >= 400 && resp.StatusCode != http.StatusRequestedRangeNotSatisfiable {
		return fmt.Errorf("upstream audio returned %s", resp.Status)
	}
	// Chunked loopback responses (e.g. plugin-spawned ffmpeg -listen 1) are single-use;
	// evict immediately so subsequent requests ask the plugin for a fresh listener.
	if isLoopbackURL(st.URL) && resp.ContentLength < 0 {
		p.streams.Delete(cacheKey)
	}

	ct := resp.Header.Get("Content-Type")
	if ct == "" || strings.HasPrefix(strings.ToLower(ct), "application/octet-stream") {
		ct = ContentTypeForFormat(srcType)
	}
	w.Header().Set("Content-Type", ct)
	for _, h := range []string{"Content-Length", "Content-Range", "Accept-Ranges", "ETag", "Last-Modified"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	if w.Header().Get("Accept-Ranges") == "" && resp.StatusCode == http.StatusOK && resp.ContentLength > 0 {
		w.Header().Set("Accept-Ranges", "bytes")
	}
	w.WriteHeader(resp.StatusCode)
	if r.Method != http.MethodHead {
		_, _ = copyWithPool(w, resp.Body)
	}
	return nil
}

func (p *Proxy) doUpstreamDirect(r *http.Request, method string, st *music.Stream) (*http.Response, error) {
	upReq, err := p.newUpstreamRequest(r.Context(), method, st.URL, st.Headers)
	if err != nil {
		return nil, err
	}
	for _, h := range []string{"Range", "If-Range", "If-Modified-Since", "If-None-Match"} {
		if v := r.Header.Get(h); v != "" {
			upReq.Header.Set(h, v)
		}
	}
	return music.HeadersStay(p.audioClient, upReq.URL.Hostname(), st.Headers).Do(upReq)
}

func isExpiredStatus(code int) bool {
	return code == http.StatusUnauthorized || code == http.StatusForbidden || code == http.StatusNotFound || code == http.StatusGone
}

func isLoopbackURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (p *Proxy) newUpstreamRequest(ctx context.Context, method, targetURL string, headers map[string]string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, targetURL, nil)
	if err != nil {
		return nil, err
	}
	hasUA := false
	for k, v := range headers {
		if strings.EqualFold(k, "user-agent") {
			hasUA = true
		}
		req.Header.Set(k, v)
	}
	if !hasUA {
		req.Header.Set("User-Agent", music.Agent)
	}
	return req, nil
}

// NormalizeBitRateKbps converts plugin bitRate values (bps like 320000 or kbps like 320) to kbps.
func NormalizeBitRateKbps(br int) int {
	if br <= 0 {
		return 0
	}
	if br > 10000 {
		return br / 1000
	}
	return br
}

// ContentTypeForFormat returns the MIME type for a Subsonic/MyGo audio format.
func ContentTypeForFormat(format string) string {
	switch normalizeFormat(format) {
	case "flac":
		return "audio/flac"
	case "ogg", "opus", "vorbis":
		return "audio/ogg"
	case "wav":
		return "audio/wav"
	case "m4a", "mp4":
		return "audio/mp4"
	case "aac":
		return "audio/aac"
	default:
		return "audio/mpeg"
	}
}

func normalizeFormat(f string) string {
	f = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(f, ".")))
	if f == "mpeg" {
		return "mp3"
	}
	return f
}

func isSameContainer(a, b string) bool {
	if a == b {
		return true
	}
	return (a == "m4a" || a == "mp4") && (b == "m4a" || b == "mp4")
}

func inferFormatFromURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(u.Path), "."))
	switch ext {
	case "mp3", "flac", "ogg", "opus", "wav", "m4a", "aac":
		return ext
	default:
		return ""
	}
}

func safeFilename(id, ext string) string {
	ext = cmp.Or(ext, "mp3")
	var b strings.Builder
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	return cmp.Or(b.String(), "track") + "." + ext
}
