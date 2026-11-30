// Package admin serves GoSonic's embedded web management UI and JSON API for
// installing, configuring, authorizing, and signing into MyGo Music plugins.
package admin

import (
	"crypto/subtle"
	"embed"
	"errors"
	"io/fs"
	"net/http"
	"os/exec"

	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"

	"gosonic/internal/catalog"
	"gosonic/internal/config"
	"gosonic/internal/i18n"
	"gosonic/internal/music"
	"gosonic/internal/netutil"
	"gosonic/internal/plugin"
	"gosonic/internal/reqlog"
	"gosonic/internal/subsonic"
)

//go:embed ui/*
var uiFS embed.FS

// Server exposes the embedded web panel and /api/* plugin administration endpoints.
type Server struct {
	cfg     config.Config
	plugins *plugin.Manager
	store   *catalog.Store
	logs    *reqlog.Logger
}

func NewServer(cfg config.Config, mgr *plugin.Manager, store *catalog.Store, logs *reqlog.Logger) *Server {
	return &Server{cfg: cfg, plugins: mgr, store: store, logs: logs}
}

// Register mounts the web UI and /api/* routes on Echo under Basic Auth.
func (s *Server) Register(e *echo.Echo) {
	subFS, _ := fs.Sub(uiFS, "ui")

	protected := e.Group("", middleware.BasicAuthWithConfig(middleware.BasicAuthConfig{
		Realm: "GoSonic Admin",
		Validator: func(_ *echo.Context, username, password string) (bool, error) {
			cfgUser, exists := s.cfg.FindUser(username)
			if !exists || !cfgUser.Admin {
				return false, nil
			}
			return subtle.ConstantTimeCompare([]byte(password), []byte(cfgUser.Password)) == 1, nil
		},
	}))

	protected.FileFS("/", "index.html", subFS)
	protected.StaticFS("/assets", subFS)

	api := protected.Group("/api", jsonErrorMiddleware)
	api.GET("/info", s.handleInfo)
	api.POST("/scan", s.handleScan)
	api.GET("/logs", s.handleGetLogs)
	api.DELETE("/logs", s.handleClearLogs)
	api.GET("/logs/stream", s.handleLogsStream)

	plugins := api.Group("/plugins")
	plugins.GET("", s.handleListPlugins)
	plugins.POST("/stage", s.handleStageInstall)
	plugins.POST("/install", s.handleConfirmInstall)
	plugins.POST("/discard", s.handleDiscardInstall)
	plugins.POST("/:id/enable", s.handleEnable)
	plugins.POST("/:id/grant", s.handleGrant)
	plugins.POST("/:id/settings", s.handleSettings)
	plugins.POST("/:id/reload", s.handleReload)
	plugins.GET("/:id/update", s.handleCheckUpdate)
	plugins.POST("/:id/update", s.handleUpdate)
	plugins.DELETE("/:id", s.handleRemove)
	plugins.GET("/:id/account", s.handleAccount)
	plugins.POST("/:id/login", s.handleStartLogin)
	plugins.GET("/:id/login", s.handleLoginStatus)
	plugins.GET("/:id/login/qr", s.handleLoginQR)
	plugins.POST("/:id/login/cookie", s.handleSubmitCookie)
	plugins.DELETE("/:id/login", s.handleCancelLogin)
	plugins.POST("/:id/logout", s.handleLogout)
}

// jsonErrorMiddleware normalizes /api/* handler errors to {"error": "..."} JSON responses.
func jsonErrorMiddleware(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c *echo.Context) error {
		err := next(c)
		if err == nil {
			return nil
		}
		if r, uerr := echo.UnwrapResponse(c.Response()); uerr == nil && r.Committed {
			return nil
		}
		status := http.StatusBadRequest
		msg := err.Error()
		var he *echo.HTTPError
		if errors.As(err, &he) {
			status = he.Code
			if he.Message != "" {
				msg = he.Message
			}
		}
		return c.JSON(status, map[string]string{"error": msg})
	}
}

func bindJSON[T any](c *echo.Context) (T, error) {
	var body T
	if err := c.Bind(&body); err != nil {
		return body, echo.NewHTTPError(http.StatusBadRequest, "invalid JSON request body")
	}
	return body, nil
}

func okJSON(c *echo.Context) error {
	return c.JSON(http.StatusOK, map[string]bool{"ok": true})
}

// pluginDTO reuses music.Info directly to avoid duplicating manifest fields.
type pluginDTO struct {
	music.Info
	FolderID    int                `json:"folderId"`
	Enabled     bool               `json:"enabled"`
	Permissions plugin.Permissions `json:"permissions"`
	Granted     bool               `json:"granted"`
	Values      map[string]string  `json:"values"`
	Exports     []string           `json:"exports"`
	Origin      *plugin.Origin     `json:"origin,omitempty"`
	Login       plugin.LoginStatus `json:"login"`
}

func (s *Server) toPluginDTO(mp *plugin.ManagedPlugin) pluginDTO {
	id := mp.Plugin.Manifest().ID
	return pluginDTO{
		Info:        mp.Plugin.Info(),
		FolderID:    mp.FolderID,
		Enabled:     mp.Enabled,
		Permissions: mp.Plugin.Permissions(),
		Granted:     mp.Plugin.Granted(),
		Values:      mp.Plugin.Settings(),
		Exports:     mp.Plugin.Exports(),
		Origin:      mp.Plugin.Origin(),
		Login:       s.plugins.LoginStatus(id),
	}
}

func (s *Server) handleInfo(c *echo.Context) error {
	tracks, albums, artists := s.store.Stats()
	ffmpegPath, ffmpegErr := exec.LookPath(s.cfg.FFmpegPath)
	return c.JSON(http.StatusOK, map[string]any{
		"serverType":      subsonic.ServerType,
		"serverVersion":   subsonic.ServerVersion,
		"apiVersion":      subsonic.APIVersion,
		"language":        i18n.Language(),
		"defaultQuality":  s.cfg.DefaultQuality,
		"ffmpegAvailable": ffmpegErr == nil,
		"ffmpegPath":      ffmpegPath,
		"proxy":           netutil.ProxySummary(),
		"license":         "GNU AGPL-3.0",
		"catalog":         map[string]int{"tracks": tracks, "albums": albums, "artists": artists},
	})
}

func (s *Server) handleScan(c *echo.Context) error {
	if err := s.plugins.Scan(); err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, err.Error())
	}
	if s.store != nil {
		s.store.RetainPlugins(s.plugins.EnabledIDs())
	}
	return okJSON(c)
}
