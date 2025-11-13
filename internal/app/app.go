package app

import (
	"context"
	"html/template"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/kjagosz/vultr-scheduler/internal/api"
	"github.com/kjagosz/vultr-scheduler/internal/config"
	"github.com/kjagosz/vultr-scheduler/internal/domain"
	"github.com/kjagosz/vultr-scheduler/internal/scheduler"
)

// Run composes the application and starts the HTTP server and scheduler.
// It expects fully constructed dependencies. This allows a thin main.go.
func Run(
	ctx context.Context,
	cfg *config.Config,
	cloud domain.Cloud,
	store domain.Store,
	tmpl *template.Template,
	logger domain.Logger,
	metrics domain.Metrics,
	force api.ForceNowFunc,
	tick scheduler.TickFunc,
) error {
	// Build API router guarded with auth via internal/api.
	apiRouter := api.New(cloud, store, tmpl, logger, metrics, force, cfg.BasicUser, cfg.BasicPass, cfg.UIToken).Routes()

	mux := http.NewServeMux()
	mux.Handle("/", apiRouter)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	if metrics != nil {
		mux.Handle("/metrics", metrics.Handler())
	}

	// Start scheduler loop
	if tick != nil {
		go scheduler.New(tick).Start(ctx)
	}

	// Setup HTTP server with graceful shutdown
	srv := &http.Server{Addr: cfg.Addr, Handler: mux}

	// Listen for termination signals
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	errCh := make(chan error, 1)
	go func() {
		log.Printf("[INFO] listening on %s", cfg.Addr)
		errCh <- srv.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
		// context cancelled — fallthrough to shutdown
	case sig := <-sigCh:
		log.Printf("[INFO] received signal %s — shutting down", sig)
	case err := <-errCh:
		if err != nil && err != http.ErrServerClosed {
			return err
		}
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
	return nil
}
