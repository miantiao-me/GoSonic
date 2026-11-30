import { subsonic } from "/assets/api.js";
import { fmtDur } from "/assets/media.js";

const PAGE_SIZE = 24;
const SEARCH_SONG_SIZE = 30;
const DETAIL_TYPES = new Set(["album", "artist", "playlist", "podcast"]);

const TABS = [
  { id: "albums", label: "Albums" },
  { id: "songs", label: "Songs" },
  { id: "artists", label: "Artists" },
  { id: "playlists", label: "Playlists" },
  { id: "starred", label: "Starred" },
  { id: "folders", label: "Folders" },
  { id: "podcasts", label: "Podcasts" },
];

const ALBUM_TYPES = [
  { id: "newest", label: "Newest" },
  { id: "alphabeticalByName", label: "A–Z" },
  { id: "alphabeticalByArtist", label: "By Artist" },
  { id: "starred", label: "Starred" },
];

const joinMeta = (...parts) => parts.filter(Boolean).join(" · ");
const plural = (n, unit) => (n ? `${n} ${unit}${n === 1 ? "" : "s"}` : "");

function dedupeById(existing, incoming) {
  const seen = new Set(existing.map((x) => x.id));
  return existing.concat((incoming || []).filter((x) => x && (!x.id || (!seen.has(x.id) && seen.add(x.id)))));
}

// Normalize every Subsonic browse entity into a single card view-model for the UI.
const cardMappers = {
  dir: (d) => ({ kind: "dir", id: d.id, title: d.title || d.name, subtitle: d.artist || "", coverArt: d.coverArt, fallback: "▸" }),
  playlist: (pl) => ({ kind: "playlist", id: pl.id, title: pl.name, subtitle: joinMeta(pl.owner, plural(pl.songCount, "song")), coverArt: pl.coverArt, fallback: "♪" }),
  album: (al) => ({ kind: "album", id: al.id, title: al.name, subtitle: joinMeta(al.artist || al.displayArtist, al.year || ""), coverArt: al.coverArt, fallback: "♪" }),
  artist: (ar) => ({ kind: "artist", id: ar.id, title: ar.name, subtitle: plural(ar.albumCount, "album"), coverArt: ar.coverArt, round: true, fallback: "♪" }),
  podcast: (ch) => ({ kind: "podcast", id: ch.id, title: ch.title, subtitle: ch.description || "", coverArt: ch.coverArt, fallback: "♪" }),
};

const toCards = (kind, items) => (items || []).map(cardMappers[kind]);

function buildHeader(p) {
  if (!p) return null;
  if (p.type === "album" && p.album) {
    const al = p.album;
    const count = p.songs.length || al.songCount || 0;
    return {
      kind: "album", entity: al, title: al.name, coverArt: al.coverArt, songs: p.songs,
      artistId: al.artistId || al.artists?.[0]?.id || "", artistName: al.artist || al.displayArtist || "",
      meta: joinMeta(al.year || "", plural(count, "song"), fmtDur(al.duration)),
      canStar: true, starred: Boolean(al.starred),
    };
  }
  if (p.type === "playlist" && p.playlist) {
    const pl = p.playlist;
    const count = p.songs.length || pl.songCount || 0;
    return {
      kind: "playlist", entity: pl, title: pl.name, coverArt: pl.coverArt, songs: p.songs,
      meta: joinMeta(pl.owner, plural(count, "song"), fmtDur(pl.duration)),
      description: pl.comment || "",
    };
  }
  if (p.type === "artist" && p.artist) {
    const ar = p.artist;
    return {
      kind: "artist", entity: ar, title: ar.name, coverArt: ar.coverArt, round: true, songs: p.songs,
      meta: joinMeta(plural(p.songs.length, "top song"), plural(p.albums.length, "album")),
      canStar: true, starred: Boolean(ar.starred),
    };
  }
  if (p.type === "podcast" && p.channel) {
    const ch = p.channel;
    return {
      kind: "podcast", entity: ch, title: ch.title, coverArt: ch.coverArt, songs: p.episodes,
      meta: plural(p.episodes.length, "episode"),
      description: ch.description || "",
    };
  }
  return null;
}

function buildSections(p) {
  if (!p) return [];
  const compact = (list, empty) => (list.length ? list : [{ empty }]);

  switch (p.type) {
    case "albums": return [{ cards: toCards("album", p.albums), empty: "No albums available." }];
    case "songs": return [{ songs: p.songs, empty: "No songs available." }];
    case "playlists": return [{ cards: toCards("playlist", p.playlists), empty: "No playlists available." }];
    case "folders": return [{ cards: toCards("dir", p.dirs), empty: "No music folders available." }];
    case "podcasts": return [{ cards: toCards("podcast", p.channels), empty: "No podcasts available." }];
    case "album":
    case "playlist": return [{ songs: p.songs, empty: "No songs in this collection." }];
    case "podcast": return [{ songs: p.episodes, empty: "No episodes available." }];
    case "artists":
      return compact((p.indexes || []).map((g) => ({ title: g.name, cards: toCards("artist", g.artist) })), "No artists indexed yet. Try searching or browsing Albums first.");
    case "starred":
      return compact([
        ...(p.songs.length ? [{ title: "Starred Songs", songs: p.songs }] : []),
        ...(p.albums.length ? [{ title: "Starred Albums", cards: toCards("album", p.albums) }] : []),
      ], "No starred songs or albums yet.");
    case "directory":
      return compact([
        ...(p.dirs.length ? [{ title: p.songs.length ? "Folders" : "", cards: toCards("dir", p.dirs) }] : []),
        ...(p.songs.length ? [{ title: p.dirs.length ? "Songs" : "", songs: p.songs }] : []),
      ], "This folder is empty.");
    case "search":
      return compact([
        ...(p.songs.length ? [{ title: "Songs", songs: p.songs }] : []),
        ...(p.albums.length ? [{ title: "Albums", cards: toCards("album", p.albums) }] : []),
        ...(p.artists.length ? [{ title: "Artists", cards: toCards("artist", p.artists) }] : []),
      ], `No results found for "${p.query}".`);
    case "artist":
      return compact([
        ...(p.songs.length ? [{ title: "Top Songs", songs: p.songs }] : []),
        ...(p.albums.length ? [{ title: "Albums", cards: toCards("album", p.albums) }] : []),
      ], "No songs or albums found for this artist.");
    default:
      return [];
  }
}

// Pure Subsonic 1.16.1 / OpenSubsonic browser with explicit navigation & async state:
// status: "idle" | "loading" | "ready" | "error", navMode: "detail" | "search" | "tabs"
export function createMusicStore({ getPlayer }) {
  let reqSeq = 0;
  let stale = true;

  return {
    status: "idle",
    loadingMore: false,
    error: null, // { message, code }
    folders: [],
    folderId: "",
    activeTab: "albums",
    albumType: "newest",
    query: "",
    tabs: TABS,
    albumTypes: ALBUM_TYPES,
    page: null,
    history: [],

    get loading() { return this.status === "loading"; },
    get musicFolderId() { return this.folderId || undefined; },
    get detailHeader() { return buildHeader(this.page); },
    get sections() { return buildSections(this.page); },
    get navMode() {
      if (this.history.length > 0 || (this.page && DETAIL_TYPES.has(this.page.type))) return "detail";
      if (this.page?.type === "search") return "search";
      return "tabs";
    },

    fmtDur,
    coverURL(coverArt, size = 300) { return subsonic.coverArtURL(coverArt, size); },

    songArtists(song) {
      if (Array.isArray(song?.artists) && song.artists.length) return song.artists;
      return song?.artist ? [{ id: song.artistId || "", name: song.artist }] : [];
    },

    invalidate() { stale = true; },

    async navigate(loader, { push = false, clearHistory = false, scrollTop = false } = {}) {
      if (clearHistory) this.history = [];
      else if (push && this.page) this.history = [...this.history, this.page];

      const token = ++reqSeq;
      this.status = "loading";
      this.loadingMore = false;
      this.error = null;
      this.page = null;
      try {
        const nextPage = await loader();
        if (token !== reqSeq) return;
        this.page = nextPage;
        this.status = "ready";
        if (scrollTop) window.scrollTo({ top: 0, behavior: "smooth" });
      } catch (err) {
        if (token !== reqSeq) return;
        this.status = "error";
        this.error = { message: err.message, code: err.code ?? 0 };
      }
    },

    async refreshFolders() {
      try {
        const res = await subsonic.getMusicFolders();
        this.folders = res.musicFolders?.musicFolder || [];
      } catch {
        this.folders = [];
      }
      if (this.folderId && !this.folders.some((f) => String(f.id) === String(this.folderId))) {
        this.folderId = "";
      }
    },

    async ensureReady() {
      await this.refreshFolders();
      if (!this.folders.length) {
        stale = false;
        this.status = "idle";
        this.page = null;
        this.history = [];
        this.error = null;
        return;
      }
      if (stale || !this.page) {
        stale = false;
        await this.selectTab(this.activeTab || "albums");
      }
    },

    async selectFolder(nextId) {
      this.folderId = nextId || "";
      if (this.page?.type === "search" && this.query.trim()) return this.runSearch(true);
      await this.selectTab(this.activeTab || "albums");
    },

    async setAlbumType(nextType) {
      if (this.albumType === nextType && this.page?.type === "albums") return;
      this.albumType = nextType;
      await this.selectTab("albums");
    },

    async selectTab(tabId) {
      this.activeTab = tabId;
      const musicFolderId = this.musicFolderId;
      await this.navigate(async () => {
        if (tabId === "albums") {
          const res = await subsonic.getAlbumList2({ type: this.albumType, size: PAGE_SIZE, offset: 0, musicFolderId });
          const albums = res.albumList2?.album || [];
          return { type: "albums", albumType: this.albumType, musicFolderId, albums, more: albums.length >= PAGE_SIZE };
        }
        if (tabId === "songs") {
          const res = await subsonic.getRandomSongs({ size: SEARCH_SONG_SIZE, musicFolderId });
          return { type: "songs", songs: res.randomSongs?.song || [] };
        }
        if (tabId === "artists") {
          const res = await subsonic.getArtists({ musicFolderId });
          return { type: "artists", indexes: res.artists?.index || [] };
        }
        if (tabId === "playlists") {
          const res = await subsonic.getPlaylists({ musicFolderId });
          return { type: "playlists", playlists: res.playlists?.playlist || [] };
        }
        if (tabId === "starred") {
          const res = await subsonic.getStarred2({ musicFolderId });
          const songs = res.starred2?.song || [];
          getPlayer()?.markStarred(songs.map((s) => s.id), true);
          return { type: "starred", songs, albums: res.starred2?.album || [] };
        }
        if (tabId === "folders") {
          const res = await subsonic.getIndexes({ musicFolderId });
          const dirs = res.indexes?.child || [];
          if (musicFolderId && dirs.length === 1) {
            const d = (await subsonic.getMusicDirectory(dirs[0].id)).directory || {};
            const kids = d.child || [];
            return { type: "directory", id: d.id, title: d.name || dirs[0].title, dirs: kids.filter((c) => c.isDir), songs: kids.filter((c) => !c.isDir) };
          }
          return { type: "folders", dirs };
        }
        if (tabId === "podcasts") {
          const res = await subsonic.getPodcasts({ includeEpisodes: false, musicFolderId });
          return { type: "podcasts", channels: res.podcasts?.channel || [] };
        }
        return null;
      }, { clearHistory: true });
    },

    submitSearch() {
      return this.query.trim() ? this.runSearch(true) : this.clearSearch();
    },

    async runSearch(clearHistory = true) {
      const q = this.query.trim();
      if (!q) return;
      const musicFolderId = this.musicFolderId;
      await this.navigate(async () => {
        const sr = (await subsonic.search3({ query: q, artistCount: 12, albumCount: 12, songCount: SEARCH_SONG_SIZE, musicFolderId })).searchResult3 || {};
        const songs = sr.song || [];
        return { type: "search", query: q, musicFolderId, songs, albums: sr.album || [], artists: sr.artist || [], more: songs.length >= SEARCH_SONG_SIZE };
      }, { clearHistory });
    },

    clearSearch() {
      this.query = "";
      return this.selectTab(this.activeTab || "albums");
    },

    back() {
      reqSeq++;
      this.loadingMore = false;
      this.error = null;
      if (this.history.length) {
        const prev = this.history.slice();
        this.page = prev.pop();
        this.history = prev;
        this.status = "ready";
        return;
      }
      this.selectTab(this.activeTab || "albums");
    },

    openCard(card) {
      if (!card?.id) return;
      if (card.kind === "album") return this.openAlbum(card.id);
      if (card.kind === "artist") return this.openArtist(card.id);
      if (card.kind === "playlist") return this.openPlaylist(card.id);
      if (card.kind === "dir") return this.openDirectory(card.id, card.title);
      if (card.kind === "podcast") return this.openPodcast(card.id);
    },

    openAlbum(id) {
      if (!id) return;
      return this.navigate(async () => {
        const album = (await subsonic.getAlbum(id)).album || {};
        return { type: "album", album, songs: album.song || [] };
      }, { push: true, scrollTop: true });
    },

    openArtist(id) {
      if (!id) return;
      return this.navigate(async () => {
        const artist = (await subsonic.getArtist(id)).artist || {};
        const top = artist.name ? await subsonic.getTopSongs(artist.name, 20).catch(() => ({})) : {};
        return { type: "artist", artist, albums: artist.album || [], songs: top.topSongs?.song || [] };
      }, { push: true, scrollTop: true });
    },

    openPlaylist(id) {
      if (!id) return;
      return this.navigate(async () => {
        const playlist = (await subsonic.getPlaylist(id)).playlist || {};
        return { type: "playlist", playlist, songs: playlist.entry || [] };
      }, { push: true, scrollTop: true });
    },

    openDirectory(id, fallbackTitle = "") {
      if (!id) return;
      return this.navigate(async () => {
        const d = (await subsonic.getMusicDirectory(id)).directory || {};
        const kids = d.child || [];
        return { type: "directory", id: d.id || id, title: d.name || fallbackTitle, dirs: kids.filter((c) => c.isDir), songs: kids.filter((c) => !c.isDir) };
      }, { push: true, scrollTop: true });
    },

    openPodcast(id) {
      if (!id) return;
      return this.navigate(async () => {
        const channel = ((await subsonic.getPodcasts({ id, includeEpisodes: true })).podcasts?.channel || [])[0] || {};
        return { type: "podcast", channel, episodes: channel.episode || [] };
      }, { push: true, scrollTop: true });
    },

    async toggleHeaderStar(header) {
      if (!header?.entity?.id || !header.canStar) return;
      const next = !header.starred;
      const prev = header.entity.starred;
      header.entity.starred = next ? new Date().toISOString() : null;
      const payload = header.kind === "album" ? { albumId: header.entity.id } : { artistId: header.entity.id };
      try {
        await (next ? subsonic.star(payload) : subsonic.unstar(payload));
      } catch (err) {
        header.entity.starred = prev;
        this.error = { message: err.message, code: err.code ?? 0 };
      }
    },

    async loadMore() {
      const p = this.page;
      if (!p?.more || this.loadingMore) return;
      this.loadingMore = true;
      const token = reqSeq;
      try {
        if (p.type === "albums") {
          const prevLen = p.albums.length;
          const fresh = (await subsonic.getAlbumList2({ type: p.albumType, size: PAGE_SIZE, offset: prevLen, musicFolderId: p.musicFolderId })).albumList2?.album || [];
          if (token !== reqSeq || !this.page) return;
          this.page.albums = dedupeById(this.page.albums, fresh);
          this.page.more = fresh.length >= PAGE_SIZE && this.page.albums.length > prevLen;
        } else if (p.type === "search") {
          const prevLen = p.songs.length;
          const fresh = (await subsonic.search3({ query: p.query, artistCount: 0, albumCount: 0, songCount: SEARCH_SONG_SIZE, songOffset: prevLen, musicFolderId: p.musicFolderId })).searchResult3?.song || [];
          if (token !== reqSeq || !this.page) return;
          this.page.songs = dedupeById(this.page.songs, fresh);
          this.page.more = fresh.length >= SEARCH_SONG_SIZE && this.page.songs.length > prevLen;
        }
      } catch (err) {
        if (token === reqSeq) this.error = { message: err.message, code: err.code ?? 0 };
      } finally {
        if (token === reqSeq) this.loadingMore = false;
      }
    },
  };
}
