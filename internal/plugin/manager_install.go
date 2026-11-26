package plugin

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"time"
)

// StagedInstall describes a verified plugin waiting for administrator confirmation.
type StagedInstall struct {
	Token    string   `json:"token"`
	Repo     string   `json:"repo,omitempty"`
	Path     string   `json:"path,omitempty"`
	Version  string   `json:"version,omitempty"`
	Manifest Manifest `json:"manifest"`
	Replace  bool     `json:"replace"`
}

// UpdateInfo describes whether an installed GitHub plugin has a newer release/commit.
type UpdateInfo struct {
	Repo      string `json:"repo"`
	Installed string `json:"installed"`
	Latest    string `json:"latest"`
	HasUpdate bool   `json:"hasUpdate"`
}

type stagedEntry struct {
	pending   *Pending
	createdAt time.Time
}

func (m *Manager) StageRepo(repoInput string) (*StagedInstall, error) {
	repo, err := ParseRepo(repoInput)
	if err != nil {
		return nil, err
	}
	pend, err := Fetch(repo, m.pluginsDir)
	if err != nil {
		return nil, err
	}
	return m.registerStaged(pend), nil
}

func (m *Manager) StagePath(path string) (*StagedInstall, error) {
	pend, err := Open(path, m.pluginsDir)
	if err != nil {
		return nil, err
	}
	return m.registerStaged(pend), nil
}

func (m *Manager) registerStaged(pend *Pending) *StagedInstall {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	for k, e := range m.staged {
		if now.Sub(e.createdAt) > 30*time.Minute {
			e.pending.Discard()
			delete(m.staged, k)
		}
	}
	token := randomToken()
	m.staged[token] = &stagedEntry{pending: pend, createdAt: now}
	_, replace := m.plugins[pend.Manifest.ID]
	return &StagedInstall{
		Token:    token,
		Repo:     pend.Repo,
		Path:     pend.Path,
		Version:  pend.Version,
		Manifest: pend.Manifest,
		Replace:  replace,
	}
}

func (m *Manager) ConfirmInstall(token string) (*ManagedPlugin, error) {
	m.mu.Lock()
	entry, ok := m.staged[token]
	if ok {
		delete(m.staged, token)
	}
	m.mu.Unlock()
	if !ok {
		return nil, errors.New("install session not found or expired; please fetch again")
	}
	return m.finishInstall(entry.pending)
}

func (m *Manager) DiscardInstall(token string) {
	m.mu.Lock()
	entry, ok := m.staged[token]
	if ok {
		delete(m.staged, token)
	}
	m.mu.Unlock()
	if ok {
		entry.pending.Discard()
	}
}

func (m *Manager) InstallRepoDirectly(repoInput string) (*ManagedPlugin, error) {
	repo, err := ParseRepo(repoInput)
	if err != nil {
		return nil, err
	}
	pend, err := Fetch(repo, m.pluginsDir)
	if err != nil {
		return nil, err
	}
	return m.finishInstall(pend)
}

func (m *Manager) InstallPathDirectly(path string) (*ManagedPlugin, error) {
	pend, err := Open(path, m.pluginsDir)
	if err != nil {
		return nil, err
	}
	return m.finishInstall(pend)
}

func (m *Manager) CheckUpdate(id string) (*UpdateInfo, error) {
	origin, err := m.githubOrigin(id)
	if err != nil {
		return nil, err
	}
	rel, err := Latest(origin.Repo)
	if err != nil {
		return nil, err
	}
	return &UpdateInfo{
		Repo:      origin.Repo,
		Installed: origin.Version,
		Latest:    rel.Version,
		HasUpdate: IsNewer(rel.Version, origin.Version),
	}, nil
}

func (m *Manager) Update(id string) (*ManagedPlugin, error) {
	origin, err := m.githubOrigin(id)
	if err != nil {
		return nil, err
	}
	pend, err := Fetch(origin.Repo, m.pluginsDir)
	if err != nil {
		return nil, err
	}
	return m.finishInstall(pend)
}

func (m *Manager) githubOrigin(id string) (*Origin, error) {
	mp, err := m.mustGet(id)
	if err != nil {
		return nil, err
	}
	origin := mp.Plugin.Origin()
	if origin == nil || origin.Repo == "" {
		return nil, errors.New("plugin was not installed from GitHub and does not support online updates")
	}
	return origin, nil
}

func (m *Manager) finishInstall(pend *Pending) (*ManagedPlugin, error) {
	id := pend.Manifest.ID
	var prevProcess Programs
	if old, exists := m.Get(id); exists {
		prevProcess = old.Plugin.Permissions().Process
		old.Plugin.Close()
	}
	if err := pend.Install(m.pluginsDir); err != nil {
		return nil, err
	}
	loaded, err := Load(filepath.Join(m.pluginsDir, id), m.dataDir)
	if err != nil {
		return nil, err
	}
	// Require re-approval whenever an update requests new process permissions.
	if loaded.Granted() && processPermissionsExpanded(prevProcess, loaded.Permissions().Process) {
		_ = loaded.Grant(false)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	fid := m.ensureFolderIDLocked(id)
	mp := &ManagedPlugin{
		Plugin:   loaded,
		FolderID: fid,
		Enabled:  !m.state.Disabled[id],
	}
	_, existed := m.plugins[id]
	m.plugins[id] = mp
	if !existed {
		m.order = append(m.order, id)
		m.sortOrderLocked()
	}
	_ = m.saveStateLocked()
	return mp, nil
}

func processPermissionsExpanded(oldProgs, newProgs Programs) bool {
	for _, p := range newProgs {
		if !slices.Contains(oldProgs, p) {
			return true
		}
	}
	return false
}

func randomToken() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("t%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}
