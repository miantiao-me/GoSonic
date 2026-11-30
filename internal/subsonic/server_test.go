package subsonic

import (
	"bytes"
	"crypto/md5"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"

	"gosonic/internal/catalog"
	"gosonic/internal/config"
	"gosonic/internal/plugin"
	"gosonic/internal/stream"
)

const demoPluginJSON = `{
  "id": "demo",
  "name": "Demo",
  "version": "1.0.0",
  "main": "index.js",
  "playback": "stream",
  "permissions": {},
  "navigation": [
    { "builtin": "home" },
    { "title": "Discover", "page": "discover", "icon": "star" },
    { "builtin": "liked" },
    { "builtin": "savedAlbums" },
    { "builtin": "stations" },
    { "builtin": "shows" }
  ]
}`

const demoPluginJS = `
const artist = { id: "a1", name: "The Examples" };
const album = { id: "al1", name: "First Album", artists: [artist], released: "2026-01-01" };
const tracks = [1, 2, 3].map((n) => ({
  id: "t" + n,
  name: "Song " + n,
  artists: [artist],
  album,
  duration: 12000,
})).concat([{
  id: "single1",
  name: "Loose Single",
  artists: [artist],
  album: { id: "", name: "" },
  duration: 15000,
}]);
const episodes = [1, 2].map((n) => ({
  id: "e" + n,
  name: "Episode " + n,
  artists: [{ id: "host", name: "The Host" }],
  album: { id: "s1", name: "The Show" },
  duration: 12000,
  showId: "s1",
  description: "Episode " + n + " notes",
  published: "2026-02-01",
}));
const showObj = { id: "s1", name: "The Show", publisher: "The Host", description: "A podcast.", episodeCount: 2 };
const stationObj = { id: "st1", name: "Endless", description: "Radio" };

const load = (k, fb) => host.storage.get(k) ?? fb;
const save = (k, v) => host.storage.set(k, v);
const byId = (id) => [...tracks, ...episodes].find((t) => t.id === id);
function playlistsNow() {
  return load("playlists", [{ id: "p1", name: "Favourites", mine: true, trackIds: ["t1", "t2", "t3"] }]);
}
const withTracks = (p) => ({ ...p, tracks: p.trackIds.map(byId).filter(Boolean), trackCount: p.trackIds.length });
function toggled(key, id, on) {
  const set = new Set(load(key, []));
  if (on) set.add(id); else set.delete(id);
  save(key, [...set]);
}

export function home() {
  return {
    title: "Welcome",
    sections: [
      { title: "Picked", tracks, morePage: "discover" },
      { title: "Albums", albums: [album] },
      { title: "Listen", shows: [showObj], stations: [stationObj] },
      { title: "Explore", links: [{ title: "Discover", page: "discover" }] },
    ],
  };
}
export function browse({ page }) {
  if (page !== "discover") { const e = new Error("missing"); e.code = "unavailable"; throw e; }
  return { title: "Discover", sections: [{ title: "Artists", artists: [artist] }, { title: "Songs", tracks }] };
}
export function search({ query, kind, offset }) {
  const q = String(query || "").toLowerCase();
  const found = {
    tracks: tracks.filter((t) => t.name.toLowerCase().includes(q)),
    albums: [album].filter((a) => a.name.toLowerCase().includes(q)),
    artists: [artist].filter((a) => a.name.toLowerCase().includes(q)),
  };
  return { [kind]: offset > 0 ? [] : (found[kind] || []), more: false };
}
export { getAlbum as album, getArtist as artist };
function getAlbum() { return { album, tracks: tracks.filter((t) => t.album.id === album.id) }; }
function getArtist() { return { artist, tracks, albums: [album] }; }
export function playlists() { return playlistsNow().map((p) => ({ ...p, trackIds: undefined, trackCount: p.trackIds.length })); }
export function playlist({ id }) {
  const p = playlistsNow().find((x) => x.id === id);
  if (!p) { const e = new Error("no such playlist"); e.code = "unavailable"; throw e; }
  return withTracks(p);
}
export function createPlaylist({ name }) {
  const all = playlistsNow();
  const made = { id: "p" + Date.now(), name, mine: true, trackIds: [] };
  save("playlists", [...all, made]);
  return withTracks(made);
}
export function renamePlaylist({ id, name }) {
  const all = playlistsNow();
  const p = all.find((x) => x.id === id);
  if (p) { p.name = name; save("playlists", all); }
}
export function deletePlaylist({ id }) {
  save("playlists", playlistsNow().filter((x) => x.id !== id));
}
export function addToPlaylist({ id, trackIds }) {
  const all = playlistsNow();
  const p = all.find((x) => x.id === id);
  if (p) { p.trackIds.push(...trackIds); save("playlists", all); }
}
export function removeFromPlaylist({ id, trackIds }) {
  const all = playlistsNow();
  const p = all.find((x) => x.id === id);
  if (p) { p.trackIds = p.trackIds.filter((x) => !trackIds.includes(x)); save("playlists", all); }
}
export function liked() { return { tracks: load("liked", []).map(byId).filter(Boolean), more: false }; }
export function like({ id, on }) { toggled("liked", id, on); }
export function saveAlbum({ id, on }) { toggled("albums", id, on); }
export function savedAlbums() { return { albums: load("albums", []).length ? [album] : [], more: false }; }
export function shows() { return [showObj]; }
export function show() { return { show: showObj, episodes, more: false }; }
export function stations() { return [stationObj]; }
export function stationNext() { return tracks; }
export function played({ id }) { save("lastPlayed", id); }
export function lyrics({ id }) {
  return { lrc: "[00:01.00]A plain line\n[00:04.00]And another", translation: "[00:01.00]Translated" };
}
export function stream({ id, quality }) {
  if (!byId(id)) { const e = new Error("missing"); e.code = "unavailable"; throw e; }
  return { url: "file://" + host.dir + "/tone.wav", type: "wav", bitRate: 256000, quality };
}
`

func makeTestWAV() []byte {
	const sampleRate = 16000
	numSamples := sampleRate
	dataSize := numSamples * 2
	buf := bytes.NewBuffer(make([]byte, 0, 44+dataSize))
	buf.WriteString("RIFF")
	_ = binary.Write(buf, binary.LittleEndian, uint32(36+dataSize))
	buf.WriteString("WAVEfmt ")
	_ = binary.Write(buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(buf, binary.LittleEndian, uint32(sampleRate))
	_ = binary.Write(buf, binary.LittleEndian, uint32(sampleRate*2))
	_ = binary.Write(buf, binary.LittleEndian, uint16(2))
	_ = binary.Write(buf, binary.LittleEndian, uint16(16))
	buf.WriteString("data")
	_ = binary.Write(buf, binary.LittleEndian, uint32(dataSize))
	for i := range numSamples {
		sample := int16(10000 * math.Sin(2*math.Pi*440*float64(i)/float64(sampleRate)))
		_ = binary.Write(buf, binary.LittleEndian, sample)
	}
	return buf.Bytes()
}

func setupTestServer(t *testing.T) (*httptest.Server, *plugin.Manager, *catalog.Store) {
	t.Helper()
	root := t.TempDir()
	pluginsDir := filepath.Join(root, "plugins")
	plugDir := filepath.Join(pluginsDir, "demo")
	if err := os.MkdirAll(plugDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(plugDir, "plugin.json"), []byte(demoPluginJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(plugDir, "index.js"), []byte(demoPluginJS), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(plugDir, "tone.wav"), makeTestWAV(), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := config.Config{
		Addr:           ":4533",
		DataDir:        root,
		Language:       "en",
		DefaultQuality: "lossless",
		FFmpegPath:     "ffmpeg",
		Users:          []config.User{{Username: "tester", Password: "secret", Admin: true}},
	}
	mgr, err := plugin.NewManager(pluginsDir, filepath.Join(root, "plugin-data"), filepath.Join(root, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	cat := catalog.Open(filepath.Join(root, "catalog.json"))
	proxy := stream.NewProxy("ffmpeg", "lossless", filepath.Join(root, "cache"), cat)
	srv := NewServer(cfg, mgr, cat, proxy)

	e := echo.New()
	srv.Register(e)
	ts := httptest.NewServer(e)
	t.Cleanup(func() {
		ts.Close()
		_ = cat.Close()
		mgr.Close()
	})
	return ts, mgr, cat
}

func tokenAuthQuery(user, pass string) url.Values {
	salt := "mysalt"
	sum := md5.Sum([]byte(pass + salt))
	q := url.Values{}
	q.Set("u", user)
	q.Set("t", hex.EncodeToString(sum[:]))
	q.Set("s", salt)
	q.Set("v", "1.16.1")
	q.Set("c", "GoSonicTest")
	q.Set("f", "json")
	return q
}

func getJSON(t *testing.T, baseURL, endpoint string, q url.Values) Subsonic {
	t.Helper()
	resp, err := http.Get(baseURL + "/rest/" + endpoint + "?" + q.Encode())
	if err != nil {
		t.Fatalf("GET %s failed: %v", endpoint, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s returned HTTP %d", endpoint, resp.StatusCode)
	}
	var wrap JSONWrapper
	if err := json.NewDecoder(resp.Body).Decode(&wrap); err != nil {
		t.Fatalf("decode JSON %s failed: %v", endpoint, err)
	}
	return wrap.Subsonic
}

func TestSubsonicAuthFormatsAndOpenSubsonicExtensions(t *testing.T) {
	ts, _, _ := setupTestServer(t)

	// 1. getOpenSubsonicExtensions works without auth (JSON).
	res := getJSON(t, ts.URL, "getOpenSubsonicExtensions.view", url.Values{"f": {"json"}})
	if res.Status != "ok" || !res.OpenSubsonic || res.OpenSubsonicExtensions == nil || len(*res.OpenSubsonicExtensions) < 2 {
		t.Fatalf("unexpected openSubsonicExtensions: %+v", res)
	}

	// 2. XML default format with enc:hex password
	qXML := url.Values{
		"u": {"tester"},
		"p": {"enc:" + hex.EncodeToString([]byte("secret"))},
		"v": {"1.16.1"},
		"c": {"xml-client"},
	}
	httpResp, err := http.Get(ts.URL + "/rest/ping.view?" + qXML.Encode())
	if err != nil {
		t.Fatal(err)
	}
	defer httpResp.Body.Close()
	if !strings.Contains(httpResp.Header.Get("Content-Type"), "application/xml") {
		t.Fatalf("expected xml content type, got %s", httpResp.Header.Get("Content-Type"))
	}
	var parsedXML Subsonic
	if err := xml.NewDecoder(httpResp.Body).Decode(&parsedXML); err != nil {
		t.Fatalf("decode XML failed: %v", err)
	}
	if parsedXML.Status != "ok" || parsedXML.Type != ServerType {
		t.Fatalf("unexpected XML ping: %+v", parsedXML)
	}

	// 3. POST formPost with token+salt
	form := tokenAuthQuery("tester", "secret")
	postResp, err := http.PostForm(ts.URL+"/rest/ping", form)
	if err != nil {
		t.Fatal(err)
	}
	defer postResp.Body.Close()
	var postWrap JSONWrapper
	if err := json.NewDecoder(postResp.Body).Decode(&postWrap); err != nil {
		t.Fatal(err)
	}
	if postWrap.Subsonic.Status != "ok" {
		t.Fatalf("POST ping failed: %+v", postWrap.Subsonic)
	}

	// 4. Wrong credentials -> error code 40
	bad := tokenAuthQuery("tester", "wrong")
	badRes := getJSON(t, ts.URL, "ping", bad)
	if badRes.Status != "failed" || badRes.Error == nil || badRes.Error.Code != ErrWrongAuth {
		t.Fatalf("expected auth error 40, got %+v", badRes)
	}
}

func TestSubsonicEndToEndDemoPlugin(t *testing.T) {
	ts, _, _ := setupTestServer(t)
	auth := func() url.Values { return tokenAuthQuery("tester", "secret") }

	// Music folders
	mf := getJSON(t, ts.URL, "getMusicFolders", auth())
	if mf.MusicFolders == nil || len(mf.MusicFolders.Folders) != 1 || mf.MusicFolders.Folders[0].Name != "Demo" {
		t.Fatalf("unexpected musicFolders: %+v", mf.MusicFolders)
	}

	// Search3
	q := auth()
	q.Set("query", "Song")
	sr := getJSON(t, ts.URL, "search3", q)
	if sr.SearchResult3 == nil || len(sr.SearchResult3.Song) != 3 {
		t.Fatalf("expected 3 songs from search3, got %+v", sr.SearchResult3)
	}
	song := sr.SearchResult3.Song[0]
	if song.Title != "Song 1" || song.Duration != 12 {
		t.Fatalf("unexpected song[0]: %+v", song)
	}

	// getSong (served via catalog cache populated by search3)
	qSong := auth()
	qSong.Set("id", song.ID)
	gotSong := getJSON(t, ts.URL, "getSong", qSong)
	if gotSong.Song == nil || gotSong.Song.Title != "Song 1" {
		t.Fatalf("getSong failed: %+v", gotSong)
	}

	// getAlbum & getArtist
	qAl := auth()
	qAl.Set("id", song.AlbumID)
	gotAl := getJSON(t, ts.URL, "getAlbum", qAl)
	if gotAl.AlbumWithSongsID3 == nil || len(gotAl.AlbumWithSongsID3.Song) != 3 {
		t.Fatalf("getAlbum failed: %+v", gotAl)
	}
	qAr := auth()
	qAr.Set("id", song.ArtistID)
	gotAr := getJSON(t, ts.URL, "getArtist", qAr)
	if gotAr.ArtistWithAlbumsID3 == nil || len(gotAr.ArtistWithAlbumsID3.Album) != 1 {
		t.Fatalf("getArtist failed: %+v", gotAr)
	}

	// Directory browsing: getIndexes -> root -> browse page
	idx := getJSON(t, ts.URL, "getIndexes", auth())
	if idx.Indexes == nil || len(idx.Indexes.Child) != 1 {
		t.Fatalf("unexpected indexes: %+v", idx.Indexes)
	}
	qDir := auth()
	qDir.Set("id", idx.Indexes.Child[0].ID)
	dir := getJSON(t, ts.URL, "getMusicDirectory", qDir)
	if dir.Directory == nil || len(dir.Directory.Child) == 0 {
		t.Fatalf("expected non-empty plugin root directory, got %+v", dir.Directory)
	}

	// Playlists CRUD (creating with songId should return the newly added entry immediately)
	qCreate := auth()
	qCreate.Set("name", "My Mix")
	qCreate.Add("songId", song.ID)
	created := getJSON(t, ts.URL, "createPlaylist", qCreate)
	if created.Playlist == nil || created.Playlist.Name != "My Mix" || len(created.Playlist.Entry) != 1 {
		t.Fatalf("createPlaylist failed or missing initial entry: %+v", created.Playlist)
	}
	plID := created.Playlist.ID

	qUpd := auth()
	qUpd.Set("playlistId", plID)
	qUpd.Set("name", "Renamed Mix")
	qUpd.Add("songIdToAdd", sr.SearchResult3.Song[1].ID)
	if upd := getJSON(t, ts.URL, "updatePlaylist", qUpd); upd.Status != "ok" {
		t.Fatalf("updatePlaylist failed: %+v", upd)
	}

	qPl := auth()
	qPl.Set("id", plID)
	gotPl := getJSON(t, ts.URL, "getPlaylist", qPl)
	if gotPl.Playlist == nil || gotPl.Playlist.Name != "Renamed Mix" || len(gotPl.Playlist.Entry) != 2 {
		t.Fatalf("unexpected updated playlist: %+v", gotPl.Playlist)
	}

	qDel := auth()
	qDel.Set("id", plID)
	if del := getJSON(t, ts.URL, "deletePlaylist", qDel); del.Status != "ok" {
		t.Fatalf("deletePlaylist failed: %+v", del)
	}

	// Star / getStarred2 / unstar
	qStar := auth()
	qStar.Set("id", song.ID)
	if st := getJSON(t, ts.URL, "star", qStar); st.Status != "ok" {
		t.Fatalf("star failed: %+v", st)
	}
	starred := getJSON(t, ts.URL, "getStarred2", auth())
	if starred.Starred2 == nil || len(starred.Starred2.Song) != 1 || starred.Starred2.Song[0].ID != song.ID {
		t.Fatalf("expected 1 starred song, got %+v", starred.Starred2)
	}
	if unst := getJSON(t, ts.URL, "unstar", qStar); unst.Status != "ok" {
		t.Fatalf("unstar failed: %+v", unst)
	}

	// Podcasts
	pods := getJSON(t, ts.URL, "getPodcasts", auth())
	if pods.Podcasts == nil || len(pods.Podcasts.Channel) != 1 || len(pods.Podcasts.Channel[0].Episode) != 2 {
		t.Fatalf("unexpected podcasts: %+v", pods.Podcasts)
	}

	// Lyrics (OpenSubsonic structured + legacy)
	qLyr := auth()
	qLyr.Set("id", song.ID)
	lyr := getJSON(t, ts.URL, "getLyricsBySongId", qLyr)
	if lyr.LyricsList == nil || len(lyr.LyricsList.StructuredLyrics) < 2 {
		t.Fatalf("expected main + translation structured lyrics, got %+v", lyr.LyricsList)
	}
	qOldLyr := auth()
	qOldLyr.Set("artist", "The Examples")
	qOldLyr.Set("title", "Song 1")
	oldLyr := getJSON(t, ts.URL, "getLyrics", qOldLyr)
	if oldLyr.Lyrics == nil || !strings.Contains(oldLyr.Lyrics.Value, "A plain line") {
		t.Fatalf("legacy getLyrics failed: %+v", oldLyr.Lyrics)
	}

	// Songs by genre must return the songsByGenre envelope (not randomSongs).
	qGenre := auth()
	qGenre.Set("genre", "Pop")
	qGenre.Set("count", "5")
	byGenre := getJSON(t, ts.URL, "getSongsByGenre", qGenre)
	if byGenre.SongsByGenre == nil || len(byGenre.SongsByGenre.Songs) == 0 || byGenre.RandomSongs != nil {
		t.Fatalf("expected songsByGenre envelope with songs, got songsByGenre=%+v randomSongs=%+v", byGenre.SongsByGenre, byGenre.RandomSongs)
	}

	// Stream direct (file://tone.wav) with Range
	qStream := auth()
	qStream.Set("id", song.ID)
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/rest/stream?"+qStream.Encode(), nil)
	req.Header.Set("Range", "bytes=0-127")
	sResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer sResp.Body.Close()
	if sResp.StatusCode != http.StatusPartialContent {
		t.Fatalf("expected 206 Partial Content for local file stream, got %d", sResp.StatusCode)
	}

	// Stream transcoded via ffmpeg if installed
	if _, err := exec.LookPath("ffmpeg"); err == nil {
		qTrans := auth()
		qTrans.Set("id", song.ID)
		qTrans.Set("format", "mp3")
		qTrans.Set("maxBitRate", "128")
		tResp, err := http.Get(ts.URL + "/rest/stream?" + qTrans.Encode())
		if err != nil {
			t.Fatal(err)
		}
		defer tResp.Body.Close()
		if tResp.StatusCode != http.StatusOK || tResp.Header.Get("Content-Type") != "audio/mpeg" {
			t.Fatalf("expected transcoded audio/mpeg 200, got %d %s", tResp.StatusCode, tResp.Header.Get("Content-Type"))
		}
	}
}

func TestMuseAmpCompatibilityWorkflow(t *testing.T) {
	ts, _, _ := setupTestServer(t)
	museAuth := func() url.Values {
		q := tokenAuthQuery("tester", "secret")
		q.Set("c", "museamp")
		return q
	}

	// 1. ping.view
	if p := getJSON(t, ts.URL, "ping.view", museAuth()); p.Status != "ok" {
		t.Fatalf("museamp ping failed: %+v", p)
	}

	// 2. search3.view returns pure-numeric IDs and m4a/audio/mp4 metadata
	qSearch := museAuth()
	qSearch.Set("query", "Song")
	qSearch.Set("songCount", "10")
	qSearch.Set("albumCount", "0")
	qSearch.Set("artistCount", "0")
	sr := getJSON(t, ts.URL, "search3.view", qSearch)
	if sr.SearchResult3 == nil || len(sr.SearchResult3.Song) == 0 {
		t.Fatalf("expected songs from museamp search3, got %+v", sr.SearchResult3)
	}
	song := sr.SearchResult3.Song[0]
	if !catalog.IsNumericID(song.ID) || !catalog.IsNumericID(song.AlbumID) || !catalog.IsNumericID(song.ArtistID) {
		t.Fatalf("museamp expects pure numeric IDs, got id=%q albumId=%q artistId=%q", song.ID, song.AlbumID, song.ArtistID)
	}
	if song.Suffix != "m4a" || song.ContentType != "audio/mp4" {
		t.Fatalf("museamp expects suffix=m4a contentType=audio/mp4, got %q %q", song.Suffix, song.ContentType)
	}

	// 3. getSong.view and getAlbum.view work with numeric IDs
	qSong := museAuth()
	qSong.Set("id", song.ID)
	gotSong := getJSON(t, ts.URL, "getSong.view", qSong)
	if gotSong.Song == nil || gotSong.Song.ID != song.ID || gotSong.Song.Suffix != "m4a" {
		t.Fatalf("museamp getSong failed: %+v", gotSong.Song)
	}

	qAl := museAuth()
	qAl.Set("id", song.AlbumID)
	gotAl := getJSON(t, ts.URL, "getAlbum.view", qAl)
	if gotAl.AlbumWithSongsID3 == nil || gotAl.AlbumWithSongsID3.ID != song.AlbumID || len(gotAl.AlbumWithSongsID3.Song) == 0 {
		t.Fatalf("museamp getAlbum failed: %+v", gotAl.AlbumWithSongsID3)
	}

	// 4. Album-less single gets a synthetic numeric albumId that resolves via getAlbum.view
	qSingle := museAuth()
	qSingle.Set("query", "Loose Single")
	qSingle.Set("songCount", "5")
	qSingle.Set("albumCount", "0")
	qSingle.Set("artistCount", "0")
	srSingle := getJSON(t, ts.URL, "search3.view", qSingle)
	if srSingle.SearchResult3 == nil || len(srSingle.SearchResult3.Song) != 1 {
		t.Fatalf("expected 1 single track, got %+v", srSingle.SearchResult3)
	}
	single := srSingle.SearchResult3.Song[0]
	if !catalog.IsNumericID(single.AlbumID) {
		t.Fatalf("expected synthetic numeric albumId for album-less single, got %q", single.AlbumID)
	}
	qSynAl := museAuth()
	qSynAl.Set("id", single.AlbumID)
	synAl := getJSON(t, ts.URL, "getAlbum.view", qSynAl)
	if synAl.AlbumWithSongsID3 == nil || len(synAl.AlbumWithSongsID3.Song) != 1 {
		t.Fatalf("synthetic single album lookup failed: %+v", synAl.AlbumWithSongsID3)
	}

	// 5. getLyrics.view?id=<numericID> returns timestamped LRC text
	qLyr := museAuth()
	qLyr.Set("id", song.ID)
	lyr := getJSON(t, ts.URL, "getLyrics.view", qLyr)
	if lyr.Lyrics == nil || !strings.Contains(lyr.Lyrics.Value, "[00:01.00]A plain line") {
		t.Fatalf("museamp getLyrics.view?id= must preserve LRC timestamps, got %+v", lyr.Lyrics)
	}

	// 5b. scrobble (nowPlaying) and savePlayQueue resolve numeric IDs transparently via catalog.Store
	qScrob := museAuth()
	qScrob.Set("id", song.ID)
	qScrob.Set("submission", "false")
	if sc := getJSON(t, ts.URL, "scrobble.view", qScrob); sc.Status != "ok" {
		t.Fatalf("museamp scrobble failed: %+v", sc)
	}
	np := getJSON(t, ts.URL, "getNowPlaying.view", museAuth())
	if np.NowPlaying == nil || len(np.NowPlaying.Entry) != 1 || np.NowPlaying.Entry[0].ID != song.ID {
		t.Fatalf("expected numeric nowPlaying entry %s, got %+v", song.ID, np.NowPlaying)
	}
	qQueue := museAuth()
	qQueue.Set("id", song.ID)
	qQueue.Set("current", song.ID)
	qQueue.Set("position", "1234")
	if sq := getJSON(t, ts.URL, "savePlayQueue.view", qQueue); sq.Status != "ok" {
		t.Fatalf("museamp savePlayQueue failed: %+v", sq)
	}
	pq := getJSON(t, ts.URL, "getPlayQueue.view", museAuth())
	if pq.PlayQueue == nil || len(pq.PlayQueue.Entry) != 1 || pq.PlayQueue.Entry[0].ID != song.ID || pq.PlayQueue.Current != song.ID {
		t.Fatalf("expected numeric playQueue entry %s, got %+v", song.ID, pq.PlayQueue)
	}

	// 6. stream.view automatically transcodes non-m4a source to compliant faststart M4A with Content-Length
	if _, err := exec.LookPath("ffmpeg"); err == nil {
		qStream := museAuth()
		qStream.Del("f")
		qStream.Set("id", song.ID)
		sResp, err := http.Get(ts.URL + "/rest/stream.view?" + qStream.Encode())
		if err != nil {
			t.Fatal(err)
		}
		defer sResp.Body.Close()
		if sResp.StatusCode != http.StatusOK || sResp.Header.Get("Content-Type") != "audio/mp4" {
			t.Fatalf("expected audio/mp4 200 for museamp stream.view, got %d %s", sResp.StatusCode, sResp.Header.Get("Content-Type"))
		}
		if sResp.ContentLength <= 0 {
			t.Fatalf("expected positive Content-Length on museamp m4a stream, got %d", sResp.ContentLength)
		}
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(sResp.Body)
		raw := buf.Bytes()
		if !bytes.Contains(raw[:min(len(raw), 64)], []byte("ftyp")) || !bytes.Contains(raw, []byte("moov")) {
			t.Fatalf("expected valid M4A container with ftyp+moov, got %d bytes", len(raw))
		}
	}
}

func TestSubsonicBasicAuthAccess(t *testing.T) {
	ts, _, _ := setupTestServer(t)

	doBasic := func(path string) *http.Response {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, ts.URL+path, nil)
		req.SetBasicAuth("tester", "secret")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	resp := doBasic("/rest/getMusicFolders?f=json&v=1.16.1&c=GoSonicWeb")
	defer resp.Body.Close()
	var foldersWrap JSONWrapper
	if err := json.NewDecoder(resp.Body).Decode(&foldersWrap); err != nil {
		t.Fatal(err)
	}
	if foldersWrap.Subsonic.Status != "ok" || foldersWrap.Subsonic.MusicFolders == nil || len(foldersWrap.Subsonic.MusicFolders.Folders) != 1 {
		t.Fatalf("basic auth getMusicFolders failed: %+v", foldersWrap.Subsonic)
	}

	sResp := doBasic("/rest/search3?query=Song&f=json&v=1.16.1&c=GoSonicWeb")
	defer sResp.Body.Close()
	var searchWrap JSONWrapper
	if err := json.NewDecoder(sResp.Body).Decode(&searchWrap); err != nil {
		t.Fatal(err)
	}
	if searchWrap.Subsonic.Status != "ok" || searchWrap.Subsonic.SearchResult3 == nil || len(searchWrap.Subsonic.SearchResult3.Song) == 0 {
		t.Fatalf("basic auth search3 failed: %+v", searchWrap.Subsonic)
	}

	streamResp := doBasic("/rest/stream?id=" + url.QueryEscape(searchWrap.Subsonic.SearchResult3.Song[0].ID) + "&v=1.16.1&c=GoSonicWeb")
	defer streamResp.Body.Close()
	if streamResp.StatusCode != http.StatusOK || !strings.HasPrefix(streamResp.Header.Get("Content-Type"), "audio/wav") {
		t.Fatalf("basic auth stream failed: %d %q", streamResp.StatusCode, streamResp.Header.Get("Content-Type"))
	}
}
