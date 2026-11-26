package subsonic

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"

	"gosonic/internal/config"
	"gosonic/internal/music"
	"gosonic/internal/plugin"
)

type searchAggregate struct {
	artists []ArtistID3
	albums  []AlbumID3
	songs   []Child
}

func (s *Server) runSearch(r *http.Request) searchAggregate {
	query := strings.TrimSpace(strings.Trim(param(r, "query"), `"`))
	artistCount, artistOffset := paramInt(r, "artistCount", 20), paramInt(r, "artistOffset", 0)
	albumCount, albumOffset := paramInt(r, "albumCount", 20), paramInt(r, "albumOffset", 0)
	songCount, songOffset := paramInt(r, "songCount", 20), paramInt(r, "songOffset", 0)

	targets := s.targetPlugins(r)
	if query == "" {
		// Some Subsonic clients send search3?query="" to sync cached library entries.
		filterPID := singlePluginID(targets)
		var agg searchAggregate
		if artistCount > 0 {
			for _, e := range slicePage(s.store.ListArtists(filterPID, artistOffset+artistCount), artistOffset, artistCount) {
				agg.artists = append(agg.artists, s.artistToID3(e.PluginID, e.Artist, 0))
			}
		}
		if albumCount > 0 {
			for _, e := range slicePage(s.store.ListAlbums(filterPID, albumOffset+albumCount), albumOffset, albumCount) {
				agg.albums = append(agg.albums, s.albumToID3(e.PluginID, e.Album, 0, 0))
			}
		}
		if songCount > 0 {
			for _, e := range slicePage(s.store.ListTracks(filterPID, songOffset+songCount), songOffset, songCount) {
				agg.songs = append(agg.songs, s.trackToChild(e.PluginID, e.Track))
			}
		}
		return agg
	}

	results := fanOut(targets, func(mp *plugin.ManagedPlugin) searchAggregate {
		if !mp.Plugin.Can("search") {
			return searchAggregate{}
		}
		pid := mp.Plugin.Manifest().ID
		var out searchAggregate
		var wg sync.WaitGroup

		run := func(count int, fn func()) {
			if count <= 0 {
				return
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				fn()
			}()
		}

		run(songCount, func() {
			if res, err := mp.Plugin.Search(query, music.SearchTracks, songOffset); err == nil {
				for _, tr := range res.Tracks {
					out.songs = append(out.songs, s.trackToChild(pid, tr))
				}
			} else {
				logSearchErr(pid, "tracks", err)
			}
		})
		run(albumCount, func() {
			if res, err := mp.Plugin.Search(query, music.SearchAlbums, albumOffset); err == nil {
				for _, al := range res.Albums {
					out.albums = append(out.albums, s.albumToID3(pid, al, 0, 0))
				}
			} else {
				logSearchErr(pid, "albums", err)
			}
		})
		run(artistCount, func() {
			if res, err := mp.Plugin.Search(query, music.SearchArtists, artistOffset); err == nil {
				for _, ar := range res.Artists {
					out.artists = append(out.artists, s.artistToID3(pid, ar, 0))
				}
			} else {
				logSearchErr(pid, "artists", err)
			}
		})
		wg.Wait()
		return out
	})

	artistSlices := make([][]ArtistID3, len(results))
	albumSlices := make([][]AlbumID3, len(results))
	songSlices := make([][]Child, len(results))
	for i, res := range results {
		artistSlices[i], albumSlices[i], songSlices[i] = res.artists, res.albums, res.songs
	}
	return searchAggregate{
		artists: interleave(artistSlices, artistCount),
		albums:  interleave(albumSlices, albumCount),
		songs:   interleave(songSlices, songCount),
	}
}

func (s *Server) handleSearch3(r *http.Request, _ config.User) (Subsonic, error) {
	agg := s.runSearch(r)
	resp := okResponse()
	resp.SearchResult3 = &SearchResult3{Artist: agg.artists, Album: agg.albums, Song: agg.songs}
	return resp, nil
}

func (s *Server) handleSearch2(r *http.Request, _ config.User) (Subsonic, error) {
	agg := s.runSearch(r)
	artists := make([]Artist, len(agg.artists))
	for i, a := range agg.artists {
		artists[i] = artistID3ToLegacy(a)
	}
	albums := make([]Child, len(agg.albums))
	for i, al := range agg.albums {
		albums[i] = albumID3ToChild(al)
	}
	resp := okResponse()
	resp.SearchResult2 = &SearchResult2{Artist: artists, Album: albums, Song: agg.songs}
	return resp, nil
}

func logSearchErr(pluginID, kind string, err error) {
	if !errors.Is(err, music.ErrUnsupported) && !errors.Is(err, music.ErrSignIn) {
		slog.Warn("subsonic search failed", "kind", kind, "plugin", pluginID, "error", err)
	}
}

func interleave[T any](lists [][]T, limit int) []T {
	var out []T
	for idx := 0; ; idx++ {
		progressed := false
		for _, list := range lists {
			if idx < len(list) {
				out = append(out, list[idx])
				progressed = true
				if limit > 0 && len(out) >= limit {
					return out
				}
			}
		}
		if !progressed {
			return out
		}
	}
}
