package plugin

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"gosonic/internal/i18n"
	"gosonic/internal/music"
)

func writeTestPlugin(t *testing.T, dir string, manifest map[string]any, mainFile, code string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, mainFile), []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestPluginRuntimeAndHostAPIs(t *testing.T) {
	i18n.SetLanguage(i18n.Chinese)
	root := t.TempDir()
	plugDir := filepath.Join(root, "plugins", "demo")
	dataDir := filepath.Join(root, "data")

	writeTestPlugin(t, plugDir, map[string]any{
		"id":            "demo",
		"name":          "Demo Source",
		"version":       "1.0.0",
		"minAppVersion": "0.1.21",
		"main":          "index.ts",
		"playback":      "stream",
		"permissions": map[string]any{
			"network": []string{"api.example.com", "*.cdn.example.com"},
		},
		"requestHeaders": []map[string]any{
			{
				"hosts":   []string{"*.cdn.example.com"},
				"kinds":   []string{"audio", "image"},
				"headers": map[string]string{"cookie": "tok={storage:token}", "x-key": "{setting:apiKey}"},
			},
		},
		"settings": []map[string]any{
			{"key": "apiKey", "label": "API Key"},
		},
	}, "index.ts", `
interface Query { query: string; kind: string; offset: number; }

export async function search(p: Query) {
  host.storage.set("token", "abc123");
  const hash: string = host.crypto.md5(p.query);
  const enc: string = host.crypto.aesEcbEncrypt("0123456789abcdef", "hello");
  return {
    tracks: [{
      id: hash,
      name: host.t("Song") + ":" + p.query + ":" + host.setting("apiKey") + ":" + enc.length,
      artists: [{ id: "a1", name: "Artist" }],
      album: { id: "al1", name: "Album" },
      duration: 180000,
    }],
    more: false,
  };
}

export function stream({ id }: { id: string }) {
  return { url: "https://a.cdn.example.com/audio/" + id + ".mp3", type: "mp3" };
}
`)

	if err := os.MkdirAll(filepath.Join(plugDir, "locales"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(plugDir, "locales", "zh-CN.json"), []byte(`{"Demo Source":"演示音乐源","Song":"歌曲"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	p, err := Load(plugDir, dataDir)
	if err != nil {
		t.Fatalf("Load TS plugin failed: %v", err)
	}
	defer p.Close()

	if got := p.Info().Name; got != "演示音乐源" {
		t.Fatalf("expected localized name 演示音乐源, got %q", got)
	}
	if err := p.SetSetting("apiKey", "k9"); err != nil {
		t.Fatal(err)
	}

	res, err := p.Search("test", music.SearchTracks, 0)
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}
	if len(res.Tracks) != 1 {
		t.Fatalf("expected 1 track, got %d", len(res.Tracks))
	}
	tr := res.Tracks[0]
	if tr.Source != "demo" {
		t.Fatalf("expected stamped source demo, got %q", tr.Source)
	}
	if !strings.HasPrefix(tr.Name, "歌曲:test:k9:32") {
		t.Fatalf("unexpected track name: %q", tr.Name)
	}

	st, err := p.Stream(tr.ID, "lossless")
	if err != nil {
		t.Fatalf("Stream failed: %v", err)
	}
	if st.Headers["cookie"] != "tok=abc123" || st.Headers["x-key"] != "k9" {
		t.Fatalf("expected merged requestHeaders, got %+v", st.Headers)
	}
	imgU, _ := url.Parse("https://img.cdn.example.com/cover.jpg")
	if h := p.HeadersFor(imgU, KindImage); h["cookie"] != "tok=abc123" {
		t.Fatalf("expected image header cookie, got %+v", h)
	}
}

func TestManagerLifecycleAndHeadlessLoginBridges(t *testing.T) {
	root := t.TempDir()
	pluginsDir := filepath.Join(root, "plugins")
	dataDir := filepath.Join(root, "plugin-data")
	stateFile := filepath.Join(root, "state.json")

	// Plugin 1: QR sign-in flow
	writeTestPlugin(t, filepath.Join(pluginsDir, "qrplug"), map[string]any{
		"id":   "qrplug",
		"name": "QR Plugin",
		"main": "index.js",
	}, "index.js", `
export async function signIn() {
  host.signInPrompt({ qr: "https://example.com/qr/123", text: "请扫码" });
  await new Promise((r) => setTimeout(r, 80));
  const me = { id: "u1", name: "QR User" };
  host.storage.set("me", me);
  return me;
}
export function account() { return host.storage.get("me") || null; }
export function signOut() { host.storage.remove("me"); }
`)

	// Plugin 2: webSignIn cookie bridge flow
	writeTestPlugin(t, filepath.Join(pluginsDir, "webplug"), map[string]any{
		"id":          "webplug",
		"name":        "Web Plugin",
		"main":        "index.js",
		"permissions": map[string]any{"network": []string{"music.example.com"}},
	}, "index.js", `
export async function signIn() {
  const res = await host.webSignIn({
    url: "https://music.example.com/login",
    cookiesOf: "https://music.example.com/",
    until: ["SESSION", "TOKEN"]
  });
  host.storage.set("cookie", res.cookie);
  return { id: "u2", name: "Web User" };
}
export function account() {
  return host.storage.get("cookie") ? { id: "u2", name: "Web User" } : null;
}
export function signOut() { host.storage.remove("cookie"); }
`)

	mgr, err := NewManager(pluginsDir, dataDir, stateFile)
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	defer mgr.Close()

	if len(mgr.List()) != 2 {
		t.Fatalf("expected 2 plugins, got %d", len(mgr.List()))
	}

	// Test QR flow + PNG generation + explicit LoginPhase
	if _, err := mgr.StartSignIn("qrplug"); err != nil {
		t.Fatalf("StartSignIn qrplug failed: %v", err)
	}
	var qrPNG []byte
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if pngBytes, err := mgr.LoginQRPNG("qrplug"); err == nil && len(pngBytes) > 0 {
			qrPNG = pngBytes
		}
		if st := mgr.LoginStatus("qrplug"); st.Phase == PhaseSucceeded {
			if st.Account == nil || st.Account.Name != "QR User" || st.Active {
				t.Fatalf("unexpected account status: %+v", st)
			}
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if len(qrPNG) == 0 {
		if b, err := QRCodePNG("https://example.com/qr/123"); err != nil || len(b) == 0 {
			t.Fatalf("QRCodePNG failed: %v", err)
		}
	}

	// Test webSignIn explicit phase transitions: starting -> awaiting_cookie -> verifying -> succeeded
	if _, err := mgr.StartSignIn("webplug"); err != nil {
		t.Fatalf("StartSignIn webplug failed: %v", err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if mgr.LoginStatus("webplug").Phase == PhaseAwaitingCookie {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if st := mgr.LoginStatus("webplug"); st.Phase != PhaseAwaitingCookie || !st.Active {
		t.Fatalf("expected PhaseAwaitingCookie, got %+v", st)
	}
	if err := mgr.SubmitWebSignInCookie("webplug", "SESSION=abc"); err == nil {
		t.Fatal("expected error when TOKEN cookie is missing")
	}
	if err := mgr.SubmitWebSignInCookie("webplug", "Cookie: SESSION=abc; TOKEN=xyz"); err != nil {
		t.Fatalf("SubmitWebSignInCookie failed: %v", err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if mgr.LoginStatus("webplug").Phase == PhaseSucceeded {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if st := mgr.LoginStatus("webplug"); st.Phase != PhaseSucceeded || st.Account == nil || st.Account.Name != "Web User" {
		t.Fatalf("expected webplug sign-in success, got %+v", st)
	}

	// Test enable/disable persistence and stable FolderID across manager restart.
	mp1, _ := mgr.Get("qrplug")
	fid1 := mp1.FolderID
	if err := mgr.SetEnabled("qrplug", false); err != nil {
		t.Fatal(err)
	}
	mgr.Close()

	mgr2, err := NewManager(pluginsDir, dataDir, stateFile)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr2.Close()
	mp1Reloaded, ok := mgr2.Get("qrplug")
	if !ok || mp1Reloaded.FolderID != fid1 || mp1Reloaded.Enabled {
		t.Fatalf("expected persisted FolderID=%d and Enabled=false, got %+v", fid1, mp1Reloaded)
	}
}

func TestIsNewerSemver(t *testing.T) {
	cases := []struct {
		latest, installed string
		want              bool
	}{
		{"v1.2.0", "v1.1.9", true},
		{"1.2.0", "1.1.9", true},
		{"1.0.0", "1.0.0-beta.1", true},
		{"v1.0.0", "1.0.0", false},
		{"v0.9.0", "v1.0.0", false},
		{"abc1234", "def5678", true},
		{"abc1234", "abc1234", false},
		{"", "v1.0.0", false},
	}
	for _, tc := range cases {
		if got := IsNewer(tc.latest, tc.installed); got != tc.want {
			t.Errorf("IsNewer(%q, %q) = %v, want %v", tc.latest, tc.installed, got, tc.want)
		}
	}
}

func TestSpawnInheritsNormalizedProxyEnv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	for _, k := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy", "NO_PROXY", "no_proxy"} {
		t.Setenv(k, "")
	}
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:7890")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:7890")

	root := t.TempDir()
	plugDir := filepath.Join(root, "plugins", "spawnplug")
	writeTestPlugin(t, plugDir, map[string]any{
		"id":          "spawnplug",
		"name":        "Spawn",
		"main":        "index.js",
		"permissions": map[string]any{"process": []string{"sh"}},
	}, "index.js", `
export async function search() {
  const proc = host.spawn("sh", ["-c", "printf '%s|%s' \"$http_proxy\" \"$no_proxy\""]);
  proc.closeStdin();
  const out = await proc.readLine();
  await proc.wait();
  return { tracks: [{ id: "env", name: out || "" }], more: false };
}
`)
	mgr, err := NewManager(filepath.Join(root, "plugins"), filepath.Join(root, "pdata"), filepath.Join(root, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	if err := mgr.GrantProcess("spawnplug", true); err != nil {
		t.Fatal(err)
	}
	mp, _ := mgr.Get("spawnplug")
	res, err := mp.Plugin.Search("", "tracks", 0)
	if err != nil || len(res.Tracks) != 1 {
		t.Fatalf("spawn search failed: res=%+v err=%v", res, err)
	}
	parts := strings.SplitN(res.Tracks[0].Name, "|", 2)
	if len(parts) != 2 || parts[0] != "http://127.0.0.1:7890" || !strings.Contains(parts[1], "127.0.0.1") {
		t.Fatalf("expected normalized lowercase http_proxy and loopback no_proxy, got %q", res.Tracks[0].Name)
	}
}
