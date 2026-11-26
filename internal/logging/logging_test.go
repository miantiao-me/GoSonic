package logging

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewWritesToBaseAndRotatingLogFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")
	var baseBuf bytes.Buffer
	base := slog.New(slog.NewTextHandler(&baseBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))

	logger, closer, err := New(base, dir)
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	defer closer.Close()

	logger.Info("server started", "addr", ":4533")
	logger.Debug("debug detail", "plugin", "demo")

	if !strings.Contains(baseBuf.String(), "server started") {
		t.Fatalf("expected info log on base handler, got %q", baseBuf.String())
	}
	if strings.Contains(baseBuf.String(), "debug detail") {
		t.Fatalf("base handler at Info level should not receive Debug logs: %q", baseBuf.String())
	}

	b, err := os.ReadFile(filepath.Join(dir, "app.log"))
	if err != nil {
		t.Fatalf("reading app.log failed: %v", err)
	}
	content := string(b)
	if !strings.Contains(content, "server started") || !strings.Contains(content, "debug detail") {
		t.Fatalf("expected both info and debug logs in app.log, got %q", content)
	}
}
