// Thin HTTP clients for GoSonic admin (/api/*) and Subsonic (/rest/*) endpoints.

const enc = encodeURIComponent;
const SUBSONIC_BASE = { v: "1.16.1", c: "GoSonicWeb" };

async function readJSON(res) {
  const text = await res.text();
  try {
    return text ? JSON.parse(text) : {};
  } catch {
    return {};
  }
}

async function request(path, options = {}) {
  const res = await fetch(path, {
    credentials: "same-origin",
    headers: { "Content-Type": "application/json", ...(options.headers || {}) },
    ...options,
  });
  const data = await readJSON(res);
  if (!res.ok) throw new Error(data.error || data.message || `Request failed (HTTP ${res.status})`);
  return data;
}

const post = (path, body) => request(path, { method: "POST", body: body ? JSON.stringify(body) : undefined });

export const api = {
  info: () => request("/api/info"),
  scan: () => post("/api/scan"),
  logs: (limit = 300) => request(`/api/logs?limit=${limit}`),
  clearLogs: () => request("/api/logs", { method: "DELETE" }),
  logStreamURL: "/api/logs/stream",
  listPlugins: () => request("/api/plugins"),
  stageInstall: (source) => post("/api/plugins/stage", { source }),
  confirmInstall: (token) => post("/api/plugins/install", { token }),
  discardInstall: (token) => post("/api/plugins/discard", { token }),
  setEnabled: (id, enabled) => post(`/api/plugins/${enc(id)}/enable`, { enabled }),
  setGrant: (id, granted) => post(`/api/plugins/${enc(id)}/grant`, { granted }),
  saveSettings: (id, values) => post(`/api/plugins/${enc(id)}/settings`, { values }),
  reload: (id) => post(`/api/plugins/${enc(id)}/reload`),
  checkUpdate: (id) => request(`/api/plugins/${enc(id)}/update`),
  applyUpdate: (id) => post(`/api/plugins/${enc(id)}/update`),
  remove: (id) => request(`/api/plugins/${enc(id)}`, { method: "DELETE" }),
  account: (id) => request(`/api/plugins/${enc(id)}/account`),
  startLogin: (id) => post(`/api/plugins/${enc(id)}/login`),
  loginStatus: (id) => request(`/api/plugins/${enc(id)}/login`),
  submitCookie: (id, cookie) => post(`/api/plugins/${enc(id)}/login/cookie`, { cookie }),
  cancelLogin: (id) => request(`/api/plugins/${enc(id)}/login`, { method: "DELETE" }),
  logout: (id) => post(`/api/plugins/${enc(id)}/logout`),
  qrURL: (id, stamp) => `/api/plugins/${enc(id)}/login/qr?t=${enc(stamp || Date.now())}`,
};

function qs(params) {
  const sp = new URLSearchParams();
  for (const [k, v] of Object.entries(params || {})) {
    if (v === undefined || v === null || v === "") continue;
    sp.set(k, String(v));
  }
  return sp.toString();
}

async function callSubsonic(endpoint, params = {}) {
  const res = await fetch(`/rest/${endpoint}?${qs({ ...SUBSONIC_BASE, f: "json", ...params })}`, {
    credentials: "same-origin",
  });
  const data = await readJSON(res);
  if (!res.ok) throw new Error(`Request failed (HTTP ${res.status})`);
  const sr = data["subsonic-response"];
  if (!sr) throw new Error("Invalid Subsonic response");
  if (sr.status !== "ok") {
    const err = new Error(sr.error?.message || "Subsonic request failed");
    err.code = sr.error?.code ?? 0;
    throw err;
  }
  return sr;
}

export const subsonic = {
  getMusicFolders: () => callSubsonic("getMusicFolders"),
  getAlbumList2: (params) => callSubsonic("getAlbumList2", params),
  getAlbum: (id) => callSubsonic("getAlbum", { id }),
  getArtists: (params) => callSubsonic("getArtists", params),
  getArtist: (id) => callSubsonic("getArtist", { id }),
  getTopSongs: (artist, count = 20) => callSubsonic("getTopSongs", { artist, count }),
  getRandomSongs: (params) => callSubsonic("getRandomSongs", params),
  getPlaylists: (params) => callSubsonic("getPlaylists", params),
  getPlaylist: (id) => callSubsonic("getPlaylist", { id }),
  getStarred2: (params) => callSubsonic("getStarred2", params),
  star: (params) => callSubsonic("star", params),
  unstar: (params) => callSubsonic("unstar", params),
  search3: (params) => callSubsonic("search3", params),
  getIndexes: (params) => callSubsonic("getIndexes", params),
  getMusicDirectory: (id) => callSubsonic("getMusicDirectory", { id }),
  getPodcasts: ({ id, includeEpisodes = false, musicFolderId } = {}) =>
    callSubsonic("getPodcasts", { id, includeEpisodes: String(Boolean(includeEpisodes)), musicFolderId }),
  getLyricsBySongId: (id) => callSubsonic("getLyricsBySongId", { id }),
  scrobble: (id, submission = true) => callSubsonic("scrobble", { id, submission: String(Boolean(submission)) }),
  coverArtURL: (id, size = 300) => (id ? `/rest/getCoverArt?${qs({ ...SUBSONIC_BASE, id, size })}` : ""),
  streamURL: (id, opts = {}) => `/rest/stream?${qs({ ...SUBSONIC_BASE, id, ...opts })}`,
};
