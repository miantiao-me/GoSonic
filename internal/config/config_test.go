package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadGeneratesInitialConfigAndRespectsEnv(t *testing.T) {
	dir := t.TempDir()
	res, err := Load("", dir, "")
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if res.GeneratedPassword == "" {
		t.Fatal("expected generated password on first run")
	}
	if len(res.Config.Users) != 1 || res.Config.Users[0].Username != "admin" || !res.Config.Users[0].Admin {
		t.Fatalf("unexpected users: %+v", res.Config.Users)
	}
	if _, err := os.Stat(filepath.Join(dir, "config.json")); err != nil {
		t.Fatalf("expected config.json to be written: %v", err)
	}

	// Reloading should reuse persisted credentials without regenerating.
	res2, err := Load("", dir, ":9000")
	if err != nil {
		t.Fatalf("second Load failed: %v", err)
	}
	if res2.GeneratedPassword != "" {
		t.Fatal("should not regenerate password on existing config")
	}
	if res2.Config.Addr != ":9000" {
		t.Fatalf("expected flag override :9000, got %s", res2.Config.Addr)
	}
	if res2.Config.Users[0].Password != res.GeneratedPassword {
		t.Fatalf("password mismatch on reload")
	}

	// Env credentials should upsert admin user cleanly for Docker usage.
	t.Setenv("GOSONIC_USER", "docker")
	t.Setenv("GOSONIC_PASSWORD", "secret123")
	t.Setenv("GOSONIC_QUALITY", "high")
	res3, err := Load("", dir, "")
	if err != nil {
		t.Fatalf("env Load failed: %v", err)
	}
	u, ok := res3.Config.FindUser("docker")
	if !ok || u.Password != "secret123" || !u.Admin {
		t.Fatalf("expected docker admin user, got %+v (ok=%v)", u, ok)
	}
	if res3.Config.DefaultQuality != "high" {
		t.Fatalf("expected high quality, got %s", res3.Config.DefaultQuality)
	}
}
