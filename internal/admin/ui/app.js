import Alpine from "/assets/alpine.esm.min.js";
import { api } from "/assets/api.js";
import { createLogsStore } from "/assets/logs.js";
import { createMusicStore } from "/assets/music.js";
import { createPlayerStore } from "/assets/player.js";

function parseViewHash(hash) {
  if (hash === "#logs") return "logs";
  if (hash === "#music") return "music";
  return "sources";
}

function isEditableTarget(el) {
  if (!el) return false;
  const tag = (el.tagName || "").toUpperCase();
  return tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT" || tag === "BUTTON" || tag === "A" || el.isContentEditable;
}

function emptyUI() {
  return {
    settings: {},
    account: null, // { state: "loading" | "ready" | "error", account, error }
    notice: null,  // { text, isErr, update }
    login: null,   // server LoginStatus
    cookie: { value: "", error: "", busy: false },
  };
}

Alpine.data("gosonic", () => {
  const loginTimers = new Map();
  let root = null;

  return {
    view: parseViewHash(location.hash), // sources | music | logs
    subsonicURL: `${location.origin}/rest`,
    copied: false,
    info: null,
    scanning: false,

    installOpen: false,
    installSource: "",
    install: { phase: "idle", staged: null, error: "" }, // idle | staging | reviewing | installing | error

    plugins: [],
    ui: {}, // per-plugin ephemeral state keyed by plugin ID
    logs: createLogsStore(),
    player: createPlayerStore({
      canFFmpeg: () => Boolean(root?.info?.ffmpegAvailable),
    }),
    music: createMusicStore({
      getPlayer: () => root?.player,
    }),

    async init() {
      root = this;
      await Promise.all([this.loadInfo(), this.loadPlugins()]);
      if (this.view === "logs") this.logs.connect();
      else if (this.view === "music") await this.music.ensureReady();
    },

    get installBusy() {
      return this.install.phase === "staging" || this.install.phase === "installing";
    },

    // --- Presentation helpers ---

    joinOrNone(list) {
      return (list || []).join(", ") || "None";
    },

    qrURL(id, stamp) {
      return api.qrURL(id, stamp);
    },

    pluginSubtitle(p) {
      if (!p.enabled) return "Disabled";
      return p.version ? `v${p.version}` : `Folder #${p.folderId}`;
    },

    accountSummary(id) {
      const a = this.ui[id]?.account;
      if (!a || a.state === "loading") return "Checking account...";
      if (a.account) return `Signed in as ${a.account.name}`;
      if (a.error) return `Account check: ${a.error}`;
      return "Not signed in";
    },

    // --- Navigation & server info ---

    setView(next) {
      const target = next === "logs" || next === "music" ? next : "sources";
      this.view = target;
      const nextHash = `#${target}`;
      if (location.hash !== nextHash) history.replaceState(null, "", nextHash);
      if (this.view === "logs") {
        if (this.logs.status !== "paused") this.logs.connect();
      } else {
        this.logs.disconnect("disconnected");
      }
      if (this.view === "music") {
        this.music.ensureReady();
      }
    },

    onKeydown(ev) {
      if (ev.key === "Escape") {
        if (this.installOpen) this.closeInstall();
        else if (this.player.panel) this.player.closePanel();
        return;
      }
      if (ev.code === "Space" && !ev.metaKey && !ev.ctrlKey && !ev.altKey && this.player.current && !this.installOpen) {
        if (isEditableTarget(ev.target)) return;
        ev.preventDefault();
        this.player.togglePlay();
      }
    },

    async openFromPlayer(kind, id) {
      if (!id) return;
      this.player.closePanel();
      if (this.view !== "music") this.setView("music");
      if (kind === "album") await this.music.openAlbum(id);
      else if (kind === "artist") await this.music.openArtist(id);
    },

    async copyEndpoint() {
      try {
        await navigator.clipboard.writeText(this.subsonicURL);
        this.copied = true;
        setTimeout(() => { this.copied = false; }, 1600);
      } catch {
        // ignore clipboard restrictions on non-HTTPS origins
      }
    },

    async loadInfo() {
      this.info = await api.info();
    },

    async scan() {
      this.scanning = true;
      try {
        await api.scan();
        this.music.invalidate();
        await Promise.all([this.loadPlugins(), this.loadInfo()]);
      } finally {
        this.scanning = false;
      }
    },

    // --- Plugin install modal ---

    openInstall() {
      this.installOpen = true;
      this.$nextTick(() => this.$refs.installInput?.focus());
    },

    closeInstall() {
      if (this.install.phase === "installing") return;
      if (this.install.staged?.token) api.discardInstall(this.install.staged.token).catch(() => {});
      this.install = { phase: "idle", staged: null, error: "" };
      this.installOpen = false;
    },

    async stageInstall() {
      if (!this.installSource) return;
      this.install = { phase: "staging", staged: null, error: "" };
      try {
        this.install = { phase: "reviewing", staged: await api.stageInstall(this.installSource), error: "" };
      } catch (err) {
        this.install = { phase: "error", staged: null, error: err.message };
      }
    },

    async confirmInstall() {
      const token = this.install.staged?.token;
      if (!token) return;
      this.install = { ...this.install, phase: "installing" };
      try {
        await api.confirmInstall(token);
        this.installSource = "";
        this.install = { phase: "idle", staged: null, error: "" };
        this.installOpen = false;
        this.setView("sources");
        await Promise.all([this.loadPlugins(), this.loadInfo()]);
      } catch (err) {
        this.install = { phase: "error", staged: null, error: err.message };
      }
    },

    discardInstall() {
      if (this.install.staged?.token) api.discardInstall(this.install.staged.token).catch(() => {});
      this.install = { phase: "idle", staged: null, error: "" };
    },

    // --- Plugins & settings ---

    ensureUI(id) {
      if (!this.ui[id]) this.ui[id] = emptyUI();
      return this.ui[id];
    },

    syncPlugin(p) {
      const state = this.ensureUI(p.id);
      const vals = { ...(p.values || {}) };
      for (const st of p.settings || []) {
        if (!(st.key in vals)) vals[st.key] = "";
      }
      state.settings = vals;
      if (p.login?.phase && p.login.phase !== "idle") state.login = p.login;
      const idx = this.plugins.findIndex((x) => x.id === p.id);
      if (idx >= 0) this.plugins.splice(idx, 1, p);
      else this.plugins.push(p);
    },

    async loadPlugins() {
      const { plugins } = await api.listPlugins();
      const activeIDs = new Set(plugins.map((p) => p.id));
      for (const id of Object.keys(this.ui)) {
        if (!activeIDs.has(id)) {
          this.stopPollingLogin(id);
          delete this.ui[id];
        }
      }
      this.plugins = [];
      for (const p of plugins) this.syncPlugin(p);
      for (const p of plugins) {
        if (p.exports.includes("account")) this.refreshAccount(p.id);
        if (p.login?.active) this.startPollingLogin(p.id);
      }
    },

    setNotice(id, text, isErr = false, update = null) {
      this.ensureUI(id).notice = text || update ? { text, isErr, update } : null;
    },

    async toggleEnable(p) {
      try {
        this.syncPlugin(await api.setEnabled(p.id, !p.enabled));
        this.music.invalidate();
      } catch (err) {
        this.setNotice(p.id, err.message, true);
      }
    },

    async toggleGrant(p) {
      if (!p.granted && !confirm("Allow this plugin to spawn external programs (e.g. ffmpeg / yt-dlp)? Only approve plugins you trust.")) {
        return;
      }
      try {
        this.syncPlugin(await api.setGrant(p.id, !p.granted));
      } catch (err) {
        this.setNotice(p.id, err.message, true);
      }
    },

    async reloadPlugin(p) {
      try {
        this.syncPlugin(await api.reload(p.id));
        this.setNotice(p.id, "Plugin reloaded");
      } catch (err) {
        this.setNotice(p.id, err.message, true);
      }
    },

    async checkUpdate(p) {
      this.setNotice(p.id, "Checking GitHub for updates...");
      try {
        const info = await api.checkUpdate(p.id);
        if (!info.hasUpdate) this.setNotice(p.id, `Already up to date (${info.installed})`);
        else this.setNotice(p.id, "", false, info);
      } catch (err) {
        this.setNotice(p.id, err.message, true);
      }
    },

    async applyUpdate(p) {
      this.setNotice(p.id, "Downloading and updating plugin...");
      try {
        this.syncPlugin(await api.applyUpdate(p.id));
        this.setNotice(p.id, "Plugin updated");
      } catch (err) {
        this.setNotice(p.id, err.message, true);
      }
    },

    async removePlugin(p) {
      if (!confirm(`Remove plugin ${p.id}? Persistent plugin data will be kept.`)) return;
      this.stopPollingLogin(p.id);
      try {
        await api.remove(p.id);
        this.plugins = this.plugins.filter((x) => x.id !== p.id);
        delete this.ui[p.id];
        this.music.invalidate();
        await this.loadInfo();
      } catch (err) {
        this.setNotice(p.id, err.message, true);
      }
    },

    async saveSettings(p) {
      try {
        this.syncPlugin(await api.saveSettings(p.id, this.ensureUI(p.id).settings));
        this.setNotice(p.id, "Settings saved");
      } catch (err) {
        this.setNotice(p.id, err.message, true);
      }
    },

    // --- Accounts & headless login ---

    async refreshAccount(id) {
      const state = this.ensureUI(id);
      state.account = { state: "loading" };
      try {
        const res = await api.account(id);
        state.account = { state: "ready", account: res.account, error: res.error };
      } catch (e) {
        state.account = { state: "error", error: e.message };
      }
    },

    stopPollingLogin(id) {
      const timer = loginTimers.get(id);
      if (timer) {
        clearInterval(timer);
        loginTimers.delete(id);
      }
    },

    startPollingLogin(id) {
      this.stopPollingLogin(id);
      loginTimers.set(id, setInterval(async () => {
        try {
          const st = await api.loginStatus(id);
          if (this.ui[id]) this.ui[id].login = st;
          if (!st.active) {
            this.stopPollingLogin(id);
            if (st.phase === "succeeded") this.refreshAccount(id);
          }
        } catch {
          this.stopPollingLogin(id);
        }
      }, 1500));
    },

    async startLogin(p) {
      const state = this.ensureUI(p.id);
      state.cookie = { value: "", error: "", busy: false };
      try {
        const st = await api.startLogin(p.id);
        state.login = st;
        if (st.active) this.startPollingLogin(p.id);
      } catch (err) {
        this.setNotice(p.id, err.message, true);
      }
    },

    async cancelLogin(p) {
      this.stopPollingLogin(p.id);
      await api.cancelLogin(p.id).catch(() => {});
      if (this.ui[p.id]) this.ui[p.id].login = null;
    },

    async logout(p) {
      this.stopPollingLogin(p.id);
      try {
        await api.logout(p.id);
        if (this.ui[p.id]) this.ui[p.id].login = null;
        await this.refreshAccount(p.id);
      } catch (err) {
        this.setNotice(p.id, err.message, true);
      }
    },

    async submitCookie(p) {
      const cookie = this.ensureUI(p.id).cookie;
      cookie.busy = true;
      cookie.error = "";
      try {
        await api.submitCookie(p.id, cookie.value || "");
      } catch (err) {
        cookie.error = err.message;
        cookie.busy = false;
      }
    },
  };
});

Alpine.start();
