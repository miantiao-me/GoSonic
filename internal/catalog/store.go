package catalog

import (
	"cmp"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/golang-lru/v2/simplelru"

	"gosonic/internal/fsutil"
	"gosonic/internal/music"
)

const (
	maxTracks     = 20000
	maxAlbums     = 5000
	maxArtists    = 5000
	maxPlaylists  = 2000
	maxCovers     = 30000
	maxNumericIDs = 100000
)

type CoverRef struct {
	PluginID string `json:"pluginId"`
	URL      string `json:"url"`
}

type TrackEntry struct {
	PluginID  string      `json:"pluginId"`
	Track     music.Track `json:"track"`
	StreamExt string      `json:"streamExt,omitempty"`
	BitRate   int         `json:"bitRate,omitempty"` // kbps
	Size      int64       `json:"size,omitempty"`
}

type AlbumEntry struct {
	PluginID string      `json:"pluginId"`
	Album    music.Album `json:"album"`
}

type ArtistEntry struct {
	PluginID string       `json:"pluginId"`
	Artist   music.Artist `json:"artist"`
}

type PlaylistEntry struct {
	PluginID string         `json:"pluginId"`
	Playlist music.Playlist `json:"playlist"`
}

type snapshot struct {
	Tracks     map[string]TrackEntry    `json:"tracks"`
	Albums     map[string]AlbumEntry    `json:"albums"`
	Artists    map[string]ArtistEntry   `json:"artists"`
	Playlists  map[string]PlaylistEntry `json:"playlists"`
	Covers     map[string]CoverRef      `json:"covers"`
	NumericIDs map[string]string        `json:"numericIds,omitempty"`
}

// Store is a thread-safe, LRU-bounded, disk-backed metadata and cover cache.
type Store struct {
	path string

	mu        sync.Mutex
	tracks    *simplelru.LRU[string, TrackEntry]
	albums    *simplelru.LRU[string, AlbumEntry]
	artists   *simplelru.LRU[string, ArtistEntry]
	playlists *simplelru.LRU[string, PlaylistEntry]
	covers    *simplelru.LRU[string, CoverRef]
	toNum     *simplelru.LRU[string, string]
	fromNum   *simplelru.LRU[string, string]
	dirty     bool

	stopCh chan struct{}
	doneCh chan struct{}
}

func mustLRU[V any](size int) *simplelru.LRU[string, V] {
	c, err := simplelru.NewLRU[string, V](size, nil)
	if err != nil {
		panic(err)
	}
	return c
}

// Open loads any existing catalog snapshot from path and starts background flushing.
func Open(path string) *Store {
	s := &Store{
		path:      path,
		tracks:    mustLRU[TrackEntry](maxTracks),
		albums:    mustLRU[AlbumEntry](maxAlbums),
		artists:   mustLRU[ArtistEntry](maxArtists),
		playlists: mustLRU[PlaylistEntry](maxPlaylists),
		covers:    mustLRU[CoverRef](maxCovers),
		toNum:     mustLRU[string](maxNumericIDs),
		fromNum:   mustLRU[string](maxNumericIDs),
		stopCh:    make(chan struct{}),
		doneCh:    make(chan struct{}),
	}
	if path != "" {
		var snap snapshot
		if fsutil.ReadJSON(path, &snap) {
			loadLRU(s.tracks, snap.Tracks)
			loadLRU(s.albums, snap.Albums)
			loadLRU(s.artists, snap.Artists)
			loadLRU(s.playlists, snap.Playlists)
			loadLRU(s.covers, snap.Covers)
			for num, cid := range snap.NumericIDs {
				if IsNumericID(num) && cid != "" {
					s.fromNum.Add(num, cid)
					s.toNum.Add(cid, num)
				}
			}
		}
	}
	go s.flushLoop()
	return s
}

func (s *Store) flushLoop() {
	defer close(s.doneCh)
	if s.path == "" {
		<-s.stopCh
		return
	}
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			_ = s.Flush()
		case <-s.stopCh:
			_ = s.Flush()
			return
		}
	}
}

func (s *Store) Close() error {
	select {
	case <-s.stopCh:
	default:
		close(s.stopCh)
	}
	<-s.doneCh
	return s.Flush()
}

func (s *Store) Flush() error {
	if s.path == "" {
		return nil
	}
	s.mu.Lock()
	if !s.dirty {
		s.mu.Unlock()
		return nil
	}
	snap := snapshot{
		Tracks:     dumpLRU(s.tracks),
		Albums:     dumpLRU(s.albums),
		Artists:    dumpLRU(s.artists),
		Playlists:  dumpLRU(s.playlists),
		Covers:     dumpLRU(s.covers),
		NumericIDs: dumpLRU(s.fromNum),
	}
	s.dirty = false
	s.mu.Unlock()
	return fsutil.WriteJSONAtomic(s.path, snap, false)
}

func (s *Store) RegisterCover(pluginID, imageURL string) string {
	imageURL = strings.TrimSpace(imageURL)
	if imageURL == "" {
		return ""
	}
	cid := CoverID(pluginID, imageURL)
	s.mu.Lock()
	if cur, ok := s.covers.Get(cid); !ok || cur.URL != imageURL {
		s.covers.Add(cid, CoverRef{PluginID: pluginID, URL: imageURL})
		s.dirty = true
	}
	s.mu.Unlock()
	return cid
}

func (s *Store) PutTrack(pluginID string, track music.Track) string {
	if track.ID == "" {
		return ""
	}
	s.mu.Lock()
	cid := s.putTrackLocked(pluginID, track)
	s.mu.Unlock()
	return cid
}

func (s *Store) PutTracks(pluginID string, tracks []music.Track) {
	if len(tracks) == 0 {
		return
	}
	s.mu.Lock()
	for _, tr := range tracks {
		s.putTrackLocked(pluginID, tr)
	}
	s.mu.Unlock()
}

func (s *Store) putTrackLocked(pluginID string, track music.Track) string {
	if track.ID == "" {
		return ""
	}
	track.Source = pluginID
	cid := EncodeID(KindTrack, pluginID, track.ID)
	entry, existed := s.tracks.Peek(cid)
	changed := !existed ||
		entry.PluginID != pluginID ||
		entry.Track.Name != track.Name ||
		entry.Track.Duration != track.Duration ||
		entry.Track.Album.ID != track.Album.ID ||
		entry.Track.Album.ImageURL != track.Album.ImageURL ||
		len(entry.Track.Artists) != len(track.Artists)
	entry.PluginID = pluginID
	entry.Track = track
	s.tracks.Add(cid, entry)
	if changed {
		s.dirty = true
	}
	if s.registerCoverLocked(pluginID, track.Album.ImageURL) {
		s.dirty = true
	}
	if _, dirty := s.putAlbumLocked(pluginID, track.Album); dirty {
		s.dirty = true
	}
	for _, a := range track.Artists {
		if _, dirty := s.putArtistLocked(pluginID, a); dirty {
			s.dirty = true
		}
	}
	return cid
}

func (s *Store) PutTrackStreamHint(pluginID, rawTrackID, ext string, bitRateKbps int, size int64) {
	if rawTrackID == "" {
		return
	}
	cid := EncodeID(KindTrack, pluginID, rawTrackID)
	s.mu.Lock()
	if entry, ok := s.tracks.Peek(cid); ok {
		nextExt := cmp.Or(ext, entry.StreamExt)
		nextBitRate := entry.BitRate
		if bitRateKbps > 0 {
			nextBitRate = bitRateKbps
		}
		nextSize := entry.Size
		if size > 0 {
			nextSize = size
		}
		if nextExt != entry.StreamExt || nextBitRate != entry.BitRate || nextSize != entry.Size {
			entry.StreamExt = nextExt
			entry.BitRate = nextBitRate
			entry.Size = nextSize
			s.tracks.Add(cid, entry)
			s.dirty = true
		}
	}
	s.mu.Unlock()
}

func (s *Store) PutAlbum(pluginID string, album music.Album) string {
	if album.ID == "" {
		return ""
	}
	s.mu.Lock()
	cid, dirty := s.putAlbumLocked(pluginID, album)
	if dirty {
		s.dirty = true
	}
	s.mu.Unlock()
	return cid
}

func (s *Store) PutArtist(pluginID string, artist music.Artist) string {
	if artist.ID == "" {
		return ""
	}
	s.mu.Lock()
	cid, dirty := s.putArtistLocked(pluginID, artist)
	if dirty {
		s.dirty = true
	}
	s.mu.Unlock()
	return cid
}

func (s *Store) PutPlaylist(pluginID string, pl music.Playlist) string {
	if pl.ID == "" {
		return ""
	}
	cid := EncodeID(KindPlaylist, pluginID, pl.ID)
	meta := pl
	meta.Tracks = nil // tracks are indexed individually to keep catalog.json compact
	s.mu.Lock()
	s.playlists.Add(cid, PlaylistEntry{PluginID: pluginID, Playlist: meta})
	s.registerCoverLocked(pluginID, pl.ImageURL)
	s.dirty = true
	s.mu.Unlock()
	if len(pl.Tracks) > 0 {
		s.PutTracks(pluginID, pl.Tracks)
	}
	return cid
}

func (s *Store) PutBrowse(pluginID string, b *music.Browse) {
	if b == nil {
		return
	}
	s.RegisterCover(pluginID, b.ImageURL)
	for _, sec := range b.Sections {
		s.PutTracks(pluginID, sec.Tracks)
		for _, al := range sec.Albums {
			s.PutAlbum(pluginID, al)
		}
		for _, ar := range sec.Artists {
			s.PutArtist(pluginID, ar)
		}
		for _, pl := range sec.Playlists {
			s.PutPlaylist(pluginID, pl)
		}
		for _, sh := range sec.Shows {
			s.RegisterCover(pluginID, sh.ImageURL)
		}
		for _, st := range sec.Stations {
			s.RegisterCover(pluginID, st.ImageURL)
		}
		for _, l := range sec.Links {
			s.RegisterCover(pluginID, l.ImageURL)
		}
	}
}

func (s *Store) putAlbumLocked(pluginID string, album music.Album) (string, bool) {
	if album.ID == "" {
		return "", false
	}
	cid := EncodeID(KindAlbum, pluginID, album.ID)
	prev, existed := s.albums.Peek(cid)
	merged := mergeAlbum(prev.Album, album)
	dirty := !existed ||
		prev.PluginID != pluginID ||
		prev.Album.Name != merged.Name ||
		prev.Album.ImageURL != merged.ImageURL ||
		prev.Album.Released != merged.Released ||
		prev.Album.Saved != merged.Saved ||
		len(prev.Album.Artists) != len(merged.Artists)
	s.albums.Add(cid, AlbumEntry{PluginID: pluginID, Album: merged})
	if s.registerCoverLocked(pluginID, album.ImageURL) {
		dirty = true
	}
	for _, a := range album.Artists {
		if _, d := s.putArtistLocked(pluginID, a); d {
			dirty = true
		}
	}
	return cid, dirty
}

func (s *Store) putArtistLocked(pluginID string, artist music.Artist) (string, bool) {
	if artist.ID == "" {
		return "", false
	}
	cid := EncodeID(KindArtist, pluginID, artist.ID)
	prev, existed := s.artists.Peek(cid)
	merged := mergeArtist(prev.Artist, artist)
	dirty := !existed ||
		prev.PluginID != pluginID ||
		prev.Artist.Name != merged.Name ||
		prev.Artist.ImageURL != merged.ImageURL ||
		prev.Artist.Following != merged.Following
	s.artists.Add(cid, ArtistEntry{PluginID: pluginID, Artist: merged})
	if s.registerCoverLocked(pluginID, artist.ImageURL) {
		dirty = true
	}
	return cid, dirty
}

func (s *Store) registerCoverLocked(pluginID, imageURL string) bool {
	imageURL = strings.TrimSpace(imageURL)
	if imageURL == "" {
		return false
	}
	cid := CoverID(pluginID, imageURL)
	if cur, ok := s.covers.Peek(cid); ok && cur.PluginID == pluginID && cur.URL == imageURL {
		return false
	}
	s.covers.Add(cid, CoverRef{PluginID: pluginID, URL: imageURL})
	return true
}

func loadLRU[V any](c *simplelru.LRU[string, V], m map[string]V) {
	for k, v := range m {
		c.Add(k, v)
	}
}

func dumpLRU[V any](c *simplelru.LRU[string, V]) map[string]V {
	keys := c.Keys()
	out := make(map[string]V, len(keys))
	for _, k := range keys {
		if v, ok := c.Peek(k); ok {
			out[k] = v
		}
	}
	return out
}

// RetainPlugins removes cached tracks, albums, artists, playlists, and covers
// belonging to plugins not present in allowed, flushing disk state when changed.
func (s *Store) RetainPlugins(allowed map[string]bool) int {
	s.mu.Lock()
	removed := 0
	removed += pruneLRU(s.tracks, func(v TrackEntry) bool { return allowed[v.PluginID] })
	removed += pruneLRU(s.albums, func(v AlbumEntry) bool { return allowed[v.PluginID] })
	removed += pruneLRU(s.artists, func(v ArtistEntry) bool { return allowed[v.PluginID] })
	removed += pruneLRU(s.playlists, func(v PlaylistEntry) bool { return allowed[v.PluginID] })
	removed += pruneLRU(s.covers, func(v CoverRef) bool { return allowed[v.PluginID] })
	if removed > 0 {
		s.dirty = true
	}
	s.mu.Unlock()
	if removed > 0 {
		_ = s.Flush()
	}
	return removed
}

func pruneLRU[V any](c *simplelru.LRU[string, V], keep func(V) bool) int {
	removed := 0
	for _, k := range c.Keys() {
		if v, ok := c.Peek(k); ok && !keep(v) {
			c.Remove(k)
			removed++
		}
	}
	return removed
}
