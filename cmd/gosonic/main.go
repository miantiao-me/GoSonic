// GoSonic: A Subsonic / OpenSubsonic server powered by MyGo Music plugins on Moejs.
// Licensed under GNU AGPL-3.0. See LICENSE.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"

	"gosonic/internal/admin"
	"gosonic/internal/catalog"
	"gosonic/internal/config"
	"gosonic/internal/i18n"
	"gosonic/internal/logging"
	"gosonic/internal/netutil"
	"gosonic/internal/plugin"
	"gosonic/internal/reqlog"
	"gosonic/internal/stream"
	"gosonic/internal/subsonic"
)

func main() {
	baseLogger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	slog.SetDefault(baseLogger)

	if len(os.Args) < 2 || strings.HasPrefix(os.Args[1], "-") {
		if err := runServe(os.Args[1:]); err != nil {
			slog.Error("fatal", "error", err)
			os.Exit(1)
		}
		return
	}

	switch os.Args[1] {
	case "serve":
		if err := runServe(os.Args[2:]); err != nil {
			slog.Error("fatal", "error", err)
			os.Exit(1)
		}
	case "plugins":
		if err := runPlugins(os.Args[2:]); err != nil {
			slog.Error("fatal", "error", err)
			os.Exit(1)
		}
	case "version", "-v", "--version":
		fmt.Printf("%s %s (Subsonic API %s)\n", subsonic.ServerType, subsonic.ServerVersion, subsonic.APIVersion)
	case "help", "-h", "--help":
		printUsage()
	default:
		printUsage()
		os.Exit(2)
	}
}

func printUsage() {
	fmt.Print(`GoSonic - Subsonic / OpenSubsonic server powered by MyGo Music plugins (GNU AGPL-3.0)

Usage:
  gosonic [serve] [-config path] [-data dir] [-addr :4533]
  gosonic plugins list [-config path] [-data dir]
  gosonic plugins install <owner/repo|github-url|local-path> [-config path] [-data dir]
  gosonic plugins update <plugin-id> [-config path] [-data dir]
  gosonic plugins remove <plugin-id> [-config path] [-data dir]
  gosonic plugins grant <plugin-id> <true|false> [-config path] [-data dir]
  gosonic plugins enable <plugin-id> <true|false> [-config path] [-data dir]
  gosonic version
`)
}

func runServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	cfgPath := fs.String("config", "", "config file path (default: <dataDir>/config.json)")
	dataDir := fs.String("data", "", "data directory (default: ./data or GOSONIC_DATA_DIR)")
	addr := fs.String("addr", "", "listen address (default: :4533 or GOSONIC_ADDR)")
	_ = fs.Parse(args)

	res, err := config.Load(*cfgPath, *dataDir, *addr)
	if err != nil {
		return err
	}
	cfg := res.Config
	i18n.SetLanguage(cfg.Language)

	logger, logCloser, err := logging.New(slog.Default(), cfg.LogsDir())
	if err != nil {
		slog.Warn("file logging unavailable; continuing with stderr only", "dir", cfg.LogsDir(), "error", err)
		logger = slog.Default()
	} else {
		defer logCloser.Close()
		slog.SetDefault(logger)
	}

	if res.GeneratedPassword != "" {
		logger.Info("created initial admin config", "path", res.ConfigPath)
		logger.Info("initial login credentials (change it or set GOSONIC_PASSWORD)", "username", "admin", "password", res.GeneratedPassword)
	}

	mgr, err := plugin.NewManager(cfg.PluginsDir(), cfg.PluginDataDir(), cfg.StateFile())
	if err != nil {
		return fmt.Errorf("init plugin manager: %w", err)
	}
	defer mgr.Close()

	cat := catalog.Open(cfg.CatalogFile())
	defer cat.Close()

	proxy := stream.NewProxy(cfg.FFmpegPath, cfg.DefaultQuality, cfg.CacheDir(), cat)
	logs := reqlog.New(500, logger)

	e := echo.New()
	e.Logger = logger
	e.Use(middleware.Recover(), logs.Middleware())
	subsonic.NewServer(cfg, mgr, cat, proxy).Register(e)
	admin.NewServer(cfg, mgr, cat, logs).Register(e)
	e.GET("/healthz", func(c *echo.Context) error {
		return c.String(http.StatusOK, "ok\n")
	})

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	startAttrs := []any{
		"version", subsonic.ServerVersion,
		"addr", cfg.Addr,
		"plugins", len(mgr.List()),
		"data_dir", cfg.DataDir,
		"subsonic_url", "http://localhost"+displayPort(cfg.Addr)+"/rest",
		"admin_url", "http://localhost"+displayPort(cfg.Addr)+"/",
	}
	if p := netutil.ProxySummary(); p != "" {
		startAttrs = append(startAttrs, "proxy", p)
	}
	logger.Info("GoSonic listening", startAttrs...)

	sc := echo.StartConfig{
		Address:         cfg.Addr,
		HideBanner:      true,
		HidePort:        true,
		GracefulTimeout: 10 * time.Second,
		OnShutdownError: func(err error) { logger.Error("server shutdown error", "error", err) },
		BeforeServeFunc: func(s *http.Server) error {
			s.ReadHeaderTimeout = 15 * time.Second
			return nil
		},
	}
	if err := sc.Start(ctx, e); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func displayPort(addr string) string {
	if strings.HasPrefix(addr, ":") {
		return addr
	}
	if _, port, ok := strings.Cut(addr, ":"); ok {
		return ":" + port
	}
	return ""
}

func runPlugins(args []string) error {
	if len(args) == 0 {
		printUsage()
		return errors.New("missing plugins subcommand")
	}
	sub := args[0]
	fs := flag.NewFlagSet("plugins "+sub, flag.ExitOnError)
	cfgPath := fs.String("config", "", "config file path")
	dataDir := fs.String("data", "", "data directory")
	_ = fs.Parse(args[1:])
	rest := fs.Args()

	res, err := config.Load(*cfgPath, *dataDir, "")
	if err != nil {
		return err
	}
	cfg := res.Config
	i18n.SetLanguage(cfg.Language)

	mgr, err := plugin.NewManager(cfg.PluginsDir(), cfg.PluginDataDir(), cfg.StateFile())
	if err != nil {
		return err
	}
	defer mgr.Close()

	switch sub {
	case "list":
		list := mgr.List()
		if len(list) == 0 {
			fmt.Println("No plugins installed.")
			return nil
		}
		for _, mp := range list {
			info := mp.Plugin.Info()
			fmt.Printf("Folder #%d  %-20s  %-16s  v%-10s  enabled=%v  processGranted=%v\n",
				mp.FolderID, mp.Plugin.Manifest().ID, info.Name, info.Version, mp.Enabled, mp.Plugin.Granted())
		}
		return nil
	case "install":
		if len(rest) < 1 {
			return errors.New("usage: gosonic plugins install <owner/repo|url|path>")
		}
		src := rest[0]
		var mp *plugin.ManagedPlugin
		if _, statErr := os.Stat(src); statErr == nil {
			mp, err = mgr.InstallPathDirectly(src)
		} else {
			mp, err = mgr.InstallRepoDirectly(src)
		}
		if err != nil {
			return err
		}
		fmt.Printf("Installed plugin %s (%s) -> MusicFolder #%d\n", mp.Plugin.Info().Name, mp.Plugin.Manifest().ID, mp.FolderID)
		if len(mp.Plugin.Permissions().Process) > 0 && !mp.Plugin.Granted() {
			fmt.Printf("Note: this plugin requests process permissions %v. To allow, run: gosonic plugins grant %s true\n",
				mp.Plugin.Permissions().Process, mp.Plugin.Manifest().ID)
		}
		return nil
	case "update":
		if len(rest) < 1 {
			return errors.New("usage: gosonic plugins update <plugin-id>")
		}
		mp, err := mgr.Update(rest[0])
		if err != nil {
			return err
		}
		fmt.Printf("Updated plugin %s (%s)\n", mp.Plugin.Info().Name, mp.Plugin.Manifest().ID)
		return nil
	case "remove":
		if len(rest) < 1 {
			return errors.New("usage: gosonic plugins remove <plugin-id>")
		}
		if err := mgr.Remove(rest[0]); err != nil {
			return err
		}
		fmt.Printf("Removed plugin %s\n", rest[0])
		return nil
	case "grant":
		if len(rest) < 2 {
			return errors.New("usage: gosonic plugins grant <plugin-id> <true|false>")
		}
		on, err := strconv.ParseBool(rest[1])
		if err != nil {
			return err
		}
		if err := mgr.GrantProcess(rest[0], on); err != nil {
			return err
		}
		fmt.Printf("Set process permission for %s to %v\n", rest[0], on)
		return nil
	case "enable":
		if len(rest) < 2 {
			return errors.New("usage: gosonic plugins enable <plugin-id> <true|false>")
		}
		on, err := strconv.ParseBool(rest[1])
		if err != nil {
			return err
		}
		if err := mgr.SetEnabled(rest[0], on); err != nil {
			return err
		}
		fmt.Printf("Set enabled state for %s to %v\n", rest[0], on)
		return nil
	default:
		printUsage()
		return fmt.Errorf("unknown subcommand: %s", sub)
	}
}
