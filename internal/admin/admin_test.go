package admin

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v5"

	"gosonic/internal/catalog"
	"gosonic/internal/config"
	"gosonic/internal/music"
	"gosonic/internal/plugin"
	"gosonic/internal/reqlog"
)

func TestAdminAuthAndPluginAPI(t *testing.T) {
	root := t.TempDir()
	pluginsDir := filepath.Join(root, "plugins")
	srcPlug := filepath.Join(root, "src-plugin")
	if err := os.MkdirAll(srcPlug, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(srcPlug, "plugin.json"), []byte(`{
		"id":"sample","name":"Sample","version":"1.0.0","main":"index.js",
		"permissions":{"process":["ffmpeg"]},
		"settings":[{"key":"token","label":"Token"}]
	}`), 0o644)
	_ = os.WriteFile(filepath.Join(srcPlug, "index.js"), []byte(`
		export function account() { return null; }
		export function search() { return { tracks: [], more: false }; }
	`), 0o644)

	cfg := config.Config{
		DataDir:        root,
		DefaultQuality: "lossless",
		FFmpegPath:     "ffmpeg",
		Users: []config.User{
			{Username: "admin", Password: "pw", Admin: true},
			{Username: "guest", Password: "pw", Admin: false},
		},
	}
	mgr, err := plugin.NewManager(pluginsDir, filepath.Join(root, "plugin-data"), filepath.Join(root, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	cat := catalog.Open("")
	defer cat.Close()
	logs := reqlog.New(50, nil)

	e := echo.New()
	e.Use(logs.Middleware())
	NewServer(cfg, mgr, cat, logs).Register(e)
	ts := httptest.NewServer(e)
	defer ts.Close()

	// Unauthenticated and non-admin requests must be rejected.
	if resp, _ := http.Get(ts.URL + "/api/info"); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without auth, got %d", resp.StatusCode)
	}
	reqGuest, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/info", nil)
	reqGuest.SetBasicAuth("guest", "pw")
	if resp, _ := http.DefaultClient.Do(reqGuest); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for non-admin, got %d", resp.StatusCode)
	}

	doAdmin := func(method, path string, body any) *http.Response {
		t.Helper()
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req, _ := http.NewRequest(method, ts.URL+path, &buf)
		req.SetBasicAuth("admin", "pw")
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	// HTML dashboard, embedded Pico CSS, and separated static assets serve cleanly under admin auth.
	resp := doAdmin(http.MethodGet, "/", nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("unexpected dashboard response: %d", resp.StatusCode)
	}
	var htmlBuf bytes.Buffer
	_, _ = htmlBuf.ReadFrom(resp.Body)
	html := htmlBuf.String()
	if !strings.Contains(html, "GoSonic · Subsonic + OpenSubsonic · MyGo Music") {
		t.Fatalf("expected version-free footer text in index.html")
	}
	if !strings.Contains(html, "https://music.egoist.dev/plugins") {
		t.Fatalf("expected English plugin directory URL in index.html")
	}
	for _, asset := range []string{"/assets/pico.min.css", "/assets/alpine.esm.min.js", "/assets/style.css", "/assets/api.js", "/assets/logs.js", "/assets/media.js", "/assets/music.js", "/assets/player.js", "/assets/app.js"} {
		aResp := doAdmin(http.MethodGet, asset, nil)
		aResp.Body.Close()
		if aResp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 for %s, got %d", asset, aResp.StatusCode)
		}
	}

	// Stage local plugin -> Confirm install -> Set setting -> Grant process -> Remove
	stageResp := doAdmin(http.MethodPost, "/api/plugins/stage", map[string]string{"source": srcPlug})
	defer stageResp.Body.Close()
	if stageResp.StatusCode != http.StatusOK {
		t.Fatalf("stage failed: %d", stageResp.StatusCode)
	}
	var staged plugin.StagedInstall
	if err := json.NewDecoder(stageResp.Body).Decode(&staged); err != nil {
		t.Fatal(err)
	}

	instResp := doAdmin(http.MethodPost, "/api/plugins/install", map[string]string{"token": staged.Token})
	defer instResp.Body.Close()
	if instResp.StatusCode != http.StatusOK {
		t.Fatalf("install failed: %d", instResp.StatusCode)
	}

	setResp := doAdmin(http.MethodPost, "/api/plugins/sample/settings", map[string]any{"values": map[string]string{"token": "xyz"}})
	setResp.Body.Close()
	if setResp.StatusCode != http.StatusOK {
		t.Fatalf("settings failed: %d", setResp.StatusCode)
	}
	mp, _ := mgr.Get("sample")
	if mp.Plugin.Setting("token") != "xyz" {
		t.Fatalf("expected persisted setting xyz, got %q", mp.Plugin.Setting("token"))
	}

	grantResp := doAdmin(http.MethodPost, "/api/plugins/sample/grant", map[string]bool{"granted": true})
	grantResp.Body.Close()
	if !mp.Plugin.Granted() {
		t.Fatal("expected granted=true")
	}

	// Disabling a plugin and triggering Rescan (/api/scan) must prune its cached catalog entries.
	cat.PutTrack("sample", music.Track{
		ID:      "t1",
		Name:    "Cached Track",
		Artists: []music.Artist{{ID: "ar1", Name: "Cached Artist"}},
		Album:   music.Album{ID: "al1", Name: "Cached Album"},
	})
	if tracks, _, _ := cat.Stats(); tracks != 1 {
		t.Fatalf("expected 1 cached track before disable, got %d", tracks)
	}
	disResp := doAdmin(http.MethodPost, "/api/plugins/sample/enable", map[string]bool{"enabled": false})
	disResp.Body.Close()
	if disResp.StatusCode != http.StatusOK {
		t.Fatalf("disable failed: %d", disResp.StatusCode)
	}
	scanResp := doAdmin(http.MethodPost, "/api/scan", nil)
	scanResp.Body.Close()
	if scanResp.StatusCode != http.StatusOK {
		t.Fatalf("scan failed: %d", scanResp.StatusCode)
	}
	if tracks, albums, artists := cat.Stats(); tracks != 0 || albums != 0 || artists != 0 {
		t.Fatalf("expected disabled plugin catalog cleared after rescan, got tracks=%d albums=%d artists=%d", tracks, albums, artists)
	}

	delResp := doAdmin(http.MethodDelete, "/api/plugins/sample", nil)
	delResp.Body.Close()
	if _, ok := mgr.Get("sample"); ok {
		t.Fatal("expected sample plugin removed")
	}

	// Request logs API: recent entries recorded, SSE live stream pushes new entries, and DELETE clears buffer.
	logsResp := doAdmin(http.MethodGet, "/api/logs", nil)
	defer logsResp.Body.Close()
	var logsBody struct {
		Logs []reqlog.Entry `json:"logs"`
	}
	if err := json.NewDecoder(logsResp.Body).Decode(&logsBody); err != nil {
		t.Fatal(err)
	}
	if len(logsBody.Logs) == 0 {
		t.Fatal("expected non-empty request logs")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	sseReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/logs/stream", nil)
	sseReq.SetBasicAuth("admin", "pw")
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("SSE connect failed: %v", err)
	}
	defer sseResp.Body.Close()
	if !strings.Contains(sseResp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("expected text/event-stream, got %q", sseResp.Header.Get("Content-Type"))
	}

	scanner := bufio.NewScanner(sseResp.Body)
	// Wait for initial ": connected" comment so subscription is active before triggering a new request.
	if !scanner.Scan() || !strings.HasPrefix(scanner.Text(), ": connected") {
		t.Fatalf("expected SSE connected frame, got %q", scanner.Text())
	}
	infoResp := doAdmin(http.MethodGet, "/api/info", nil)
	infoResp.Body.Close()

	gotEvent := false
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "data: ") && strings.Contains(line, `"/api/info"`) {
			gotEvent = true
			break
		}
	}
	if !gotEvent {
		t.Fatalf("did not receive live SSE log event for /api/info")
	}
	cancel()

	clearResp := doAdmin(http.MethodDelete, "/api/logs", nil)
	clearResp.Body.Close()
	if len(logs.Recent(10)) != 0 {
		t.Fatalf("expected logs cleared, still has %d entries", len(logs.Recent(10)))
	}
}
