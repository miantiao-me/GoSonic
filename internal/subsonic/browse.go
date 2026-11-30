package subsonic

import (
	"cmp"
	"net/http"
	"slices"
	"strings"

	"gosonic/internal/catalog"
	"gosonic/internal/config"
	"gosonic/internal/music"
	"gosonic/internal/plugin"
)

func (s *Server) handleGetArtists(r *http.Request, _ config.User) (Subsonic, error) {
	targets := s.targetPlugins(r)
	allowed := plugin.IDSet(targets)
	entries := s.store.ListArtists(allowed, 500)
	if len(entries) == 0 {
		s.warmFromHome(targets)
		entries = s.store.ListArtists(allowed, 500)
	}

	grouped := map[string][]ArtistID3{}
	for _, e := range entries {
		if e.Artist.Name != "" {
			letter := indexLetter(e.Artist.Name)
			grouped[letter] = append(grouped[letter], s.artistToID3(e.PluginID, e.Artist, 0))
		}
	}
	letters := make([]string, 0, len(grouped))
	for k := range grouped {
		letters = append(letters, k)
	}
	slices.Sort(letters)
	idxs := make([]IndexID3, len(letters))
	for i, l := range letters {
		idxs[i] = IndexID3{Name: l, Artist: grouped[l]}
	}
	resp := okResponse()
	resp.Artists = &Artists{IgnoredArticles: "The El La Los Las Le Les", Index: idxs}
	return resp, nil
}

func (s *Server) handleGetArtist(r *http.Request, _ config.User) (Subsonic, error) {
	mp, _, rawID, err := s.resolveTarget(r, "id")
	if err != nil {
		return Subsonic{}, err
	}
	pid := mp.Plugin.Manifest().ID
	page, err := mp.Plugin.Artist(rawID)
	if err != nil {
		return Subsonic{}, err
	}
	s.store.PutTracks(pid, page.Tracks)
	albums := make([]AlbumID3, len(page.Albums))
	for i, al := range page.Albums {
		albums[i] = s.albumToID3(pid, al, 0, 0)
	}
	resp := okResponse()
	resp.ArtistWithAlbumsID3 = &ArtistWithAlbumsID3{
		ArtistID3: s.artistToID3(pid, page.Artist, len(albums)),
		Album:     albums,
	}
	return resp, nil
}

func (s *Server) handleGetArtistInfo(r *http.Request, _ config.User) (Subsonic, error) {
	resp := okResponse()
	resp.ArtistInfo = &ArtistInfo{ArtistInfoBase: s.loadArtistInfoBase(param(r, "id"))}
	return resp, nil
}

func (s *Server) handleGetArtistInfo2(r *http.Request, _ config.User) (Subsonic, error) {
	resp := okResponse()
	resp.ArtistInfo2 = &ArtistInfo2{ArtistInfoBase: s.loadArtistInfoBase(param(r, "id"))}
	return resp, nil
}

func (s *Server) loadArtistInfoBase(id string) ArtistInfoBase {
	if ae, ok := s.store.GetArtist(id); ok && ae.Artist.ImageURL != "" {
		img := music.SizedImage(ae.Artist.ImageURL, 600)
		return ArtistInfoBase{SmallImageURL: img, MediumImageURL: img, LargeImageURL: img}
	}
	return ArtistInfoBase{}
}

func (s *Server) handleGetAlbum(r *http.Request, _ config.User) (Subsonic, error) {
	mp, _, rawID, err := s.resolveTarget(r, "id")
	if err != nil {
		return Subsonic{}, err
	}
	pid := mp.Plugin.Manifest().ID

	// Synthetic single-track albums created for album-less tracks (e.g. MuseAmp compatibility).
	if rawTrackID, ok := parseSyntheticAlbumRawID(rawID); ok {
		trackCID := catalog.EncodeID(catalog.KindTrack, pid, rawTrackID)
		te, exists := s.store.GetTrack(trackCID)
		if !exists {
			return Subsonic{}, errNotFound("Album not found")
		}
		albumMeta := te.Track.Album
		albumMeta.ID = rawID
		albumMeta.Name = cmp.Or(albumMeta.Name, te.Track.Name)
		if len(albumMeta.Artists) == 0 {
			albumMeta.Artists = te.Track.Artists
		}
		c := s.trackToChild(pid, te.Track)
		c.AlbumID = catalog.EncodeID(catalog.KindAlbum, pid, rawID)
		c.Track = 1
		resp := okResponse()
		resp.AlbumWithSongsID3 = &AlbumWithSongsID3{
			AlbumID3: s.albumToID3(pid, albumMeta, 1, te.Track.Duration),
			Song:     []Child{c},
		}
		return resp, nil
	}

	page, err := mp.Plugin.Album(rawID)
	if err != nil {
		// Fall back to cached album metadata if the upstream plugin lacks album lookup.
		if ae, ok := s.store.GetAlbum(catalog.EncodeID(catalog.KindAlbum, pid, rawID)); ok {
			resp := okResponse()
			resp.AlbumWithSongsID3 = &AlbumWithSongsID3{
				AlbumID3: s.albumToID3(pid, ae.Album, 0, 0),
			}
			return resp, nil
		}
		return Subsonic{}, err
	}
	songs := make([]Child, len(page.Tracks))
	var totalMs int64
	for i, tr := range page.Tracks {
		if tr.Album.ID == "" {
			tr.Album = page.Album
		}
		tr.Album.ImageURL = cmp.Or(tr.Album.ImageURL, page.Album.ImageURL)
		c := s.trackToChild(pid, tr)
		c.Track = int32(i + 1)
		songs[i] = c
		totalMs += tr.Duration
	}
	resp := okResponse()
	resp.AlbumWithSongsID3 = &AlbumWithSongsID3{
		AlbumID3: s.albumToID3(pid, page.Album, len(songs), totalMs),
		Song:     songs,
	}
	return resp, nil
}

func (s *Server) handleGetAlbumInfo(r *http.Request, _ config.User) (Subsonic, error) {
	var info AlbumInfo
	if ae, ok := s.store.GetAlbum(strings.TrimSpace(param(r, "id"))); ok && ae.Album.ImageURL != "" {
		img := music.SizedImage(ae.Album.ImageURL, 600)
		info.SmallImageURL, info.MediumImageURL, info.LargeImageURL = img, img, img
	}
	resp := okResponse()
	resp.AlbumInfo = &info
	return resp, nil
}

func (s *Server) handleGetSong(r *http.Request, _ config.User) (Subsonic, error) {
	id, err := requireParam(r, "id")
	if err != nil {
		return Subsonic{}, err
	}
	if te, ok := s.store.GetTrack(id); ok {
		c := s.trackToChild(te.PluginID, te.Track)
		resp := okResponse()
		resp.Song = &c
		return resp, nil
	}
	mp, kind, rawID, err := s.resolveID(id)
	if err != nil || kind != catalog.KindTrack {
		return Subsonic{}, errNotFound("Song not found")
	}
	c := s.trackToChild(mp.Plugin.Manifest().ID, music.Track{ID: rawID, Name: rawID})
	resp := okResponse()
	resp.Song = &c
	return resp, nil
}

func (s *Server) handleGetTopSongs(r *http.Request, _ config.User) (Subsonic, error) {
	artistName := strings.TrimSpace(param(r, "artist"))
	count := paramInt(r, "count", 50)
	var songs []Child
	if artistName != "" {
		for _, e := range s.store.ListArtists(s.plugins.EnabledIDs(), 500) {
			if !strings.EqualFold(e.Artist.Name, artistName) {
				continue
			}
			if mp, ok := s.plugins.Get(e.PluginID); ok && mp.Enabled && mp.Plugin.Can("artist") {
				if page, err := mp.Plugin.Artist(e.Artist.ID); err == nil {
					for _, tr := range page.Tracks {
						songs = append(songs, s.trackToChild(e.PluginID, tr))
					}
					break
				}
			}
		}
		if len(songs) == 0 {
			batches := fanOut(s.plugins.Enabled(), func(mp *plugin.ManagedPlugin) []Child {
				if !mp.Plugin.Can("search") {
					return nil
				}
				res, err := mp.Plugin.Search(artistName, music.SearchTracks, 0)
				if err != nil || res == nil {
					return nil
				}
				pid := mp.Plugin.Manifest().ID
				out := make([]Child, len(res.Tracks))
				for i, tr := range res.Tracks {
					out[i] = s.trackToChild(pid, tr)
				}
				return out
			})
			for _, batch := range batches {
				songs = append(songs, batch...)
			}
		}
	}
	if count > 0 && len(songs) > count {
		songs = songs[:count]
	}
	resp := okResponse()
	resp.TopSongs = &TopSongs{Song: songs}
	return resp, nil
}

func (s *Server) handleGetGenres(_ *http.Request, _ config.User) (Subsonic, error) {
	resp := okResponse()
	resp.Genres = &Genres{Genre: []Genre{}}
	return resp, nil
}
