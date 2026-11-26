// Adapted from egoist/mygo-music (AGPL-3.0) on 2026-11-24.
package plugin

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"gosonic/internal/fsutil"
)

const (
	originFile = ".origin.json"
	reservedID = "local"
)

// Pending is a downloaded and validated plugin awaiting install confirmation.
type Pending struct {
	Release
	Path     string
	Manifest Manifest
	root     string
	tmp      string
}

// Fetch downloads, unpacks, and compiles a GitHub plugin without installing it.
func Fetch(repo, dir string) (*Pending, error) {
	rel, err := Latest(repo)
	if err != nil {
		return nil, err
	}
	return stageInTemp(dir, func(tmp string) (*Pending, error) {
		archive := filepath.Join(tmp, "archive.zip")
		if err := downloadArchive(rel.url, archive); err != nil {
			return nil, err
		}
		unpacked := filepath.Join(tmp, "unpacked")
		if err := unzip(archive, unpacked); err != nil {
			return nil, fmt.Errorf("unpacking %s: %w", rel.Repo, err)
		}
		return verifyStaged(unpacked, tmp, rel.Repo, &Pending{Release: *rel})
	})
}

// Open stages a local folder or zip archive into dir for verification and install.
func Open(path, dir string) (*Pending, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	name := filepath.Base(path)
	return stageInTemp(dir, func(tmp string) (*Pending, error) {
		unpacked := filepath.Join(tmp, "unpacked")
		if info.IsDir() {
			err = copyPlugin(path, unpacked)
		} else {
			err = unzip(path, unpacked)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		p, err := verifyStaged(unpacked, tmp, name, &Pending{Path: path})
		if err != nil {
			return nil, err
		}
		p.Version = p.Manifest.Version
		return p, nil
	})
}

func stageInTemp(dir string, build func(tmp string) (*Pending, error)) (*Pending, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp(dir, ".installing-")
	if err != nil {
		return nil, err
	}
	p, err := build(tmp)
	if err != nil {
		_ = os.RemoveAll(tmp)
		return nil, err
	}
	return p, nil
}

func verifyStaged(unpacked, tmp, from string, p *Pending) (*Pending, error) {
	root, err := pluginRoot(unpacked)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", from, err)
	}
	loaded, err := Load(root, filepath.Join(tmp, "data"))
	if err != nil {
		return nil, err
	}
	id := loaded.manifest.ID
	if id == reservedID || !pluginName.MatchString(id) {
		return nil, fmt.Errorf("%s: a plugin can't be called %q", from, id)
	}
	p.Manifest, p.root, p.tmp = loaded.manifest, root, tmp
	return p, nil
}

// Discard removes staged files without installing.
func (p *Pending) Discard() { _ = os.RemoveAll(p.tmp) }

// Install moves the staged plugin into dir, preserving existing data.
func (p *Pending) Install(dir string) error {
	defer os.RemoveAll(p.tmp)
	target := filepath.Join(dir, p.Manifest.ID)
	if _, err := os.Stat(target); err == nil {
		var was Origin
		fsutil.ReadJSON(filepath.Join(target, originFile), &was)
		if was.Repo != p.Repo {
			return fmt.Errorf("a plugin called %s is already installed", p.Manifest.ID)
		}
	}
	if p.Repo != "" {
		b, err := json.Marshal(Origin{Repo: p.Repo, Version: p.Version})
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(p.root, originFile), b, 0o644); err != nil {
			return err
		}
	}
	old := filepath.Join(p.tmp, "replaced")
	hadOne := false
	if err := os.Rename(target, old); err == nil {
		hadOne = true
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(p.root, target); err != nil {
		if hadOne {
			_ = os.Rename(old, target)
		}
		return err
	}
	return nil
}
