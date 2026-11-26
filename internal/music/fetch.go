// Adapted from egoist/mygo-music (AGPL-3.0) on 2026-11-24.
package music

import (
	"errors"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

// Agent is the default User-Agent sent when proxying media or artwork.
const Agent = "GoSonic/1.0 (MyGoMusic-compatible)"

const defaultImageSize = 600

var sizePlaceholder = regexp.MustCompile(`\{size\}|%7[Bb]size%7[Dd]`)

// SizedImage substitutes {size} placeholders in an image URL with px (default 600).
func SizedImage(u string, px int) string {
	if px <= 0 {
		px = defaultImageSize
	}
	if !strings.Contains(u, "size") {
		return u
	}
	return sizePlaceholder.ReplaceAllLiteralString(u, strconv.Itoa(px))
}

// HeadersStay returns a shallow copy of client that strips headers when a redirect
// crosses to a different host (preventing credential leakage to third parties).
func HeadersStay(client *http.Client, host string, headers map[string]string) *http.Client {
	if len(headers) == 0 {
		return client
	}
	host = strings.ToLower(host)
	c := *client
	c.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		if to := strings.ToLower(next.URL.Hostname()); to != host && !strings.HasSuffix(to, "."+host) {
			for k := range headers {
				next.Header.Del(k)
			}
		}
		return nil
	}
	return &c
}

// PathOf extracts the local filesystem path from a file:// URL.
func PathOf(u string) (string, bool) {
	if !strings.HasPrefix(u, "file:") {
		return "", false
	}
	parsed, err := url.Parse(u)
	if err != nil || parsed.Path == "" {
		return "", false
	}
	path := parsed.Path
	if runtime.GOOS == "windows" {
		path = strings.TrimPrefix(path, "/")
	}
	return filepath.FromSlash(path), true
}
