// Package netutil provides proxy-aware HTTP transports and clients honoring
// HTTP_PROXY, HTTPS_PROXY, ALL_PROXY, and NO_PROXY (case-insensitive).
package netutil

import (
	"cmp"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/http/httpproxy"
)

var (
	proxyCacheMu  sync.RWMutex
	cachedCfg     httpproxy.Config
	cachedFn      func(*url.URL) (*url.URL, error)
	cachedFnReady bool
)

// ProxyFromEnv resolves the proxy URL for req using HTTP_PROXY, HTTPS_PROXY,
// ALL_PROXY, and NO_PROXY (case-insensitive). Supports http://, https://,
// socks5://, and socks5h:// schemes while respecting NO_PROXY and loopback bypass.
func ProxyFromEnv(req *http.Request) (*url.URL, error) {
	if req == nil || req.URL == nil {
		return nil, nil
	}
	return envProxyFunc()(req.URL)
}

func envProxyConfig() httpproxy.Config {
	cfg := *httpproxy.FromEnvironment()
	all := cmp.Or(strings.TrimSpace(os.Getenv("ALL_PROXY")), strings.TrimSpace(os.Getenv("all_proxy")))
	if all != "" {
		if cfg.HTTPProxy == "" {
			cfg.HTTPProxy = all
		}
		if cfg.HTTPSProxy == "" {
			cfg.HTTPSProxy = all
		}
	}
	return cfg
}

// envProxyFunc caches the compiled proxy matcher while still observing runtime
// environment changes (e.g. t.Setenv in tests).
func envProxyFunc() func(*url.URL) (*url.URL, error) {
	cfg := envProxyConfig()
	proxyCacheMu.RLock()
	if cachedFnReady && cachedCfg == cfg {
		fn := cachedFn
		proxyCacheMu.RUnlock()
		return fn
	}
	proxyCacheMu.RUnlock()

	fn := cfg.ProxyFunc()
	proxyCacheMu.Lock()
	cachedCfg = cfg
	cachedFn = fn
	cachedFnReady = true
	proxyCacheMu.Unlock()
	return fn
}

// NewTransport returns an HTTP transport configured with ProxyFromEnv,
// HTTP/2, high per-host connection reuse for media/cover CDNs, and sane timeouts.
func NewTransport() *http.Transport {
	return &http.Transport{
		Proxy: ProxyFromEnv,
		DialContext: (&net.Dialer{
			Timeout:   15 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          128,
		MaxIdleConnsPerHost:   32,
		MaxConnsPerHost:       64,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	}
}

// NewClient returns an HTTP client backed by NewTransport with the given timeout.
func NewClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Transport: NewTransport(),
		Timeout:   timeout,
	}
}

// ProxySummary returns a credential-stripped summary of active proxy environment
// variables (e.g. "http://127.0.0.1:7890"), or "" when no proxy is configured.
func ProxySummary() string {
	cfg := envProxyConfig()
	raw := cmp.Or(cfg.HTTPSProxy, cfg.HTTPProxy)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "configured"
	}
	if u.Scheme == "" && u.Host == "" {
		if u2, err2 := url.Parse("http://" + raw); err2 == nil {
			u = u2
		}
	}
	u.User = nil
	u.Path = ""
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}
