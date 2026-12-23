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
	"github.com/mikuta0407/m-mail/internal/netguard"
	"github.com/mikuta0407/m-mail/internal/notify"
	"github.com/mikuta0407/m-mail/internal/searchindex"
	smtppkg "github.com/mikuta0407/m-mail/internal/smtp"
	storagedb "github.com/mikuta0407/m-mail/internal/storage/db"
	"github.com/mikuta0407/m-mail/static"
)

func main() {
	logLevel := new(slog.LevelVar)
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: logLevel}))
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg, err := config.Load()
	if err != nil {
		slog.Error("failed to load config", "error", err)
		os.Exit(1)
	}
	logLevel.Set(cfg.SlogLevel())
	if !cfg.Secure {
		slog.Warn("SECURE is not true: session and CSRF cookies are sent without the Secure flag. " +
			"Fine for local plain-HTTP development; when serving over HTTPS (including behind a TLS-terminating proxy) set SECURE=true")
	}
	// Restrict IMAP/SMTP dials to public addresses unless explicitly allowed.
	netguard.Configure(cfg.AllowPrivateMailHosts)
	imapmanager.MaxMessageSize = cfg.MaxMessageSize

	database, err := storagedb.New(cfg.DBPath, dbpkg.Migrations)
	if err != nil {
		slog.Error("failed to open database", "error", err)
		os.Exit(1)
	}
	// Closed at the end of main, after the IMAP manager has stopped; left
	// open if the manager's goroutines did not stop in time (they may still
	// be writing, and the process is about to exit anyway).
	closeDB := true
	defer func() {
		if closeDB {
			database.Close()
		}
	}()
	slog.Info("database ready", "path", cfg.DBPath)

	crypto, err := auth.NewCrypto(cfg.AppSecretKey)
	if err != nil {
		slog.Error("failed to init crypto", "error", err)
		os.Exit(1)
	}

	var searchIndex *searchindex.Client
	if cfg.SearchIndex.URL != "" {
		searchIndex, err = searchindex.NewClient(cfg.SearchIndex)
		if err != nil {
			slog.Error("invalid SEARCH_INDEX_* configuration", "error", err)
			os.Exit(1)
		}
	}

	sessions := auth.NewSessionStore(cfg.SessionAuthKey, cfg.SessionEncKey, cfg.Secure)
	broker := notify.NewBroker()
	manager := imapmanager.NewAccountManager(database, broker, crypto)

	// Start IMAP sync for all existing accounts. Accounts whose server is
	// unreachable are registered anyway and keep retrying in the background.
	if err := manager.StartAll(ctx); err != nil {
		slog.Error("manager: StartAll failed", "error", err)
	}

	// Start outbox worker. It gets its own context so it can be stopped
	// after the HTTP server has drained (requests may still enqueue mail).
	workerCtx, stopWorker := context.WithCancel(context.Background())
	defer stopWorker()
	outboxWorker := smtppkg.NewWorker(database, crypto, manager)
	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		outboxWorker.Start(workerCtx)
	}()

	distFS, err := fs.Sub(static.FS, "dist")
	if err != nil {
		slog.Error("failed to sub embedded FS", "error", err)
		os.Exit(1)
	}

	router, routerCleanup := api.NewRouter(api.RouterDeps{
		DB:                database,
		Sessions:          sessions,
		Crypto:            crypto,
		Broker:            broker,
		Manager:           manager,
		CSRFKey:           auth.DeriveCSRFKey(cfg.SessionAuthKey),
		Secure:            cfg.Secure,
		FrontendFS:        distFS,
		AppName:           cfg.AppName,
		AccentColor:       cfg.AccentColor,
		AllowRegistration: cfg.AllowRegistration,
		TrustedProxies:    cfg.TrustedProxies,
		TrustedOrigins:    cfg.TrustedOrigins,
		MaxAccounts:       cfg.MaxAccountsPerUser,
		SearchIndex:       searchIndex,
	})

	server := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           router,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		IdleTimeout:       120 * time.Second,
		// No WriteTimeout: it would cut off long-lived SSE streams (/api/events).
	}
	// Shutdown doesn't cancel in-flight requests; end SSE streams explicitly
	// or they would hold Shutdown until its timeout.
	server.RegisterOnShutdown(broker.Shutdown)

	serverErr := make(chan error, 1)
	go func() {
		slog.Info("starting server", "addr", cfg.ListenAddr)
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			serverErr <- err
		}
	}()

	// Wait for SIGINT/SIGTERM or a fatal server error.
	exitCode := 0
	select {
	case <-ctx.Done():
	case err := <-serverErr:
		slog.Error("server error", "error", err)
		exitCode = 1
	}
	stop() // unregister signal handler so a second signal kills the process

	// Shut down in dependency order: HTTP (stop accepting work) → outbox
	// worker → IMAP manager → DB (closed by the deferred Close).
	slog.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	if err := server.Shutdown(shutdownCtx); err != nil {
		slog.Error("server shutdown error", "error", err)
	}
	routerCleanup() // stop rate-limiter background goroutine

	stopWorker()
	select {
	case <-workerDone:
	case <-shutdownCtx.Done():
		slog.Error("outbox worker did not stop in time")
	}

	// The manager gets its own deadline: a slow HTTP drain must not use
	// up the time its goroutines need to stop before the DB is closed.
	// Cancelling closes their IMAP connections, so they stop promptly.
	managerCtx, cancelManager := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancelManager()
	if err := manager.Shutdown(managerCtx); err != nil {
		slog.Error("imap manager shutdown error; leaving the database open", "error", err)
		closeDB = false
	}

	slog.Info("shutdown complete")
	if exitCode != 0 {
		if closeDB {
			database.Close()
		}
		os.Exit(exitCode)
	}
}
