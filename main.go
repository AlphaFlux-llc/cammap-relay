// Command cammap-relay is the CamMap phone link relay. A desktop
// CamMap tab opens a room; a phone joins it with a short code and
// posts photos; the relay passes each photo straight to the desktop
// over a Server-Sent Events stream. It stores nothing: rooms and
// photos live in memory only and die with the room.
package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	cfg := DefaultConfig()
	server := NewServer(cfg)

	// The sweeper keeps the no-storage promise on time: expired rooms
	// are cleared at least every 30 seconds (this runs every 15).
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go func() {
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				server.SweepExpired()
			case <-ctx.Done():
				return
			}
		}
	}()

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	httpServer := &http.Server{
		Addr:              ":" + port,
		Handler:           server.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		// No WriteTimeout: the events stream is long-lived by design.
	}

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutdownCtx)
	}()

	diag.Info("listening", "port", port, "room_ttl", cfg.RoomTTL.String())
	if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		diag.Error("server_failed", "err", err.Error())
		os.Exit(1)
	}
	diag.Info("stopped")
}
