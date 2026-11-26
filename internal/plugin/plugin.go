// Package plugin runs MyGo Music compatible sources (JavaScript or TypeScript)
// on Moejs. Adapted from egoist/mygo-music (AGPL-3.0) on 2026-11-24 for headless
// server hosting in GoSonic.
package plugin

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/MoeForge/moejs"

	"gosonic/internal/fsutil"
	"gosonic/internal/i18n"
	"gosonic/internal/music"
)

// Plugin is a compiled MyGo Music JS/TS plugin with a lazily started Moejs VM.
// VM lifecycle: stopped (vm == nil) -> starting (starting lock held) -> running -> closed/restarted.
type Plugin struct {
	manifest Manifest
	dir      string
	data     string
	mod      *moejs.Module
	exports  map[string]bool
	locales  map[string]map[string]string

	starting sync.Mutex

	mu          sync.Mutex
	settings    map[string]string
	storage     map[string]json.RawMessage
	granted     bool
	vm          *vm
	prompt      func(music.SignInPrompt)
	onOpenURL   func(string) error
	onWebSignIn func(WebSignIn) (string, error)
}

// Load reads and compiles the plugin in dir without executing top-level JS yet.
func Load(dir, dataDir string) (*Plugin, error) {
	b, err := os.ReadFile(filepath.Join(dir, "plugin.json"))
	if err != nil {
		return nil, err
	}
	var m Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("%s: %w", dir, err)
	}
	if m.ID == "" {
		return nil, fmt.Errorf("%s: plugin.json needs an id", dir)
	}
	if !pluginName.MatchString(m.ID) {
		return nil, fmt.Errorf("%s: a plugin can't be called %q", dir, m.ID)
	}
	m.Name = cmp.Or(m.Name, m.ID)
	m.Playback = cmp.Or(m.Playback, music.PlaybackStream)
	m.Main = cmp.Or(m.Main, "index.js")
	if m.MinAppVersion != "" {
		if _, ok := normalizeSemver(m.MinAppVersion); !ok {
			return nil, fmt.Errorf("%s: invalid minAppVersion %q", dir, m.MinAppVersion)
		}
	}
	if err := checkRequestHeaders(&m); err != nil {
		return nil, fmt.Errorf("%s: %w", dir, err)
	}
	if !filepath.IsLocal(m.Main) {
		return nil, fmt.Errorf("%s: main must be inside plugin folder: %q", dir, m.Main)
	}
	source, err := os.ReadFile(filepath.Join(dir, m.Main))
	if err != nil {
		return nil, err
	}
	compile := moejs.Compile
	if strings.HasSuffix(m.Main, ".ts") {
		compile = moejs.CompileTS
	}
	mod, err := compile(m.Main, string(source))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", dir, err)
	}
	p := &Plugin{
		manifest: m,
		dir:      dir,
		data:     filepath.Join(dataDir, m.ID),
		mod:      mod,
		exports:  map[string]bool{},
		settings: map[string]string{},
		storage:  map[string]json.RawMessage{},
	}
	for _, name := range mod.Exports() {
		p.exports[name] = true
	}
	if p.locales, err = readLocales(dir); err != nil {
		return nil, err
	}
	fsutil.ReadJSON(filepath.Join(p.data, "settings.json"), &p.settings)
	fsutil.ReadJSON(filepath.Join(p.data, "storage.json"), &p.storage)
	fsutil.ReadJSON(filepath.Join(p.data, "granted.json"), &p.granted)
	return p, nil
}

// Discover loads every valid plugin folder inside dir.
func Discover(dir, dataDir string) []*Plugin {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var plugins []*Plugin
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		p, err := Load(filepath.Join(dir, e.Name()), dataDir)
		if err != nil {
			slog.Warn("failed to load plugin", "dir", e.Name(), "error", err)
			continue
		}
		plugins = append(plugins, p)
	}
	return plugins
}

func readLocales(dir string) (map[string]map[string]string, error) {
	locales := map[string]map[string]string{}
	for _, l := range i18n.Languages {
		if l.Code == i18n.English {
			continue
		}
		path := filepath.Join(dir, "locales", l.Code+".json")
		b, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		var texts map[string]string
		if err := json.Unmarshal(b, &texts); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		locales[l.Code] = texts
	}
	return locales, nil
}

func (p *Plugin) t(text string) string {
	if tr := p.locales[i18n.Language()][text]; tr != "" {
		return tr
	}
	return text
}

func (p *Plugin) writeJSON(name string, v any) error {
	return fsutil.WriteJSONAtomic(filepath.Join(p.data, name), v, false)
}

func (p *Plugin) Manifest() Manifest       { return p.manifest }
func (p *Plugin) Permissions() Permissions { return p.manifest.Permissions }
func (p *Plugin) Can(what string) bool     { return p.exports[what] }

func (p *Plugin) Exports() []string {
	out := make([]string, 0, len(p.exports))
	for k := range p.exports {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func (p *Plugin) OnSignInPrompt(show func(music.SignInPrompt)) {
	p.mu.Lock()
	p.prompt = show
	p.mu.Unlock()
}

func (p *Plugin) OnOpenURL(fn func(string) error) {
	p.mu.Lock()
	p.onOpenURL = fn
	p.mu.Unlock()
}

func (p *Plugin) OnWebSignIn(fn func(WebSignIn) (string, error)) {
	p.mu.Lock()
	p.onWebSignIn = fn
	p.mu.Unlock()
}

func (p *Plugin) Granted() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.granted
}

func (p *Plugin) Grant(on bool) error {
	p.mu.Lock()
	p.granted = on
	p.mu.Unlock()
	p.Close()
	return p.writeJSON("granted.json", on)
}

// Info returns localized metadata from plugin.json.
func (p *Plugin) Info() music.Info {
	info := p.manifest.Info
	if len(p.locales[i18n.Language()]) == 0 {
		return info
	}
	info.Name = p.t(info.Name)
	info.Settings = slices.Clone(info.Settings)
	for i, st := range info.Settings {
		info.Settings[i].Label, info.Settings[i].Help = p.t(st.Label), p.t(st.Help)
		info.Settings[i].Options = slices.Clone(st.Options)
		for j, opt := range st.Options {
			info.Settings[i].Options[j].Label = p.t(opt.Label)
		}
	}
	info.Navigation = slices.Clone(info.Navigation)
	for i, n := range info.Navigation {
		info.Navigation[i].Title = p.t(n.Title)
	}
	return info
}

func (p *Plugin) Setting(key string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.settings[key]
}

func (p *Plugin) Settings() map[string]string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return maps.Clone(p.settings)
}

func (p *Plugin) SetSetting(key, value string) error {
	p.mu.Lock()
	p.settings[key] = value
	snapshot := maps.Clone(p.settings)
	running := p.vm != nil
	p.mu.Unlock()
	if err := p.writeJSON("settings.json", snapshot); err != nil {
		return err
	}
	if running && p.exports["setSetting"] {
		return p.call("setSetting", map[string]string{"key": key, "value": value}, nil)
	}
	return nil
}

// Remove stops the plugin and deletes its directory while preserving plugin-data.
func (p *Plugin) Remove() error {
	p.Close()
	return os.RemoveAll(p.dir)
}

// Origin returns installation source info, or nil for manually placed plugins.
func (p *Plugin) Origin() *Origin {
	var o Origin
	fsutil.ReadJSON(filepath.Join(p.dir, originFile), &o)
	if o.Repo == "" {
		return nil
	}
	return &o
}

// Reloaded closes this plugin instance and loads it fresh from disk.
func (p *Plugin) Reloaded(dataDir string) (*Plugin, error) {
	p.Close()
	return Load(p.dir, dataDir)
}
