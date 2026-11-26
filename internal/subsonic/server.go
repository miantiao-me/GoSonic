package subsonic

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/golang-lru/v2/simplelru"
	"github.com/labstack/echo/v5"
	"golang.org/x/sync/singleflight"

	"gosonic/internal/catalog"
	"gosonic/internal/config"
	"gosonic/internal/music"
	"gosonic/internal/plugin"
	"gosonic/internal/stream"
)

const (
	homeCacheTTL     = 30 * time.Second
	lyricsCacheTTL   = 10 * time.Minute
	lyricsCacheLimit = 256
)

type cachedHome struct {
	browse    *music.Browse
	expiresAt time.Time
}

type cachedLyrics struct {
	lyrics    *music.Lyrics
	expiresAt time.Time
}

type nowPlayingItem struct {
	entry    Child
	username string
	player   string
	at       time.Time
}

type playQueueState struct {
	entries   []Child
	current   string
	position  int64
	changed   time.Time
	changedBy string
}

// Server exposes Subsonic 1.16.1 + OpenSubsonic REST endpoints backed by plugin.Manager.
type Server struct {
	cfg     config.Config
	plugins *plugin.Manager
	store   *catalog.Store
	proxy   *stream.Proxy

	mu         sync.RWMutex
	nowPlaying map[string]nowPlayingItem
	playQueues map[string]playQueueState

	homeMu      sync.Mutex
	homeCache   map[string]cachedHome
	homeGroup   singleflight.Group
	lyricsMu    sync.Mutex
	lyricsCache *simplelru.LRU[string, cachedLyrics]
	lyricsGroup singleflight.Group
}

func NewServer(cfg config.Config, mgr *plugin.Manager, store *catalog.Store, proxy *stream.Proxy) *Server {
	lCache, _ := simplelru.NewLRU[string, cachedLyrics](lyricsCacheLimit, nil)
	return &Server{
		cfg:         cfg,
		plugins:     mgr,
		store:       store,
		proxy:       proxy,
		nowPlaying:  map[string]nowPlayingItem{},
		playQueues:  map[string]playQueueState{},
		homeCache:   map[string]cachedHome{},
		lyricsCache: lCache,
	}
}

type apiEndpoint func(r *http.Request, user config.User) (Subsonic, error)
type rawEndpoint func(w http.ResponseWriter, r *http.Request, user config.User) error

// Register mounts all /rest/<endpoint> and /rest/<endpoint>.view routes on Echo.
func (s *Server) Register(e *echo.Echo) {
	rest := e.Group("/rest")

	// OpenSubsonic allows querying extensions before authentication.
	s.mountAPI(rest, "getOpenSubsonicExtensions", false, s.handleOpenSubsonicExtensions)

	apiRoutes := map[string]apiEndpoint{
		// System
		"ping":            s.handlePing,
		"getLicense":      s.handleGetLicense,
		"getUser":         s.handleGetUser,
		"getUsers":        s.handleGetUsers,
		"getMusicFolders": s.handleGetMusicFolders,
		"getScanStatus":   s.handleGetScanStatus,
		"startScan":       s.handleStartScan,

		// Search
		"search":  s.handleSearch2,
		"search2": s.handleSearch2,
		"search3": s.handleSearch3,

		// Browsing & Lists
		"getArtists":        s.handleGetArtists,
		"getArtist":         s.handleGetArtist,
		"getArtistInfo":     s.handleGetArtistInfo,
		"getArtistInfo2":    s.handleGetArtistInfo2,
		"getAlbum":          s.handleGetAlbum,
		"getAlbumInfo":      s.handleGetAlbumInfo,
		"getAlbumInfo2":     s.handleGetAlbumInfo,
		"getSong":           s.handleGetSong,
		"getTopSongs":       s.handleGetTopSongs,
		"getGenres":         s.handleGetGenres,
		"getIndexes":        s.handleGetIndexes,
		"getMusicDirectory": s.handleGetMusicDirectory,
		"getAlbumList":      s.handleGetAlbumList,
		"getAlbumList2":     s.handleGetAlbumList2,
		"getRandomSongs":    s.handleGetRandomSongs,
		"getSongsByGenre":   s.handleGetSongsByGenre,
		"getSimilarSongs":   s.handleGetSimilarSongs,
		"getSimilarSongs2":  s.handleGetSimilarSongs2,

		// Playlists
		"getPlaylists":   s.handleGetPlaylists,
		"getPlaylist":    s.handleGetPlaylist,
		"createPlaylist": s.handleCreatePlaylist,
		"updatePlaylist": s.handleUpdatePlaylist,
		"deletePlaylist": s.handleDeletePlaylist,

		// Starred / Scrobble / Queues
		"getStarred":    s.handleGetStarred,
		"getStarred2":   s.handleGetStarred2,
		"star":          s.handleStar(true),
		"unstar":        s.handleStar(false),
		"scrobble":      s.handleScrobble,
		"getNowPlaying": s.handleGetNowPlaying,
		"getPlayQueue":  s.handleGetPlayQueue,
		"savePlayQueue": s.handleSavePlayQueue,
		"getBookmarks":  s.handleGetBookmarks,
		"getShares":     s.handleGetShares,

		// Lyrics & Podcasts & Radio
		"getLyricsBySongId":        s.handleGetLyricsBySongId,
		"getLyrics":                s.handleGetLyrics,
		"getPodcasts":              s.handleGetPodcasts,
		"getNewestPodcasts":        s.handleGetNewestPodcasts,
		"getInternetRadioStations": s.handleGetInternetRadioStations,
	}
	for name, fn := range apiRoutes {
		s.mountAPI(rest, name, true, fn)
	}

	rawRoutes := map[string]rawEndpoint{
		"stream":      s.handleStream(false),
		"download":    s.handleStream(true),
		"getCoverArt": s.handleGetCoverArt,
		"getAvatar":   s.handleGetAvatar,
	}
	for name, fn := range rawRoutes {
		s.mountRaw(rest, name, fn)
	}
}

func (s *Server) mountAPI(g *echo.Group, name string, requireAuth bool, fn apiEndpoint) {
	h := func(c *echo.Context) error {
		r, w := c.Request(), c.Response()
		_ = r.ParseForm()
		var user config.User
		if requireAuth {
			var err error
			if user, err = s.authenticate(r); err != nil {
				writeResponse(w, r, errorToSubsonic(err))
				return nil
			}
		}
		resp, err := fn(r, user)
		if err != nil {
			writeResponse(w, r, errorToSubsonic(err))
			return nil
		}
		if isMuseAmp(r) {
			s.applyMuseAmpProfile(&resp)
		}
		writeResponse(w, r, resp)
		return nil
	}
	g.Any("/"+name, h)
	g.Any("/"+name+".view", h)
}

func (s *Server) mountRaw(g *echo.Group, name string, fn rawEndpoint) {
	h := func(c *echo.Context) error {
		r, w := c.Request(), c.Response()
		_ = r.ParseForm()
		user, err := s.authenticate(r)
		if err != nil {
			writeResponse(w, r, errorToSubsonic(err))
			return nil
		}
		if err := fn(w, r, user); err != nil {
			writeResponse(w, r, errorToSubsonic(err))
		}
		return nil
	}
	g.Any("/"+name, h)
	g.Any("/"+name+".view", h)
}

func (s *Server) targetPlugins(r *http.Request) []*plugin.ManagedPlugin {
	if fid, err := strconv.Atoi(strings.TrimSpace(param(r, "musicFolderId"))); err == nil && fid > 0 {
		if mp, ok := s.plugins.ByFolderID(fid); ok && mp.Enabled {
			return []*plugin.ManagedPlugin{mp}
		}
		return nil
	}
	return s.plugins.Enabled()
}

func (s *Server) resolveTarget(r *http.Request, key string) (*plugin.ManagedPlugin, string, string, error) {
	id, err := requireParam(r, key)
	if err != nil {
		return nil, "", "", err
	}
	return s.resolveID(id)
}

func (s *Server) resolveID(compositeID string) (*plugin.ManagedPlugin, string, string, error) {
	compositeID = s.store.ResolveNumericID(compositeID)
	kind, pid, rawID, err := catalog.DecodeID(compositeID)
	if err != nil {
		return nil, "", "", errNotFound(err.Error())
	}
	mp, ok := s.plugins.Get(pid)
	if !ok {
		return nil, "", "", errNotFound(fmt.Sprintf("plugin %q not found", pid))
	}
	return mp, kind, rawID, nil
}

// fanOut executes fn concurrently across targets, preserving slice order and isolating failures.
func fanOut[T any](targets []*plugin.ManagedPlugin, fn func(*plugin.ManagedPlugin) T) []T {
	results := make([]T, len(targets))
	var wg sync.WaitGroup
	for i, mp := range targets {
		wg.Add(1)
		go func(idx int, target *plugin.ManagedPlugin) {
			defer wg.Done()
			results[idx] = fn(target)
		}(i, mp)
	}
	wg.Wait()
	return results
}

func singlePluginID(targets []*plugin.ManagedPlugin) string {
	if len(targets) == 1 {
		return targets[0].Plugin.Manifest().ID
	}
	return ""
}

// cachedHome deduplicates concurrent Home() bursts from Subsonic client startups
// (e.g. simultaneous getAlbumList2 + getRandomSongs calls) with a short 30s TTL.
func (s *Server) cachedHome(mp *plugin.ManagedPlugin) (*music.Browse, error) {
	pid := mp.Plugin.Manifest().ID
	s.homeMu.Lock()
	if item, ok := s.homeCache[pid]; ok && time.Now().Before(item.expiresAt) {
		s.homeMu.Unlock()
		return item.browse, nil
	}
	s.homeMu.Unlock()

	val, err, _ := s.homeGroup.Do(pid, func() (any, error) {
		b, err := mp.Plugin.Home()
		if err != nil {
			return nil, err
		}
		if b != nil {
			s.store.PutBrowse(pid, b)
			s.homeMu.Lock()
			s.homeCache[pid] = cachedHome{browse: b, expiresAt: time.Now().Add(homeCacheTTL)}
			s.homeMu.Unlock()
		}
		return b, nil
	})
	if err != nil {
		return nil, err
	}
	return val.(*music.Browse), nil
}

func (s *Server) clearHomeCache() {
	s.homeMu.Lock()
	clear(s.homeCache)
	s.homeMu.Unlock()
}

// cachedLyrics coalesces repeated getLyrics / getLyricsBySongId lookups per track.
func (s *Server) cachedLyrics(mp *plugin.ManagedPlugin, rawID string) (*music.Lyrics, error) {
	key := mp.Plugin.Manifest().ID + "\x00" + rawID
	s.lyricsMu.Lock()
	if item, ok := s.lyricsCache.Get(key); ok && time.Now().Before(item.expiresAt) {
		s.lyricsMu.Unlock()
		return item.lyrics, nil
	}
	s.lyricsMu.Unlock()

	val, err, _ := s.lyricsGroup.Do(key, func() (any, error) {
		l, err := mp.Plugin.Lyrics(rawID)
		if err != nil {
			return nil, err
		}
		s.lyricsMu.Lock()
		s.lyricsCache.Add(key, cachedLyrics{lyrics: l, expiresAt: time.Now().Add(lyricsCacheTTL)})
		s.lyricsMu.Unlock()
		return l, nil
	})
	if err != nil {
		return nil, err
	}
	return val.(*music.Lyrics), nil
}
