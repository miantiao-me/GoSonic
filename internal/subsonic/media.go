package subsonic

import (
	"cmp"
	"log/slog"
	"net/http"
	"strings"

	"gosonic/internal/config"
	"gosonic/internal/music"
	"gosonic/internal/plugin"
	"gosonic/internal/stream"
)

func (s *Server) handleGetLyricsBySongId(r *http.Request, _ config.User) (Subsonic, error) {
	id, err := requireParam(r, "id")
	if err != nil {
		return Subsonic{}, err
	}
	mp, _, rawID, err := s.resolveID(id)
	if err != nil {
		return Subsonic{}, err
	}
	resp := okResponse()
	resp.LyricsList = &LyricsList{}
	if !mp.Plugin.Can("lyrics") {
		return resp, nil
	}
	var artist, title string
	if te, ok := s.store.GetTrack(id); ok {
		artist, title = te.Track.ArtistNames(), te.Track.Name
	}
	if l, err := s.cachedLyrics(mp, rawID); err == nil {
		resp.LyricsList.StructuredLyrics = buildStructuredLyrics(l, artist, title)
	}
	return resp, nil
}

func (s *Server) handleGetLyrics(r *http.Request, _ config.User) (Subsonic, error) {
	if id := strings.TrimSpace(param(r, "id")); id != "" {
		mp, _, rawID, err := s.resolveID(id)
		if err != nil {
			return Subsonic{}, err
		}
		var out Lyrics
		if te, ok := s.store.GetTrack(id); ok {
			out.Artist = te.Track.ArtistNames()
			out.Title = te.Track.Name
		}
		if mp.Plugin.Can("lyrics") {
			if l, err := s.cachedLyrics(mp, rawID); err == nil {
				out.Value = buildLRCLyrics(l)
			}
		}
		resp := okResponse()
		resp.Lyrics = &out
		return resp, nil
	}

	artist := strings.TrimSpace(param(r, "artist"))
	title := strings.TrimSpace(param(r, "title"))
	out := Lyrics{Artist: artist, Title: title}
	if te, ok := s.store.FindTrackByArtistTitle(artist, title); ok {
		if mp, exists := s.plugins.Get(te.PluginID); exists && mp.Enabled && mp.Plugin.Can("lyrics") {
			if l, err := s.cachedLyrics(mp, te.Track.ID); err == nil {
				if isMuseAmp(r) {
					out.Value = buildLRCLyrics(l)
				} else {
					out.Value = buildPlainLyrics(l)
				}
			}
		}
	}
	resp := okResponse()
	resp.Lyrics = &out
	return resp, nil
}

func (s *Server) handleGetPodcasts(r *http.Request, _ config.User) (Subsonic, error) {
	includeEpisodes := paramBool(r, "includeEpisodes", true)
	var channels []PodcastChannel

	if targetID := strings.TrimSpace(param(r, "id")); targetID != "" {
		mp, _, rawID, err := s.resolveID(targetID)
		if err != nil {
			return Subsonic{}, err
		}
		if page, err := mp.Plugin.Show(rawID, 0); err == nil && page != nil {
			var eps []music.Track
			if includeEpisodes {
				eps = page.Episodes
			}
			channels = append(channels, s.showToPodcastChannel(mp.Plugin.Manifest().ID, page.Show, eps))
		}
	} else {
		batches := fanOut(s.targetPlugins(r), func(mp *plugin.ManagedPlugin) []PodcastChannel {
			if !mp.Plugin.Can("shows") {
				return nil
			}
			pid := mp.Plugin.Manifest().ID
			shows, err := mp.Plugin.Shows()
			if err != nil {
				return nil
			}
			out := make([]PodcastChannel, 0, len(shows))
			for _, sh := range shows {
				var eps []music.Track
				if includeEpisodes && mp.Plugin.Can("show") {
					if page, err := mp.Plugin.Show(sh.ID, 0); err == nil && page != nil {
						eps = page.Episodes
					}
				}
				out = append(out, s.showToPodcastChannel(pid, sh, eps))
			}
			return out
		})
		for _, batch := range batches {
			channels = append(channels, batch...)
		}
	}

	resp := okResponse()
	resp.Podcasts = &Podcasts{Channel: channels}
	return resp, nil
}

func (s *Server) handleGetNewestPodcasts(r *http.Request, _ config.User) (Subsonic, error) {
	count := paramInt(r, "count", 20)
	batches := fanOut(s.targetPlugins(r), func(mp *plugin.ManagedPlugin) []PodcastEpisode {
		if !mp.Plugin.Can("shows") || !mp.Plugin.Can("show") {
			return nil
		}
		pid := mp.Plugin.Manifest().ID
		shows, err := mp.Plugin.Shows()
		if err != nil {
			return nil
		}
		var eps []PodcastEpisode
		for _, sh := range shows {
			if count > 0 && len(eps) >= count {
				break
			}
			if page, err := mp.Plugin.Show(sh.ID, 0); err == nil && page != nil {
				ch := s.showToPodcastChannel(pid, page.Show, page.Episodes)
				eps = append(eps, ch.Episode...)
			}
		}
		return eps
	})
	var episodes []PodcastEpisode
	for _, batch := range batches {
		episodes = append(episodes, batch...)
	}
	if count > 0 && len(episodes) > count {
		episodes = episodes[:count]
	}
	resp := okResponse()
	resp.NewestPodcasts = &NewestPodcasts{Episode: episodes}
	return resp, nil
}

func (s *Server) handleGetInternetRadioStations(_ *http.Request, _ config.User) (Subsonic, error) {
	resp := okResponse()
	resp.InternetRadioStations = &InternetRadioStations{}
	return resp, nil
}

func (s *Server) handleStream(download bool) rawEndpoint {
	return func(w http.ResponseWriter, r *http.Request, _ config.User) error {
		id, err := requireParam(r, "id")
		if err != nil {
			return err
		}
		mp, _, rawID, err := s.resolveID(id)
		if err != nil {
			return err
		}
		museAmp := isMuseAmp(r)
		format := param(r, "format")
		if museAmp {
			format = cmp.Or(format, "m4a")
		}
		err = s.proxy.ServeAudio(w, r, stream.AudioRequest{
			Plugin:     mp.Plugin,
			PluginID:   mp.Plugin.Manifest().ID,
			RawTrackID: rawID,
			Format:     format,
			MaxBitRate: paramInt(r, "maxBitRate", 0),
			TimeOffset: paramInt(r, "timeOffset", 0),
			Download:   download,
			Seekable:   museAmp,
		})
		if err != nil {
			slog.Warn("subsonic stream failed", "id", id, "error", err)
		}
		return err
	}
}

func (s *Server) handleGetCoverArt(w http.ResponseWriter, r *http.Request, _ config.User) error {
	id, err := requireParam(r, "id")
	if err != nil {
		return err
	}
	pluginID, imageURL := s.lookupCover(id)
	if imageURL == "" {
		return errNotFound("Cover art not found")
	}
	mp, _ := s.plugins.Get(pluginID)
	if err := s.proxy.ServeCoverArt(w, r, mp, imageURL, paramInt(r, "size", 600)); err != nil {
		return errNotFound(err.Error())
	}
	return nil
}

func (s *Server) lookupCover(id string) (pluginID, imageURL string) {
	if ref, ok := s.store.GetCover(id); ok {
		return ref.PluginID, ref.URL
	}
	if te, ok := s.store.GetTrack(id); ok {
		return te.PluginID, te.Track.Album.ImageURL
	}
	if ae, ok := s.store.GetAlbum(id); ok {
		return ae.PluginID, ae.Album.ImageURL
	}
	if ar, ok := s.store.GetArtist(id); ok {
		return ar.PluginID, ar.Artist.ImageURL
	}
	if pl, ok := s.store.GetPlaylist(id); ok {
		return pl.PluginID, pl.Playlist.ImageURL
	}
	return "", ""
}

func (s *Server) handleGetAvatar(_ http.ResponseWriter, _ *http.Request, _ config.User) error {
	return errNotFound("Avatar not found")
}
