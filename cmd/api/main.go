package main

import (
	"context"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	dbpkg "github.com/mikuta0407/m-mail/db"
	"github.com/mikuta0407/m-mail/internal/api"
	"github.com/mikuta0407/m-mail/internal/auth"
	"github.com/mikuta0407/m-mail/internal/config"
	imapmanager "github.com/mikuta0407/m-mail/internal/imap"
	"github.com/mikuta0407/m-mail/internal/notify"
	smtppkg "github.com/mikuta0407/m-mail/internal/smtp"
	storagedb "github.com/mikuta0407/m-mail/internal/storage/db"
	"github.com/mikuta0407/m-mail/static"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg, err := config.Load()
	if err != nil {
		slog.Error("failed to load config", "error", err)
		os.Exit(1)
	}

	database, err := storagedb.New(cfg.DBPath, dbpkg.Migrations)
	if err != nil {
		slog.Error("failed to open database", "error", err)
		os.Exit(1)
	}
	defer database.Close()
	slog.Info("database ready", "path", cfg.DBPath)

	crypto, err := auth.NewCrypto(cfg.AppSecretKey)
	if err != nil {
		slog.Error("failed to init crypto", "error", err)
		os.Exit(1)
	}

	sessions := auth.NewSessionStore(cfg.SessionAuthKey, cfg.SessionEncKey, cfg.Secure)
	broker := notify.NewBroker()
	manager := imapmanager.NewAccountManager(database, broker, crypto)

	// Start IMAP sync for all existing accounts.
	go func() {
		if err := manager.StartAll(ctx); err != nil {
			slog.Error("manager: StartAll failed", "error", err)
		}
	}()

	// Start outbox worker.
	outboxWorker := smtppkg.NewWorker(database, crypto, manager)
	go outboxWorker.Start(ctx)

	distFS, err := fs.Sub(static.FS, "dist")
	if err != nil {
		slog.Error("failed to sub embedded FS", "error", err)
		os.Exit(1)
	}

	router, routerCleanup := api.NewRouter(api.RouterDeps{
		DB:          database,
		Sessions:    sessions,
		Crypto:      crypto,
		Broker:      broker,
		Manager:     manager,
		CSRFKey:     cfg.SessionAuthKey[:32],
		Secure:      cfg.Secure,
		FrontendFS:  distFS,
		AppName:     cfg.AppName,
		AccentColor: cfg.AccentColor,
	})

	server := &http.Server{
		Addr:    cfg.ListenAddr,
		Handler: router,
	}

	go func() {
		slog.Info("starting server", "addr", cfg.ListenAddr)
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("server error", "error", err)
			os.Exit(1)
		}
	}()

	// Wait for SIGINT/SIGTERM.
	<-ctx.Done()
	stop() // unregister signal handler so a second signal kills the process

	routerCleanup() // stop rate-limiter background goroutine

	slog.Info("shutting down server")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		slog.Error("server shutdown error", "error", err)
	}
	slog.Info("server stopped")
}
