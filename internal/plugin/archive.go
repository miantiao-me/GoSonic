// Adapted from egoist/mygo-music (AGPL-3.0).
package plugin

import (
	"archive/zip"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const (
	maxArchive  = 1 << 30
	maxUnpacked = 2 << 30
	maxFiles    = 50000
)

func copyPlugin(from, dir string) error {
	var files int
	var total int64
	return filepath.WalkDir(from, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		if rel != "." && strings.HasPrefix(e.Name(), ".") {
			if e.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		to := filepath.Join(dir, rel)
		if e.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("a link in the plugin: %s", filepath.ToSlash(rel))
		}
		if e.IsDir() {
			return os.MkdirAll(to, 0o755)
		}
		if !e.Type().IsRegular() {
			return nil
		}
		if files++; files > maxFiles {
			return errors.New("too many files")
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		perm := filePerm(info.Mode())
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		n, err := writeLimitedFile(in, to, perm, maxUnpacked-total)
		_ = in.Close()
		if err != nil {
			return err
		}
		if total += n; total > maxUnpacked {
			return errors.New("the plugin is too large")
		}
		return nil
	})
}

func unzip(archive, dir string) error {
	z, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer z.Close()
	if len(z.File) > maxFiles {
		return errors.New("too many files")
	}
	var total int64
	for _, f := range z.File {
		name := filepath.FromSlash(f.Name)
		if !filepath.IsLocal(name) {
			return fmt.Errorf("a file outside the plugin: %s", f.Name)
		}
		mode := f.Mode()
		if mode&os.ModeSymlink != 0 {
			return fmt.Errorf("a link in the plugin: %s", f.Name)
		}
		path := filepath.Join(dir, name)
		if mode.IsDir() || strings.HasSuffix(f.Name, "/") {
			if err := os.MkdirAll(path, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		in, err := f.Open()
		if err != nil {
			return err
		}
		n, err := writeLimitedFile(in, path, filePerm(mode), maxUnpacked-total)
		_ = in.Close()
		if err != nil {
			return err
		}
		if total += n; total > maxUnpacked {
			return errors.New("the plugin is too large")
		}
	}
	return nil
}

func filePerm(mode os.FileMode) os.FileMode {
	if mode&0o111 != 0 {
		return 0o755
	}
	return 0o644
}

func pluginRoot(dir string) (string, error) {
	if _, err := os.Stat(filepath.Join(dir, "plugin.json")); err == nil {
		return dir, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var folders []string
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			folders = append(folders, e.Name())
		}
	}
	if len(folders) == 1 {
		root := filepath.Join(dir, folders[0])
		if _, err := os.Stat(filepath.Join(root, "plugin.json")); err == nil {
			return root, nil
		}
	}
	return "", errors.New("no plugin.json found at top level")
}
