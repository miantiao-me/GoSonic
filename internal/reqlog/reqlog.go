// Package reqlog provides an Echo v5 request logging middleware backed by a
// bounded in-memory ring buffer and non-blocking live subscribers (for SSE).
package reqlog

import (
	"context"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"
)

const (
	defaultCapacity   = 500
	subscriberBufSize = 256
)

// Entry describes a single completed HTTP request.
type Entry struct {
	ID         uint64    `json:"id"`
	Time       time.Time `json:"time"`
	Method     string    `json:"method"`
	Path       string    `json:"path"`
	Query      string    `json:"query,omitempty"`
	Client     string    `json:"client,omitempty"`
	Status     int       `json:"status"`
	Bytes      int64     `json:"bytes"`
	DurationMs int64     `json:"durationMs"`
	Remote     string    `json:"remote,omitempty"`
}

// Logger stores recent HTTP requests in a fixed-size ring buffer and broadcasts new entries.
type Logger struct {
	mu      sync.RWMutex
	entries []Entry
	head    int
	count   int
	nextID  uint64
	subs    map[chan Entry]struct{}
	slogger *slog.Logger
}

// New creates a Logger holding up to capacity recent entries. When slogger is non-nil,
// each recorded request is also emitted via structured slog.Info.
func New(capacity int, slogger *slog.Logger) *Logger {
	if capacity <= 0 {
		capacity = defaultCapacity
	}
	return &Logger{
		entries: make([]Entry, capacity),
		subs:    map[chan Entry]struct{}{},
		slogger: slogger,
	}
}

// Record stores e in the ring buffer, notifies subscribers without blocking, and optionally logs via slog.
func (l *Logger) Record(e Entry) Entry {
	if e.Time.IsZero() {
		e.Time = time.Now().UTC()
	}

	l.mu.Lock()
	l.nextID++
	e.ID = l.nextID
	capLen := len(l.entries)
	if l.count < capLen {
		l.entries[(l.head+l.count)%capLen] = e
		l.count++
	} else {
		l.entries[l.head] = e
		l.head = (l.head + 1) % capLen
	}
	for ch := range l.subs {
		select {
		case ch <- e:
		default:
			// Drop for slow consumers so logging never stalls live audio streams.
		}
	}
	l.mu.Unlock()

	if l.slogger != nil && l.slogger.Enabled(context.Background(), slog.LevelInfo) {
		var attrs [8]slog.Attr
		n := 5
		attrs[0] = slog.String("method", e.Method)
		attrs[1] = slog.String("path", e.Path)
		attrs[2] = slog.Int("status", e.Status)
		attrs[3] = slog.Int64("bytes", e.Bytes)
		attrs[4] = slog.Int64("duration_ms", e.DurationMs)
		if e.Client != "" {
			attrs[n] = slog.String("client", e.Client)
			n++
		}
		if e.Query != "" {
			attrs[n] = slog.String("query", e.Query)
			n++
		}
		if e.Remote != "" {
			attrs[n] = slog.String("remote", e.Remote)
			n++
		}
		l.slogger.LogAttrs(context.Background(), slog.LevelInfo, "request", attrs[:n]...)
	}
	return e
}

// Recent returns up to limit entries in chronological order (oldest to newest).
func (l *Logger) Recent(limit int) []Entry {
	l.mu.RLock()
	defer l.mu.RUnlock()
	n := l.count
	if limit > 0 && limit < n {
		n = limit
	}
	out := make([]Entry, n)
	capLen := len(l.entries)
	start := (l.head + l.count - n) % capLen
	for i := range n {
		out[i] = l.entries[(start+i)%capLen]
	}
	return out
}

// Clear empties the ring buffer.
func (l *Logger) Clear() {
	l.mu.Lock()
	l.head = 0
	l.count = 0
	l.mu.Unlock()
}

// Subscribe returns a channel receiving live entries and an idempotent unsubscribe callback.
func (l *Logger) Subscribe() (<-chan Entry, func()) {
	ch := make(chan Entry, subscriberBufSize)
	l.mu.Lock()
	l.subs[ch] = struct{}{}
	l.mu.Unlock()

	var once sync.Once
	return ch, func() {
		once.Do(func() {
			l.mu.Lock()
			delete(l.subs, ch)
			l.mu.Unlock()
		})
	}
}

// Middleware returns an Echo v5 RequestLogger middleware that records redacted requests
// while skipping noisy static, health, and log endpoints.
func (l *Logger) Middleware() echo.MiddlewareFunc {
	return middleware.RequestLoggerWithConfig(middleware.RequestLoggerConfig{
		Skipper: func(c *echo.Context) bool {
			return shouldSkip(c.Request().URL.Path)
		},
		HandleError:     true,
		LogLatency:      true,
		LogRemoteIP:     true,
		LogMethod:       true,
		LogURIPath:      true,
		LogStatus:       true,
		LogResponseSize: true,
		LogValuesFunc: func(c *echo.Context, v middleware.RequestLoggerValues) error {
			path := v.URIPath
			if path == "" {
				path = c.Request().URL.Path
			}
			query, client := SanitizeQuery(c.Request().URL.RawQuery)
			if client == "" && strings.HasPrefix(path, "/api/") {
				client = "admin"
			}
			l.Record(Entry{
				Time:       v.StartTime.UTC(),
				Method:     v.Method,
				Path:       path,
				Query:      query,
				Client:     client,
				Status:     v.Status,
				Bytes:      v.ResponseSize,
				DurationMs: v.Latency.Milliseconds(),
				Remote:     v.RemoteIP,
			})
			return nil
		},
	})
}

func shouldSkip(path string) bool {
	return path == "/healthz" ||
		strings.HasPrefix(path, "/assets/") ||
		path == "/api/logs" ||
		strings.HasPrefix(path, "/api/logs/")
}

var sensitiveKeys = map[string]bool{
	"p":             true,
	"t":             true,
	"s":             true,
	"password":      true,
	"token":         true,
	"salt":          true,
	"cookie":        true,
	"apikey":        true,
	"api_key":       true,
	"secret":        true,
	"auth":          true,
	"authorization": true,
}

// SanitizeQuery redacts credentials/tokens from rawQuery and extracts Subsonic's client name ("c").
func SanitizeQuery(rawQuery string) (sanitized, client string) {
	if rawQuery == "" {
		return "", ""
	}
	vals, err := url.ParseQuery(rawQuery)
	if err != nil {
		return "", ""
	}
	client = strings.TrimSpace(vals.Get("c"))

	keys := make([]string, 0, len(vals))
	for k := range vals {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	var b strings.Builder
	b.Grow(len(rawQuery))
	first := true
	writePair := func(k, v string) {
		if !first {
			b.WriteByte('&')
		}
		first = false
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(v)
	}
	for _, k := range keys {
		if sensitiveKeys[strings.ToLower(k)] {
			writePair(k, "***")
			continue
		}
		for _, v := range vals[k] {
			if len(v) > 80 {
				if !first {
					b.WriteByte('&')
				}
				first = false
				b.WriteString(k)
				b.WriteByte('=')
				b.WriteString(v[:80])
				b.WriteString("...")
				continue
			}
			writePair(k, v)
		}
	}
	return b.String(), client
}
