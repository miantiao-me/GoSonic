// Package music defines the MyGo Music compatible domain types exchanged with plugins.
// Adapted from egoist/mygo-music (AGPL-3.0) on 2026-11-24.
package music

import (
	"errors"
	"strings"
)

type Artist struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	ImageURL  string `json:"imageUrl,omitempty"`
	Following bool   `json:"following,omitempty"`
}

type Album struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	ImageURL string   `json:"imageUrl,omitempty"`
	Artists  []Artist `json:"artists,omitempty"`
	Released string   `json:"released,omitempty"`
	Saved    bool     `json:"saved,omitempty"`
}

type Track struct {
	ID          string   `json:"id"`
	Source      string   `json:"source,omitempty"`
	Name        string   `json:"name"`
	Artists     []Artist `json:"artists,omitempty"`
	Album       Album    `json:"album"`
	Duration    int64    `json:"duration"` // milliseconds
	URL         string   `json:"url,omitempty"`
	Unavailable bool     `json:"unavailable,omitempty"`
	ShowID      string   `json:"showId,omitempty"`
	Description string   `json:"description,omitempty"`
	Published   string   `json:"published,omitempty"`
}

// ArtistNames joins track artist names as a credit string.
func (t *Track) ArtistNames() string {
	names := make([]string, len(t.Artists))
	for i, a := range t.Artists {
		names[i] = a.Name
	}
	return strings.Join(names, ", ")
}

type Playlist struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	ImageURL    string  `json:"imageUrl,omitempty"`
	Description string  `json:"description,omitempty"`
	Owner       string  `json:"owner,omitempty"`
	TrackCount  int     `json:"trackCount,omitempty"`
	Mine        bool    `json:"mine,omitempty"`
	Saved       bool    `json:"saved,omitempty"`
	Fixed       bool    `json:"fixed,omitempty"`
	Tracks      []Track `json:"tracks,omitempty"`
}

type ArtistPage struct {
	Artist Artist  `json:"artist"`
	Tracks []Track `json:"tracks,omitempty"`
	Albums []Album `json:"albums,omitempty"`
}

type AlbumPage struct {
	Album  Album   `json:"album"`
	Tracks []Track `json:"tracks,omitempty"`
}

type Account struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	ImageURL string `json:"imageUrl,omitempty"`
	Page     string `json:"page,omitempty"`
}

type SearchKind string

const (
	SearchTracks    SearchKind = "tracks"
	SearchAlbums    SearchKind = "albums"
	SearchArtists   SearchKind = "artists"
	SearchPlaylists SearchKind = "playlists"
	SearchShows     SearchKind = "shows"
)

type SearchResult struct {
	Tracks    []Track    `json:"tracks,omitempty"`
	Albums    []Album    `json:"albums,omitempty"`
	Artists   []Artist   `json:"artists,omitempty"`
	Playlists []Playlist `json:"playlists,omitempty"`
	Shows     []Show     `json:"shows,omitempty"`
	More      bool       `json:"more,omitempty"`
}

type Page struct {
	Tracks []Track `json:"tracks,omitempty"`
	More   bool    `json:"more,omitempty"`
}

type AlbumList struct {
	Albums []Album `json:"albums,omitempty"`
	More   bool    `json:"more,omitempty"`
}

type Show struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	ImageURL      string `json:"imageUrl,omitempty"`
	Description   string `json:"description,omitempty"`
	Publisher     string `json:"publisher,omitempty"`
	PublisherPage string `json:"publisherPage,omitempty"`
	EpisodeCount  int    `json:"episodeCount,omitempty"`
	Subscribed    bool   `json:"subscribed,omitempty"`
}

type ShowPage struct {
	Show     Show    `json:"show"`
	Episodes []Track `json:"episodes,omitempty"`
	More     bool    `json:"more,omitempty"`
}

type Station struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	ImageURL    string `json:"imageUrl,omitempty"`
}

type Browse struct {
	Title       string    `json:"title,omitempty"`
	Subtitle    string    `json:"subtitle,omitempty"`
	ImageURL    string    `json:"imageUrl,omitempty"`
	Description string    `json:"description,omitempty"`
	Sections    []Section `json:"sections,omitempty"`
}

type Section struct {
	Title     string     `json:"title,omitempty"`
	Tracks    []Track    `json:"tracks,omitempty"`
	Albums    []Album    `json:"albums,omitempty"`
	Artists   []Artist   `json:"artists,omitempty"`
	Playlists []Playlist `json:"playlists,omitempty"`
	Shows     []Show     `json:"shows,omitempty"`
	Stations  []Station  `json:"stations,omitempty"`
	Links     []Link     `json:"links,omitempty"`
	MorePage  string     `json:"morePage,omitempty"`
	Empty     string     `json:"empty,omitempty"`
	PageTitle string     `json:"pageTitle,omitempty"`
	Subtitle  string     `json:"subtitle,omitempty"`
}

type Link struct {
	Title    string `json:"title"`
	Subtitle string `json:"subtitle,omitempty"`
	ImageURL string `json:"imageUrl,omitempty"`
	Page     string `json:"page"`
}

type NavItem struct {
	Title   string `json:"title"`
	Page    string `json:"page,omitempty"`
	Builtin string `json:"builtin,omitempty"`
	Icon    string `json:"icon,omitempty"`
}

type Stream struct {
	URL     string            `json:"url"`
	Type    string            `json:"type"` // mp3, flac, ogg, wav, m4a or aac
	Quality string            `json:"quality,omitempty"`
	BitRate int               `json:"bitRate,omitempty"`
	Size    int64             `json:"size,omitempty"`
	Peak    float64           `json:"peak,omitempty"`
	Gain    float64           `json:"gain,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

type Lyrics struct {
	LRC         string      `json:"lrc,omitempty"`
	Translation string      `json:"translation,omitempty"`
	Lines       []LyricLine `json:"lines,omitempty"`
}

type LyricLine struct {
	Start       int64       `json:"start"`
	End         int64       `json:"end,omitempty"`
	Text        string      `json:"text,omitempty"`
	Translation string      `json:"translation,omitempty"`
	Words       []LyricWord `json:"words,omitempty"`
}

type LyricWord struct {
	Start int64  `json:"start"`
	End   int64  `json:"end"`
	Text  string `json:"text"`
}

type Playback string

const (
	PlaybackStream Playback = "stream"
	PlaybackRemote Playback = "remote"
)

type Setting struct {
	Key     string          `json:"key"`
	Label   string          `json:"label"`
	Help    string          `json:"help,omitempty"`
	Link    string          `json:"link,omitempty"`
	Type    string          `json:"type,omitempty"`
	Options []SettingOption `json:"options,omitempty"`
}

type SettingOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

type Info struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Version    string    `json:"version,omitempty"`
	Playback   Playback  `json:"playback"`
	Settings   []Setting `json:"settings,omitempty"`
	Navigation []NavItem `json:"navigation,omitempty"`
}

type SignInPrompt struct {
	QR   string `json:"qr,omitempty"`
	Text string `json:"text,omitempty"`
}

var (
	ErrSignIn      = errors.New("sign in first")
	ErrSetup       = errors.New("the plugin needs setting up")
	ErrUnavailable = errors.New("not available")
	ErrUnsupported = errors.New("not supported by this source")
)

// Fail attaches a plugin-provided message to one of the sentinel errors above.
func Fail(kind error, reason string) error {
	if reason == "" {
		return kind
	}
	return &failure{kind: kind, reason: reason}
}

type failure struct {
	kind   error
	reason string
}

func (f *failure) Error() string { return f.kind.Error() + ": " + f.reason }
func (f *failure) Unwrap() error { return f.kind }
