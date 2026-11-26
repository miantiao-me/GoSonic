package subsonic

import (
	"cmp"
	"net/http"
	"time"

	"gosonic/internal/catalog"
	"gosonic/internal/config"
	"gosonic/internal/music"
)

func (s *Server) handleGetIndexes(r *http.Request, _ config.User) (Subsonic, error) {
	targets := s.targetPlugins(r)
	children := make([]Child, len(targets))
	for i, mp := range targets {
		pid := mp.Plugin.Manifest().ID
		name := mp.Plugin.Info().Name
		children[i] = Child{
			ID:    catalog.EncodeID(catalog.KindRoot, pid, "root"),
			IsDir: true,
			Title: name,
			Name:  name,
		}
	}
	resp := okResponse()
	resp.Indexes = &Indexes{
		LastModified:    time.Now().UnixMilli(),
		IgnoredArticles: "The El La Los Las Le Les",
		Child:           children,
	}
	return resp, nil
}

func (s *Server) handleGetMusicDirectory(r *http.Request, _ config.User) (Subsonic, error) {
	id, err := requireParam(r, "id")
	if err != nil {
		return Subsonic{}, err
	}
	mp, kind, rawID, err := s.resolveID(id)
	if err != nil {
		return Subsonic{}, err
	}
	pid := mp.Plugin.Manifest().ID
	dir := Directory{ID: id, Name: mp.Plugin.Info().Name}

	appendTracks := func(tracks []music.Track, numbered bool) {
		for i, tr := range tracks {
			c := s.trackToChild(pid, tr)
			c.Parent = id
			if numbered {
				c.Track = int32(i + 1)
			}
			dir.Child = append(dir.Child, c)
		}
	}

	switch kind {
	case catalog.KindRoot:
		for _, nav := range mp.Plugin.Info().Navigation {
			if nav.Page != "" {
				title := cmp.Or(nav.Title, nav.Page)
				dir.Child = append(dir.Child, Child{
					ID: catalog.EncodeID(catalog.KindBrowse, pid, nav.Page), Parent: id, IsDir: true, Title: title, Name: title,
				})
			}
		}
		if mp.Plugin.Can("home") {
			if b, err := mp.Plugin.Home(); err == nil && b != nil {
				s.store.PutBrowse(pid, b)
				dir.Child = append(dir.Child, s.browseToChildren(pid, id, b)...)
			}
		}
		if mp.Plugin.Can("stations") {
			if sts, err := mp.Plugin.Stations(); err == nil {
				for _, st := range sts {
					dir.Child = append(dir.Child, Child{
						ID: catalog.EncodeID(catalog.KindStation, pid, st.ID), Parent: id, IsDir: true,
						Title: st.Name, Name: st.Name, CoverArt: s.store.RegisterCover(pid, st.ImageURL),
					})
				}
			}
		}
	case catalog.KindBrowse:
		b, err := mp.Plugin.Browse(rawID)
		if err != nil {
			return Subsonic{}, err
		}
		s.store.PutBrowse(pid, b)
		dir.Name = cmp.Or(b.Title, dir.Name)
		dir.Child = s.browseToChildren(pid, id, b)
	case catalog.KindAlbum:
		page, err := mp.Plugin.Album(rawID)
		if err != nil {
			return Subsonic{}, err
		}
		dir.Name = page.Album.Name
		dir.Artist = joinArtistNames(page.Album.Artists)
		dir.CoverArt = s.store.RegisterCover(pid, page.Album.ImageURL)
		for i := range page.Tracks {
			if page.Tracks[i].Album.ID == "" {
				page.Tracks[i].Album = page.Album
			}
		}
		appendTracks(page.Tracks, true)
	case catalog.KindArtist:
		page, err := mp.Plugin.Artist(rawID)
		if err != nil {
			return Subsonic{}, err
		}
		dir.Name = page.Artist.Name
		dir.CoverArt = s.store.RegisterCover(pid, page.Artist.ImageURL)
		for _, al := range page.Albums {
			c := s.albumToChild(pid, al)
			c.Parent = id
			dir.Child = append(dir.Child, c)
		}
		appendTracks(page.Tracks, false)
	case catalog.KindPlaylist:
		pl, err := mp.Plugin.Playlist(rawID)
		if err != nil {
			return Subsonic{}, err
		}
		dir.Name = pl.Name
		dir.CoverArt = s.store.RegisterCover(pid, pl.ImageURL)
		appendTracks(pl.Tracks, true)
	case catalog.KindShow:
		page, err := mp.Plugin.Show(rawID, 0)
		if err != nil {
			return Subsonic{}, err
		}
		dir.Name = page.Show.Name
		dir.CoverArt = s.store.RegisterCover(pid, page.Show.ImageURL)
		appendTracks(page.Episodes, false)
	case catalog.KindStation:
		tracks, err := mp.Plugin.StationNext(rawID)
		if err != nil {
			return Subsonic{}, err
		}
		dir.Name = rawID
		appendTracks(tracks, false)
	default:
		return Subsonic{}, errNotFound("Directory not found")
	}

	resp := okResponse()
	resp.Directory = &dir
	return resp, nil
}

func (s *Server) browseToChildren(pid, parentID string, b *music.Browse) []Child {
	if b == nil {
		return nil
	}
	var out []Child
	seen := map[string]bool{}
	add := func(c Child) {
		if c.ID == "" || seen[c.ID] {
			return
		}
		seen[c.ID] = true
		c.Parent = parentID
		out = append(out, c)
	}
	addDir := func(id, title, img string) {
		add(Child{ID: id, IsDir: true, Title: title, Name: title, CoverArt: s.store.RegisterCover(pid, img)})
	}
	for _, sec := range b.Sections {
		for _, l := range sec.Links {
			addDir(catalog.EncodeID(catalog.KindBrowse, pid, l.Page), l.Title, l.ImageURL)
		}
		if sec.MorePage != "" {
			addDir(catalog.EncodeID(catalog.KindBrowse, pid, sec.MorePage), cmp.Or(sec.PageTitle, sec.Title, sec.MorePage), "")
		}
		for _, pl := range sec.Playlists {
			addDir(s.store.PutPlaylist(pid, pl), pl.Name, pl.ImageURL)
		}
		for _, al := range sec.Albums {
			add(s.albumToChild(pid, al))
		}
		for _, ar := range sec.Artists {
			addDir(s.store.PutArtist(pid, ar), ar.Name, ar.ImageURL)
		}
		for _, sh := range sec.Shows {
			addDir(catalog.EncodeID(catalog.KindShow, pid, sh.ID), sh.Name, sh.ImageURL)
		}
		for _, st := range sec.Stations {
			addDir(catalog.EncodeID(catalog.KindStation, pid, st.ID), st.Name, st.ImageURL)
		}
		for _, tr := range sec.Tracks {
			add(s.trackToChild(pid, tr))
		}
	}
	return out
}
