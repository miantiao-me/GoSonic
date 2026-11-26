import { api } from "/assets/api.js";

const MAX_LOG_ITEMS = 500;
const PAGE_SIZE = 100;

function pad2(n) {
  return n < 10 ? `0${n}` : `${n}`;
}

function fmtTime(ts) {
  if (!ts) return "";
  const d = new Date(ts);
  if (Number.isNaN(d.getTime())) return "";
  return `${pad2(d.getHours())}:${pad2(d.getMinutes())}:${pad2(d.getSeconds())}`;
}

function fmtBytes(n) {
  if (!n || n < 0) return "0 B";
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  return `${(n / (1024 * 1024)).toFixed(2)} MB`;
}

function statusClass(code) {
  if (code >= 500) return "err-text";
  if (code >= 400) return "st-warn";
  return "st-ok";
}

// Precompute display/search fields once and freeze the row so Alpine's reactivity
// skips creating deep Proxies for hundreds of immutable historical log entries.
function formatEntry(e) {
  const path = e.path || "";
  const reqText = e.query ? `${path}?${e.query}` : path;
  const scope = path.startsWith("/rest/") ? "rest" : path.startsWith("/api/") ? "api" : "other";
  return Object.freeze({
    id: e.id,
    method: e.method || "",
    status: e.status,
    client: e.client || "—",
    scope,
    timeText: fmtTime(e.time),
    statusCls: statusClass(e.status),
    reqText,
    sizeText: fmtBytes(e.bytes),
    durText: `${e.durationMs}ms`,
    searchText: `${e.method || ""} ${e.status} ${e.client || ""} ${reqText}`.toLowerCase(),
  });
}

// createLogsStore encapsulates the SSE live-log state machine (disconnected | live | paused),
// coalesces bursts via requestAnimationFrame, and pauses DOM updates while hidden in background tabs.
export function createLogsStore() {
  const seen = new Set();
  let pending = [];
  let es = null;
  let rafID = 0;
  let gen = 0;
  let visHandler = null;

  return {
    status: "disconnected", // disconnected | live | paused
    scope: "all",           // all | rest | api
    filter: "",
    items: [],
    visibleLimit: PAGE_SIZE,

    get statusLabel() {
      if (this.status === "live") return "· Live";
      if (this.status === "paused") return "· Paused";
      return "· Disconnected";
    },

    get statusClass() {
      if (this.status === "live") return "st-ok";
      if (this.status === "paused") return "st-warn";
      return "";
    },

    get filtered() {
      const q = this.filter.trim().toLowerCase();
      if (this.scope === "all" && !q) return this.items;
      return this.items.filter((e) => {
        if (this.scope !== "all" && e.scope !== this.scope) return false;
        return !q || e.searchText.includes(q);
      });
    },

    get visible() {
      const list = this.filtered;
      return list.length > this.visibleLimit ? list.slice(0, this.visibleLimit) : list;
    },

    get remainingCount() {
      return Math.max(0, this.filtered.length - this.visibleLimit);
    },

    showMore() {
      this.visibleLimit += PAGE_SIZE;
    },

    flushPending() {
      rafID = 0;
      if (!pending.length) return;
      const incoming = pending;
      pending = [];
      incoming.reverse(); // newest first
      const next = incoming.concat(this.items);
      if (next.length > MAX_LOG_ITEMS) {
        for (let i = MAX_LOG_ITEMS; i < next.length; i++) seen.delete(next[i].id);
        next.length = MAX_LOG_ITEMS;
      }
      this.items = next;
    },

    enqueue(entry) {
      if (!entry || seen.has(entry.id)) return;
      seen.add(entry.id);
      pending.push(formatEntry(entry));
      if (pending.length > MAX_LOG_ITEMS) {
        const dropped = pending.shift();
        if (dropped) seen.delete(dropped.id);
      }
      if (document.hidden) return;
      if (!rafID) {
        rafID = requestAnimationFrame(() => this.flushPending());
      }
    },

    disconnect(nextStatus = "disconnected") {
      gen++;
      if (rafID) {
        cancelAnimationFrame(rafID);
        rafID = 0;
      }
      if (visHandler) {
        document.removeEventListener("visibilitychange", visHandler);
        visHandler = null;
      }
      if (es) {
        es.close();
        es = null;
      }
      pending = [];
      this.status = nextStatus;
    },

    async connect() {
      this.disconnect("disconnected");
      this.visibleLimit = PAGE_SIZE;
      const token = gen;

      try {
        const { logs } = await api.logs(300);
        if (token !== gen) return;
        const fresh = [];
        for (let i = (logs || []).length - 1; i >= 0; i--) {
          const entry = logs[i];
          if (!entry || seen.has(entry.id)) continue;
          seen.add(entry.id);
          fresh.push(formatEntry(entry));
        }
        if (fresh.length) {
          const merged = fresh.concat(this.items);
          if (merged.length > MAX_LOG_ITEMS) {
            for (let i = MAX_LOG_ITEMS; i < merged.length; i++) seen.delete(merged[i].id);
            merged.length = MAX_LOG_ITEMS;
          }
          this.items = merged;
        }
      } catch {
        // ignore initial snapshot failure
      }
      if (token !== gen) return;

      visHandler = () => {
        if (!document.hidden && pending.length && !rafID) {
          rafID = requestAnimationFrame(() => this.flushPending());
        }
      };
      document.addEventListener("visibilitychange", visHandler);

      const source = new EventSource(api.logStreamURL);
      es = source;
      this.status = "live";
      source.onmessage = (ev) => {
        try {
          this.enqueue(JSON.parse(ev.data));
        } catch {
          // ignore malformed frames
        }
      };
      source.onerror = () => {
        if (source.readyState === EventSource.CLOSED && es === source) {
          this.disconnect("disconnected");
        }
      };
    },

    toggle() {
      if (this.status === "live") this.disconnect("paused");
      else this.connect();
    },

    async clear() {
      await api.clearLogs();
      pending = [];
      this.items = [];
      this.visibleLimit = PAGE_SIZE;
      seen.clear();
    },
  };
}
