// Pure media helpers: time formatting, preference storage, OpenSubsonic lyrics, and Media Session.

export function fmtTime(seconds) {
  if (!Number.isFinite(seconds) || seconds < 0) return "0:00";
  const total = Math.floor(seconds);
  const h = Math.floor(total / 3600);
  const m = Math.floor((total % 3600) / 60);
  const s = String(total % 60).padStart(2, "0");
  return h > 0 ? `${h}:${String(m).padStart(2, "0")}:${s}` : `${m}:${s}`;
}

export function fmtDur(seconds) {
  return seconds > 0 ? fmtTime(seconds) : "";
}

export const prefs = {
  get(key, fallback) {
    try {
      const v = localStorage.getItem(key);
      return v === null ? fallback : v;
    } catch {
      return fallback;
    }
  },
  set(key, value) {
    try {
      localStorage.setItem(key, String(value));
    } catch {
      // ignore private browsing quota errors
    }
  },
};

// Parse OpenSubsonic structuredLyrics, aligning a second translation track by start timestamp.
export function parseLyrics(groups) {
  const primary = Array.isArray(groups) ? groups[0] : null;
  if (!primary?.line?.length) return { synced: false, lines: [] };

  const synced = Boolean(primary.synced);
  const transByStart = new Map();
  if (synced && Array.isArray(groups[1]?.line)) {
    for (const tl of groups[1].line) {
      if (typeof tl?.start === "number" && tl.value && !transByStart.has(tl.start)) {
        transByStart.set(tl.start, tl.value);
      }
    }
  }
  const lines = primary.line
    .filter((l) => l?.value)
    .map((l) => {
      const atMs = typeof l.start === "number" ? Math.max(0, l.start) : 0;
      return { atMs, text: l.value, translation: synced ? transByStart.get(atMs) || "" : "" };
    });
  return { synced, lines };
}

export function findActiveLyric(lyrics, seconds) {
  if (!lyrics?.synced || !lyrics.lines.length) return -1;
  const nowMs = seconds * 1000 + 150;
  let active = -1;
  for (let i = 0; i < lyrics.lines.length; i++) {
    if (lyrics.lines[i].atMs <= nowMs) active = i;
    else break;
  }
  return active;
}

export const mediaSession = {
  bind(handlers) {
    if (!("mediaSession" in navigator)) return;
    for (const [action, fn] of Object.entries(handlers)) {
      try {
        navigator.mediaSession.setActionHandler(action, fn);
      } catch {
        // ignore unsupported media actions
      }
    }
  },
  setTrack(track, coverURL) {
    if (!("mediaSession" in navigator) || typeof MediaMetadata === "undefined") return;
    navigator.mediaSession.metadata = track
      ? new MediaMetadata({
          title: track.title || track.name || "",
          artist: track.artist || "",
          album: track.album || "",
          artwork: coverURL ? [{ src: `${location.origin}${coverURL}`, sizes: "600x600" }] : [],
        })
      : null;
  },
  setState(state) {
    if (!("mediaSession" in navigator)) return;
    try {
      navigator.mediaSession.playbackState = state;
    } catch {
      // ignore
    }
  },
};
