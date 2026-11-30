package netutil

import (
	"bufio"
	"encoding/base64"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func clearProxyEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy", "NO_PROXY", "no_proxy"} {
		t.Setenv(k, "")
	}
}

func envMap(env []string) map[string]string {
	m := make(map[string]string, len(env))
	for _, e := range env {
		if k, v, ok := strings.Cut(e, "="); ok {
			m[k] = v
		}
	}
	return m
}

func TestChildProxyEnvNormalization(t *testing.T) {
	clearProxyEnv(t)
	if got := ChildProxyEnv([]string{"PATH=/usr/bin"}); got != nil {
		t.Fatalf("expected nil when no proxy configured, got %v", got)
	}

	// Matching uppercase HTTP_PROXY & HTTPS_PROXY take fast path and set lowercase http_proxy/no_proxy.
	clearProxyEnv(t)
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:7890")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:7890")
	t.Setenv("NO_PROXY", "internal.local")
	got := envMap(ChildProxyEnv([]string{"PATH=/usr/bin", "HTTP_PROXY=http://127.0.0.1:7890", "HTTPS_PROXY=http://127.0.0.1:7890", "NO_PROXY=internal.local"}))
	if got["http_proxy"] != "http://127.0.0.1:7890" {
		t.Fatalf("expected lowercase http_proxy, got %q", got["http_proxy"])
	}
	if !strings.Contains(got["no_proxy"], "internal.local") || !strings.Contains(got["no_proxy"], "127.0.0.1") || !strings.Contains(got["no_proxy"], "localhost") {
		t.Fatalf("expected merged loopback no_proxy, got %q", got["no_proxy"])
	}

	// Scheme-less ALL_PROXY host:port gets normalized with http:// on the fast path.
	clearProxyEnv(t)
	t.Setenv("ALL_PROXY", "127.0.0.1:7890")
	got = envMap(ChildProxyEnv([]string{"PATH=/usr/bin"}))
	if got["http_proxy"] != "http://127.0.0.1:7890" {
		t.Fatalf("expected http:// prefix, got %q", got["http_proxy"])
	}

	// HTTPS_PROXY alone uses local bridge so plain HTTP traffic is not misrouted through it.
	clearProxyEnv(t)
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:7890")
	got = envMap(ChildProxyEnv([]string{"PATH=/usr/bin", "HTTPS_PROXY=http://127.0.0.1:7890"}))
	if !strings.HasPrefix(got["http_proxy"], "http://127.0.0.1:") || got["http_proxy"] == "http://127.0.0.1:7890" {
		t.Fatalf("expected local bridge for asymmetric HTTPS_PROXY, got %q", got["http_proxy"])
	}

	// SOCKS5 proxy uses local HTTP bridge and strips ALL_PROXY for child process.
	clearProxyEnv(t)
	t.Setenv("ALL_PROXY", "socks5://127.0.0.1:1080")
	got = envMap(ChildProxyEnv([]string{"PATH=/usr/bin", "ALL_PROXY=socks5://127.0.0.1:1080"}))
	if !strings.HasPrefix(got["http_proxy"], "http://127.0.0.1:") || got["http_proxy"] == "http://127.0.0.1:1080" {
		t.Fatalf("expected local bridge http_proxy for socks5, got %q", got["http_proxy"])
	}
	if _, exists := got["ALL_PROXY"]; exists {
		t.Fatalf("expected ALL_PROXY stripped when bridged, got %q", got["ALL_PROXY"])
	}

	// Authenticated proxy uses local bridge and does not leak credentials to child env.
	clearProxyEnv(t)
	t.Setenv("HTTPS_PROXY", "http://alice:secret@127.0.0.1:7890")
	got = envMap(ChildProxyEnv([]string{"PATH=/usr/bin", "HTTPS_PROXY=http://alice:secret@127.0.0.1:7890"}))
	if strings.Contains(got["http_proxy"], "secret") || !strings.HasPrefix(got["http_proxy"], "http://127.0.0.1:") {
		t.Fatalf("expected credential-free local bridge, got %q", got["http_proxy"])
	}
}

func TestLocalProxyBridgeConnectAuthAndFFmpegHostHeader(t *testing.T) {
	clearProxyEnv(t)

	// Echo TCP target.
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echoLn.Close()
	go func() {
		for {
			c, err := echoLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()

	// Mock upstream HTTP CONNECT proxy verifying Basic Auth.
	wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("alice:s@cret"))
	var gotAuth atomic.Value
	var gotTarget atomic.Value
	upProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			http.Error(w, "only CONNECT", http.StatusMethodNotAllowed)
			return
		}
		gotAuth.Store(r.Header.Get("Proxy-Authorization"))
		gotTarget.Store(r.Host)
		if r.Header.Get("Proxy-Authorization") != wantAuth {
			http.Error(w, "unauthorized", http.StatusProxyAuthRequired)
			return
		}
		dst, err := net.DialTimeout("tcp", echoLn.Addr().String(), 2*time.Second)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer dst.Close()
		hj := w.(http.Hijacker)
		cc, _, err := hj.Hijack()
		if err != nil {
			return
		}
		defer cc.Close()
		_, _ = io.WriteString(cc, "HTTP/1.1 200 Connection Established\r\n\r\n")
		go io.Copy(dst, cc)
		_, _ = io.Copy(cc, dst)
	}))
	defer upProxy.Close()

	upURL, _ := url.Parse(upProxy.URL)
	t.Setenv("HTTPS_PROXY", "http://alice:s%40cret@"+upURL.Host)

	bridgeURLStr, err := ensureLocalProxyBridge()
	if err != nil {
		t.Fatal(err)
	}
	bridgeURL, _ := url.Parse(bridgeURLStr)

	// Send an FFmpeg-style CONNECT where Host header is the proxy address rather than the tunnel target.
	conn, err := net.DialTimeout("tcp", bridgeURL.Host, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

	rawReq := "CONNECT music.example.invalid:443 HTTP/1.1\r\nHost: " + bridgeURL.Host + "\r\nConnection: close\r\n\r\n"
	if _, err := io.WriteString(conn, rawReq); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatalf("read bridge CONNECT response: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from bridge, got %s", resp.Status)
	}
	if gotTarget.Load() != "music.example.invalid:443" {
		t.Fatalf("expected upstream CONNECT target music.example.invalid:443, got %v", gotTarget.Load())
	}
	if gotAuth.Load() != wantAuth {
		t.Fatalf("expected Basic auth %q, got %v", wantAuth, gotAuth.Load())
	}

	// Verify bidirectional tunnel data.
	if _, err := io.WriteString(conn, "ping-gosonic"); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, len("ping-gosonic"))
	if _, err := io.ReadFull(br, buf); err != nil {
		t.Fatalf("read echoed payload: %v", err)
	}
	if string(buf) != "ping-gosonic" {
		t.Fatalf("unexpected echoed payload %q", string(buf))
	}
}

func startMockSOCKS5(t *testing.T, targetDialAddr string) (addr string, lastTarget *atomic.Value) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	var targetVal atomic.Value
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
				// Greeting: VER NMETHODS METHODS...
				hdr := make([]byte, 2)
				if _, err := io.ReadFull(conn, hdr); err != nil || hdr[0] != 5 {
					return
				}
				methods := make([]byte, hdr[1])
				if _, err := io.ReadFull(conn, methods); err != nil {
					return
				}
				_, _ = conn.Write([]byte{5, 0}) // No auth

				// Request: VER CMD RSV ATYP DST.ADDR DST.PORT
				req := make([]byte, 4)
				if _, err := io.ReadFull(conn, req); err != nil || req[0] != 5 || req[1] != 1 {
					return
				}
				var host string
				switch req[3] {
				case 1: // IPv4
					ip := make([]byte, 4)
					if _, err := io.ReadFull(conn, ip); err != nil {
						return
					}
					host = net.IP(ip).String()
				case 3: // Domain
					var n [1]byte
					if _, err := io.ReadFull(conn, n[:]); err != nil {
						return
					}
					dom := make([]byte, n[0])
					if _, err := io.ReadFull(conn, dom); err != nil {
						return
					}
					host = string(dom)
				default:
					return
				}
				var portBuf [2]byte
				if _, err := io.ReadFull(conn, portBuf[:]); err != nil {
					return
				}
				port := binary.BigEndian.Uint16(portBuf[:])
				targetVal.Store(net.JoinHostPort(host, strconv.Itoa(int(port))))

				if targetDialAddr == "" {
					// Reply general failure after recording target.
					_, _ = conn.Write([]byte{5, 1, 0, 1, 0, 0, 0, 0, 0, 0})
					return
				}
				dst, err := net.DialTimeout("tcp", targetDialAddr, 2*time.Second)
				if err != nil {
					_, _ = conn.Write([]byte{5, 5, 0, 1, 0, 0, 0, 0, 0, 0})
					return
				}
				defer dst.Close()
				_, _ = conn.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0})
				_ = conn.SetDeadline(time.Time{})
				go io.Copy(dst, conn)
				_, _ = io.Copy(conn, dst)
			}(c)
		}
	}()
	return ln.Addr().String(), &targetVal
}

func TestLocalProxyBridgeRoutesHTTPAndConnectViaSOCKS5(t *testing.T) {
	clearProxyEnv(t)

	httpTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "hello-over-socks5")
	}))
	defer httpTarget.Close()
	targetURL, _ := url.Parse(httpTarget.URL)

	socksAddr, lastTarget := startMockSOCKS5(t, targetURL.Host)
	t.Setenv("ALL_PROXY", "socks5://"+socksAddr)

	bridgeURLStr, err := ensureLocalProxyBridge()
	if err != nil {
		t.Fatal(err)
	}
	bridgeURL, _ := url.Parse(bridgeURLStr)

	// 1. Plain HTTP request forwarded through bridge -> SOCKS5 -> target.
	client := &http.Client{
		Transport: &http.Transport{Proxy: http.ProxyURL(bridgeURL)},
		Timeout:   5 * time.Second,
	}
	resp, err := client.Get("http://audio.example.invalid/track.mp3")
	if err != nil {
		t.Fatalf("HTTP via bridge->SOCKS5 failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "hello-over-socks5" {
		t.Fatalf("unexpected body %q", string(body))
	}
	if lastTarget.Load() != "audio.example.invalid:80" {
		t.Fatalf("expected SOCKS5 target audio.example.invalid:80, got %v", lastTarget.Load())
	}

	// 2. CONNECT tunnel forwarded through bridge -> SOCKS5.
	conn, err := net.DialTimeout("tcp", bridgeURL.Host, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = io.WriteString(conn, "CONNECT video.example.invalid:443 HTTP/1.1\r\nHost: "+bridgeURL.Host+"\r\n\r\n")
	br := bufio.NewReader(conn)
	cResp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil || cResp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT via bridge->SOCKS5 failed: resp=%v err=%v", cResp, err)
	}
	if lastTarget.Load() != "video.example.invalid:443" {
		t.Fatalf("expected SOCKS5 target video.example.invalid:443, got %v", lastTarget.Load())
	}
}

func TestFFmpegFollowsChildProxyEnv(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}

	// 1. Matching uppercase HTTP_PROXY & HTTPS_PROXY work directly with real ffmpeg (fast path).
	clearProxyEnv(t)
	var httpProxyTarget atomic.Value
	mockHTTPProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect {
			httpProxyTarget.Store(r.URL.Host)
		}
		http.Error(w, "intercepted", http.StatusBadGateway)
	}))
	defer mockHTTPProxy.Close()

	t.Setenv("HTTP_PROXY", mockHTTPProxy.URL)
	t.Setenv("HTTPS_PROXY", mockHTTPProxy.URL)
	cmd := exec.Command(ffmpeg, "-nostdin", "-hide_banner", "-loglevel", "error", "-rw_timeout", "2000000", "-i", "https://yt.example.invalid/videoplayback", "-f", "null", "-")
	cmd.Env = ChildProxyEnv(os.Environ())
	_ = cmd.Run()
	if httpProxyTarget.Load() != "yt.example.invalid:443" {
		t.Fatalf("expected ffmpeg to CONNECT via uppercase HTTP_PROXY/HTTPS_PROXY, got %v", httpProxyTarget.Load())
	}

	// 2. Asymmetric HTTPS_PROXY alone works with real ffmpeg via local HTTP bridge.
	httpProxyTarget.Store("")
	t.Setenv("HTTP_PROXY", "")
	cmdAsym := exec.Command(ffmpeg, "-nostdin", "-hide_banner", "-loglevel", "error", "-rw_timeout", "2000000", "-i", "https://asym.example.invalid/videoplayback", "-f", "null", "-")
	cmdAsym.Env = ChildProxyEnv(os.Environ())
	_ = cmdAsym.Run()
	if httpProxyTarget.Load() != "asym.example.invalid:443" {
		t.Fatalf("expected ffmpeg to CONNECT via bridged HTTPS_PROXY, got %v", httpProxyTarget.Load())
	}

	// 3. ALL_PROXY=socks5://... works with real ffmpeg via local HTTP bridge.
	clearProxyEnv(t)
	socksAddr, socksTarget := startMockSOCKS5(t, "")
	t.Setenv("ALL_PROXY", "socks5://"+socksAddr)
	cmd2 := exec.Command(ffmpeg, "-nostdin", "-hide_banner", "-loglevel", "error", "-rw_timeout", "2000000", "-i", "https://rr4.example.invalid/videoplayback", "-f", "null", "-")
	cmd2.Env = ChildProxyEnv(os.Environ())
	_ = cmd2.Run()
	if socksTarget.Load() != "rr4.example.invalid:443" {
		t.Fatalf("expected ffmpeg to reach SOCKS5 proxy via local bridge, got %v", socksTarget.Load())
	}
}
