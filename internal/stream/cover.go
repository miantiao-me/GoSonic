package stream

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gosonic/internal/fsutil"
	"gosonic/internal/music"
	"gosonic/internal/plugin"
)

// ServeCoverArt fetches (with singleflight deduplication, ETag/304, and disk caching) and serves artwork.
func (p *Proxy) ServeCoverArt(w http.ResponseWriter, r *http.Request, mp *plugin.ManagedPlugin, imageURL string, size int) error {
	if imageURL == "" {
		return os.ErrNotExist
	}
	resolved := music.SizedImage(imageURL, bucketCoverSize(size))

	if path, isFile := music.PathOf(resolved); isFile {
		return serveCoverFile(w, r, path, "")
	}

	cacheKey := p.coverKey(mp, resolved)
	etag := `"` + cacheKey + `"`
	if matchETag(r.Header.Get("If-None-Match"), etag) {
		w.Header().Set("ETag", etag)
		w.Header().Set("Cache-Control", "public, max-age=604800")
		w.WriteHeader(http.StatusNotModified)
		return nil
	}

	cachePath := p.coverCachePath(cacheKey)
	if cachePath != "" {
		if err := serveCoverFile(w, r, cachePath, etag); err == nil {
			return nil
		}
	}

	val, err, _ := p.coverGroup.Do(cacheKey, func() (any, error) {
		if cachePath != "" {
			if b, err := os.ReadFile(cachePath); err == nil && len(b) > 0 {
				return b, nil
			}
		}
		b, err := p.fetchCover(context.Background(), mp, resolved)
		if err != nil {
			return nil, err
		}
		if cachePath != "" {
			_ = fsutil.WriteFileAtomic(cachePath, b, 0o600)
		}
		return b, nil
	})
	if err != nil {
		return err
	}
	writeCoverBytes(w, val.([]byte), etag)
	return nil
}

func (p *Proxy) fetchCover(ctx context.Context, mp *plugin.ManagedPlugin, resolved string) ([]byte, error) {
	u, err := url.Parse(resolved)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("unsupported cover url")
	}
	var headers map[string]string
	if mp != nil {
		headers = mp.Plugin.HeadersFor(u, plugin.KindImage)
	}
	upReq, err := p.newUpstreamRequest(ctx, http.MethodGet, resolved, headers)
	if err != nil {
		return nil, err
	}
	resp, err := music.HeadersStay(p.coverClient, u.Hostname(), headers).Do(upReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("cover fetch returned %s", resp.Status)
	}
	const maxCoverSize = 16 << 20
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxCoverSize))
	if err != nil {
		return nil, err
	}
	if len(b) == 0 {
		return nil, os.ErrNotExist
	}
	return b, nil
}

func (p *Proxy) coverKey(mp *plugin.ManagedPlugin, resolvedURL string) string {
	pid := "ext"
	if mp != nil {
		pid = mp.Plugin.Manifest().ID
	}
	sum := sha256.Sum256([]byte(pid + "\x00" + resolvedURL))
	return hex.EncodeToString(sum[:16])
}

func (p *Proxy) coverCachePath(key string) string {
	if p.cacheDir == "" {
		return ""
	}
	return filepath.Join(p.cacheDir, "covers", key[:2], key)
}

func serveCoverFile(w http.ResponseWriter, r *http.Request, path, etag string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() == 0 {
		return os.ErrNotExist
	}
	var sniff [512]byte
	n, _ := f.Read(sniff[:])
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if etag != "" {
		w.Header().Set("ETag", etag)
	}
	w.Header().Set("Content-Type", http.DetectContentType(sniff[:n]))
	w.Header().Set("Cache-Control", "public, max-age=604800")
	http.ServeContent(w, r, filepath.Base(path), info.ModTime(), f)
	return nil
}

func writeCoverBytes(w http.ResponseWriter, b []byte, etag string) {
	if etag != "" {
		w.Header().Set("ETag", etag)
	}
	w.Header().Set("Content-Type", http.DetectContentType(b))
	w.Header().Set("Cache-Control", "public, max-age=604800")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(b)
}

func matchETag(header, etag string) bool {
	if header == "" || etag == "" {
		return false
	}
	for part := range strings.SplitSeq(header, ",") {
		tag := strings.TrimPrefix(strings.TrimSpace(part), "W/")
		if tag == "*" || tag == etag {
			return true
		}
	}
	return false
}

func bucketCoverSize(size int) int {
	switch {
	case size <= 0:
		return 600
	case size <= 300:
		return 300
	case size <= 600:
		return 600
	default:
		return 1000
	}
}
