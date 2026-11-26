package subsonic

import (
	"cmp"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"gosonic/internal/catalog"
	"gosonic/internal/lyrics"
	"gosonic/internal/music"
	"gosonic/internal/stream"
)

func (s *Server) trackToChild(pluginID string, track music.Track) Child {
	cid := s.store.PutTrack(pluginID, track)
	ext := "mp3"
	var bitRate int32
	var size int64
	if te, ok := s.store.GetTrack(cid); ok {
		ext = cmp.Or(te.StreamExt, ext)
		bitRate = int32(te.BitRate)
		size = te.Size
	}

	coverID := s.store.RegisterCover(pluginID, track.Album.ImageURL)
	artistName := track.ArtistNames()
	artistID, refs := buildArtistRefs(pluginID, track.Artists)

	var albumID string
	if track.Album.ID != "" {
		albumID = catalog.EncodeID(catalog.KindAlbum, pluginID, track.Album.ID)
	}
	parent := cmp.Or(albumID, catalog.EncodeID(catalog.KindRoot, pluginID, "home"))

	itemType, mediaType := "music", "song"
	if track.ShowID != "" {
		itemType, mediaType = "podcast", "podcast"
	}

	return Child{
		ID:            cid,
		Parent:        parent,
		IsDir:         false,
		Title:         track.Name,
		Album:         track.Album.Name,
		Artist:        artistName,
		Year:          parseYear(track.Album.Released),
		CoverArt:      coverID,
		Size:          size,
		ContentType:   stream.ContentTypeForFormat(ext),
		Suffix:        ext,
		Duration:      int32(max(track.Duration/1000, 0)),
		BitRate:       bitRate,
		Path:          pluginID + "/" + safeSegment(artistName) + "/" + safeSegment(track.Name) + "." + ext,
		AlbumID:       albumID,
		ArtistID:      artistID,
		Type:          itemType,
		MediaType:     mediaType,
		Artists:       Array[ArtistID3Ref](refs),
		DisplayArtist: artistName,
	}
}

func (s *Server) albumToID3(pluginID string, album music.Album, songCount int, totalDurMs int64) AlbumID3 {
	cid := s.store.PutAlbum(pluginID, album)
	artistName := joinArtistNames(album.Artists)
	artistID, refs := buildArtistRefs(pluginID, album.Artists)

	var starred *time.Time
	if album.Saved {
		now := time.Now().UTC()
		starred = &now
	}
	return AlbumID3{
		ID:            cid,
		Name:          album.Name,
		Artist:        artistName,
		ArtistID:      artistID,
		CoverArt:      s.store.RegisterCover(pluginID, album.ImageURL),
		SongCount:     int32(songCount),
		Duration:      int32(totalDurMs / 1000),
		Created:       parseDate(album.Released),
		Year:          parseYear(album.Released),
		Starred:       starred,
		Artists:       Array[ArtistID3Ref](refs),
		DisplayArtist: artistName,
	}
}

func (s *Server) albumToChild(pluginID string, album music.Album) Child {
	c := albumID3ToChild(s.albumToID3(pluginID, album, 0, 0))
	c.Parent = catalog.EncodeID(catalog.KindRoot, pluginID, "home")
	return c
}

func albumID3ToChild(al AlbumID3) Child {
	created := al.Created
	return Child{
		ID:            al.ID,
		IsDir:         true,
		Title:         al.Name,
		Name:          al.Name,
		Album:         al.Name,
		Artist:        al.Artist,
		Year:          al.Year,
		CoverArt:      al.CoverArt,
		Created:       &created,
		Starred:       al.Starred,
		AlbumID:       al.ID,
		ArtistID:      al.ArtistID,
		DisplayArtist: al.DisplayArtist,
	}
}

func (s *Server) artistToID3(pluginID string, artist music.Artist, albumCount int) ArtistID3 {
	cid := s.store.PutArtist(pluginID, artist)
	var starred *time.Time
	if artist.Following {
		now := time.Now().UTC()
		starred = &now
	}
	return ArtistID3{
		ID:             cid,
		Name:           artist.Name,
		CoverArt:       s.store.RegisterCover(pluginID, artist.ImageURL),
		ArtistImageURL: artist.ImageURL,
		AlbumCount:     int32(albumCount),
		Starred:        starred,
	}
}

func artistID3ToLegacy(a ArtistID3) Artist {
	return Artist{
		ID:             a.ID,
		Name:           a.Name,
		CoverArt:       a.CoverArt,
		ArtistImageURL: a.ArtistImageURL,
		Starred:        a.Starred,
	}
}

func (s *Server) playlistToSubsonic(pluginID string, pl music.Playlist, ownerFallback string) Playlist {
	cid := s.store.PutPlaylist(pluginID, pl)
	coverID := s.store.RegisterCover(pluginID, pl.ImageURL)
	if coverID == "" && len(pl.Tracks) > 0 {
		coverID = s.store.RegisterCover(pluginID, pl.Tracks[0].Album.ImageURL)
	}
	var durMs int64
	for _, tr := range pl.Tracks {
		durMs += tr.Duration
	}
	now := time.Now().UTC()
	return Playlist{
		ID:        cid,
		Name:      pl.Name,
		Comment:   pl.Description,
		Owner:     cmp.Or(pl.Owner, ownerFallback),
		Public:    !pl.Mine,
		SongCount: int32(max(pl.TrackCount, len(pl.Tracks))),
		Duration:  int32(durMs / 1000),
		Created:   now,
		Changed:   now,
		CoverArt:  coverID,
		Readonly:  pl.Fixed || !pl.Mine,
	}
}

func (s *Server) playlistWithSongs(pluginID string, pl music.Playlist, ownerFallback string) *PlaylistWithSongs {
	entries := make([]Child, 0, len(pl.Tracks))
	for i, tr := range pl.Tracks {
		c := s.trackToChild(pluginID, tr)
		c.Track = int32(i + 1)
		entries = append(entries, c)
	}
	return &PlaylistWithSongs{
		Playlist: s.playlistToSubsonic(pluginID, pl, ownerFallback),
		Entry:    entries,
	}
}

func (s *Server) showToPodcastChannel(pluginID string, sh music.Show, episodes []music.Track) PodcastChannel {
	cid := catalog.EncodeID(catalog.KindShow, pluginID, sh.ID)
	ch := PodcastChannel{
		ID:               cid,
		Title:            sh.Name,
		Description:      sh.Description,
		CoverArt:         s.store.RegisterCover(pluginID, sh.ImageURL),
		OriginalImageURL: sh.ImageURL,
		Status:           "completed",
	}
	for _, ep := range episodes {
		child := s.trackToChild(pluginID, ep)
		var pub *time.Time
		if ep.Published != "" {
			t := parseDate(ep.Published)
			pub = &t
		}
		ch.Episode = append(ch.Episode, PodcastEpisode{
			Child:       child,
			StreamID:    child.ID,
			ChannelID:   cid,
			Description: ep.Description,
			Status:      "completed",
			PublishDate: pub,
		})
	}
	return ch
}

func buildStructuredLyrics(src *music.Lyrics, artist, title string) []StructuredLyric {
	if src == nil {
		return nil
	}
	lines := lyrics.FromSource(src)
	if len(lines) == 0 {
		raw := strings.TrimSpace(src.LRC)
		if raw == "" {
			return nil
		}
		var plain []LyricLine
		for _, row := range strings.Split(raw, "\n") {
			if row = strings.TrimSpace(row); row != "" {
				plain = append(plain, LyricLine{Value: row})
			}
		}
		if len(plain) == 0 {
			return nil
		}
		return []StructuredLyric{{DisplayArtist: artist, DisplayTitle: title, Lang: "xxx", Synced: false, Line: plain}}
	}

	lang := cmp.Or(lyrics.Lang(lines), "xxx")
	mainLines := make([]LyricLine, 0, len(lines))
	var transLines []LyricLine
	for _, l := range lines {
		ms := l.At.Milliseconds()
		mainMs := ms
		mainLines = append(mainLines, LyricLine{Start: &mainMs, Value: l.Text})
		if strings.TrimSpace(l.Translation) != "" {
			transMs := ms
			transLines = append(transLines, LyricLine{Start: &transMs, Value: l.Translation})
		}
	}
	out := []StructuredLyric{{DisplayArtist: artist, DisplayTitle: title, Lang: lang, Synced: true, Line: mainLines}}
	if len(transLines) > 0 {
		out = append(out, StructuredLyric{DisplayArtist: artist, DisplayTitle: title, Lang: "zho", Synced: true, Line: transLines})
	}
	return out
}

func buildPlainLyrics(src *music.Lyrics) string {
	if src == nil {
		return ""
	}
	lines := lyrics.FromSource(src)
	if len(lines) == 0 {
		return strings.TrimSpace(src.LRC)
	}
	parts := make([]string, len(lines))
	for i, l := range lines {
		parts[i] = l.Text
	}
	return strings.Join(parts, "\n")
}

// buildLRCLyrics preserves raw LRC timestamps when available or formats structured lines as [mm:ss.xx] LRC.
func buildLRCLyrics(src *music.Lyrics) string {
	if src == nil {
		return ""
	}
	if raw := strings.TrimSpace(src.LRC); raw != "" {
		return raw
	}
	lines := lyrics.FromSource(src)
	if len(lines) == 0 {
		return ""
	}
	parts := make([]string, len(lines))
	for i, l := range lines {
		ms := max(l.At.Milliseconds(), 0)
		mins := ms / 60000
		secs := (ms % 60000) / 1000
		centis := (ms % 1000) / 10
		parts[i] = fmt.Sprintf("[%02d:%02d.%02d]%s", mins, secs, centis, l.Text)
	}
	return strings.Join(parts, "\n")
}

func buildArtistRefs(pluginID string, artists []music.Artist) (string, []ArtistID3Ref) {
	var primaryID string
	refs := make([]ArtistID3Ref, 0, len(artists))
	for i, a := range artists {
		var aid string
		if a.ID != "" {
			aid = catalog.EncodeID(catalog.KindArtist, pluginID, a.ID)
			if i == 0 {
				primaryID = aid
			}
		}
		if a.Name != "" {
			refs = append(refs, ArtistID3Ref{ID: aid, Name: a.Name})
		}
	}
	return primaryID, refs
}

func indexLetter(name string) string {
	for _, r := range strings.TrimSpace(name) {
		if unicode.IsLetter(r) {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
				return string(unicode.ToUpper(r))
			}
		}
		break
	}
	return "#"
}

func joinArtistNames(artists []music.Artist) string {
	names := make([]string, 0, len(artists))
	for _, a := range artists {
		if a.Name != "" {
			names = append(names, a.Name)
		}
	}
	return strings.Join(names, ", ")
}

func parseYear(s string) int32 {
	s = strings.TrimSpace(s)
	if len(s) < 4 {
		return 0
	}
	y, err := strconv.Atoi(s[:4])
	if err != nil || y < 1000 || y > 9999 {
		return 0
	}
	return int32(y)
}

func parseDate(s string) time.Time {
	s = strings.TrimSpace(s)
	for _, layout := range []string{time.RFC3339, "2006-01-02", "2006-01", "2006"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return time.Unix(0, 0).UTC()
}

func safeSegment(s string) string {
	return cmp.Or(strings.TrimSpace(strings.ReplaceAll(s, "/", "_")), "unknown")
}

func slicePage[T any](items []T, offset, count int) []T {
	offset = max(offset, 0)
	if offset >= len(items) {
		return nil
	}
	items = items[offset:]
	if count > 0 && len(items) > count {
		items = items[:count]
	}
	return items
}
