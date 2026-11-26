package subsonic

import (
	"cmp"
	"net/http"
	"strconv"
	"time"

	"gosonic/internal/catalog"
	"gosonic/internal/config"
	"gosonic/internal/music"
	"gosonic/internal/plugin"
)

func (s *Server) collectStarred(r *http.Request) ([]AlbumID3, []Child) {
	type starRes struct {
		albums []AlbumID3
		songs  []Child
	}
	now := time.Now().UTC()
	results := fanOut(s.targetPlugins(r), func(mp *plugin.ManagedPlugin) starRes {
		pid := mp.Plugin.Manifest().ID
		var res starRes
		if mp.Plugin.Can("liked") {
			if page, err := mp.Plugin.Liked(0); err == nil && page != nil {
				for _, tr := range page.Tracks {
					c := s.trackToChild(pid, tr)
					t := now
					c.Starred = &t
					res.songs = append(res.songs, c)
				}
			}
		}
		if mp.Plugin.Can("savedAlbums") {
			if alList, err := mp.Plugin.SavedAlbums(0); err == nil && alList != nil {
				for _, al := range alList.Albums {
					al.Saved = true
					res.albums = append(res.albums, s.albumToID3(pid, al, 0, 0))
				}
			}
		}
		return res
	})
	var albums []AlbumID3
	var songs []Child
	for _, r := range results {
		albums = append(albums, r.albums...)
		songs = append(songs, r.songs...)
	}
	return albums, songs
}

func (s *Server) handleGetStarred2(r *http.Request, _ config.User) (Subsonic, error) {
	albums, songs := s.collectStarred(r)
	resp := okResponse()
	resp.Starred2 = &Starred2{Album: albums, Song: songs}
	return resp, nil
}

func (s *Server) handleGetStarred(r *http.Request, _ config.User) (Subsonic, error) {
	albums, songs := s.collectStarred(r)
	alChildren := make([]Child, len(albums))
	for i, al := range albums {
		alChildren[i] = albumID3ToChild(al)
	}
	resp := okResponse()
	resp.Starred = &Starred{Album: alChildren, Song: songs}
	return resp, nil
}

func (s *Server) handleStar(on bool) apiEndpoint {
	return func(r *http.Request, _ config.User) (Subsonic, error) {
		var firstErr error
		apply := func(cid, fallbackKind string) {
			mp, kind, rawID, err := s.resolveID(cid)
			if err != nil {
				return
			}
			var opErr error
			switch cmp.Or(kind, fallbackKind) {
			case catalog.KindTrack:
				opErr = mp.Plugin.Like(rawID, on)
			case catalog.KindAlbum:
				opErr = mp.Plugin.SaveAlbum(rawID, on)
			case catalog.KindArtist:
				opErr = mp.Plugin.FollowArtist(rawID, on)
			case catalog.KindPlaylist:
				opErr = mp.Plugin.SavePlaylist(rawID, on)
			case catalog.KindShow:
				opErr = mp.Plugin.SubscribeShow(rawID, on)
			}
			if opErr != nil && firstErr == nil {
				firstErr = opErr
			}
		}
		for _, id := range params(r, "id") {
			apply(id, catalog.KindTrack)
		}
		for _, id := range params(r, "albumId") {
			apply(id, catalog.KindAlbum)
		}
		for _, id := range params(r, "artistId") {
			apply(id, catalog.KindArtist)
		}
		if firstErr != nil {
			return Subsonic{}, firstErr
		}
		return okResponse(), nil
	}
}

func (s *Server) handleScrobble(r *http.Request, user config.User) (Subsonic, error) {
	ids := params(r, "id")
	if len(ids) == 0 {
		return Subsonic{}, errMissing("id")
	}
	submission := paramBool(r, "submission", true)
	player := param(r, "c")
	for _, cid := range ids {
		mp, _, rawID, err := s.resolveID(cid)
		if err != nil {
			continue
		}
		if !submission {
			if te, ok := s.store.GetTrack(cid); ok {
				s.mu.Lock()
				s.nowPlaying[user.Username] = nowPlayingItem{
					entry:    s.trackToChild(te.PluginID, te.Track),
					username: user.Username,
					player:   player,
					at:       time.Now(),
				}
				s.mu.Unlock()
			}
			continue
		}
		if mp.Plugin.Can("played") {
			go mp.Plugin.Played(music.Track{ID: rawID})
		}
	}
	return okResponse(), nil
}

func (s *Server) handleGetNowPlaying(_ *http.Request, _ config.User) (Subsonic, error) {
	s.mu.RLock()
	var entries []NowPlayingEntry
	now := time.Now()
	for _, item := range s.nowPlaying {
		if now.Sub(item.at) <= 30*time.Minute {
			entries = append(entries, NowPlayingEntry{
				Child:      item.entry,
				Username:   item.username,
				MinutesAgo: int(now.Sub(item.at).Minutes()),
				PlayerID:   1,
				PlayerName: item.player,
			})
		}
	}
	s.mu.RUnlock()
	resp := okResponse()
	resp.NowPlaying = &NowPlaying{Entry: entries}
	return resp, nil
}

func (s *Server) handleGetPlayQueue(_ *http.Request, user config.User) (Subsonic, error) {
	s.mu.RLock()
	pq, ok := s.playQueues[user.Username]
	s.mu.RUnlock()
	resp := okResponse()
	if ok {
		resp.PlayQueue = &PlayQueue{
			Entry:     pq.entries,
			Current:   pq.current,
			Position:  pq.position,
			Username:  user.Username,
			Changed:   pq.changed,
			ChangedBy: pq.changedBy,
		}
	}
	return resp, nil
}

func (s *Server) handleSavePlayQueue(r *http.Request, user config.User) (Subsonic, error) {
	var entries []Child
	for _, cid := range params(r, "id") {
		if te, ok := s.store.GetTrack(cid); ok {
			entries = append(entries, s.trackToChild(te.PluginID, te.Track))
		}
	}
	pos, _ := strconv.ParseInt(param(r, "position"), 10, 64)
	s.mu.Lock()
	s.playQueues[user.Username] = playQueueState{
		entries:   entries,
		current:   s.store.ResolveNumericID(param(r, "current")),
		position:  pos,
		changed:   time.Now().UTC(),
		changedBy: param(r, "c"),
	}
	s.mu.Unlock()
	return okResponse(), nil
}

func (s *Server) handleGetBookmarks(_ *http.Request, _ config.User) (Subsonic, error) {
	resp := okResponse()
	resp.Bookmarks = &Bookmarks{}
	return resp, nil
}

func (s *Server) handleGetShares(_ *http.Request, _ config.User) (Subsonic, error) {
	resp := okResponse()
	resp.Shares = &Shares{}
	return resp, nil
}
