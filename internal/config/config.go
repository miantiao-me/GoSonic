// Package config loads, validates, and persists GoSonic server configuration.
package config

import (
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gosonic/internal/fsutil"
)

// User represents a Subsonic/Admin account.
type User struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Admin    bool   `json:"admin"`
}

// Config holds server runtime settings.
type Config struct {
	Addr           string `json:"addr"`
	DataDir        string `json:"dataDir"`
	Language       string `json:"language"`
	DefaultQuality string `json:"defaultQuality"`
	FFmpegPath     string `json:"ffmpegPath"`
	Users          []User `json:"users"`
}

// Default returns sensible defaults for a fresh server instance.
func Default() Config {
	return Config{
		Addr:           ":4533",
		DataDir:        "./data",
		Language:       "en",
		DefaultQuality: "lossless",
		FFmpegPath:     "ffmpeg",
	}
}

// LoadResult describes the effective config and any newly generated initial password.
type LoadResult struct {
	Config            Config
	ConfigPath        string
	GeneratedPassword string
}

// Load reads config from path (or <dataDir>/config.json), overlays environment variables
// and CLI flags, and ensures at least one admin account exists.
func Load(configPath, dataDirFlag, addrFlag string) (*LoadResult, error) {
	cfg := Default()
	cfg.DataDir = cmp.Or(dataDirFlag, env("GOSONIC_DATA_DIR"), cfg.DataDir)
	configPath = cmp.Or(configPath, env("GOSONIC_CONFIG"), filepath.Join(cfg.DataDir, "config.json"))

	fileExisted := false
	if b, err := os.ReadFile(configPath); err == nil {
		fileExisted = true
		if err := json.Unmarshal(b, &cfg); err != nil {
			return nil, fmt.Errorf("parsing %s: %w", configPath, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	// Priority: CLI flags > environment variables > file > defaults.
	cfg.DataDir = cmp.Or(dataDirFlag, env("GOSONIC_DATA_DIR"), cfg.DataDir, "./data")
	cfg.Addr = cmp.Or(addrFlag, env("GOSONIC_ADDR"), cfg.Addr, ":4533")
	cfg.Language = cmp.Or(env("GOSONIC_LANG"), cfg.Language, "en")
	cfg.DefaultQuality = normalizeQuality(cmp.Or(env("GOSONIC_QUALITY"), cfg.DefaultQuality))
	cfg.FFmpegPath = cmp.Or(env("GOSONIC_FFMPEG"), cfg.FFmpegPath, "ffmpeg")

	envUser := env("GOSONIC_USER")
	envPass := os.Getenv("GOSONIC_PASSWORD")
	if envUser != "" && envPass != "" {
		upsertUser(&cfg.Users, User{Username: envUser, Password: envPass, Admin: true})
	} else if envPass != "" && len(cfg.Users) == 0 {
		upsertUser(&cfg.Users, User{Username: "admin", Password: envPass, Admin: true})
	}

	res := &LoadResult{Config: cfg, ConfigPath: configPath}
	if len(cfg.Users) == 0 {
		pass := randomPassword()
		cfg.Users = []User{{Username: "admin", Password: pass, Admin: true}}
		res.GeneratedPassword = pass
	}
	res.Config = cfg

	if !fileExisted && (res.GeneratedPassword != "" || (envUser == "" && envPass == "")) {
		if err := Save(configPath, cfg); err != nil {
			return nil, fmt.Errorf("writing initial config %s: %w", configPath, err)
		}
	}
	return res, nil
}

// Save writes cfg atomically with restrictive permissions (0600).
func Save(path string, cfg Config) error {
	return fsutil.WriteJSONAtomic(path, cfg, true)
}

func (c Config) PluginsDir() string    { return filepath.Join(c.DataDir, "plugins") }
func (c Config) PluginDataDir() string { return filepath.Join(c.DataDir, "plugin-data") }
func (c Config) CacheDir() string      { return filepath.Join(c.DataDir, "cache") }
func (c Config) LogsDir() string       { return filepath.Join(c.DataDir, "logs") }
func (c Config) StateFile() string     { return filepath.Join(c.DataDir, "state.json") }
func (c Config) CatalogFile() string   { return filepath.Join(c.DataDir, "catalog.json") }

// FindUser matches username exactly first, then case-insensitively.
func (c Config) FindUser(username string) (User, bool) {
	for _, u := range c.Users {
		if u.Username == username {
			return u, true
		}
	}
	for _, u := range c.Users {
		if strings.EqualFold(u.Username, username) {
			return u, true
		}
	}
	return User{}, false
}

func env(key string) string { return strings.TrimSpace(os.Getenv(key)) }

func normalizeQuality(q string) string {
	switch strings.ToLower(q) {
	case "standard", "high", "lossless":
		return strings.ToLower(q)
	default:
		return "lossless"
	}
}

func upsertUser(users *[]User, u User) {
	for i := range *users {
		if (*users)[i].Username == u.Username {
			(*users)[i] = u
			return
		}
	}
	*users = append(*users, u)
}

func randomPassword() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "gosonic-change-me"
	}
	return hex.EncodeToString(b[:])
}
