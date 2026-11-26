package subsonic

import (
	"net/http"
	"slices"
	"strings"

	"gosonic/internal/config"
	"gosonic/internal/music"
	"gosonic/internal/plugin"
)

func (s *Server) collectAlbumList(r *http.Request) []AlbumID3 {
	listType := strings.ToLower(strings.TrimSpace(param(r, "type")))
	size, offset := paramInt(r, "size", 20), paramInt(r, "offset", 0)
	targets := s.targetPlugins(r)
	need := offset + size

	var batches [][]AlbumID3
	if listType == "starred" {
		batches = fanOut(targets, func(mp *plugin.ManagedPlugin) []AlbumID3 {
			if !mp.Plugin.Can("savedAlbums") {
				return nil
			}
			pid := mp.Plugin.Manifest().ID
			res, err := mp.Plugin.SavedAlbums(offset)
			if err != nil || res == nil {
				return nil
			}
			out := make([]AlbumID3, 0, len(res.Albums))
			for _, al := range res.Albums {
				al.Saved = true
				out = append(out, s.albumToID3(pid, al, 0, 0))
			}
			return out
		})
	} else {
		batches = fanOut(targets, func(mp *plugin.ManagedPlugin) []AlbumID3 {
			pid := mp.Plugin.Manifest().ID
			var out []AlbumID3
			if mp.Plugin.Can("home") {
				if b, err := s.cachedHome(mp); err == nil && b != nil {
					for _, sec := range b.Sections {
						for _, al := range sec.Albums {
							out = append(out, s.albumToID3(pid, al, 0, 0))
						}
						for _, tr := range sec.Tracks {
							if tr.Album.ID != "" {
								out = append(out, s.albumToID3(pid, tr.Album, 0, 0))
							}
						}
					}
				}
			}
			if len(out) < need && mp.Plugin.Can("savedAlbums") {
				if res, err := mp.Plugin.SavedAlbums(0); err == nil && res != nil {
					for _, al := range res.Albums {
						out = append(out, s.albumToID3(pid, al, 0, 0))
					}
				}
			}
			if len(out) < need && mp.Plugin.Can("recent") {
				if trs, err := mp.Plugin.Recent(); err == nil {
					s.store.PutTracks(pid, trs)
					for _, tr := range trs {
						if tr.Album.ID != "" {
							out = append(out, s.albumToID3(pid, tr.Album, 0, 0))
						}
					}
				}
			}
			return out
		})
	}

	var albums []AlbumID3
	seen := map[string]bool{}
	add := func(al AlbumID3) {
		if al.ID != "" && !seen[al.ID] {
			seen[al.ID] = true
			albums = append(albums, al)
		}
	}
	for _, batch := range batches {
		for _, al := range batch {
			add(al)
		}
	}
	if listType == "starred" {
		return slicePage(albums, 0, size)
	}
	if len(albums) < need {
		for _, e := range s.store.ListAlbums(singlePluginID(targets), need) {
			add(s.albumToID3(e.PluginID, e.Album, 0, 0))
		}
	}

	switch listType {
	case "alphabeticalbyname":
		slices.SortFunc(albums, func(a, b AlbumID3) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	case "alphabeticalbyartist":
		slices.SortFunc(albums, func(a, b AlbumID3) int { return strings.Compare(strings.ToLower(a.Artist), strings.ToLower(b.Artist)) })
	}
	return slicePage(albums, offset, size)
}

func (s *Server) handleGetAlbumList2(r *http.Request, _ config.User) (Subsonic, error) {
	resp := okResponse()
	resp.AlbumList2 = &AlbumList2{Album: s.collectAlbumList(r)}
	return resp, nil
}

func (s *Server) handleGetAlbumList(r *http.Request, _ config.User) (Subsonic, error) {
	list := s.collectAlbumList(r)
	out := make([]Child, len(list))
	for i, al := range list {
		out[i] = albumID3ToChild(al)
	}
	resp := okResponse()
	resp.AlbumList = &AlbumList{Album: out}
	return resp, nil
}

func (s *Server) handleGetRandomSongs(r *http.Request, _ config.User) (Subsonic, error) {
	resp := okResponse()
	resp.RandomSongs = &Songs{Songs: s.collectSampleSongs(s.targetPlugins(r), paramInt(r, "size", 20))}
	return resp, nil
}

func (s *Server) handleGetSongsByGenre(r *http.Request, _ config.User) (Subsonic, error) {
	resp := okResponse()
	resp.SongsByGenre = &Songs{Songs: s.collectSampleSongs(s.targetPlugins(r), paramInt(r, "count", 20))}
	return resp, nil
}

func (s *Server) handleGetSimilarSongs(r *http.Request, _ config.User) (Subsonic, error) {
	resp := okResponse()
	resp.SimilarSongs = &SimilarSongs{Song: s.collectSimilar(param(r, "id"), paramInt(r, "count", 20))}
	return resp, nil
}

func (s *Server) handleGetSimilarSongs2(r *http.Request, _ config.User) (Subsonic, error) {
	resp := okResponse()
	resp.SimilarSongs2 = &SimilarSongs2{Song: s.collectSimilar(param(r, "id"), paramInt(r, "count", 20))}
	return resp, nil
}

func (s *Server) collectSimilar(id string, count int) []Child {
	if mp, _, _, err := s.resolveID(id); err == nil && mp.Enabled {
		return s.collectSampleSongs([]*plugin.ManagedPlugin{mp}, count)
	}
	return s.collectSampleSongs(s.plugins.Enabled(), count)
}

func (s *Server) collectSampleSongs(targets []*plugin.ManagedPlugin, limit int) []Child {
	if limit <= 0 {
		limit = 20
	}
	batches := fanOut(targets, func(mp *plugin.ManagedPlugin) []Child {
		pid := mp.Plugin.Manifest().ID
		var out []Child
		appendTracks := func(tracks []music.Track) {
			for _, tr := range tracks {
				out = append(out, s.trackToChild(pid, tr))
			}
		}
		if mp.Plugin.Can("stations") && mp.Plugin.Can("stationNext") {
			if sts, err := mp.Plugin.Stations(); err == nil && len(sts) > 0 {
				if trs, err := mp.Plugin.StationNext(sts[0].ID); err == nil {
					appendTracks(trs)
				}
			}
		}
		if len(out) < limit && mp.Plugin.Can("home") {
			if b, err := s.cachedHome(mp); err == nil && b != nil {
				for _, sec := range b.Sections {
					appendTracks(sec.Tracks)
				}
			}
		}
		if len(out) < limit && mp.Plugin.Can("liked") {
			if page, err := mp.Plugin.Liked(0); err == nil && page != nil {
				appendTracks(page.Tracks)
			}
		}
		return out
	})

	var out []Child
	seen := map[string]bool{}
	add := func(c Child) {
		if c.ID != "" && !seen[c.ID] {
			seen[c.ID] = true
			out = append(out, c)
		}
	}
	for _, batch := range batches {
		for _, c := range batch {
			add(c)
		}
	}
	if len(out) < limit {
		for _, e := range s.store.ListTracks(singlePluginID(targets), limit) {
			add(s.trackToChild(e.PluginID, e.Track))
		}
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func (s *Server) warmFromHome(targets []*plugin.ManagedPlugin) {
	fanOut(targets, func(mp *plugin.ManagedPlugin) struct{} {
		if mp.Plugin.Can("home") {
			_, _ = s.cachedHome(mp)
		}
		return struct{}{}
	})
}
