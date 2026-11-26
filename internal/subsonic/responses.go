// Package subsonic implements a Subsonic 1.16.1 + OpenSubsonic compatible REST API
// backed by MyGo Music plugins.
package subsonic

import (
	"encoding/json"
	"encoding/xml"
	"time"
)

const (
	APIVersion    = "1.16.1"
	ServerType    = "GoSonic"
	ServerVersion = "0.1.0"
)

// Standard Subsonic API error codes.
const (
	ErrGeneric            = 0
	ErrMissingParam       = 10
	ErrIncompatibleClient = 20
	ErrIncompatibleServer = 30
	ErrWrongAuth          = 40
	ErrNotAuthorized      = 50
	ErrDataNotFound       = 70
)

// Array marshals empty slices as [] rather than null in JSON.
type Array[T any] []T

func (a Array[T]) MarshalJSON() ([]byte, error) {
	if len(a) == 0 {
		return []byte("[]"), nil
	}
	return json.Marshal([]T(a))
}

type JSONWrapper struct {
	Subsonic Subsonic `json:"subsonic-response"`
}

type Subsonic struct {
	XMLName                xml.Name                `xml:"http://subsonic.org/restapi subsonic-response" json:"-"`
	Status                 string                  `xml:"status,attr"                                   json:"status"`
	Version                string                  `xml:"version,attr"                                  json:"version"`
	Type                   string                  `xml:"type,attr"                                     json:"type"`
	ServerVersion          string                  `xml:"serverVersion,attr"                            json:"serverVersion"`
	OpenSubsonic           bool                    `xml:"openSubsonic,attr,omitempty"                   json:"openSubsonic,omitempty"`
	Error                  *Error                  `xml:"error,omitempty"                               json:"error,omitempty"`
	OpenSubsonicExtensions *OpenSubsonicExtensions `xml:"openSubsonicExtensions,omitempty"              json:"openSubsonicExtensions,omitempty"`
	License                *License                `xml:"license,omitempty"                             json:"license,omitempty"`
	MusicFolders           *MusicFolders           `xml:"musicFolders,omitempty"                        json:"musicFolders,omitempty"`
	Indexes                *Indexes                `xml:"indexes,omitempty"                             json:"indexes,omitempty"`
	Directory              *Directory              `xml:"directory,omitempty"                           json:"directory,omitempty"`
	User                   *User                   `xml:"user,omitempty"                                json:"user,omitempty"`
	Users                  *Users                  `xml:"users,omitempty"                               json:"users,omitempty"`
	AlbumList              *AlbumList              `xml:"albumList,omitempty"                           json:"albumList,omitempty"`
	AlbumList2             *AlbumList2             `xml:"albumList2,omitempty"                          json:"albumList2,omitempty"`
	Playlists              *Playlists              `xml:"playlists,omitempty"                           json:"playlists,omitempty"`
	Playlist               *PlaylistWithSongs      `xml:"playlist,omitempty"                            json:"playlist,omitempty"`
	SearchResult2          *SearchResult2          `xml:"searchResult2,omitempty"                       json:"searchResult2,omitempty"`
	SearchResult3          *SearchResult3          `xml:"searchResult3,omitempty"                       json:"searchResult3,omitempty"`
	Starred                *Starred                `xml:"starred,omitempty"                             json:"starred,omitempty"`
	Starred2               *Starred2               `xml:"starred2,omitempty"                            json:"starred2,omitempty"`
	NowPlaying             *NowPlaying             `xml:"nowPlaying,omitempty"                          json:"nowPlaying,omitempty"`
	Song                   *Child                  `xml:"song,omitempty"                                json:"song,omitempty"`
	RandomSongs            *Songs                  `xml:"randomSongs,omitempty"                         json:"randomSongs,omitempty"`
	SongsByGenre           *Songs                  `xml:"songsByGenre,omitempty"                        json:"songsByGenre,omitempty"`
	Genres                 *Genres                 `xml:"genres,omitempty"                              json:"genres,omitempty"`
	Artists                *Artists                `xml:"artists,omitempty"                             json:"artists,omitempty"`
	ArtistWithAlbumsID3    *ArtistWithAlbumsID3    `xml:"artist,omitempty"                              json:"artist,omitempty"`
	AlbumWithSongsID3      *AlbumWithSongsID3      `xml:"album,omitempty"                               json:"album,omitempty"`
	AlbumInfo              *AlbumInfo              `xml:"albumInfo,omitempty"                           json:"albumInfo,omitempty"`
	ArtistInfo             *ArtistInfo             `xml:"artistInfo,omitempty"                          json:"artistInfo,omitempty"`
	ArtistInfo2            *ArtistInfo2            `xml:"artistInfo2,omitempty"                         json:"artistInfo2,omitempty"`
	SimilarSongs           *SimilarSongs           `xml:"similarSongs,omitempty"                        json:"similarSongs,omitempty"`
	SimilarSongs2          *SimilarSongs2          `xml:"similarSongs2,omitempty"                       json:"similarSongs2,omitempty"`
	TopSongs               *TopSongs               `xml:"topSongs,omitempty"                            json:"topSongs,omitempty"`
	ScanStatus             *ScanStatus             `xml:"scanStatus,omitempty"                          json:"scanStatus,omitempty"`
	Lyrics                 *Lyrics                 `xml:"lyrics,omitempty"                              json:"lyrics,omitempty"`
	LyricsList             *LyricsList             `xml:"lyricsList,omitempty"                          json:"lyricsList,omitempty"`
	Podcasts               *Podcasts               `xml:"podcasts,omitempty"                            json:"podcasts,omitempty"`
	NewestPodcasts         *NewestPodcasts         `xml:"newestPodcasts,omitempty"                      json:"newestPodcasts,omitempty"`
	InternetRadioStations  *InternetRadioStations  `xml:"internetRadioStations,omitempty"               json:"internetRadioStations,omitempty"`
	PlayQueue              *PlayQueue              `xml:"playQueue,omitempty"                           json:"playQueue,omitempty"`
	Bookmarks              *Bookmarks              `xml:"bookmarks,omitempty"                           json:"bookmarks,omitempty"`
	Shares                 *Shares                 `xml:"shares,omitempty"                              json:"shares,omitempty"`
}

func okResponse() Subsonic {
	return Subsonic{
		Status:        "ok",
		Version:       APIVersion,
		Type:          ServerType,
		ServerVersion: ServerVersion,
		OpenSubsonic:  true,
	}
}

func errResponse(code int, message string) Subsonic {
	return Subsonic{
		Status:        "failed",
		Version:       APIVersion,
		Type:          ServerType,
		ServerVersion: ServerVersion,
		OpenSubsonic:  true,
		Error:         &Error{Code: code, Message: message},
	}
}

type Error struct {
	Code    int    `xml:"code,attr"    json:"code"`
	Message string `xml:"message,attr" json:"message"`
}

type OpenSubsonicExtension struct {
	Name     string  `xml:"name,attr" json:"name"`
	Versions []int32 `xml:"versions"  json:"versions"`
}

type OpenSubsonicExtensions []OpenSubsonicExtension

type License struct {
	Valid bool `xml:"valid,attr" json:"valid"`
}

type MusicFolder struct {
	ID   int    `xml:"id,attr"   json:"id"`
	Name string `xml:"name,attr" json:"name"`
}

type MusicFolders struct {
	Folders []MusicFolder `xml:"musicFolder" json:"musicFolder,omitempty"`
}

type User struct {
	Username            string `xml:"username,attr"            json:"username"`
	ScrobblingEnabled   bool   `xml:"scrobblingEnabled,attr"   json:"scrobblingEnabled"`
	AdminRole           bool   `xml:"adminRole,attr"           json:"adminRole"`
	SettingsRole        bool   `xml:"settingsRole,attr"        json:"settingsRole"`
	DownloadRole        bool   `xml:"downloadRole,attr"        json:"downloadRole"`
	UploadRole          bool   `xml:"uploadRole,attr"          json:"uploadRole"`
	PlaylistRole        bool   `xml:"playlistRole,attr"        json:"playlistRole"`
	CoverArtRole        bool   `xml:"coverArtRole,attr"        json:"coverArtRole"`
	CommentRole         bool   `xml:"commentRole,attr"         json:"commentRole"`
	PodcastRole         bool   `xml:"podcastRole,attr"         json:"podcastRole"`
	StreamRole          bool   `xml:"streamRole,attr"          json:"streamRole"`
	JukeboxRole         bool   `xml:"jukeboxRole,attr"         json:"jukeboxRole"`
	ShareRole           bool   `xml:"shareRole,attr"           json:"shareRole"`
	VideoConversionRole bool   `xml:"videoConversionRole,attr" json:"videoConversionRole"`
	Folder              []int  `xml:"folder,omitempty"         json:"folder,omitempty"`
}

type Users struct {
	User []User `xml:"user" json:"user,omitempty"`
}

type ArtistID3Ref struct {
	ID   string `xml:"id,attr"   json:"id"`
	Name string `xml:"name,attr" json:"name"`
}

type Child struct {
	ID            string              `xml:"id,attr"                      json:"id"`
	Parent        string              `xml:"parent,attr,omitempty"        json:"parent,omitempty"`
	IsDir         bool                `xml:"isDir,attr"                   json:"isDir"`
	Title         string              `xml:"title,attr"                   json:"title"`
	Name          string              `xml:"name,attr,omitempty"          json:"name,omitempty"`
	Album         string              `xml:"album,attr,omitempty"         json:"album,omitempty"`
	Artist        string              `xml:"artist,attr,omitempty"        json:"artist,omitempty"`
	Track         int32               `xml:"track,attr,omitempty"         json:"track,omitempty"`
	DiscNumber    int32               `xml:"discNumber,attr,omitempty"    json:"discNumber,omitempty"`
	Year          int32               `xml:"year,attr,omitempty"          json:"year,omitempty"`
	Genre         string              `xml:"genre,attr,omitempty"         json:"genre,omitempty"`
	CoverArt      string              `xml:"coverArt,attr,omitempty"      json:"coverArt,omitempty"`
	Size          int64               `xml:"size,attr,omitempty"          json:"size,omitempty"`
	ContentType   string              `xml:"contentType,attr,omitempty"   json:"contentType,omitempty"`
	Suffix        string              `xml:"suffix,attr,omitempty"        json:"suffix,omitempty"`
	Duration      int32               `xml:"duration,attr,omitempty"      json:"duration,omitempty"`
	BitRate       int32               `xml:"bitRate,attr,omitempty"       json:"bitRate,omitempty"`
	Path          string              `xml:"path,attr,omitempty"          json:"path,omitempty"`
	IsVideo       bool                `xml:"isVideo,attr"                 json:"isVideo"`
	Created       *time.Time          `xml:"created,attr,omitempty"       json:"created,omitempty"`
	Starred       *time.Time          `xml:"starred,attr,omitempty"       json:"starred,omitempty"`
	AlbumID       string              `xml:"albumId,attr,omitempty"       json:"albumId,omitempty"`
	ArtistID      string              `xml:"artistId,attr,omitempty"      json:"artistId,omitempty"`
	Type          string              `xml:"type,attr,omitempty"          json:"type,omitempty"`
	MediaType     string              `xml:"mediaType,attr,omitempty"     json:"mediaType,omitempty"`
	Artists       Array[ArtistID3Ref] `xml:"artists,omitempty"            json:"artists,omitempty"`
	DisplayArtist string              `xml:"displayArtist,attr,omitempty" json:"displayArtist,omitempty"`
}

type Songs struct {
	Songs []Child `xml:"song" json:"song,omitempty"`
}

type Directory struct {
	ID         string     `xml:"id,attr"                  json:"id"`
	Parent     string     `xml:"parent,attr,omitempty"    json:"parent,omitempty"`
	Name       string     `xml:"name,attr"                json:"name"`
	Artist     string     `xml:"artist,attr,omitempty"    json:"artist,omitempty"`
	ArtistID   string     `xml:"artistId,attr,omitempty"  json:"artistId,omitempty"`
	CoverArt   string     `xml:"coverArt,attr,omitempty"  json:"coverArt,omitempty"`
	SongCount  int32      `xml:"songCount,attr,omitempty" json:"songCount,omitempty"`
	Duration   int32      `xml:"duration,attr,omitempty"  json:"duration,omitempty"`
	Created    *time.Time `xml:"created,attr,omitempty"   json:"created,omitempty"`
	Child      []Child    `xml:"child"                    json:"child,omitempty"`
}

type Artist struct {
	ID             string     `xml:"id,attr"                       json:"id"`
	Name           string     `xml:"name,attr"                     json:"name"`
	CoverArt       string     `xml:"coverArt,attr,omitempty"       json:"coverArt,omitempty"`
	ArtistImageURL string     `xml:"artistImageUrl,attr,omitempty" json:"artistImageUrl,omitempty"`
	Starred        *time.Time `xml:"starred,attr,omitempty"        json:"starred,omitempty"`
}

type Index struct {
	Name   string   `xml:"name,attr" json:"name"`
	Artist []Artist `xml:"artist"    json:"artist,omitempty"`
}

type Indexes struct {
	LastModified    int64   `xml:"lastModified,attr"    json:"lastModified"`
	IgnoredArticles string  `xml:"ignoredArticles,attr" json:"ignoredArticles"`
	Index           []Index `xml:"index"                json:"index,omitempty"`
	Child           []Child `xml:"child"                json:"child,omitempty"`
}

type ArtistID3 struct {
	ID             string     `xml:"id,attr"                       json:"id"`
	Name           string     `xml:"name,attr"                     json:"name"`
	CoverArt       string     `xml:"coverArt,attr,omitempty"       json:"coverArt,omitempty"`
	ArtistImageURL string     `xml:"artistImageUrl,attr,omitempty" json:"artistImageUrl,omitempty"`
	AlbumCount     int32      `xml:"albumCount,attr"               json:"albumCount"`
	Starred        *time.Time `xml:"starred,attr,omitempty"        json:"starred,omitempty"`
}

type IndexID3 struct {
	Name   string      `xml:"name,attr" json:"name"`
	Artist []ArtistID3 `xml:"artist"    json:"artist,omitempty"`
}

type Artists struct {
	IgnoredArticles string     `xml:"ignoredArticles,attr" json:"ignoredArticles"`
	Index           []IndexID3 `xml:"index"                json:"index,omitempty"`
}

type AlbumID3 struct {
	ID            string              `xml:"id,attr"                      json:"id"`
	Name          string              `xml:"name,attr"                    json:"name"`
	Artist        string              `xml:"artist,attr,omitempty"        json:"artist,omitempty"`
	ArtistID      string              `xml:"artistId,attr,omitempty"      json:"artistId,omitempty"`
	CoverArt      string              `xml:"coverArt,attr,omitempty"      json:"coverArt,omitempty"`
	SongCount     int32               `xml:"songCount,attr"               json:"songCount"`
	Duration      int32               `xml:"duration,attr"                json:"duration"`
	Created       time.Time           `xml:"created,attr"                 json:"created"`
	Year          int32               `xml:"year,attr,omitempty"          json:"year,omitempty"`
	Genre         string              `xml:"genre,attr,omitempty"         json:"genre,omitempty"`
	Starred       *time.Time          `xml:"starred,attr,omitempty"       json:"starred,omitempty"`
	Artists       Array[ArtistID3Ref] `xml:"artists,omitempty"            json:"artists,omitempty"`
	DisplayArtist string              `xml:"displayArtist,attr,omitempty" json:"displayArtist,omitempty"`
}

type ArtistWithAlbumsID3 struct {
	ArtistID3
	Album []AlbumID3 `xml:"album" json:"album,omitempty"`
}

type AlbumWithSongsID3 struct {
	AlbumID3
	Song []Child `xml:"song" json:"song,omitempty"`
}

type AlbumList struct {
	Album []Child `xml:"album" json:"album,omitempty"`
}

type AlbumList2 struct {
	Album []AlbumID3 `xml:"album" json:"album,omitempty"`
}

type Playlist struct {
	ID        string    `xml:"id,attr"                 json:"id"`
	Name      string    `xml:"name,attr"               json:"name"`
	Comment   string    `xml:"comment,attr,omitempty"  json:"comment,omitempty"`
	Owner     string    `xml:"owner,attr,omitempty"    json:"owner,omitempty"`
	Public    bool      `xml:"public,attr"             json:"public"`
	SongCount int32     `xml:"songCount,attr"          json:"songCount"`
	Duration  int32     `xml:"duration,attr"           json:"duration"`
	Created   time.Time `xml:"created,attr"            json:"created"`
	Changed   time.Time `xml:"changed,attr"            json:"changed"`
	CoverArt  string    `xml:"coverArt,attr,omitempty" json:"coverArt,omitempty"`
	Readonly  bool      `xml:"readonly,attr,omitempty" json:"readonly,omitempty"`
}

type Playlists struct {
	Playlist []Playlist `xml:"playlist" json:"playlist,omitempty"`
}

type PlaylistWithSongs struct {
	Playlist
	Entry []Child `xml:"entry" json:"entry,omitempty"`
}

type SearchResult2 struct {
	Artist []Artist `xml:"artist" json:"artist,omitempty"`
	Album  []Child  `xml:"album"  json:"album,omitempty"`
	Song   []Child  `xml:"song"   json:"song,omitempty"`
}

type SearchResult3 struct {
	Artist []ArtistID3 `xml:"artist" json:"artist,omitempty"`
	Album  []AlbumID3  `xml:"album"  json:"album,omitempty"`
	Song   []Child     `xml:"song"   json:"song,omitempty"`
}

type Starred struct {
	Artist []Artist `xml:"artist" json:"artist,omitempty"`
	Album  []Child  `xml:"album"  json:"album,omitempty"`
	Song   []Child  `xml:"song"   json:"song,omitempty"`
}

type Starred2 struct {
	Artist []ArtistID3 `xml:"artist" json:"artist,omitempty"`
	Album  []AlbumID3  `xml:"album"  json:"album,omitempty"`
	Song   []Child     `xml:"song"   json:"song,omitempty"`
}

type NowPlayingEntry struct {
	Child
	Username   string `xml:"username,attr"   json:"username"`
	MinutesAgo int    `xml:"minutesAgo,attr" json:"minutesAgo"`
	PlayerID   int    `xml:"playerId,attr"   json:"playerId"`
	PlayerName string `xml:"playerName,attr" json:"playerName"`
}

type NowPlaying struct {
	Entry []NowPlayingEntry `xml:"entry" json:"entry,omitempty"`
}

type Genre struct {
	Name       string `xml:",chardata"       json:"value"`
	SongCount  int32  `xml:"songCount,attr"  json:"songCount"`
	AlbumCount int32  `xml:"albumCount,attr" json:"albumCount"`
}

type Genres struct {
	Genre []Genre `xml:"genre" json:"genre,omitempty"`
}

type AlbumInfo struct {
	Notes          string `xml:"notes,omitempty"          json:"notes,omitempty"`
	SmallImageURL  string `xml:"smallImageUrl,omitempty"  json:"smallImageUrl,omitempty"`
	MediumImageURL string `xml:"mediumImageUrl,omitempty" json:"mediumImageUrl,omitempty"`
	LargeImageURL  string `xml:"largeImageUrl,omitempty"  json:"largeImageUrl,omitempty"`
}

type ArtistInfoBase struct {
	Biography      string `xml:"biography,omitempty"      json:"biography,omitempty"`
	SmallImageURL  string `xml:"smallImageUrl,omitempty"  json:"smallImageUrl,omitempty"`
	MediumImageURL string `xml:"mediumImageUrl,omitempty" json:"mediumImageUrl,omitempty"`
	LargeImageURL  string `xml:"largeImageUrl,omitempty"  json:"largeImageUrl,omitempty"`
}

type ArtistInfo struct {
	ArtistInfoBase
	SimilarArtist []Artist `xml:"similarArtist,omitempty" json:"similarArtist,omitempty"`
}

type ArtistInfo2 struct {
	ArtistInfoBase
	SimilarArtist []ArtistID3 `xml:"similarArtist,omitempty" json:"similarArtist,omitempty"`
}

type TopSongs struct {
	Song []Child `xml:"song,omitempty" json:"song,omitempty"`
}

type SimilarSongs struct {
	Song []Child `xml:"song,omitempty" json:"song,omitempty"`
}

type SimilarSongs2 struct {
	Song []Child `xml:"song,omitempty" json:"song,omitempty"`
}

type ScanStatus struct {
	Scanning    bool       `xml:"scanning,attr"           json:"scanning"`
	Count       int64      `xml:"count,attr"              json:"count"`
	FolderCount int64      `xml:"folderCount,attr"        json:"folderCount"`
	LastScan    *time.Time `xml:"lastScan,attr,omitempty" json:"lastScan,omitempty"`
}

type Lyrics struct {
	Artist string `xml:"artist,attr,omitempty" json:"artist,omitempty"`
	Title  string `xml:"title,attr,omitempty"  json:"title,omitempty"`
	Value  string `xml:",chardata"             json:"value,omitempty"`
}

type LyricLine struct {
	Start *int64 `xml:"start,attr,omitempty" json:"start,omitempty"`
	Value string `xml:",chardata"            json:"value"`
}

type StructuredLyric struct {
	DisplayArtist string      `xml:"displayArtist,attr,omitempty" json:"displayArtist,omitempty"`
	DisplayTitle  string      `xml:"displayTitle,attr,omitempty"  json:"displayTitle,omitempty"`
	Lang          string      `xml:"lang,attr"                    json:"lang"`
	Line          []LyricLine `xml:"line"                         json:"line"`
	Offset        *int64      `xml:"offset,attr,omitempty"        json:"offset,omitempty"`
	Synced        bool        `xml:"synced,attr"                  json:"synced"`
}

type LyricsList struct {
	StructuredLyrics []StructuredLyric `xml:"structuredLyrics,omitempty" json:"structuredLyrics,omitempty"`
}

type PodcastEpisode struct {
	Child
	StreamID    string     `xml:"streamId,attr,omitempty"    json:"streamId,omitempty"`
	ChannelID   string     `xml:"channelId,attr,omitempty"   json:"channelId,omitempty"`
	Description string     `xml:"description,attr,omitempty" json:"description,omitempty"`
	Status      string     `xml:"status,attr"                json:"status"`
	PublishDate *time.Time `xml:"publishDate,attr,omitempty" json:"publishDate,omitempty"`
}

type PodcastChannel struct {
	ID               string           `xml:"id,attr"                    json:"id"`
	URL              string           `xml:"url,attr,omitempty"         json:"url,omitempty"`
	Title            string           `xml:"title,attr"                 json:"title"`
	Description      string           `xml:"description,attr,omitempty" json:"description,omitempty"`
	CoverArt         string           `xml:"coverArt,attr,omitempty"    json:"coverArt,omitempty"`
	OriginalImageURL string           `xml:"originalImageUrl,attr,omitempty" json:"originalImageUrl,omitempty"`
	Status           string           `xml:"status,attr"                json:"status"`
	Episode          []PodcastEpisode `xml:"episode,omitempty"          json:"episode,omitempty"`
}

type Podcasts struct {
	Channel []PodcastChannel `xml:"channel" json:"channel,omitempty"`
}

type NewestPodcasts struct {
	Episode []PodcastEpisode `xml:"episode" json:"episode,omitempty"`
}

type InternetRadioStation struct {
	ID          string `xml:"id,attr"                  json:"id"`
	Name        string `xml:"name,attr"                json:"name"`
	StreamURL   string `xml:"streamUrl,attr"           json:"streamUrl"`
	HomePageURL string `xml:"homePageUrl,attr,omitempty" json:"homePageUrl,omitempty"`
}

type InternetRadioStations struct {
	Stations []InternetRadioStation `xml:"internetRadioStation" json:"internetRadioStation,omitempty"`
}

type PlayQueue struct {
	Entry     []Child   `xml:"entry,omitempty"        json:"entry,omitempty"`
	Current   string    `xml:"current,attr,omitempty" json:"current,omitempty"`
	Position  int64     `xml:"position,attr,omitempty" json:"position,omitempty"`
	Username  string    `xml:"username,attr"          json:"username"`
	Changed   time.Time `xml:"changed,attr"           json:"changed"`
	ChangedBy string    `xml:"changedBy,attr"         json:"changedBy"`
}

type Bookmarks struct {
	Bookmark []struct{} `xml:"bookmark,omitempty" json:"bookmark,omitempty"`
}

type Shares struct {
	Share []struct{} `xml:"share,omitempty" json:"share,omitempty"`
}
