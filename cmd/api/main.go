package main

import (
	"io/fs"
	"log/slog"
	"net/http"
	"os"

	"github.com/mikuta0407/m-mail/internal/api"
	"github.com/mikuta0407/m-mail/internal/auth"
	"github.com/mikuta0407/m-mail/internal/config"
	dbpkg "github.com/mikuta0407/m-mail/db"
	storagedb "github.com/mikuta0407/m-mail/internal/storage/db"
	"github.com/mikuta0407/m-mail/static"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)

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
	_ = crypto // used by account handlers in later tasks

	sessions := auth.NewSessionStore(cfg.SessionAuthKey, cfg.SessionEncKey, cfg.Secure)

	distFS, err := fs.Sub(static.FS, "dist")
	if err != nil {
		slog.Error("failed to sub embedded FS", "error", err)
		os.Exit(1)
	}

	router := api.NewRouter(api.RouterDeps{
		DB:         database,
		Sessions:   sessions,
		Crypto:     crypto,
		CSRFKey:    cfg.SessionAuthKey[:32],
		Secure:     cfg.Secure,
		FrontendFS: distFS,
	})

	slog.Info("starting server", "addr", cfg.ListenAddr)
	if err := http.ListenAndServe(cfg.ListenAddr, router); err != nil {
		slog.Error("server error", "error", err)
		os.Exit(1)
	}
}
