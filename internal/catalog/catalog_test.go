package catalog

import (
	"path/filepath"
	"testing"

	"gosonic/internal/music"
)

func TestEncodeDecodeCompositeIDs(t *testing.T) {
	cases := []struct {
		kind     string
		pluginID string
		rawID    string
	}{
		{KindTrack, "netease", "123456"},
		{KindTrack, "youtube-music", "dQw4w9WgXcQ"},
		{KindTrack, "bilibili", "BV1GJ411x7h7:12345678"},
		{KindBrowse, "qishui-app-login", "scene/daily?mode=1&x=a~b"},
		{KindAlbum, "my.plugin_1", "album/with spaces/中文"},
	}
	for _, tc := range cases {
		encoded := EncodeID(tc.kind, tc.pluginID, tc.rawID)
		k, pid, raw, err := DecodeID(encoded)
		if err != nil {
			t.Fatalf("DecodeID(%q) failed: %v", encoded, err)
		}
		if k != tc.kind || pid != tc.pluginID || raw != tc.rawID {
			t.Fatalf("roundtrip mismatch: got (%q,%q,%q), want (%q,%q,%q)", k, pid, raw, tc.kind, tc.pluginID, tc.rawID)
		}
	}
}

func TestStorePersistenceAndLookup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "catalog.json")
	s := Open(path)

	cid := s.PutTrack("netease", music.Track{
		ID:       "42",
		Name:     "Haruhikage",
		Artists:  []music.Artist{{ID: "ar1", Name: "MyGO!!!!!"}},
		Album:    music.Album{ID: "al1", Name: "Mayoiuta", ImageURL: "https://img.example.com/1.jpg?param={size}y{size}"},
		Duration: 240000,
	})
	coverID := s.RegisterCover("netease", "https://img.example.com/1.jpg?param={size}y{size}")
	s.PutTrackStreamHint("netease", "42", "flac", 960, 31457280)

	if err := s.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	// Re-open from disk and verify everything survived.
	s2 := Open(path)
	defer s2.Close()

	te, ok := s2.GetTrack(cid)
	if !ok || te.Track.Name != "Haruhikage" || te.StreamExt != "flac" || te.BitRate != 960 {
		t.Fatalf("unexpected persisted track: ok=%v entry=%+v", ok, te)
	}
	ref, ok := s2.GetCover(coverID)
	if !ok || ref.PluginID != "netease" || ref.URL != "https://img.example.com/1.jpg?param={size}y{size}" {
		t.Fatalf("unexpected persisted cover: ok=%v ref=%+v", ok, ref)
	}
	found, ok := s2.FindTrackByArtistTitle("mygo", "haruhikage")
	if !ok || found.Track.ID != "42" {
		t.Fatalf("FindTrackByArtistTitle failed: ok=%v found=%+v", ok, found)
	}
}

func TestNumericIDDeterminismAndPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "catalog.json")
	s := Open(path)

	cid1 := EncodeID(KindTrack, "netease", "track-abc")
	cid2 := EncodeID(KindAlbum, "netease", "album-xyz")
	num1 := s.NumericID(cid1)
	num2 := s.NumericID(cid2)

	if !IsNumericID(num1) || !IsNumericID(num2) || num1 == num2 {
		t.Fatalf("expected distinct numeric IDs, got %q and %q", num1, num2)
	}
	if s.NumericID(cid1) != num1 {
		t.Fatalf("NumericID should be deterministic")
	}
	if got := s.ResolveNumericID(num1); got != cid1 {
		t.Fatalf("ResolveNumericID(%q) = %q, want %q", num1, got, cid1)
	}
	if got := s.ResolveNumericID(cid1); got != cid1 {
		t.Fatalf("non-numeric ID should pass through unchanged, got %q", got)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	s2 := Open(path)
	defer s2.Close()
	if got := s2.ResolveNumericID(num1); got != cid1 {
		t.Fatalf("persisted ResolveNumericID(%q) = %q, want %q", num1, got, cid1)
	}
	if got := s2.NumericID(cid1); got != num1 {
		t.Fatalf("persisted NumericID(%q) = %q, want %q", cid1, got, num1)
	}
}

func TestRetainPluginsAndAllowedFilter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "catalog.json")
	s := Open(path)

	keepTrack := s.PutTrack("enabled-src", music.Track{
		ID:      "1",
		Name:    "Keep Song",
		Artists: []music.Artist{{ID: "a1", Name: "Keep Artist"}},
		Album:   music.Album{ID: "al1", Name: "Keep Album", ImageURL: "https://img.example.com/keep.jpg"},
	})
	dropTrack := s.PutTrack("disabled-src", music.Track{
		ID:      "2",
		Name:    "Drop Song",
		Artists: []music.Artist{{ID: "a2", Name: "Drop Artist"}},
		Album:   music.Album{ID: "al2", Name: "Drop Album", ImageURL: "https://img.example.com/drop.jpg"},
	})
	dropCover := CoverID("disabled-src", "https://img.example.com/drop.jpg")
	s.PutPlaylist("disabled-src", music.Playlist{ID: "p2", Name: "Drop Playlist"})

	// Listing with an allowed map filters out disabled plugins immediately even before pruning.
	onlyEnabled := map[string]bool{"enabled-src": true}
	if tracks := s.ListTracks(onlyEnabled, 10); len(tracks) != 1 || tracks[0].PluginID != "enabled-src" {
		t.Fatalf("ListTracks filter mismatch: %+v", tracks)
	}
	if tracks := s.ListTracks(map[string]bool{}, 10); len(tracks) != 0 {
		t.Fatalf("expected empty result for empty allowed set, got %d", len(tracks))
	}

	if removed := s.RetainPlugins(onlyEnabled); removed == 0 {
		t.Fatal("expected RetainPlugins to remove disabled-src entries")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s2 := Open(path)
	defer s2.Close()
	if _, ok := s2.GetTrack(keepTrack); !ok {
		t.Fatal("expected enabled-src track to remain")
	}
	if _, ok := s2.GetTrack(dropTrack); ok {
		t.Fatal("expected disabled-src track to be pruned")
	}
	if _, ok := s2.GetCover(dropCover); ok {
		t.Fatal("expected disabled-src cover to be pruned")
	}
	if tracks, albums, artists := s2.Stats(); tracks != 1 || albums != 1 || artists != 1 {
		t.Fatalf("unexpected stats after RetainPlugins: tracks=%d albums=%d artists=%d", tracks, albums, artists)
	}
}
