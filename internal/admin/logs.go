package admin

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/labstack/echo/v5"

	"gosonic/internal/reqlog"
)

const maxSSEBatch = 64

func (s *Server) handleGetLogs(c *echo.Context) error {
	if s.logs == nil {
		return c.JSON(http.StatusOK, map[string]any{"logs": []reqlog.Entry{}})
	}
	limit := 200
	if raw := strings.TrimSpace(c.QueryParam("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = min(n, 500)
		}
	}
	return c.JSON(http.StatusOK, map[string]any{"logs": s.logs.Recent(limit)})
}

func (s *Server) handleClearLogs(c *echo.Context) error {
	if s.logs != nil {
		s.logs.Clear()
	}
	return okJSON(c)
}

func (s *Server) handleLogsStream(c *echo.Context) error {
	w := c.Response()
	rc := http.NewResponseController(w)
	if s.logs == nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "streaming unsupported")
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch, unsub := s.logs.Subscribe()
	defer unsub()

	_, _ = fmt.Fprint(w, ": connected\n\n")
	if err := rc.Flush(); err != nil {
		return err
	}

	heartbeat := time.NewTicker(25 * time.Second)
	defer heartbeat.Stop()

	var buf bytes.Buffer
	appendEvent := func(entry reqlog.Entry) {
		b, err := json.Marshal(entry)
		if err != nil {
			return
		}
		buf.WriteString("data: ")
		buf.Write(b)
		buf.WriteString("\n\n")
	}

	ctx := c.Request().Context()
	for {
		select {
		case <-ctx.Done():
			return nil
		case entry := <-ch:
			buf.Reset()
			appendEvent(entry)
			// Coalesce any additional queued entries into one Write + Flush syscall.
			for range maxSSEBatch - 1 {
				select {
				case more := <-ch:
					appendEvent(more)
				default:
					goto flush
				}
			}
		flush:
			if buf.Len() > 0 {
				_, _ = w.Write(buf.Bytes())
				_ = rc.Flush()
			}
		case <-heartbeat.C:
			_, _ = fmt.Fprint(w, ": ping\n\n")
			_ = rc.Flush()
		}
	}
}
