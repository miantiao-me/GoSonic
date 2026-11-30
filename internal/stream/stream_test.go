package stream

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gosonic/internal/catalog"
	"gosonic/internal/music"
	"gosonic/internal/plugin"
)

// makeSineWAV creates a short valid PCM WAV file for direct range and ffmpeg transcode tests.
func makeSineWAV(seconds int) []byte {
	const sampleRate = 16000
	numSamples := sampleRate * seconds
	dataSize := numSamples * 2
	buf := bytes.NewBuffer(make([]byte, 0, 44+dataSize))
	buf.WriteString("RIFF")
	_ = binary.Write(buf, binary.LittleEndian, uint32(36+dataSize))
	buf.WriteString("WAVEfmt ")
	_ = binary.Write(buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(buf, binary.LittleEndian, uint16(1)) // PCM
	_ = binary.Write(buf, binary.LittleEndian, uint16(1)) // mono
	_ = binary.Write(buf, binary.LittleEndian, uint32(sampleRate))
	_ = binary.Write(buf, binary.LittleEndian, uint32(sampleRate*2))
	_ = binary.Write(buf, binary.LittleEndian, uint16(2))
	_ = binary.Write(buf, binary.LittleEndian, uint16(16))
	buf.WriteString("data")
	_ = binary.Write(buf, binary.LittleEndian, uint32(dataSize))
	for i := range numSamples {
		sample := int16(12000 * math.Sin(2*math.Pi*440*float64(i)/float64(sampleRate)))
		_ = binary.Write(buf, binary.LittleEndian, sample)
	}
	return buf.Bytes()
}

func TestDirectRangeProxyAndFFmpegTranscode(t *testing.T) {
	wavBytes := makeSineWAV(1)
	var seenCookie, seenReferer string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenCookie = r.Header.Get("Cookie")
		seenReferer = r.Header.Get("Referer")
		if r.URL.Path == "/cover.png" {
			w.Header().Set("Content-Type", "image/png")
			// Minimal valid PNG header bytes for content type detection.
			_, _ = w.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 13})
			return
		}
		http.ServeContent(w, r, "tone.wav", testModTime(), bytes.NewReader(wavBytes))
	}))
	defer upstream.Close()

	root := t.TempDir()
	plugDir := filepath.Join(root, "plugins", "audio")
	dataDir := filepath.Join(root, "plugin-data")
	if err := os.MkdirAll(plugDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest, _ := json.Marshal(map[string]any{
		"id":          "audio",
		"name":        "Audio Test",
		"main":        "index.js",
		"permissions": map[string]any{"network": []string{"*"}},
		"requestHeaders": []map[string]any{
			{
				"hosts":   []string{"127.0.0.1"},
				"kinds":   []string{"image", "audio"},
				"headers": map[string]string{"cookie": "sid=secret"},
			},
		},
	})
	_ = os.WriteFile(filepath.Join(plugDir, "plugin.json"), manifest, 0o644)
	js := `export function stream({ id }) {
		return { url: "` + upstream.URL + `/tone.wav", type: "wav", bitRate: 256000, headers: { Referer: "https://example.test/" } };
	}`
	_ = os.WriteFile(filepath.Join(plugDir, "index.js"), []byte(js), 0o644)

	mgr, err := plugin.NewManager(filepath.Join(root, "plugins"), dataDir, filepath.Join(root, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	mp, _ := mgr.Get("audio")

	cat := catalog.Open("")
	defer cat.Close()
	proxy := NewProxy("ffmpeg", "lossless", filepath.Join(root, "cache"), cat)

	// 1. Direct proxy with Range header
	req := httptest.NewRequest(http.MethodGet, "/rest/stream", nil)
	req.Header.Set("Range", "bytes=0-99")
	rec := httptest.NewRecorder()
	if err := proxy.ServeAudio(rec, req, AudioRequest{
		Plugin:     mp.Plugin,
		PluginID:   "audio",
		RawTrackID: "1",
	}); err != nil {
		t.Fatalf("ServeAudio direct failed: %v", err)
	}
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("expected 206 Partial Content, got %d", rec.Code)
	}
	if rec.Body.Len() != 100 {
		t.Fatalf("expected 100 bytes for range, got %d", rec.Body.Len())
	}
	if seenCookie != "sid=secret" || seenReferer != "https://example.test/" {
		t.Fatalf("expected merged headers, got cookie=%q referer=%q", seenCookie, seenReferer)
	}

	// 2. Cover proxy + caching + ETag 304
	coverRec := httptest.NewRecorder()
	if err := proxy.ServeCoverArt(coverRec, httptest.NewRequest(http.MethodGet, "/rest/getCoverArt", nil), mp, upstream.URL+"/cover.png", 300); err != nil {
		t.Fatalf("ServeCoverArt failed: %v", err)
	}
	if coverRec.Code != http.StatusOK || !strings.HasPrefix(coverRec.Header().Get("Content-Type"), "image/png") || coverRec.Header().Get("ETag") == "" {
		t.Fatalf("unexpected cover response: code=%d ct=%q etag=%q", coverRec.Code, coverRec.Header().Get("Content-Type"), coverRec.Header().Get("ETag"))
	}
	notModReq := httptest.NewRequest(http.MethodGet, "/rest/getCoverArt", nil)
	notModReq.Header.Set("If-None-Match", coverRec.Header().Get("ETag"))
	notModRec := httptest.NewRecorder()
	if err := proxy.ServeCoverArt(notModRec, notModReq, mp, upstream.URL+"/cover.png", 300); err != nil {
		t.Fatalf("ServeCoverArt 304 failed: %v", err)
	}
	if notModRec.Code != http.StatusNotModified || notModRec.Body.Len() != 0 {
		t.Fatalf("expected 304 Not Modified with empty body, got code=%d len=%d", notModRec.Code, notModRec.Body.Len())
	}

	// 3. FFmpeg transcode WAV -> MP3 (runs when ffmpeg is installed locally)
	if _, err := exec.LookPath("ffmpeg"); err == nil {
		tRec := httptest.NewRecorder()
		if err := proxy.ServeAudio(tRec, httptest.NewRequest(http.MethodGet, "/rest/stream", nil), AudioRequest{
			Plugin:     mp.Plugin,
			PluginID:   "audio",
			RawTrackID: "1",
			Format:     "mp3",
			MaxBitRate: 128,
		}); err != nil {
			t.Fatalf("ServeAudio ffmpeg transcode failed: %v", err)
		}
		if tRec.Code != http.StatusOK || tRec.Header().Get("Content-Type") != "audio/mpeg" {
			t.Fatalf("unexpected transcoded response: code=%d ct=%q", tRec.Code, tRec.Header().Get("Content-Type"))
		}
		if tRec.Body.Len() < 1000 {
			t.Fatalf("expected substantial mp3 output, got %d bytes", tRec.Body.Len())
		}

		// 4. Seekable M4A transcode (+faststart file with Content-Length & Range, used by MuseAmp)
		mRec := httptest.NewRecorder()
		mReq := httptest.NewRequest(http.MethodGet, "/rest/stream", nil)
		if err := proxy.ServeAudio(mRec, mReq, AudioRequest{
			Plugin:     mp.Plugin,
			PluginID:   "audio",
			RawTrackID: "1",
			Format:     "m4a",
			Seekable:   true,
		}); err != nil {
			t.Fatalf("ServeAudio seekable m4a transcode failed: %v", err)
		}
		if mRec.Code != http.StatusOK || mRec.Header().Get("Content-Type") != "audio/mp4" {
			t.Fatalf("unexpected m4a response: code=%d ct=%q", mRec.Code, mRec.Header().Get("Content-Type"))
		}
		if mRec.Header().Get("Content-Length") == "" {
			t.Fatalf("expected Content-Length on seekable m4a output")
		}
		body := mRec.Body.Bytes()
		if !bytes.Contains(body[:min(len(body), 64)], []byte("ftyp")) || !bytes.Contains(body, []byte("moov")) {
			t.Fatalf("expected valid MP4/M4A ftyp+moov container, got %d bytes", len(body))
		}
	}
}

func testModTime() time.Time { return time.Unix(1700000000, 0) }

func TestPlanDeliveryMatrix(t *testing.T) {
	if p := PlanDelivery("flac", 960, AudioRequest{Download: true, Format: "mp3"}, true); p.Mode != ModeDirect {
		t.Fatalf("standard download must stay direct, got %+v", p)
	}
	if p := PlanDelivery("flac", 960, AudioRequest{Download: true, Format: "m4a", Seekable: true}, true); p.Mode != ModeTranscodeFile || p.TargetFormat != "m4a" {
		t.Fatalf("seekable m4a download must transcode non-m4a source to file, got %+v", p)
	}
	if p := PlanDelivery("mp4", 256, AudioRequest{Format: "m4a", Seekable: true}, true); p.Mode != ModeDirect {
		t.Fatalf("mp4 source already matches m4a container and should stay direct, got %+v", p)
	}
	if p := PlanDelivery("flac", 960, AudioRequest{Format: "raw", MaxBitRate: 128}, true); p.Mode != ModeDirect {
		t.Fatalf("raw format must stay direct, got %+v", p)
	}
	if p := PlanDelivery("mp3", 128, AudioRequest{MaxBitRate: 192}, true); p.Mode != ModeDirect {
		t.Fatalf("already below maxBitRate should stay direct, got %+v", p)
	}
	if p := PlanDelivery("flac", 960, AudioRequest{MaxBitRate: 192}, true); p.Mode != ModeTranscode || p.TargetFormat != "mp3" {
		t.Fatalf("expected mp3 transcode when exceeding maxBitRate, got %+v", p)
	}
	if p := PlanDelivery("flac", 960, AudioRequest{Format: "opus"}, false); p.Mode != ModeDirect || p.FallbackReason == "" {
		t.Fatalf("expected direct fallback when ffmpeg unavailable, got %+v", p)
	}
	if p := PlanDelivery("mp3", 128, AudioRequest{TimeOffset: 30}, true); p.Mode != ModeTranscode {
		t.Fatalf("timeOffset must trigger transcode, got %+v", p)
	}
}

func TestCoverArtSingleflightDeduplication(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		time.Sleep(50 * time.Millisecond)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 13})
	}))
	defer srv.Close()

	proxy := NewProxy("ffmpeg", "lossless", t.TempDir(), nil)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := httptest.NewRecorder()
			if err := proxy.ServeCoverArt(rec, httptest.NewRequest(http.MethodGet, "/", nil), nil, srv.URL+"/a.png", 300); err != nil {
				t.Errorf("ServeCoverArt error: %v", err)
			}
		}()
	}
	wg.Wait()
	if got := hits.Load(); got != 1 {
		t.Fatalf("expected singleflight to coalesce 8 requests into 1 upstream hit, got %d", got)
	}
}

func TestStreamCacheExpiredRetryAndTranscodeReuse(t *testing.T) {
	wavBytes := makeSineWAV(1)
	var expiredOnce atomic.Bool
	var audioHits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/expired.wav" {
			// Succeed on the first hit (cached), then return 403 to trigger transparent refresh.
			if expiredOnce.Swap(true) {
				http.Error(w, "expired", http.StatusForbidden)
				return
			}
		}
		audioHits.Add(1)
		http.ServeContent(w, r, "tone.wav", testModTime(), bytes.NewReader(wavBytes))
	}))
	defer upstream.Close()

	root := t.TempDir()
	plugDir := filepath.Join(root, "plugins", "cachetest")
	if err := os.MkdirAll(plugDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(plugDir, "plugin.json"), []byte(`{"id":"cachetest","name":"Cache","main":"index.js","permissions":{"network":["*"]}}`), 0o644)
	js := `let calls = 0;
export function stream({ id }) {
  calls++;
  host.storage.set("calls", calls);
  if (id === "exp" && calls === 1) {
    return { url: "` + upstream.URL + `/expired.wav", type: "wav", bitRate: 256000 };
  }
  return { url: "` + upstream.URL + `/fresh.wav", type: "wav", bitRate: 256000 };
}
export function search() { return { tracks: [{ id: "cnt", name: String(host.storage.get("calls") || 0) }], more: false }; }
`
	_ = os.WriteFile(filepath.Join(plugDir, "index.js"), []byte(js), 0o644)

	mgr, err := plugin.NewManager(filepath.Join(root, "plugins"), filepath.Join(root, "pdata"), filepath.Join(root, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	mp, _ := mgr.Get("cachetest")
	proxy := NewProxy("ffmpeg", "lossless", filepath.Join(root, "cache"), nil)

	// 1. Expired cached stream URL transparently invalidates and refreshes from plugin.
	req1 := httptest.NewRequest(http.MethodGet, "/rest/stream", nil)
	req1.Header.Set("Range", "bytes=0-15")
	rec1 := httptest.NewRecorder()
	if err := proxy.ServeAudio(rec1, req1, AudioRequest{Plugin: mp.Plugin, PluginID: "cachetest", RawTrackID: "exp"}); err != nil || rec1.Code != http.StatusPartialContent {
		t.Fatalf("first range failed: code=%d err=%v", rec1.Code, err)
	}
	// Second request hits cached /expired.wav -> 403 -> refreshes -> /fresh.wav -> 206.
	req2 := httptest.NewRequest(http.MethodGet, "/rest/stream", nil)
	req2.Header.Set("Range", "bytes=16-31")
	rec2 := httptest.NewRecorder()
	if err := proxy.ServeAudio(rec2, req2, AudioRequest{Plugin: mp.Plugin, PluginID: "cachetest", RawTrackID: "exp"}); err != nil || rec2.Code != http.StatusPartialContent {
		t.Fatalf("expired retry failed: code=%d err=%v", rec2.Code, err)
	}

	// 2. Subsequent Range requests for the same track reuse cached stream without extra plugin calls.
	req3 := httptest.NewRequest(http.MethodGet, "/rest/stream", nil)
	req3.Header.Set("Range", "bytes=32-47")
	rec3 := httptest.NewRecorder()
	if err := proxy.ServeAudio(rec3, req3, AudioRequest{Plugin: mp.Plugin, PluginID: "cachetest", RawTrackID: "exp"}); err != nil || rec3.Code != http.StatusPartialContent {
		t.Fatalf("cached range failed: code=%d err=%v", rec3.Code, err)
	}
	res, err := mp.Plugin.Search("", "tracks", 0)
	if err != nil || len(res.Tracks) != 1 || res.Tracks[0].Name != "2" {
		t.Fatalf("expected exactly 2 plugin stream() calls (initial + 1 expired retry), got %+v (err=%v)", res, err)
	}

	// 3. Seekable M4A transcode reuses cached file across segmented Range probes (MuseAmp/AVPlayer).
	if _, err := exec.LookPath("ffmpeg"); err == nil {
		audioHits.Store(0)
		for _, rng := range []string{"bytes=0-1", "bytes=0-127", "bytes=128-255"} {
			mReq := httptest.NewRequest(http.MethodGet, "/rest/stream", nil)
			mReq.Header.Set("Range", rng)
			mRec := httptest.NewRecorder()
			if err := proxy.ServeAudio(mRec, mReq, AudioRequest{
				Plugin:     mp.Plugin,
				PluginID:   "cachetest",
				RawTrackID: "m4a-track",
				Format:     "m4a",
				Seekable:   true,
			}); err != nil {
				t.Fatalf("seekable range %s failed: %v", rng, err)
			}
			if mRec.Code != http.StatusPartialContent {
				t.Fatalf("expected 206 for %s, got %d", rng, mRec.Code)
			}
		}
		if got := audioHits.Load(); got != 1 {
			t.Fatalf("expected 3 segmented Range requests to fetch/transcode upstream once, got %d hits", got)
		}
	}
}

func TestOneShotLoopbackStreamEvictionAndRetry(t *testing.T) {
	// Spawn two one-shot chunked loopback servers (mimicking ffmpeg -listen 1).
	startOneShot := func(payload string) string {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		var srv *http.Server
		srv = &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/octet-stream")
			// Flush without Content-Length so net/http uses Transfer-Encoding: chunked.
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(payload))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			go srv.Close()
		})}
		go func() { _ = srv.Serve(ln) }()
		t.Cleanup(func() { _ = srv.Close() })
		return "http://" + ln.Addr().String() + "/"
	}

	// Obtain a dead loopback URL to verify connection-refused cache refresh.
	deadLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadURL := "http://" + deadLn.Addr().String() + "/"
	_ = deadLn.Close()

	url1 := startOneShot("chunk-one")
	url2 := startOneShot("chunk-two")
	url3 := startOneShot("chunk-three")

	root := t.TempDir()
	plugDir := filepath.Join(root, "plugins", "ytmock")
	if err := os.MkdirAll(plugDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(plugDir, "plugin.json"), []byte(`{"id":"ytmock","name":"YTMock","main":"index.js","permissions":{"network":["*"]}}`), 0o644)
	js := fmt.Sprintf(`const urls = [%q, %q, %q];
let i = 0;
export function stream() {
  return { url: urls[i++], type: "mp3", bitRate: 192000 };
}
`, url1, url2, url3)
	_ = os.WriteFile(filepath.Join(plugDir, "index.js"), []byte(js), 0o644)

	mgr, err := plugin.NewManager(filepath.Join(root, "plugins"), filepath.Join(root, "pdata"), filepath.Join(root, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	mp, _ := mgr.Get("ytmock")
	proxy := NewProxy("ffmpeg", "lossless", filepath.Join(root, "cache"), nil)

	// 1. First request consumes chunked loopback stream; Accept-Ranges must NOT be fabricated.
	rec1 := httptest.NewRecorder()
	if err := proxy.ServeAudio(rec1, httptest.NewRequest(http.MethodGet, "/rest/stream", nil), AudioRequest{
		Plugin: mp.Plugin, PluginID: "ytmock", RawTrackID: "vid1",
	}); err != nil {
		t.Fatalf("first one-shot stream failed: %v", err)
	}
	if rec1.Code != http.StatusOK || rec1.Body.String() != "chunk-one" {
		t.Fatalf("unexpected first response: code=%d body=%q", rec1.Code, rec1.Body.String())
	}
	if ar := rec1.Header().Get("Accept-Ranges"); ar != "" {
		t.Fatalf("expected no Accept-Ranges on chunked stream, got %q", ar)
	}

	// 2. Second request must NOT hit the closed first port because chunked loopback entry was evicted.
	rec2 := httptest.NewRecorder()
	if err := proxy.ServeAudio(rec2, httptest.NewRequest(http.MethodGet, "/rest/stream", nil), AudioRequest{
		Plugin: mp.Plugin, PluginID: "ytmock", RawTrackID: "vid1",
	}); err != nil {
		t.Fatalf("second one-shot stream failed: %v", err)
	}
	if rec2.Body.String() != "chunk-two" {
		t.Fatalf("expected fresh second listener chunk-two, got %q", rec2.Body.String())
	}

	// 3. Even if a cached loopback listener died before serving, connection refused refreshes cleanly.
	key := streamKey("ytmock", "vid1", "lossless")
	proxy.streams.Put(key, &music.Stream{URL: deadURL, Type: "mp3", BitRate: 192000})
	rec3 := httptest.NewRecorder()
	if err := proxy.ServeAudio(rec3, httptest.NewRequest(http.MethodGet, "/rest/stream", nil), AudioRequest{
		Plugin: mp.Plugin, PluginID: "ytmock", RawTrackID: "vid1",
	}); err != nil {
		t.Fatalf("dead loopback refresh failed: %v", err)
	}
	if rec3.Body.String() != "chunk-three" {
		t.Fatalf("expected refreshed chunk-three, got %q", rec3.Body.String())
	}
}
