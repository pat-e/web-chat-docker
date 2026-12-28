// Command webchat is a small chat server for a household.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"

	"web-chat-docker/internal/config"
	"web-chat-docker/internal/db"
	"web-chat-docker/internal/hub"
	"web-chat-docker/internal/server"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		slog.Error("Web chat stopped", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) (err error) {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	store, err := db.Open(cfg.DataDir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, store.Close()) }()
	secret, err := server.LoadSecret(cfg.SecretKey, cfg.DataDir)
	if err != nil {
		return err
	}
	h := hub.New(store)
	srv := &http.Server{
		Addr:    net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)),
		Handler: server.New(cfg, store, h, secret),
		// No limit for whole requests: a large file may take long.
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       90 * time.Second,
	}

	ctx, cancel := context.WithCancel(ctx)
	var background sync.WaitGroup
	background.Go(func() { sweep(ctx, store) })
	defer func() { cancel(); background.Wait() }() // before the store closes

	failed := make(chan error, 1)
	go func() { failed <- srv.ListenAndServe() }()
	slog.Info("Web chat is listening", "address", srv.Addr, "basePath", cfg.BasePath,
		"passphrase", cfg.ChatPassword != "", "adminPassword", cfg.AdminPass != "")
	select {
	case err := <-failed:
		h.Close()
		return err
	case <-ctx.Done():
	}
	slog.Info("Stopping")
	h.Close()
	// Docker kills the container after 10 seconds. Cut off slow transfers before.
	timeout, done := context.WithTimeout(context.Background(), 5*time.Second)
	defer done()
	if err := srv.Shutdown(timeout); err != nil {
		return srv.Close()
	}
	return nil
}

// sweep deletes files that were uploaded but never sent.
func sweep(ctx context.Context, store *db.Store) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		if err := store.SweepUploads(time.Hour); err != nil {
			slog.Warn("Cannot delete unused uploads", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
