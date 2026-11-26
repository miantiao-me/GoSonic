package netutil

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestProxyFromEnvPrecedenceAndNoProxy(t *testing.T) {
	clearEnv := func() {
		for _, k := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy", "NO_PROXY", "no_proxy"} {
			t.Setenv(k, "")
		}
	}

	clearEnv()
	t.Setenv("all_proxy", "socks5://user:pass@127.0.0.1:1080")
	t.Setenv("no_proxy", "internal.local")

	reqHTTPS, _ := http.NewRequest(http.MethodGet, "https://api.github.com/repos", nil)
	got, err := ProxyFromEnv(reqHTTPS)
	if err != nil || got == nil || got.Scheme != "socks5" || got.Host != "127.0.0.1:1080" {
		t.Fatalf("expected all_proxy socks5 fallback, got %v (err=%v)", got, err)
	}

	reqBypass, _ := http.NewRequest(http.MethodGet, "https://internal.local/test", nil)
	if got, err := ProxyFromEnv(reqBypass); err != nil || got != nil {
		t.Fatalf("expected no_proxy bypass, got %v (err=%v)", got, err)
	}

	// Specific HTTPS_PROXY overrides ALL_PROXY.
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:8080")
	if got, err := ProxyFromEnv(reqHTTPS); err != nil || got == nil || got.Host != "127.0.0.1:8080" {
		t.Fatalf("expected HTTPS_PROXY override, got %v (err=%v)", got, err)
	}

	// ProxySummary must strip embedded credentials.
	if sum := ProxySummary(); sum != "http://127.0.0.1:8080" {
		t.Fatalf("unexpected ProxySummary: %q", sum)
	}
	t.Setenv("HTTPS_PROXY", "")
	if sum := ProxySummary(); sum != "socks5://127.0.0.1:1080" || strings.Contains(sum, "pass") {
		t.Fatalf("expected credential-free summary, got %q", sum)
	}
}

func TestNewClientRoutesViaHTTPProxy(t *testing.T) {
	for _, k := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy", "NO_PROXY", "no_proxy"} {
		t.Setenv(k, "")
	}

	var proxiedTarget string
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxiedTarget = r.URL.String()
		_, _ = io.WriteString(w, "via-proxy")
	}))
	defer proxySrv.Close()

	t.Setenv("http_proxy", proxySrv.URL)
	client := NewClient(5 * time.Second)
	resp, err := client.Get("http://example.invalid/music")
	if err != nil {
		t.Fatalf("proxied GET failed: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "via-proxy" {
		t.Fatalf("expected response from proxy, got %q", string(body))
	}
	u, _ := url.Parse(proxiedTarget)
	if u == nil || u.Host != "example.invalid" {
		t.Fatalf("expected proxy to receive target URL, got %q", proxiedTarget)
	}
}
