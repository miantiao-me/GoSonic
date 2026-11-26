// Package logging configures structured slog output to stderr and a bounded,
// private rotating log file via lumberjack, matching Metrix.Bar's logging stack.
package logging

import (
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"

	"gopkg.in/natefinch/lumberjack.v2"
)

// New returns a structured logger that writes to both base (or stderr if nil)
// and a bounded rotating app.log file under dir.
func New(base *slog.Logger, dir string) (*slog.Logger, io.Closer, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, nil, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, nil, err
	}
	path := filepath.Join(dir, "app.log")
	// Open eagerly so startup reports unwritable storage; lumberjack opens lazily.
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, nil, err
	}
	if err := errors.Join(file.Chmod(0o600), file.Close()); err != nil {
		return nil, nil, err
	}
	writer := &lumberjack.Logger{Filename: path, MaxSize: 5, MaxBackups: 3}
	if base == nil {
		base = slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	fileHandler := slog.NewTextHandler(writer, &slog.HandlerOptions{Level: slog.LevelDebug})
	return slog.New(slog.NewMultiHandler(base.Handler(), fileHandler)), writer, nil
}
