package catalog

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/golang-lru/v2/simplelru"

	"gosonic/internal/music"
)

// NumericID returns a stable, deterministic pure-digit alias for compositeID,
// persisting the reverse lookup so clients requiring numeric IDs (such as MuseAmp)
// keep working seamlessly across restarts.
func (s *Store) NumericID(compositeID string) string {
	if compositeID == "" || IsNumericID(compositeID) {
		return compositeID
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if num, ok := s.toNum.Get(compositeID); ok {
		s.fromNum.Get(num)
		return num
	}

	val := deriveNumericID(compositeID)
	for {
		cand := strconv.FormatUint(val, 10)
		existing, taken := s.fromNum.Peek(cand)
		if !taken || existing == compositeID {
			s.toNum.Add(compositeID, cand)
			s.fromNum.Add(cand, compositeID)
			s.dirty = true
			return cand
		}
		val++
	}
}

// ResolveNumericID maps a numeric alias back to its composite ID; non-numeric or unknown IDs pass through unchanged.
func (s *Store) ResolveNumericID(id string) string {
	if !IsNumericID(id) {
		return id
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.resolveLocked(id)
}

func (s *Store) resolveLocked(id string) string {
	if !IsNumericID(id) {
		return id
	}
	if cid, ok := s.fromNum.Get(id); ok {
		s.toNum.Get(cid)
		return cid
	}
	return id
}

// GetCover, GetTrack, GetAlbum, GetArtist, and GetPlaylist transparently resolve numeric ID aliases.
func (s *Store) GetCover(id string) (CoverRef, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.covers.Get(s.resolveLocked(id))
}

func (s *Store) GetTrack(id string) (TrackEntry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tracks.Get(s.resolveLocked(id))
}

func (s *Store) GetAlbum(id string) (AlbumEntry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.albums.Get(s.resolveLocked(id))
}

func (s *Store) GetArtist(id string) (ArtistEntry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.artists.Get(s.resolveLocked(id))
}

func (s *Store) GetPlaylist(id string) (PlaylistEntry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.playlists.Get(s.resolveLocked(id))
}

// ListTracks returns most recently used tracks (optionally restricted to allowed plugin IDs).
func (s *Store) ListTracks(allowed map[string]bool, limit int) []TrackEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return recentValues(s.tracks, limit, func(e TrackEntry) bool { return allowed == nil || allowed[e.PluginID] })
}

// ListAlbums returns most recently used albums (optionally restricted to allowed plugin IDs).
func (s *Store) ListAlbums(allowed map[string]bool, limit int) []AlbumEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return recentValues(s.albums, limit, func(e AlbumEntry) bool { return allowed == nil || allowed[e.PluginID] })
}

// ListArtists returns cached artists sorted alphabetically by name (optionally restricted to allowed plugin IDs).
func (s *Store) ListArtists(allowed map[string]bool, limit int) []ArtistEntry {
	s.mu.Lock()
	out := recentValues(s.artists, 0, func(e ArtistEntry) bool { return allowed == nil || allowed[e.PluginID] })
	s.mu.Unlock()
	slices.SortFunc(out, func(a, b ArtistEntry) int {
		return strings.Compare(strings.ToLower(a.Artist.Name), strings.ToLower(b.Artist.Name))
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// FindTrackByArtistTitle does a best-effort match in the cache for legacy getLyrics.
func (s *Store) FindTrackByArtistTitle(artist, title string) (TrackEntry, bool) {
	artist = strings.ToLower(strings.TrimSpace(artist))
	title = strings.TrimSpace(title)
	if title == "" {
		return TrackEntry{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var fallback TrackEntry
	hasFallback := false
	for _, k := range s.tracks.Keys() {
		e, ok := s.tracks.Peek(k)
		if !ok || !strings.EqualFold(strings.TrimSpace(e.Track.Name), title) {
			continue
		}
		if artist == "" || strings.Contains(strings.ToLower(e.Track.ArtistNames()), artist) {
			return e, true
		}
		if !hasFallback {
			fallback, hasFallback = e, true
		}
	}
	return fallback, hasFallback
}

func (s *Store) Stats() (tracks, albums, artists int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tracks.Len(), s.albums.Len(), s.artists.Len()
}

func recentValues[V any](c *simplelru.LRU[string, V], limit int, match func(V) bool) []V {
	keys := c.Keys()
	out := make([]V, 0, min(len(keys), max(limit, 16)))
	for i := len(keys) - 1; i >= 0; i-- {
		v, ok := c.Peek(keys[i])
		if !ok || !match(v) {
			continue
		}
		out = append(out, v)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}

func mergeAlbum(old, cur music.Album) music.Album {
	cur.ID = cmp.Or(cur.ID, old.ID)
	cur.Name = cmp.Or(cur.Name, old.Name)
	cur.ImageURL = cmp.Or(cur.ImageURL, old.ImageURL)
	cur.Released = cmp.Or(cur.Released, old.Released)
	if len(cur.Artists) == 0 {
		cur.Artists = old.Artists
	}
	cur.Saved = cur.Saved || old.Saved
	return cur
}

func mergeArtist(old, cur music.Artist) music.Artist {
	cur.ID = cmp.Or(cur.ID, old.ID)
	cur.Name = cmp.Or(cur.Name, old.Name)
	cur.ImageURL = cmp.Or(cur.ImageURL, old.ImageURL)
	cur.Following = cur.Following || old.Following
	return cur
}
