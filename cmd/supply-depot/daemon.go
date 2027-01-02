// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/Work-Fort/SupplyDepot/internal/app"
	"github.com/Work-Fort/SupplyDepot/internal/config"
	"github.com/Work-Fort/SupplyDepot/internal/domain"
	"github.com/Work-Fort/SupplyDepot/internal/infra/hive"
	"github.com/Work-Fort/SupplyDepot/internal/infra/httpapi"
	"github.com/Work-Fort/SupplyDepot/internal/infra/mtls"
	"github.com/Work-Fort/SupplyDepot/internal/infra/oidc"
	"github.com/Work-Fort/SupplyDepot/internal/infra/policycodec"
	"github.com/Work-Fort/SupplyDepot/internal/infra/sqlite"
	"github.com/Work-Fort/SupplyDepot/web"
)

const shutdownTimeout = 10 * time.Second

// openStore opens the database at path.
func openStore(ctx context.Context, path string) (*sqlite.Store, error) {
	return sqlite.Open(ctx, path, func(text string) (string, error) {
		return domain.AdoptHubPolicy(policycodec.Codec{}, text)
	})
}

// runDaemon serves until ctx ends or a listener fails.
func runDaemon(ctx context.Context, cfg *config.Config) (err error) {
	var level slog.Level
	if err := level.UnmarshalText([]byte(cfg.LogLevel)); err != nil {
		return fmt.Errorf("log-level: %w", err)
	}
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: level})))

	store, err := openStore(ctx, cfg.DB)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, store.Close()) }()
	imported, err := store.ImportBootstrapAdmins(ctx, cfg.BootstrapAdmins)
	if err != nil {
		return fmt.Errorf("import bootstrap admins: %w", err)
	}
	if imported {
		slog.Info("imported bootstrap admins", "count", len(cfg.BootstrapAdmins))
	}

	// Background work stops, and is waited for, before the store closes.
	ctx, cancel := context.WithCancel(ctx)
	var background sync.WaitGroup
	defer background.Wait()
	defer cancel()

	var tokens domain.TokenVerifier
	var keysRefreshed func() time.Time
	if cfg.OIDC.Issuer != "" {
		verifier, err := oidc.New(oidc.Config{
			Issuer:     cfg.OIDC.Issuer,
			JWKSURL:    cfg.OIDC.JWKSURL,
			Audiences:  cfg.OIDC.Audiences,
			CACertFile: cfg.OIDC.CACertFile,
			CheckURL:   config.CheckIssuerURL,
		})
		if err != nil {
			return err
		}
		background.Go(func() { verifier.Run(ctx) })
		tokens, keysRefreshed = verifier, verifier.LastRefresh
	}

	// The recent usage is read before anyone can ask about it.
	hub := app.NewHub(store, time.Now)
	if err := hub.Warm(ctx); err != nil {
		return fmt.Errorf("read the recent usage: %w", err)
	}
	background.Go(func() { hub.Run(ctx) })

	var teams *app.Directory
	var directoryChecked func() time.Time
	if cfg.Hive.URL != "" {
		client, err := hive.New(hive.Config{URL: cfg.Hive.URL, CACertFile: cfg.Hive.CACertFile,
			CertFile: cfg.Hive.CertFile, KeyFile: cfg.Hive.KeyFile})
		if err != nil {
			return err
		}
		teams = app.NewDirectory(ctx, client, store, time.Now)
		background.Go(func() { teams.Run(ctx) })
		directoryChecked = teams.Checked
	}
	access := app.NewAccess(store, store, store, policycodec.Codec{}, teams)

	health := app.NewHealth(store)
	api := &httpapi.API{
		Health:      health,
		Metrics:     httpapi.NewMetrics(Version, health, keysRefreshed, directoryChecked),
		Hub:         hub,
		Access:      access,
		Policies:    app.NewPolicies(access),
		Reports:     app.NewReports(store, access, time.Now),
		Preferences: app.NewPreferences(store, access, time.Now),
		Version:     Version,
		UI:          web.Files(),

		WebhookKeys: cfg.WebhookKeys,
	}
	servers := []*http.Server{api.Server(cfg.Addr, httpapi.Bearer(tokens, access))}
	if cfg.MTLS.Addr != "" {
		tlsConfig, err := mtls.ServerConfig(mtls.Files{
			Cert: cfg.MTLS.CertFile, Key: cfg.MTLS.KeyFile, ClientCA: cfg.MTLS.ClientCAFile,
		})
		if err != nil {
			return fmt.Errorf("client-certificate listener: %w", err)
		}
		server := api.Server(cfg.MTLS.Addr, mtls.Authenticator(cfg.MTLS.SANSuffix))
		server.TLSConfig = tlsConfig
		servers = append(servers, server)
	}
	return serve(ctx, servers)
}

// serve runs servers until ctx ends or one of them fails, then lets the
// requests under way finish.
func serve(ctx context.Context, servers []*http.Server) error {
	listeners := make([]net.Listener, 0, len(servers))
	for _, s := range servers {
		l, err := net.Listen("tcp", s.Addr)
		if err != nil {
			for _, open := range listeners {
				_ = open.Close()
			}
			return err
		}
		listeners = append(listeners, l)
	}

	failed := make(chan error, len(servers))
	for i, s := range servers {
		slog.Info("listening", "addr", listeners[i].Addr().String(), "mtls", s.TLSConfig != nil)
		go func() {
			if s.TLSConfig != nil {
				failed <- s.ServeTLS(listeners[i], "", "")
			} else {
				failed <- s.Serve(listeners[i])
			}
		}()
	}

	var err error
	select {
	case <-ctx.Done():
		slog.Info("shutting down")
	case err = <-failed:
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	for _, s := range servers {
		err = errors.Join(err, s.Shutdown(ctx))
	}
	return err
}
