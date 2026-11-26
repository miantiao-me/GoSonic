package stream

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/golang-lru/v2/simplelru"

	"gosonic/internal/music"
)

const (
	streamCacheSize      = 512
	streamCacheTTL       = 3 * time.Minute
	transcodeCacheMaxNum = 32
	transcodeCacheMaxMB  = 256
)

type cachedStream struct {
	stream    music.Stream
	expiresAt time.Time
}

// streamCache holds short-lived resolved upstream stream URLs so rapid Range
// probes, seeking, and replays avoid repeating JS plugin calls and rate limits.
type streamCache struct {
	mu  sync.Mutex
	lru *simplelru.LRU[string, cachedStream]
}

func newStreamCache() *streamCache {
	c, _ := simplelru.NewLRU[string, cachedStream](streamCacheSize, nil)
	return &streamCache{lru: c}
}

func (c *streamCache) Get(key string) (*music.Stream, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.lru.Get(key)
	if !ok {
		return nil, false
	}
	if time.Now().After(v.expiresAt) {
		c.lru.Remove(key)
		return nil, false
	}
	cp := v.stream
	if v.stream.Headers != nil {
		cp.Headers = maps.Clone(v.stream.Headers)
	}
	return &cp, true
}

func (c *streamCache) Put(key string, st *music.Stream) {
	if st == nil || st.URL == "" {
		return
	}
	cp := *st
	if st.Headers != nil {
		cp.Headers = maps.Clone(st.Headers)
	}
	c.mu.Lock()
	c.lru.Add(key, cachedStream{stream: cp, expiresAt: time.Now().Add(streamCacheTTL)})
	c.mu.Unlock()
}

func (c *streamCache) Delete(key string) {
	c.mu.Lock()
	c.lru.Remove(key)
	c.mu.Unlock()
}

type cachedFile struct {
	path string
	size int64
}

// transcodeCache stores bounded seekable transcoded files on disk so players
// issuing segmented Range requests (e.g. MuseAmp / AVPlayer) transcode each track once.
type transcodeCache struct {
	dir      string
	maxBytes int64

	mu         sync.Mutex
	lru        *simplelru.LRU[string, cachedFile]
	totalBytes int64
}

func newTranscodeCache(cacheDir string) *transcodeCache {
	if cacheDir == "" {
		return nil
	}
	dir := filepath.Join(cacheDir, "transcode")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil
	}
	tc := &transcodeCache{
		dir:      dir,
		maxBytes: transcodeCacheMaxMB << 20,
	}
	tc.lru, _ = simplelru.NewLRU[string, cachedFile](transcodeCacheMaxNum, func(_ string, v cachedFile) {
		tc.totalBytes -= v.size
		_ = os.Remove(v.path)
	})
	tc.loadExisting()
	return tc
}

func (c *transcodeCache) loadExisting() {
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return
	}
	type diskEntry struct {
		key     string
		path    string
		size    int64
		modTime time.Time
	}
	var existing []diskEntry
	for _, de := range entries {
		if de.IsDir() {
			continue
		}
		name := de.Name()
		full := filepath.Join(c.dir, name)
		if strings.HasSuffix(name, ".tmp") {
			_ = os.Remove(full)
			continue
		}
		info, err := de.Info()
		if err != nil || info.Size() <= 0 {
			_ = os.Remove(full)
			continue
		}
		existing = append(existing, diskEntry{key: name, path: full, size: info.Size(), modTime: info.ModTime()})
	}
	// Insert oldest first so LRU evicts oldest files first when over budget.
	slices.SortFunc(existing, func(a, b diskEntry) int { return a.modTime.Compare(b.modTime) })
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, item := range existing {
		c.lru.Add(item.key, cachedFile{path: item.path, size: item.size})
		c.totalBytes += item.size
	}
	c.evictBytesLocked()
}

func (c *transcodeCache) Lookup(key string) (string, bool) {
	if c == nil {
		return "", false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.lru.Get(key)
	if !ok {
		return "", false
	}
	if _, err := os.Stat(v.path); err != nil {
		c.lru.Remove(key)
		return "", false
	}
	return v.path, true
}

func (c *transcodeCache) TempFile(key string) (*os.File, error) {
	if c == nil {
		return os.CreateTemp("", "gosonic-transcode-*-"+key)
	}
	return os.CreateTemp(c.dir, key+".*.tmp")
}

// Commit atomically promotes tmpPath into the LRU cache under key.
func (c *transcodeCache) Commit(key, tmpPath string) (string, error) {
	info, err := os.Stat(tmpPath)
	if err != nil {
		return "", err
	}
	if c == nil {
		return tmpPath, nil
	}
	finalPath := filepath.Join(c.dir, key)
	if err := os.Rename(tmpPath, finalPath); err != nil {
		return "", err
	}
	c.mu.Lock()
	if prev, ok := c.lru.Peek(key); ok {
		c.totalBytes -= prev.size
	}
	c.lru.Add(key, cachedFile{path: finalPath, size: info.Size()})
	c.totalBytes += info.Size()
	c.evictBytesLocked()
	c.mu.Unlock()
	return finalPath, nil
}

func (c *transcodeCache) evictBytesLocked() {
	for c.totalBytes > c.maxBytes && c.lru.Len() > 1 {
		c.lru.RemoveOldest()
	}
}
