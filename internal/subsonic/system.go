package subsonic

import (
	"net/http"
	"strings"
	"time"

	"gosonic/internal/config"
)

func (s *Server) handlePing(_ *http.Request, _ config.User) (Subsonic, error) {
	return okResponse(), nil
}

func (s *Server) handleGetLicense(_ *http.Request, _ config.User) (Subsonic, error) {
	resp := okResponse()
	resp.License = &License{Valid: true}
	return resp, nil
}

func (s *Server) handleOpenSubsonicExtensions(_ *http.Request, _ config.User) (Subsonic, error) {
	resp := okResponse()
	exts := OpenSubsonicExtensions{
		{Name: "formPost", Versions: []int32{1}},
		{Name: "songLyrics", Versions: []int32{1}},
		{Name: "transcodeOffset", Versions: []int32{1}},
	}
	resp.OpenSubsonicExtensions = &exts
	return resp, nil
}

func (s *Server) makeSubsonicUser(u config.User) User {
	enabled := s.plugins.Enabled()
	folders := make([]int, 0, len(enabled))
	for _, mp := range enabled {
		folders = append(folders, mp.FolderID)
	}
	return User{
		Username:          u.Username,
		ScrobblingEnabled: true,
		AdminRole:         u.Admin,
		SettingsRole:      u.Admin,
		DownloadRole:      true,
		PlaylistRole:      true,
		CoverArtRole:      true,
		CommentRole:       true,
		PodcastRole:       true,
		StreamRole:        true,
		Folder:            folders,
	}
}

func (s *Server) handleGetUser(r *http.Request, current config.User) (Subsonic, error) {
	target := strings.TrimSpace(param(r, "username"))
	u := current
	if target != "" && target != current.Username {
		if !current.Admin {
			return Subsonic{}, errForbidden("Not authorized")
		}
		found, ok := s.cfg.FindUser(target)
		if !ok {
			return Subsonic{}, errNotFound("User not found")
		}
		u = found
	}
	resp := okResponse()
	su := s.makeSubsonicUser(u)
	resp.User = &su
	return resp, nil
}

func (s *Server) handleGetUsers(_ *http.Request, current config.User) (Subsonic, error) {
	if !current.Admin {
		return Subsonic{}, errForbidden("Not authorized")
	}
	list := make([]User, 0, len(s.cfg.Users))
	for _, u := range s.cfg.Users {
		list = append(list, s.makeSubsonicUser(u))
	}
	resp := okResponse()
	resp.Users = &Users{User: list}
	return resp, nil
}

func (s *Server) handleGetMusicFolders(_ *http.Request, _ config.User) (Subsonic, error) {
	enabled := s.plugins.Enabled()
	folders := make([]MusicFolder, 0, len(enabled))
	for _, mp := range enabled {
		folders = append(folders, MusicFolder{ID: mp.FolderID, Name: mp.Plugin.Info().Name})
	}
	resp := okResponse()
	resp.MusicFolders = &MusicFolders{Folders: folders}
	return resp, nil
}

func (s *Server) handleGetScanStatus(_ *http.Request, _ config.User) (Subsonic, error) {
	tracks, _, _ := s.store.Stats()
	now := time.Now().UTC()
	resp := okResponse()
	resp.ScanStatus = &ScanStatus{
		Scanning:    false,
		Count:       int64(tracks),
		FolderCount: int64(len(s.plugins.Enabled())),
		LastScan:    &now,
	}
	return resp, nil
}

func (s *Server) handleStartScan(r *http.Request, u config.User) (Subsonic, error) {
	s.clearHomeCache()
	_ = s.plugins.Scan()
	s.store.RetainPlugins(s.plugins.EnabledIDs())
	return s.handleGetScanStatus(r, u)
}
