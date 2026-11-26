package admin

import (
	"net/http"
	"os"
	"strings"

	"github.com/labstack/echo/v5"

	"gosonic/internal/plugin"
)

func (s *Server) handleListPlugins(c *echo.Context) error {
	list := s.plugins.List()
	out := make([]pluginDTO, len(list))
	for i, mp := range list {
		out[i] = s.toPluginDTO(mp)
	}
	return c.JSON(http.StatusOK, map[string]any{"plugins": out})
}

func (s *Server) handleStageInstall(c *echo.Context) error {
	body, err := bindJSON[struct {
		Source string `json:"source"`
	}](c)
	if err != nil {
		return err
	}
	src := strings.TrimSpace(body.Source)
	if src == "" {
		return echo.NewHTTPError(http.StatusBadRequest, "please enter a GitHub repository or local plugin path")
	}
	var staged *plugin.StagedInstall
	if _, statErr := os.Stat(src); statErr == nil {
		staged, err = s.plugins.StagePath(src)
	} else {
		staged, err = s.plugins.StageRepo(src)
	}
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, staged)
}

func (s *Server) handleConfirmInstall(c *echo.Context) error {
	body, err := bindJSON[struct {
		Token string `json:"token"`
	}](c)
	if err != nil {
		return err
	}
	mp, err := s.plugins.ConfirmInstall(body.Token)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, s.toPluginDTO(mp))
}

func (s *Server) handleDiscardInstall(c *echo.Context) error {
	body, _ := bindJSON[struct {
		Token string `json:"token"`
	}](c)
	s.plugins.DiscardInstall(body.Token)
	return okJSON(c)
}

func (s *Server) handleEnable(c *echo.Context) error {
	id := c.Param("id")
	body, err := bindJSON[struct {
		Enabled bool `json:"enabled"`
	}](c)
	if err != nil {
		return err
	}
	if err := s.plugins.SetEnabled(id, body.Enabled); err != nil {
		return echo.NewHTTPError(http.StatusNotFound, err.Error())
	}
	mp, _ := s.plugins.Get(id)
	return c.JSON(http.StatusOK, s.toPluginDTO(mp))
}

func (s *Server) handleGrant(c *echo.Context) error {
	id := c.Param("id")
	body, err := bindJSON[struct {
		Granted bool `json:"granted"`
	}](c)
	if err != nil {
		return err
	}
	if err := s.plugins.GrantProcess(id, body.Granted); err != nil {
		return echo.NewHTTPError(http.StatusNotFound, err.Error())
	}
	mp, _ := s.plugins.Get(id)
	return c.JSON(http.StatusOK, s.toPluginDTO(mp))
}

func (s *Server) handleSettings(c *echo.Context) error {
	id := c.Param("id")
	body, err := bindJSON[struct {
		Values map[string]string `json:"values"`
	}](c)
	if err != nil {
		return err
	}
	for k, v := range body.Values {
		if err := s.plugins.SetSetting(id, k, v); err != nil {
			return err
		}
	}
	mp, _ := s.plugins.Get(id)
	return c.JSON(http.StatusOK, s.toPluginDTO(mp))
}

func (s *Server) handleReload(c *echo.Context) error {
	mp, err := s.plugins.Reload(c.Param("id"))
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, s.toPluginDTO(mp))
}

func (s *Server) handleCheckUpdate(c *echo.Context) error {
	info, err := s.plugins.CheckUpdate(c.Param("id"))
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, info)
}

func (s *Server) handleUpdate(c *echo.Context) error {
	mp, err := s.plugins.Update(c.Param("id"))
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, s.toPluginDTO(mp))
}

func (s *Server) handleRemove(c *echo.Context) error {
	if err := s.plugins.Remove(c.Param("id")); err != nil {
		return echo.NewHTTPError(http.StatusNotFound, err.Error())
	}
	return okJSON(c)
}

func (s *Server) handleAccount(c *echo.Context) error {
	mp, ok := s.plugins.Get(c.Param("id"))
	if !ok {
		return echo.NewHTTPError(http.StatusNotFound, "plugin not found")
	}
	if !mp.Plugin.Can("account") {
		return c.JSON(http.StatusOK, map[string]any{"supported": false, "account": nil})
	}
	acct, err := mp.Plugin.Account()
	if err != nil {
		return c.JSON(http.StatusOK, map[string]any{"supported": true, "account": nil, "error": err.Error()})
	}
	return c.JSON(http.StatusOK, map[string]any{"supported": true, "account": acct})
}

func (s *Server) handleStartLogin(c *echo.Context) error {
	st, err := s.plugins.StartSignIn(c.Param("id"))
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, st)
}

func (s *Server) handleLoginStatus(c *echo.Context) error {
	return c.JSON(http.StatusOK, s.plugins.LoginStatus(c.Param("id")))
}

func (s *Server) handleLoginQR(c *echo.Context) error {
	pngBytes, err := s.plugins.LoginQRPNG(c.Param("id"))
	if err != nil {
		return echo.NewHTTPError(http.StatusNotFound, "QR code not available")
	}
	c.Response().Header().Set("Cache-Control", "no-store")
	return c.Blob(http.StatusOK, "image/png", pngBytes)
}

func (s *Server) handleSubmitCookie(c *echo.Context) error {
	body, err := bindJSON[struct {
		Cookie string `json:"cookie"`
	}](c)
	if err != nil {
		return err
	}
	if err := s.plugins.SubmitWebSignInCookie(c.Param("id"), body.Cookie); err != nil {
		return err
	}
	return okJSON(c)
}

func (s *Server) handleCancelLogin(c *echo.Context) error {
	s.plugins.CancelSignIn(c.Param("id"))
	return okJSON(c)
}

func (s *Server) handleLogout(c *echo.Context) error {
	if err := s.plugins.SignOut(c.Param("id")); err != nil {
		return err
	}
	return okJSON(c)
}
