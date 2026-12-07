// EdgeCache: a RAM cache and firewall that sits in front of any website.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/comfuzio/edgecache/internal/admin"
	"github.com/comfuzio/edgecache/internal/assets"
	"github.com/comfuzio/edgecache/internal/badurl"
	"github.com/comfuzio/edgecache/internal/cache"
	"github.com/comfuzio/edgecache/internal/config"
	"github.com/comfuzio/edgecache/internal/crowdsec"
	"github.com/comfuzio/edgecache/internal/firewall"
	"github.com/comfuzio/edgecache/internal/proxy"
	"github.com/comfuzio/edgecache/internal/warmer"
)

// version is set at build time (-ldflags "-X main.version=v0.3.0").
var version = "dev"

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	cfgPath := flag.String("config", os.Getenv("EC_CONFIG"), "path to a JSON config file (optional)")
	flag.Parse()

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		log.Error("config", "err", err)
		os.Exit(1)
	}
	if cfg.AdminToken == "" {
		b := make([]byte, 24)
		rand.Read(b)
		cfg.AdminToken = hex.EncodeToString(b)
		log.Warn("no EC_ADMIN_TOKEN set; generated one for this run", "admin_token", cfg.AdminToken)
	}

	store := cache.New(int64(cfg.Cache.MaxMemoryMB) << 20)
	fw, err := firewall.New(cfg.Firewall, cfg.AllowedHosts)
	if err != nil {
		log.Error("firewall", "err", err)
		os.Exit(1)
	}
	fw.Logf = func(msg string, args ...any) { log.Warn(msg, args...) }
	var cs *crowdsec.Bouncer
	if cfg.CrowdSec.LAPIURL != "" || cfg.CrowdSec.AppSecURL != "" {
		cs = crowdsec.New(cfg.CrowdSec)
		cs.Logf = func(msg string, args ...any) { log.Info(msg, args...) }
		if cs.LAPIEnabled() {
			fw.External = cs // before proxy.New, so every site's firewall shares it
		}
	}
	var as *assets.Assets
	if cfg.Assets.Enabled {
		var generated bool
		if as, generated, err = assets.New(cfg.Assets, store); err != nil {
			log.Error("assets", "err", err)
			os.Exit(1)
		}
		if generated {
			log.Warn("no EC_ASSETS_SECRET set; using a random one (set it when running several replicas)")
		}
	}
	px, err := proxy.New(cfg, store, fw, as)
	if err != nil {
		log.Error("proxy", "err", err)
		os.Exit(1)
	}
	px.CrowdSec = cs
	px.Logf = func(msg string, args ...any) { log.Warn(msg, args...) }
	wm := warmer.New(cfg, px, log)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go fw.Run(ctx, func(msg string, args ...any) { log.Info(msg, args...) })
	go px.Run(ctx)
	go cs.Run(ctx)
	go wm.Run(ctx)

	// Reload re-reads the config (and sites file) and swaps in the new sites
	// and their rules, keeping cached pages. SIGHUP or POST /reload.
	reload := func() error {
		nc, err := config.Load(*cfgPath)
		if err == nil {
			err = px.Reload(nc)
		}
		if err != nil {
			log.Error("reload failed; keeping the running config", "err", err)
			return err
		}
		log.Info("config reloaded", "sites", len(nc.Sites))
		return nil
	}
	hup := make(chan os.Signal, 1)
	notifyReload(hup)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-hup:
				reload()
			}
		}
	}()

	site := &http.Server{
		Addr:              cfg.Listen,
		Handler:           px,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       5 * time.Minute,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelDebug),
	}
	adm := &http.Server{
		Addr: cfg.AdminListen,
		Handler: (&admin.Server{
			Token: cfg.AdminToken, Version: version, Proxy: px, Assets: as,
			Warmer: wm, Started: time.Now(), Ctx: ctx, Reload: reload, CrowdSec: cs,
		}).Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
	}

	errc := make(chan error, 2)
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		log.Error("listen", "err", err)
		os.Exit(1)
	}
	go func() { errc <- site.Serve(badurl.Listen(ln, cfg.BadURLStatus)) }()
	go func() { errc <- adm.ListenAndServe() }()
	log.Info("edgecache started", "version", version, "listen", cfg.Listen, "admin", cfg.AdminListen, "origin", cfg.Origin,
		"site", cfg.SiteHost, "sites", len(cfg.Sites), "cache", cfg.Cache.Enabled, "memory_mb", cfg.Cache.MaxMemoryMB,
		"firewall_mode", cfg.Firewall.Mode, "cloudflare_only", cfg.Firewall.CloudflareOnly,
		"crowdsec", cs.LAPIEnabled(), "appsec", cs.AppSecEnabled(), "static_dirs", len(cfg.StaticDirs))

	select {
	case <-ctx.Done():
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			log.Error("server", "err", err)
		}
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	site.Shutdown(shutdown)
	adm.Shutdown(shutdown)
	log.Info("edgecache stopped")
}
