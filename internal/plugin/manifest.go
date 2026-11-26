// Adapted from egoist/mygo-music (AGPL-3.0).
package plugin

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/mod/semver"

	"gosonic/internal/music"
)

// Permissions are what a plugin asks for beyond its own sandbox.
type Permissions struct {
	Network []string `json:"network,omitempty"`
	Process Programs `json:"process,omitempty"`
}

// Programs lists executable patterns allowed for host.spawn ("*" or true means any).
type Programs []string

func (ps *Programs) UnmarshalJSON(b []byte) error {
	var all bool
	if err := json.Unmarshal(b, &all); err == nil {
		*ps = nil
		if all {
			*ps = Programs{"*"}
		}
		return nil
	}
	var names []string
	if err := json.Unmarshal(b, &names); err != nil {
		return errors.New("process is a list of programs, or true for any")
	}
	*ps = names
	return nil
}

// Allows reports whether command (after resolving paths relative to dir) matches ps.
func (ps Programs) Allows(dir, command string) bool {
	bare := !strings.ContainsAny(command, `/\`)
	if !bare {
		command = filepath.Clean(command)
	}
	for _, pattern := range ps {
		if pattern == "*" {
			return true
		}
		pattern = filepath.FromSlash(pattern)
		if strings.ContainsAny(pattern, `/\`) != !bare {
			continue
		}
		if !bare && !filepath.IsAbs(pattern) {
			pattern = filepath.Join(dir, pattern)
		}
		name := command
		if runtime.GOOS == "windows" {
			pattern, name = strings.ToLower(pattern), strings.ToLower(name)
			if bare && filepath.Ext(pattern) == "" {
				name = strings.TrimSuffix(name, ".exe")
			}
		}
		if ok, _ := filepath.Match(pattern, name); ok {
			return true
		}
	}
	return false
}

// Manifest is a plugin's plugin.json.
type Manifest struct {
	music.Info
	Main           string           `json:"main,omitempty"`
	MinAppVersion  string           `json:"minAppVersion,omitempty"`
	Permissions    Permissions      `json:"permissions"`
	RequestHeaders []RequestHeaders `json:"requestHeaders,omitempty"`
}

func normalizeSemver(tag string) (string, bool) {
	v := strings.TrimSpace(tag)
	if v == "" {
		return "", false
	}
	if !strings.HasPrefix(v, "v") {
		v = "v" + v
	}
	return v, semver.IsValid(v)
}

// IsNewer reports whether latest is newer than installed using golang.org/x/mod/semver.
// Non-semver tags (such as commit SHAs) are treated as newer whenever they differ.
func IsNewer(latest, installed string) bool {
	latest = strings.TrimSpace(latest)
	installed = strings.TrimSpace(installed)
	if latest == "" || latest == installed {
		return false
	}
	a, okA := normalizeSemver(latest)
	b, okB := normalizeSemver(installed)
	if !okA || !okB {
		return true
	}
	return semver.Compare(a, b) > 0
}
