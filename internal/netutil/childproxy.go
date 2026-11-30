package netutil

import (
	"bufio"
	"cmp"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/http/httpproxy"
	"golang.org/x/net/proxy"
)

var (
	bridgeMu   sync.Mutex
	bridgeAddr string
)

// ChildProxyEnv returns a normalized copy of baseEnv so spawned tools—especially
// FFmpeg, which only honors lowercase http_proxy/no_proxy and cannot speak SOCKS5—
// follow GoSonic's proxy settings. Returns nil when no proxy is configured.
func ChildProxyEnv(baseEnv []string) []string {
	cfg := envProxyConfig()
	if cfg.HTTPProxy == "" && cfg.HTTPSProxy == "" {
		return nil
	}

	proxyURL, direct := directChildProxyURL(cfg)
	stripAllProxy := false
	if !direct {
		addr, err := ensureLocalProxyBridge()
		if err != nil {
			return nil
		}
		proxyURL = addr
		stripAllProxy = true
	}

	noProxy := ensureLoopbackNoProxy(cfg.NoProxy)
	out := make([]string, 0, len(baseEnv)+6)
	for _, entry := range baseEnv {
		k, _, ok := strings.Cut(entry, "=")
		if !ok {
			out = append(out, entry)
			continue
		}
		switch strings.ToLower(k) {
		case "http_proxy", "https_proxy", "no_proxy":
			continue
		case "all_proxy":
			if stripAllProxy {
				continue
			}
		}
		out = append(out, entry)
	}

	return append(out,
		"http_proxy="+proxyURL,
		"HTTP_PROXY="+proxyURL,
		"https_proxy="+proxyURL,
		"HTTPS_PROXY="+proxyURL,
		"no_proxy="+noProxy,
		"NO_PROXY="+noProxy,
	)
}

// directChildProxyURL reports whether the configured proxy can be passed directly
// to FFmpeg without a local HTTP CONNECT bridge.
func directChildProxyURL(cfg httpproxy.Config) (string, bool) {
	if cfg.HTTPProxy == "" || cfg.HTTPProxy != cfg.HTTPSProxy {
		return "", false
	}
	raw := cfg.HTTPProxy
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", false
	}
	// FFmpeg ignores non-HTTP schemes (e.g. socks5) and omits Proxy-Authorization on initial CONNECT.
	if !strings.EqualFold(u.Scheme, "http") || u.User != nil {
		return "", false
	}
	u.Scheme = "http"
	return u.String(), true
}

func ensureLoopbackNoProxy(existing string) string {
	var parts []string
	var hasLocalhost, hasLoopback bool
	for _, item := range strings.Split(existing, ",") {
		v := strings.TrimSpace(item)
		if v == "" {
			continue
		}
		parts = append(parts, v)
		if strings.EqualFold(v, "localhost") {
			hasLocalhost = true
		}
		if v == "127.0.0.1" {
			hasLoopback = true
		}
	}
	if !hasLocalhost {
		parts = append(parts, "localhost")
	}
	if !hasLoopback {
		parts = append(parts, "127.0.0.1")
	}
	return strings.Join(parts, ",")
}

func ensureLocalProxyBridge() (string, error) {
	bridgeMu.Lock()
	defer bridgeMu.Unlock()
	if bridgeAddr != "" {
		return bridgeAddr, nil
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	srv := &http.Server{
		Handler:           newLocalProxyHandler(),
		ReadHeaderTimeout: 30 * time.Second,
	}
	go func() { _ = srv.Serve(ln) }()

	bridgeAddr = "http://" + ln.Addr().String()
	return bridgeAddr, nil
}

type localProxyHandler struct {
	transport *http.Transport
	dialer    *net.Dialer
}

func newLocalProxyHandler() *localProxyHandler {
	return &localProxyHandler{
		transport: NewTransport(),
		dialer: &net.Dialer{
			Timeout:   15 * time.Second,
			KeepAlive: 30 * time.Second,
		},
	}
}

func (h *localProxyHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodConnect {
		h.handleConnect(w, r)
		return
	}
	h.handleHTTP(w, r)
}

func (h *localProxyHandler) handleConnect(w http.ResponseWriter, r *http.Request) {
	target := connectTarget(r)
	if target == "" {
		http.Error(w, "missing CONNECT target", http.StatusBadRequest)
		return
	}
	upstream, err := h.dialViaEnvProxy(r.Context(), target)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer upstream.Close()

	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "hijacking unsupported", http.StatusInternalServerError)
		return
	}
	clientConn, clientBuf, err := hj.Hijack()
	if err != nil {
		return
	}
	defer clientConn.Close()

	if _, err := io.WriteString(clientConn, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}

	var clientReader io.Reader = clientConn
	if clientBuf != nil && clientBuf.Reader.Buffered() > 0 {
		clientReader = io.MultiReader(io.LimitReader(clientBuf.Reader, int64(clientBuf.Reader.Buffered())), clientConn)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(upstream, clientReader)
		closeWrite(upstream)
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(clientConn, upstream)
		closeWrite(clientConn)
	}()
	wg.Wait()
}

// connectTarget extracts host:port from a CONNECT request.
// FFmpeg sets the Host header to the proxy address rather than the tunnel target,
// so r.URL.Host / r.RequestURI must take precedence over r.Host.
func connectTarget(r *http.Request) string {
	target := cmp.Or(strings.TrimSpace(r.URL.Host), strings.TrimSpace(r.RequestURI), strings.TrimSpace(r.Host))
	if target == "" {
		return ""
	}
	if _, _, err := net.SplitHostPort(target); err != nil {
		target = net.JoinHostPort(target, "443")
	}
	return target
}

func (h *localProxyHandler) dialViaEnvProxy(ctx context.Context, target string) (net.Conn, error) {
	proxyURL, err := ProxyFromEnv(&http.Request{URL: &url.URL{Scheme: "https", Host: target}})
	if err != nil {
		return nil, err
	}
	if proxyURL == nil {
		return h.dialer.DialContext(ctx, "tcp", target)
	}

	switch strings.ToLower(proxyURL.Scheme) {
	case "socks5", "socks5h":
		d, err := proxy.FromURL(proxyURL, h.dialer)
		if err != nil {
			return nil, err
		}
		if cd, ok := d.(proxy.ContextDialer); ok {
			return cd.DialContext(ctx, "tcp", target)
		}
		return d.Dial("tcp", target)
	case "http", "https":
		return h.dialViaHTTPProxy(ctx, proxyURL, target)
	default:
		return nil, fmt.Errorf("unsupported proxy scheme %q", proxyURL.Scheme)
	}
}

func (h *localProxyHandler) dialViaHTTPProxy(ctx context.Context, proxyURL *url.URL, target string) (net.Conn, error) {
	proxyAddr := proxyURL.Host
	if _, _, err := net.SplitHostPort(proxyAddr); err != nil {
		port := "80"
		if strings.EqualFold(proxyURL.Scheme, "https") {
			port = "443"
		}
		proxyAddr = net.JoinHostPort(proxyAddr, port)
	}

	conn, err := h.dialer.DialContext(ctx, "tcp", proxyAddr)
	if err != nil {
		return nil, err
	}
	if strings.EqualFold(proxyURL.Scheme, "https") {
		tlsConn := tls.Client(conn, &tls.Config{ServerName: proxyURL.Hostname()})
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			conn.Close()
			return nil, err
		}
		conn = tlsConn
	}

	var reqBuf strings.Builder
	fmt.Fprintf(&reqBuf, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n", target, target)
	if proxyURL.User != nil {
		pass, _ := proxyURL.User.Password()
		creds := base64.StdEncoding.EncodeToString([]byte(proxyURL.User.Username() + ":" + pass))
		fmt.Fprintf(&reqBuf, "Proxy-Authorization: Basic %s\r\n", creds)
	}
	reqBuf.WriteString("\r\n")

	dl := time.Now().Add(15 * time.Second)
	if ctxDL, ok := ctx.Deadline(); ok && ctxDL.Before(dl) {
		dl = ctxDL
	}
	_ = conn.SetDeadline(dl)
	if _, err := io.WriteString(conn, reqBuf.String()); err != nil {
		conn.Close()
		return nil, err
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		conn.Close()
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		conn.Close()
		return nil, fmt.Errorf("upstream proxy CONNECT %s returned %s", target, resp.Status)
	}
	if br.Buffered() > 0 {
		return &bufferedConn{Conn: conn, r: io.MultiReader(io.LimitReader(br, int64(br.Buffered())), conn)}, nil
	}
	return conn, nil
}

func (h *localProxyHandler) handleHTTP(w http.ResponseWriter, r *http.Request) {
	outReq := r.Clone(r.Context())
	outReq.RequestURI = ""
	if outReq.URL.Scheme == "" {
		outReq.URL.Scheme = "http"
	}
	if outReq.URL.Host == "" {
		outReq.URL.Host = r.Host
	}
	if outReq.URL.Host == "" {
		http.Error(w, "missing target host", http.StatusBadRequest)
		return
	}
	stripHopByHopHeaders(outReq.Header)

	resp, err := h.transport.RoundTrip(outReq)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return
		}
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	stripHopByHopHeaders(resp.Header)
	for k, vals := range resp.Header {
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func stripHopByHopHeaders(h http.Header) {
	for _, connVal := range h.Values("Connection") {
		for _, field := range strings.Split(connVal, ",") {
			if f := strings.TrimSpace(field); f != "" {
				h.Del(f)
			}
		}
	}
	for _, k := range []string{
		"Connection",
		"Keep-Alive",
		"Proxy-Authenticate",
		"Proxy-Authorization",
		"Proxy-Connection",
		"Te",
		"Trailer",
		"Transfer-Encoding",
		"Upgrade",
	} {
		h.Del(k)
	}
}

type bufferedConn struct {
	net.Conn
	r io.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.r.Read(p) }

func closeWrite(c net.Conn) {
	type halfCloser interface{ CloseWrite() error }
	if hc, ok := c.(halfCloser); ok {
		_ = hc.CloseWrite()
		return
	}
	_ = c.Close()
}
