package reqlog

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
)

func TestSanitizeQueryRedactsCredentialsAndExtractsClient(t *testing.T) {
	q, client := SanitizeQuery("u=admin&p=supersecret&t=deadbeef&s=mysalt&v=1.16.1&c=museamp&query=hello")
	if client != "museamp" {
		t.Fatalf("expected client museamp, got %q", client)
	}
	if strings.Contains(q, "supersecret") || strings.Contains(q, "deadbeef") || strings.Contains(q, "mysalt") {
		t.Fatalf("sensitive parameters leaked into sanitized query: %q", q)
	}
	for _, want := range []string{"p=***", "t=***", "s=***", "query=hello", "u=admin"} {
		if !strings.Contains(q, want) {
			t.Fatalf("expected %q in %q", want, q)
		}
	}
}

func TestRingBufferOverflowSubscribeAndEchoMiddleware(t *testing.T) {
	l := New(3, nil)
	ch, unsub := l.Subscribe()
	defer unsub()

	e := echo.New()
	e.Use(l.Middleware())
	e.GET("/rest/ping.view", func(c *echo.Context) error { return c.String(http.StatusOK, "pong") })
	e.GET("/assets/app.js", func(c *echo.Context) error { return c.String(http.StatusOK, "js") })
	e.GET("/api/logs", func(c *echo.Context) error { return c.String(http.StatusOK, "[]") })
	e.GET("/healthz", func(c *echo.Context) error { return c.String(http.StatusOK, "ok") })

	// Skipped routes should not be recorded.
	for _, p := range []string{"/assets/app.js", "/api/logs", "/healthz"} {
		e.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, p, nil))
	}
	if got := l.Recent(10); len(got) != 0 {
		t.Fatalf("expected skipped routes to produce 0 entries, got %d", len(got))
	}

	// Record 4 requests into capacity-3 buffer -> keeps last 3.
	for range 4 {
		req := httptest.NewRequest(http.MethodGet, "/rest/ping.view?u=alice&p=secret&c=Feishin", nil)
		e.ServeHTTP(httptest.NewRecorder(), req)
	}

	recent := l.Recent(10)
	if len(recent) != 3 {
		t.Fatalf("expected 3 buffered entries, got %d", len(recent))
	}
	if recent[0].ID != 2 || recent[2].ID != 4 {
		t.Fatalf("unexpected ring IDs: first=%d last=%d", recent[0].ID, recent[2].ID)
	}
	if recent[2].Client != "Feishin" || recent[2].Status != 200 || recent[2].Bytes != 4 || strings.Contains(recent[2].Query, "secret") {
		t.Fatalf("unexpected logged entry: %+v", recent[2])
	}

	select {
	case ev := <-ch:
		if ev.ID != 1 {
			t.Fatalf("expected first live event ID=1, got %d", ev.ID)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for live subscriber event")
	}

	l.Clear()
	if got := l.Recent(10); len(got) != 0 {
		t.Fatalf("expected empty buffer after Clear, got %d", len(got))
	}
}

func BenchmarkSanitizeQuery(b *testing.B) {
	q := "u=admin&p=supersecret&t=deadbeef&s=mysalt&v=1.16.1&c=museamp&id=1234567890&format=m4a"
	b.ReportAllocs()
	for b.Loop() {
		_, _ = SanitizeQuery(q)
	}
}

func BenchmarkRecord(b *testing.B) {
	l := New(500, nil)
	ch, unsub := l.Subscribe()
	defer unsub()
	go func() {
		for range ch {
		}
	}()
	entry := Entry{
		Method:     http.MethodGet,
		Path:       "/rest/stream.view",
		Query:      "c=museamp&id=12345&p=***",
		Client:     "museamp",
		Status:     http.StatusPartialContent,
		Bytes:      65536,
		DurationMs: 12,
	}
	b.ReportAllocs()
	for b.Loop() {
		l.Record(entry)
	}
}
