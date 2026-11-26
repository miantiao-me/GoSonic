package subsonic

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"gosonic/internal/catalog"
	"gosonic/internal/config"
	"gosonic/internal/music"
	"gosonic/internal/plugin"
)

func (s *Server) handleGetPlaylists(r *http.Request, user config.User) (Subsonic, error) {
	chunks := fanOut(s.targetPlugins(r), func(mp *plugin.ManagedPlugin) []Playlist {
		if !mp.Plugin.Can("playlists") {
			return nil
		}
		pid := mp.Plugin.Manifest().ID
		pls, err := mp.Plugin.Playlists()
		if err != nil {
			if !errors.Is(err, music.ErrSignIn) && !errors.Is(err, music.ErrUnsupported) {
				slog.Warn("subsonic getPlaylists failed", "plugin", pid, "error", err)
			}
			return nil
		}
		out := make([]Playlist, len(pls))
		for i, pl := range pls {
			out[i] = s.playlistToSubsonic(pid, pl, user.Username)
		}
		return out
	})
	var all []Playlist
	for _, list := range chunks {
		all = append(all, list...)
	}
	resp := okResponse()
	resp.Playlists = &Playlists{Playlist: all}
	return resp, nil
}

func (s *Server) handleGetPlaylist(r *http.Request, user config.User) (Subsonic, error) {
	mp, _, rawID, err := s.resolveTarget(r, "id")
	if err != nil {
		return Subsonic{}, err
	}
	pl, err := mp.Plugin.Playlist(rawID)
	if err != nil {
		return Subsonic{}, err
	}
	resp := okResponse()
	resp.Playlist = s.playlistWithSongs(mp.Plugin.Manifest().ID, *pl, user.Username)
	return resp, nil
}

// handleCreatePlaylist dispatches explicitly between updating an existing playlist
// (when playlistId is given per Subsonic spec) and creating a new one.
func (s *Server) handleCreatePlaylist(r *http.Request, user config.User) (Subsonic, error) {
	if plID := strings.TrimSpace(param(r, "playlistId")); plID != "" {
		return s.replaceOrAppendPlaylist(plID, strings.TrimSpace(param(r, "name")), params(r, "songId"), user)
	}
	return s.createNewPlaylist(r, user)
}

func (s *Server) replaceOrAppendPlaylist(plID, name string, songIDs []string, user config.User) (Subsonic, error) {
	mp, _, rawPlID, err := s.resolveID(plID)
	if err != nil {
		return Subsonic{}, err
	}
	pid := mp.Plugin.Manifest().ID
	if name != "" && mp.Plugin.Can("renamePlaylist") {
		if err := mp.Plugin.RenamePlaylist(rawPlID, name); err != nil {
			return Subsonic{}, err
		}
	}
	if rawTracks := extractRawTrackIDs(pid, songIDs); len(rawTracks) > 0 && mp.Plugin.Can("addToPlaylist") {
		if err := mp.Plugin.AddToPlaylist(rawPlID, rawTracks); err != nil {
			return Subsonic{}, err
		}
	}
	pl, err := mp.Plugin.Playlist(rawPlID)
	if err != nil {
		return okResponse(), nil
	}
	resp := okResponse()
	resp.Playlist = s.playlistWithSongs(pid, *pl, user.Username)
	return resp, nil
}

func (s *Server) createNewPlaylist(r *http.Request, user config.User) (Subsonic, error) {
	name, err := requireParam(r, "name")
	if err != nil {
		return Subsonic{}, err
	}
	songIDs := params(r, "songId")

	var target *plugin.ManagedPlugin
	if len(songIDs) > 0 {
		if mp, _, _, err := s.resolveID(songIDs[0]); err == nil && mp.Enabled && mp.Plugin.Can("createPlaylist") {
			target = mp
		}
	}
	if target == nil {
		for _, mp := range s.targetPlugins(r) {
			if mp.Plugin.Can("createPlaylist") {
				target = mp
				break
			}
		}
	}
	if target == nil {
		return Subsonic{}, errGeneric("No enabled plugin supports creating playlists")
	}

	pl, err := target.Plugin.CreatePlaylist(name)
	if err != nil {
		return Subsonic{}, err
	}
	pid := target.Plugin.Manifest().ID
	if rawTracks := extractRawTrackIDs(pid, songIDs); len(rawTracks) > 0 && target.Plugin.Can("addToPlaylist") {
		if err := target.Plugin.AddToPlaylist(pl.ID, rawTracks); err == nil {
			if refreshed, rErr := target.Plugin.Playlist(pl.ID); rErr == nil && refreshed != nil {
				pl = refreshed
			}
		}
	}
	resp := okResponse()
	resp.Playlist = s.playlistWithSongs(pid, *pl, user.Username)
	return resp, nil
}

func (s *Server) handleUpdatePlaylist(r *http.Request, _ config.User) (Subsonic, error) {
	mp, _, rawPlID, err := s.resolveTarget(r, "playlistId")
	if err != nil {
		return Subsonic{}, err
	}
	pid := mp.Plugin.Manifest().ID

	if name := strings.TrimSpace(param(r, "name")); name != "" {
		if err := mp.Plugin.RenamePlaylist(rawPlID, name); err != nil {
			return Subsonic{}, err
		}
	}
	if toRemoveIdx := params(r, "songIndexToRemove"); len(toRemoveIdx) > 0 {
		pl, err := mp.Plugin.Playlist(rawPlID)
		if err != nil {
			return Subsonic{}, err
		}
		var removeIDs []string
		for _, idxStr := range toRemoveIdx {
			if idx, err := strconv.Atoi(idxStr); err == nil && idx >= 0 && idx < len(pl.Tracks) {
				removeIDs = append(removeIDs, pl.Tracks[idx].ID)
			}
		}
		if len(removeIDs) > 0 {
			if err := mp.Plugin.RemoveFromPlaylist(rawPlID, removeIDs); err != nil {
				return Subsonic{}, err
			}
		}
	}
	if rawTracks := extractRawTrackIDs(pid, params(r, "songIdToAdd")); len(rawTracks) > 0 {
		if err := mp.Plugin.AddToPlaylist(rawPlID, rawTracks); err != nil {
			return Subsonic{}, err
		}
	}
	return okResponse(), nil
}

func (s *Server) handleDeletePlaylist(r *http.Request, _ config.User) (Subsonic, error) {
	mp, _, rawID, err := s.resolveTarget(r, "id")
	if err != nil {
		return Subsonic{}, err
	}
	if err := mp.Plugin.DeletePlaylist(rawID); err != nil {
		return Subsonic{}, err
	}
	return okResponse(), nil
}

func extractRawTrackIDs(pluginID string, compositeIDs []string) []string {
	var out []string
	for _, cid := range compositeIDs {
		kind, pid, rawID, err := catalog.DecodeID(cid)
		if err == nil && kind == catalog.KindTrack && pid == pluginID {
			out = append(out, rawID)
		}
	}
	return out
}
