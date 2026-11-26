package subsonic

import (
	"net/http"
	"strings"

	"gosonic/internal/catalog"
)

const syntheticAlbumPrefix = "__single__:"

// isMuseAmp detects Lakr233/MuseAmp requests via its fixed Subsonic client name ("c=museamp").
func isMuseAmp(r *http.Request) bool {
	return strings.EqualFold(strings.TrimSpace(param(r, "c")), "museamp")
}

// syntheticAlbumID derives a stable album ID for album-less single tracks so clients like
// MuseAmp (which validate albumID.isCatalogID) never receive an empty albumId.
func syntheticAlbumID(pluginID, rawTrackID string) string {
	return catalog.EncodeID(catalog.KindAlbum, pluginID, syntheticAlbumPrefix+rawTrackID)
}

func parseSyntheticAlbumRawID(rawID string) (rawTrackID string, ok bool) {
	return strings.CutPrefix(rawID, syntheticAlbumPrefix)
}

// applyMuseAmpProfile normalizes outgoing Subsonic payloads to satisfy MuseAmp's strict
// contract: pure-numeric catalog IDs, non-empty albumId on tracks, and m4a/audio/mp4 metadata.
func (s *Server) applyMuseAmpProfile(resp *Subsonic) {
	if resp == nil {
		return
	}
	if resp.Song != nil {
		s.adaptChild(resp.Song)
	}
	if resp.AlbumWithSongsID3 != nil {
		s.adaptAlbumID3(&resp.AlbumWithSongsID3.AlbumID3)
		s.adaptChildren(resp.AlbumWithSongsID3.Song)
	}
	if resp.SearchResult3 != nil {
		s.adaptArtistsID3(resp.SearchResult3.Artist)
		s.adaptAlbumsID3(resp.SearchResult3.Album)
		s.adaptChildren(resp.SearchResult3.Song)
	}
	if resp.SearchResult2 != nil {
		s.adaptArtists(resp.SearchResult2.Artist)
		s.adaptChildren(resp.SearchResult2.Album)
		s.adaptChildren(resp.SearchResult2.Song)
	}
	if resp.ArtistWithAlbumsID3 != nil {
		s.adaptArtistID3(&resp.ArtistWithAlbumsID3.ArtistID3)
		s.adaptAlbumsID3(resp.ArtistWithAlbumsID3.Album)
	}
	if resp.Artists != nil {
		for i := range resp.Artists.Index {
			s.adaptArtistsID3(resp.Artists.Index[i].Artist)
		}
	}
	if resp.AlbumList != nil {
		s.adaptChildren(resp.AlbumList.Album)
	}
	if resp.AlbumList2 != nil {
		s.adaptAlbumsID3(resp.AlbumList2.Album)
	}
	if resp.Directory != nil {
		resp.Directory.ID = s.store.NumericID(resp.Directory.ID)
		resp.Directory.Parent = s.store.NumericID(resp.Directory.Parent)
		resp.Directory.ArtistID = s.store.NumericID(resp.Directory.ArtistID)
		resp.Directory.CoverArt = s.store.NumericID(resp.Directory.CoverArt)
		s.adaptChildren(resp.Directory.Child)
	}
	if resp.Playlist != nil {
		resp.Playlist.ID = s.store.NumericID(resp.Playlist.ID)
		resp.Playlist.CoverArt = s.store.NumericID(resp.Playlist.CoverArt)
		s.adaptChildren(resp.Playlist.Entry)
	}
	if resp.Playlists != nil {
		for i := range resp.Playlists.Playlist {
			resp.Playlists.Playlist[i].ID = s.store.NumericID(resp.Playlists.Playlist[i].ID)
			resp.Playlists.Playlist[i].CoverArt = s.store.NumericID(resp.Playlists.Playlist[i].CoverArt)
		}
	}
	if resp.RandomSongs != nil {
		s.adaptChildren(resp.RandomSongs.Songs)
	}
	if resp.SongsByGenre != nil {
		s.adaptChildren(resp.SongsByGenre.Songs)
	}
	if resp.TopSongs != nil {
		s.adaptChildren(resp.TopSongs.Song)
	}
	if resp.SimilarSongs != nil {
		s.adaptChildren(resp.SimilarSongs.Song)
	}
	if resp.SimilarSongs2 != nil {
		s.adaptChildren(resp.SimilarSongs2.Song)
	}
	if resp.Starred != nil {
		s.adaptArtists(resp.Starred.Artist)
		s.adaptChildren(resp.Starred.Album)
		s.adaptChildren(resp.Starred.Song)
	}
	if resp.Starred2 != nil {
		s.adaptArtistsID3(resp.Starred2.Artist)
		s.adaptAlbumsID3(resp.Starred2.Album)
		s.adaptChildren(resp.Starred2.Song)
	}
	if resp.NowPlaying != nil {
		for i := range resp.NowPlaying.Entry {
			s.adaptChild(&resp.NowPlaying.Entry[i].Child)
		}
	}
	if resp.PlayQueue != nil {
		s.adaptChildren(resp.PlayQueue.Entry)
		resp.PlayQueue.Current = s.store.NumericID(resp.PlayQueue.Current)
	}
}

func (s *Server) adaptChildren(items []Child) {
	for i := range items {
		s.adaptChild(&items[i])
	}
}

func (s *Server) adaptChild(c *Child) {
	if !c.IsDir {
		if c.AlbumID == "" {
			if kind, pid, rawID, err := catalog.DecodeID(c.ID); err == nil && kind == catalog.KindTrack {
				c.AlbumID = syntheticAlbumID(pid, rawID)
			}
		}
		if c.Suffix != "m4a" && c.Suffix != "mp4" {
			// Clear raw upstream size because stream.view will transcode to M4A with a different byte size.
			c.Size = 0
		}
		c.Suffix = "m4a"
		c.ContentType = "audio/mp4"
	}
	c.ID = s.store.NumericID(c.ID)
	c.Parent = s.store.NumericID(c.Parent)
	c.AlbumID = s.store.NumericID(c.AlbumID)
	c.ArtistID = s.store.NumericID(c.ArtistID)
	c.CoverArt = s.store.NumericID(c.CoverArt)
	for i := range c.Artists {
		c.Artists[i].ID = s.store.NumericID(c.Artists[i].ID)
	}
}

func (s *Server) adaptAlbumsID3(items []AlbumID3) {
	for i := range items {
		s.adaptAlbumID3(&items[i])
	}
}

func (s *Server) adaptAlbumID3(al *AlbumID3) {
	al.ID = s.store.NumericID(al.ID)
	al.ArtistID = s.store.NumericID(al.ArtistID)
	al.CoverArt = s.store.NumericID(al.CoverArt)
	for i := range al.Artists {
		al.Artists[i].ID = s.store.NumericID(al.Artists[i].ID)
	}
}

func (s *Server) adaptArtistsID3(items []ArtistID3) {
	for i := range items {
		s.adaptArtistID3(&items[i])
	}
}

func (s *Server) adaptArtistID3(ar *ArtistID3) {
	ar.ID = s.store.NumericID(ar.ID)
	ar.CoverArt = s.store.NumericID(ar.CoverArt)
}

func (s *Server) adaptArtists(items []Artist) {
	for i := range items {
		items[i].ID = s.store.NumericID(items[i].ID)
		items[i].CoverArt = s.store.NumericID(items[i].CoverArt)
	}
}
