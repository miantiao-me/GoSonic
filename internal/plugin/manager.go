package plugin

import (
	"fmt"
	"log/slog"
	"os"
	"slices"
	"sync"

	"gosonic/internal/fsutil"
)

// ManagedPlugin associates a loaded Plugin with its Subsonic folder ID and enablement.
type ManagedPlugin struct {
	Plugin   *Plugin
	FolderID int
	Enabled  bool
}

// ManagerState persists stable Subsonic MusicFolder IDs and disabled plugin flags.
type ManagerState struct {
	NextFolderID int             `json:"nextFolderId"`
	FolderIDs    map[string]int  `json:"folderIds"`
	Disabled     map[string]bool `json:"disabled"`
}

// Manager owns all installed plugins, their lifecycle, settings, installation, and login flows.
type Manager struct {
	pluginsDir string
	dataDir    string
	stateFile  string

	mu      sync.RWMutex
	plugins map[string]*ManagedPlugin
	order   []string
	state   ManagerState
	logins  map[string]*loginSession
	staged  map[string]*stagedEntry
}

// NewManager discovers all plugins under pluginsDir and restores saved state.
func NewManager(pluginsDir, dataDir, stateFile string) (*Manager, error) {
	if err := os.MkdirAll(pluginsDir, 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	m := &Manager{
		pluginsDir: pluginsDir,
		dataDir:    dataDir,
		stateFile:  stateFile,
		plugins:    map[string]*ManagedPlugin{},
		state: ManagerState{
			NextFolderID: 1,
			FolderIDs:    map[string]int{},
			Disabled:     map[string]bool{},
		},
		logins: map[string]*loginSession{},
		staged: map[string]*stagedEntry{},
	}
	m.loadState()
	if err := m.Scan(); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *Manager) loadState() {
	var st ManagerState
	if !fsutil.ReadJSON(m.stateFile, &st) {
		return
	}
	if st.FolderIDs == nil {
		st.FolderIDs = map[string]int{}
	}
	if st.Disabled == nil {
		st.Disabled = map[string]bool{}
	}
	st.NextFolderID = max(st.NextFolderID, 1)
	for _, id := range st.FolderIDs {
		st.NextFolderID = max(st.NextFolderID, id+1)
	}
	m.state = st
}

// saveStateLocked persists m.state; caller holds m.mu.
func (m *Manager) saveStateLocked() error {
	if m.stateFile == "" {
		return nil
	}
	return fsutil.WriteJSONAtomic(m.stateFile, m.state, true)
}

func (m *Manager) ensureFolderIDLocked(pluginID string) int {
	if id := m.state.FolderIDs[pluginID]; id > 0 {
		return id
	}
	id := max(m.state.NextFolderID, 1)
	m.state.FolderIDs[pluginID] = id
	m.state.NextFolderID = id + 1
	return id
}

func (m *Manager) sortOrderLocked() {
	slices.SortFunc(m.order, func(a, b string) int {
		return m.plugins[a].FolderID - m.plugins[b].FolderID
	})
}

// Scan discovers new plugin folders on disk without disturbing already-loaded plugins.
func (m *Manager) Scan() error {
	loaded := Discover(m.pluginsDir, m.dataDir)
	m.mu.Lock()
	defer m.mu.Unlock()

	dirty := false
	for _, p := range loaded {
		id := p.Manifest().ID
		if _, exists := m.plugins[id]; exists {
			continue
		}
		fid := m.ensureFolderIDLocked(id)
		dirty = true
		m.plugins[id] = &ManagedPlugin{
			Plugin:   p,
			FolderID: fid,
			Enabled:  !m.state.Disabled[id],
		}
		m.order = append(m.order, id)
	}
	m.sortOrderLocked()
	if dirty {
		if err := m.saveStateLocked(); err != nil {
			slog.Warn("failed to save plugin manager state", "error", err)
		}
	}
	return nil
}

// List returns all managed plugins sorted by FolderID.
func (m *Manager) List() []*ManagedPlugin {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*ManagedPlugin, 0, len(m.order))
	for _, id := range m.order {
		if mp, ok := m.plugins[id]; ok {
			out = append(out, mp)
		}
	}
	return out
}

// Enabled returns all currently enabled managed plugins sorted by FolderID.
func (m *Manager) Enabled() []*ManagedPlugin {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*ManagedPlugin, 0, len(m.order))
	for _, id := range m.order {
		if mp, ok := m.plugins[id]; ok && mp.Enabled {
			out = append(out, mp)
		}
	}
	return out
}

// EnabledIDs returns the set of currently enabled plugin IDs.
func (m *Manager) EnabledIDs() map[string]bool {
	return IDSet(m.Enabled())
}

// IDSet builds a lookup set of plugin IDs from a managed plugin slice.
func IDSet(list []*ManagedPlugin) map[string]bool {
	ids := make(map[string]bool, len(list))
	for _, mp := range list {
		ids[mp.Plugin.Manifest().ID] = true
	}
	return ids
}

// Get looks up a managed plugin by plugin ID.
func (m *Manager) Get(id string) (*ManagedPlugin, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	mp, ok := m.plugins[id]
	return mp, ok
}

func (m *Manager) mustGet(id string) (*ManagedPlugin, error) {
	mp, ok := m.Get(id)
	if !ok {
		return nil, fmt.Errorf("plugin %q not found", id)
	}
	return mp, nil
}

// ByFolderID looks up a managed plugin by its Subsonic musicFolderId.
func (m *Manager) ByFolderID(folderID int) (*ManagedPlugin, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, mp := range m.plugins {
		if mp.FolderID == folderID {
			return mp, true
		}
	}
	return nil, false
}

// SetEnabled enables or disables a plugin. Disabling closes its VM immediately.
func (m *Manager) SetEnabled(id string, enabled bool) error {
	m.mu.Lock()
	mp, ok := m.plugins[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("plugin %q not found", id)
	}
	mp.Enabled = enabled
	if enabled {
		delete(m.state.Disabled, id)
	} else {
		m.state.Disabled[id] = true
	}
	err := m.saveStateLocked()
	p := mp.Plugin
	m.mu.Unlock()
	if !enabled {
		p.Close()
	}
	return err
}

func (m *Manager) GrantProcess(id string, granted bool) error {
	mp, err := m.mustGet(id)
	if err != nil {
		return err
	}
	return mp.Plugin.Grant(granted)
}

func (m *Manager) SetSetting(id, key, value string) error {
	mp, err := m.mustGet(id)
	if err != nil {
		return err
	}
	return mp.Plugin.SetSetting(key, value)
}

func (m *Manager) Reload(id string) (*ManagedPlugin, error) {
	mp, err := m.mustGet(id)
	if err != nil {
		return nil, err
	}
	fresh, err := mp.Plugin.Reloaded(m.dataDir)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if cur, exists := m.plugins[id]; exists {
		cur.Plugin = fresh
		return cur, nil
	}
	return mp, nil
}

// Remove stops and deletes a plugin's folder while retaining plugin-data.
func (m *Manager) Remove(id string) error {
	m.CancelSignIn(id)
	m.mu.Lock()
	mp, ok := m.plugins[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("plugin %q not found", id)
	}
	delete(m.plugins, id)
	m.order = slices.DeleteFunc(m.order, func(x string) bool { return x == id })
	m.mu.Unlock()
	return mp.Plugin.Remove()
}

// Close shuts down every plugin runtime, active login sessions, and staged archives.
func (m *Manager) Close() {
	m.mu.Lock()
	plugins := make([]*ManagedPlugin, 0, len(m.plugins))
	for _, mp := range m.plugins {
		plugins = append(plugins, mp)
	}
	for k, e := range m.staged {
		e.pending.Discard()
		delete(m.staged, k)
	}
	for id, sess := range m.logins {
		sess.cancel()
		delete(m.logins, id)
	}
	m.mu.Unlock()
	for _, mp := range plugins {
		mp.Plugin.Close()
	}
}
