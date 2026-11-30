import { subsonic } from "/assets/api.js";
import { findActiveLyric, fmtTime, mediaSession, parseLyrics, prefs } from "/assets/media.js";

const MODES = ["order", "repeat", "one", "shuffle"];
const MODE_LABELS = { order: "Order", repeat: "Repeat All", one: "Repeat One", shuffle: "Shuffle" };

function pickOtherIndex(len, exclude) {
  if (len <= 1) return 0;
  let next = exclude;
  while (next === exclude) next = Math.floor(Math.random() * len);
  return next;
}

function emptyLyrics(trackId = "", loading = false) {
  return { trackId, loading, synced: false, lines: [] };
}

// Persistent Subsonic audio player with an explicit playback state machine:
// status: "idle" | "loading" | "playing" | "paused" | "error"
export function createPlayerStore({ canFFmpeg }) {
  let audio = null;
  let self = null;
  let loadGen = 0;
  let lyricsGen = 0;
  let fallbackTried = false;
  let scrobbleStage = "none"; // "none" | "now" | "done"
  let lastScrolledLyric = -1;

  const savedVol = Number(prefs.get("gosonic_volume", "1"));
  const savedMode = prefs.get("gosonic_mode", "order");

  return {
    status: "idle",
    error: "",
    queue: [],
    index: -1,
    currentTime: 0,
    duration: 0,
    seeking: false,
    seekValue: 0,
    volume: Number.isFinite(savedVol) && savedVol >= 0 && savedVol <= 1 ? savedVol : 1,
    muted: prefs.get("gosonic_muted", "0") === "1",
    mode: MODES.includes(savedMode) ? savedMode : "order",
    panel: "", // "" | "lyrics" | "queue"
    starredMap: {},
    lyrics: emptyLyrics(),

    get playing() { return this.status === "playing"; },
    get loading() { return this.status === "loading"; },
    get current() { return this.index >= 0 && this.index < this.queue.length ? this.queue[this.index] : null; },
    get displayDuration() { return this.duration > 0 ? this.duration : Math.max(0, this.current?.duration || 0); },
    get displayTime() { return this.seeking ? this.seekValue : this.currentTime; },
    get currentTimeText() { return fmtTime(this.displayTime); },
    get durationText() { return fmtTime(this.displayDuration); },
    get modeLabel() { return MODE_LABELS[this.mode] || "Order"; },
    get currentStarred() { return this.isStarred(this.current); },
    get activeLyricIndex() { return findActiveLyric(this.lyrics, this.displayTime); },

    isCurrent(id) { return Boolean(this.current && this.current.id === id); },
    coverURL(coverArt, size = 300) { return subsonic.coverArtURL(coverArt, size); },

    isStarred(song) {
      if (!song?.id) return false;
      return song.id in this.starredMap ? this.starredMap[song.id] : Boolean(song.starred);
    },

    markStarred(ids, value = true) {
      for (const id of ids || []) {
        if (id) this.starredMap[id] = value;
      }
    },

    ensureAudio() {
      if (audio) return audio;
      self = this;
      audio = new Audio();
      audio.preload = "auto";
      audio.volume = this.volume;
      audio.muted = this.muted;

      const syncDuration = () => {
        if (Number.isFinite(audio.duration) && audio.duration > 0) self.duration = audio.duration;
      };

      audio.addEventListener("loadstart", () => { self.status = "loading"; });
      audio.addEventListener("waiting", () => { self.status = "loading"; });
      audio.addEventListener("canplay", () => { if (self.status === "loading") self.status = "paused"; });
      audio.addEventListener("loadedmetadata", syncDuration);
      audio.addEventListener("durationchange", syncDuration);
      audio.addEventListener("playing", () => {
        self.status = "playing";
        self.error = "";
        mediaSession.setState("playing");
        if (self.current && scrobbleStage === "none") {
          scrobbleStage = "now";
          subsonic.scrobble(self.current.id, false).catch(() => {});
        }
      });
      audio.addEventListener("pause", () => {
        if (self.status === "playing") self.status = "paused";
        mediaSession.setState("paused");
      });
      audio.addEventListener("timeupdate", () => {
        if (!self.seeking) self.currentTime = audio.currentTime || 0;
        self.maybeScrobble();
        self.syncLyricScroll();
      });
      audio.addEventListener("ended", () => {
        self.submitScrobble();
        self.next(true);
      });
      audio.addEventListener("error", () => self.handleAudioError());

      mediaSession.bind({
        play: () => self.play(),
        pause: () => self.pause(),
        previoustrack: () => self.prev(),
        nexttrack: () => self.next(),
        seekto: (ev) => { if (typeof ev?.seekTime === "number") self.seek(ev.seekTime); },
      });
      return audio;
    },

    maybeScrobble() {
      if (!this.current || scrobbleStage === "done") return;
      const threshold = this.displayDuration > 0 ? Math.min(this.displayDuration / 2, 30) : 30;
      if (this.currentTime >= threshold && this.currentTime > 1) this.submitScrobble();
    },

    submitScrobble() {
      if (!this.current || scrobbleStage === "done") return;
      scrobbleStage = "done";
      subsonic.scrobble(this.current.id, true).catch(() => {});
    },

    async toggleStar(song = null) {
      const target = song || this.current;
      if (!target?.id) return;
      const next = !this.isStarred(target);
      this.starredMap[target.id] = next;
      try {
        await (next ? subsonic.star({ id: target.id }) : subsonic.unstar({ id: target.id }));
      } catch (err) {
        this.starredMap[target.id] = !next;
        this.error = err.message;
      }
    },

    playTrack(track, list = null, { toggleIfCurrent = false } = {}) {
      if (!track || track.isDir) return;
      this.ensureAudio();
      if (this.isCurrent(track.id) && (!list || toggleIfCurrent)) {
        this.togglePlay();
        return;
      }
      if (Array.isArray(list) && list.length) {
        const playable = list.filter((t) => t && !t.isDir);
        const idx = playable.findIndex((t) => t.id === track.id);
        this.queue = playable;
        this.index = idx >= 0 ? idx : 0;
      } else {
        const idx = this.queue.findIndex((t) => t.id === track.id);
        if (idx >= 0) this.index = idx;
        else {
          this.queue = [track];
          this.index = 0;
        }
      }
      this.loadCurrent(true);
    },

    playAll(tracks) {
      const playable = (tracks || []).filter((t) => t && !t.isDir);
      if (playable.length) this.playTrack(playable[0], playable);
    },

    playAt(idx) {
      if (idx < 0 || idx >= this.queue.length) return;
      this.index = idx;
      this.loadCurrent(true);
    },

    enqueueNext(track) {
      if (!track || track.isDir) return;
      if (!this.queue.length || this.index < 0) return this.playTrack(track);
      const existing = this.queue.findIndex((t) => t.id === track.id);
      if (existing === this.index) return;
      const nextQueue = this.queue.slice();
      if (existing >= 0) {
        nextQueue.splice(existing, 1);
        if (existing < this.index) this.index--;
      }
      nextQueue.splice(this.index + 1, 0, track);
      this.queue = nextQueue;
    },

    removeFromQueue(idx) {
      if (idx < 0 || idx >= this.queue.length) return;
      const removingCurrent = idx === this.index;
      const nextQueue = this.queue.slice();
      nextQueue.splice(idx, 1);
      if (!nextQueue.length) return this.clearQueue();
      this.queue = nextQueue;
      if (idx < this.index) this.index--;
      else if (removingCurrent) {
        this.index = Math.min(idx, nextQueue.length - 1);
        this.loadCurrent(this.playing);
      }
    },

    clearQueue() {
      loadGen++;
      lyricsGen++;
      scrobbleStage = "none";
      if (audio) {
        audio.pause();
        audio.removeAttribute("src");
        audio.load();
      }
      this.status = "idle";
      this.error = "";
      this.queue = [];
      this.index = -1;
      this.currentTime = 0;
      this.duration = 0;
      this.panel = "";
      this.lyrics = emptyLyrics();
      mediaSession.setTrack(null, "");
      mediaSession.setState("none");
    },

    startPlay(token, fallbackMsg = "Playback failed") {
      if (!audio) return;
      audio.play().catch((err) => {
        if (token !== loadGen || err?.name === "AbortError") return;
        this.status = "error";
        this.error = err?.message || fallbackMsg;
      });
    },

    loadCurrent(autoplay = true) {
      const cur = this.current;
      if (!cur) return;
      const el = this.ensureAudio();
      const token = ++loadGen;
      fallbackTried = false;
      scrobbleStage = "none";
      lastScrolledLyric = -1;
      this.status = "loading";
      this.error = "";
      this.currentTime = 0;
      this.duration = Math.max(0, cur.duration || 0);
      mediaSession.setTrack(cur, subsonic.coverArtURL(cur.coverArt, 600));

      el.src = subsonic.streamURL(cur.id);
      el.load();
      if (autoplay) this.startPlay(token, "Playback blocked");
      this.loadLyricsFor(cur);
    },

    async loadLyricsFor(track) {
      if (!track?.id) return;
      const token = ++lyricsGen;
      this.lyrics = emptyLyrics(track.id, true);
      try {
        const res = await subsonic.getLyricsBySongId(track.id);
        if (token !== lyricsGen) return;
        this.lyrics = { trackId: track.id, loading: false, ...parseLyrics(res.lyricsList?.structuredLyrics) };
        lastScrolledLyric = -1;
        setTimeout(() => this.syncLyricScroll(true), 30);
      } catch {
        if (token === lyricsGen) this.lyrics = emptyLyrics(track.id);
      }
    },

    handleAudioError() {
      const cur = this.current;
      if (!cur || !audio?.src) return;
      // Retry once via Subsonic format=mp3 transcode if the browser cannot decode the source container.
      if (!fallbackTried && canFFmpeg()) {
        fallbackTried = true;
        this.status = "loading";
        this.error = "";
        audio.src = subsonic.streamURL(cur.id, { format: "mp3" });
        audio.load();
        this.startPlay(loadGen, "Unable to play this track");
        return;
      }
      this.status = "error";
      this.error = "Unable to play this track";
    },

    play() {
      if (!this.current) return;
      const el = this.ensureAudio();
      if (!el.src) return this.loadCurrent(true);
      this.startPlay(loadGen);
    },

    pause() { audio?.pause(); },
    togglePlay() { if (this.current) (this.playing ? this.pause() : this.play()); },

    prev() {
      if (!this.queue.length) return;
      if (audio && audio.currentTime > 3) return this.seek(0);
      if (this.mode === "shuffle" && this.queue.length > 1) this.index = pickOtherIndex(this.queue.length, this.index);
      else if (this.index > 0) this.index--;
      else if (this.mode === "repeat") this.index = this.queue.length - 1;
      else return this.seek(0);
      this.loadCurrent(true);
    },

    next(fromEnded = false) {
      if (!this.queue.length) return;
      if (fromEnded && this.mode === "one") {
        this.seek(0);
        return this.play();
      }
      if (this.mode === "shuffle" && this.queue.length > 1) {
        this.index = pickOtherIndex(this.queue.length, this.index);
        return this.loadCurrent(true);
      }
      if (this.index + 1 < this.queue.length) {
        this.index++;
        return this.loadCurrent(true);
      }
      if (this.mode === "repeat" || !fromEnded) {
        this.index = 0;
        return this.loadCurrent(true);
      }
      this.status = "paused";
    },

    cycleMode() {
      this.mode = MODES[(MODES.indexOf(this.mode) + 1) % MODES.length];
      prefs.set("gosonic_mode", this.mode);
    },

    onSeekInput(val) {
      this.seeking = true;
      this.seekValue = Number(val) || 0;
    },

    onSeekCommit(val) {
      this.seeking = false;
      this.seek(Number(val) || 0);
    },

    seek(seconds) {
      if (!audio) return;
      const maxDur = this.displayDuration;
      const clamped = Math.max(0, maxDur > 0 ? Math.min(seconds, maxDur) : seconds);
      try {
        audio.currentTime = clamped;
        this.currentTime = clamped;
      } catch {
        // ignore seek before metadata ready
      }
    },

    setVolume(val) {
      const v = Math.max(0, Math.min(1, Number(val)));
      if (!Number.isFinite(v)) return;
      this.volume = v;
      if (v > 0 && this.muted) this.muted = false;
      if (audio) {
        audio.volume = this.volume;
        audio.muted = this.muted;
      }
      prefs.set("gosonic_volume", this.volume);
      prefs.set("gosonic_muted", this.muted ? "1" : "0");
    },

    toggleMute() {
      this.muted = !this.muted;
      if (audio) audio.muted = this.muted;
      prefs.set("gosonic_muted", this.muted ? "1" : "0");
    },

    togglePanel(name) {
      this.panel = this.panel === name ? "" : name;
      if (this.panel === "lyrics") {
        lastScrolledLyric = -1;
        setTimeout(() => this.syncLyricScroll(true), 30);
      }
    },

    closePanel() { this.panel = ""; },

    syncLyricScroll(instant = false) {
      if (this.panel !== "lyrics") return;
      const idx = this.activeLyricIndex;
      if (idx < 0 || idx === lastScrolledLyric) return;
      lastScrolledLyric = idx;
      document.querySelector(`.lyric-line[data-lyric-idx="${idx}"]`)?.scrollIntoView({
        block: "center",
        behavior: instant ? "auto" : "smooth",
      });
    },
  };
}
