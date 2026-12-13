package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	_ "net/http/pprof" // #nosec G108 -- pprof is opt-in via PPROF_ENABLED and runs on a separate port
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/service/cloudbackup"
)

// startPprofServer serves /debug/pprof/ on PPROF_HOST:PPROF_PORT (default
// 127.0.0.1:6060) when PPROF_ENABLED=true.
func startPprofServer() {
	if os.Getenv("PPROF_ENABLED") != "true" {
		return
	}
	addr := net.JoinHostPort(envOr("PPROF_HOST", "127.0.0.1"), envOr("PPROF_PORT", "6060"))
	go func() {
		slog.Info("pprof debug server listening", "addr", addr+"/debug/pprof/")
		pprofSrv := &http.Server{
			Addr:              addr,
			ReadTimeout:       30 * time.Second,
			WriteTimeout:      30 * time.Second,
			ReadHeaderTimeout: 10 * time.Second,
			IdleTimeout:       120 * time.Second,
		}
		if err := pprofSrv.ListenAndServe(); err != nil {
			slog.Error("pprof server error", "error", err)
		}
	}()
}

// serve runs the HTTP server on port until SIGINT or SIGTERM, then stops the
// backup scheduler (if any) and shuts the server down within 5s.
func serve(handler http.Handler, port string, backupScheduler *cloudbackup.Scheduler) {
	srv := &http.Server{
		Addr:              fmt.Sprintf(":%s", port),
		Handler:           handler,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20, // 1 MB
	}

	go func() {
		slog.Info("Server starting", "addr", ":"+port)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			fatal("failed to start server", "error", err)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	slog.Info("Shutting down...")
	if backupScheduler != nil {
		backupScheduler.Stop()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := srv.Shutdown(ctx); err != nil {
		fatal("server forced to shutdown", "error", err)
	}

	slog.Info("Server exited")
}
