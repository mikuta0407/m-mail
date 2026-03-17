package main

import (
	"io/fs"
	"log/slog"
	"net/http"
	"os"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	dbpkg "github.com/mikuta0407/m-mail/db"
	"github.com/mikuta0407/m-mail/internal/config"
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

	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(middleware.RealIP)
	r.Use(middleware.Logger)
	r.Use(middleware.Recoverer)

	r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := database.Ping(r.Context()); err != nil {
			slog.Error("healthz: db ping failed", "error", err)
			http.Error(w, `{"status":"error","message":"db unavailable"}`, http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"status":"ok"}`))
	})

	// API routes (stub — will be filled in subsequent tasks)
	r.Route("/api", func(r chi.Router) {
		r.Post("/login", stub501)
		r.Post("/logout", stub501)
		r.Get("/me", stub501)
	})

	// Serve embedded frontend (SPA)
	distFS, err := fs.Sub(static.FS, "dist")
	if err != nil {
		slog.Error("failed to sub embedded FS", "error", err)
		os.Exit(1)
	}
	r.Handle("/*", spaHandler(http.FS(distFS)))

	slog.Info("starting server", "addr", cfg.ListenAddr)
	if err := http.ListenAndServe(cfg.ListenAddr, r); err != nil {
		slog.Error("server error", "error", err)
		os.Exit(1)
	}
}

// spaHandler serves the embedded SPA, falling back to index.html for unknown paths
// so that React Router can handle client-side routing.
func spaHandler(fsys http.FileSystem) http.Handler {
	fileServer := http.FileServer(fsys)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f, err := fsys.Open(r.URL.Path)
		if err != nil {
			r.URL.Path = "/"
		} else {
			f.Close()
		}
		fileServer.ServeHTTP(w, r)
	})
}

func stub501(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusNotImplemented)
	w.Write([]byte(`{"error":"not implemented"}`))
}
