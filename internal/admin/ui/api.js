// Thin JSON HTTP client for GoSonic admin endpoints.

async function request(path, options = {}) {
  const res = await fetch(path, {
    credentials: "same-origin",
    headers: { "Content-Type": "application/json", ...(options.headers || {}) },
    ...options,
  });
  const text = await res.text();
  let data = {};
  try {
    data = text ? JSON.parse(text) : {};
  } catch {
    // non-JSON fallback
  }
  if (!res.ok) throw new Error(data.error || data.message || `Request failed (HTTP ${res.status})`);
  return data;
}

const enc = encodeURIComponent;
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
