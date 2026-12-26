package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"fusionbeat-web-manager/internal/api"
	"fusionbeat-web-manager/internal/logo"
	"fusionbeat-web-manager/internal/meta"
	"fusionbeat-web-manager/internal/radio"
	"fusionbeat-web-manager/web"
)

var version = "0.1.0-dev"

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))

	listenAddr := envOrDefault("LISTEN_ADDR", ":8080")
	mockDir := envOrDefault("MOCK_RADIO_DIR", "./data/mock-radio")
	mockSeed := envBool("MOCK_SEED", true)

	mockClient, err := radio.NewMockRadioClient(mockDir)
	if err != nil {
		logger.Error("failed to initialize mock radio client", "dir", mockDir, "error", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if mockSeed {
		if err := mockClient.SeedIfEmpty(ctx); err != nil {
			logger.Error("failed to seed mock radio data", "error", err)
			os.Exit(1)
		}
	}

	staticFS, err := web.DistFS()
	if err != nil {
		logger.Error("failed to load embedded frontend assets", "error", err)
		os.Exit(1)
	}

	myOnlineRadioClient := meta.NewMyOnlineRadioClient(meta.DefaultConfig())

	logoManager := logo.NewManager(mockClient, logo.Config{
		MyOnlineRadio:  myOnlineRadioClient,
		ImageSearchURL: logo.DefaultImageSearchURL,
		OptionsPath:    filepath.Join(filepath.Dir(mockDir), "logo-options.json"),
	})

	handler, err := api.NewServer(api.Config{
		Radio:         mockClient,
		Logo:          logoManager,
		MyOnlineRadio: myOnlineRadioClient,
		StaticFS:      staticFS,
		Version:       version,
		Logger:        logger,
		StartedAt:     time.Now().UTC(),
	})
	if err != nil {
		logger.Error("failed to initialize api server", "error", err)
		os.Exit(1)
	}

	srv := &http.Server{
		Addr:              listenAddr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	go func() {
		logger.Info("FusionBeat Web Station Manager listening",
			"addr", listenAddr,
			"radioMode", "mock",
			"mockDir", mockDir,
			"version", version,
		)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("http server failed", "error", err)
			os.Exit(1)
		}
	}()

	<-ctx.Done()
	logger.Info("shutting down server")
	handler.Close()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Error("graceful shutdown failed", "error", err)
		os.Exit(1)
	}
}

func envOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envBool(key string, fallback bool) bool {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	parsed, err := strconv.ParseBool(v)
	if err != nil {
		return fallback
	}
	return parsed
}
