package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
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

var version = "0.2.0-dev"

const (
	defaultPortStart = 8080
	defaultPortEnd   = 8099
)

func main() {
	lanFlag := flag.Bool("lan", false, "Kötés minden hálózati interfészre (:8080) Docker/LAN eléréshez")
	listenFlag := flag.String("listen", "", "Explicit hallgatási cím (pl. 127.0.0.1:8080 vagy :8080)")
	noBrowserFlag := flag.Bool("no-browser", false, "Ne nyissa meg automatikusan a böngészőt indításkor")
	dataDirFlag := flag.String("data-dir", "", "Helyi munkaterület / adatmappa")
	flag.Parse()

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))

	envListen := strings.TrimSpace(os.Getenv("LISTEN_ADDR"))
	explicitListen := strings.TrimSpace(*listenFlag)
	if explicitListen == "" {
		explicitListen = envListen
	}
	noBrowser := *noBrowserFlag || envBool("NO_BROWSER", false)

	mockDir := strings.TrimSpace(*dataDirFlag)
	if mockDir == "" {
		mockDir = envOrDefault("MOCK_RADIO_DIR", "./data/mock-radio")
	}
	mockSeed := envBool("MOCK_SEED", true)

	mockClient, err := radio.NewMockRadioClient(mockDir)
	if err != nil {
		logger.Error("failed to initialize local staging workspace", "dir", mockDir, "error", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if mockSeed {
		if err := mockClient.SeedIfEmpty(ctx); err != nil {
			logger.Error("failed to seed staging workspace", "error", err)
			os.Exit(1)
		}
	}

	staticFS, err := web.DistFS()
	if err != nil {
		logger.Error("failed to load embedded frontend assets", "error", err)
		os.Exit(1)
	}

	dataParent := filepath.Dir(mockDir)
	myOnlineRadioClient := meta.NewMyOnlineRadioClient(meta.DefaultConfig())

	logoManager := logo.NewManager(mockClient, logo.Config{
		MyOnlineRadio:  myOnlineRadioClient,
		ImageSearchURL: logo.DefaultImageSearchURL,
		OptionsPath:    filepath.Join(dataParent, "logo-options.json"),
	})

	handler, err := api.NewServer(api.Config{
		Radio:         mockClient,
		Staging:       mockClient,
		SettingsPath:  filepath.Join(dataParent, "settings.json"),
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

	ln, boundAddr, err := listenWithFallback(explicitListen, *lanFlag)
	if err != nil {
		logger.Error("nem sikerült elindítani a HTTP szervert", "error", err)
		os.Exit(1)
	}
	browserURL := displayURL(boundAddr)

	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	printStartupBanner(browserURL, boundAddr, mockDir, *lanFlag || strings.HasPrefix(boundAddr, ":"))

	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("http server failed", "error", err)
			os.Exit(1)
		}
	}()

	if !noBrowser {
		go func() {
			time.Sleep(250 * time.Millisecond)
			if err := openBrowser(browserURL); err != nil {
				logger.Warn("böngésző automatikus megnyitása sikertelen", "url", browserURL, "error", err)
			}
		}()
	}

	<-ctx.Done()
	fmt.Println("\nSzerver leállítása...")
	handler.Close()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Error("graceful shutdown failed", "error", err)
		os.Exit(1)
	}
}

func listenWithFallback(explicitAddr string, lanMode bool) (net.Listener, string, error) {
	if explicitAddr != "" {
		ln, err := net.Listen("tcp", explicitAddr)
		if err != nil {
			return nil, "", fmt.Errorf("a megadott cím (%s) nem foglalható le: %w", explicitAddr, err)
		}
		return ln, explicitAddr, nil
	}

	host := "127.0.0.1"
	if lanMode {
		host = ""
	}
	var lastErr error
	for port := defaultPortStart; port <= defaultPortEnd; port++ {
		addr := fmt.Sprintf("%s:%d", host, port)
		ln, err := net.Listen("tcp", addr)
		if err == nil {
			return ln, addr, nil
		}
		lastErr = err
	}
	return nil, "", fmt.Errorf("nem található szabad port %d..%d között: %w", defaultPortStart, defaultPortEnd, lastErr)
}

func displayURL(boundAddr string) string {
	host, port, err := net.SplitHostPort(boundAddr)
	if err != nil {
		return "http://127.0.0.1:8080"
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port)
}

func openBrowser(url string) error {
	switch runtime.GOOS {
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	case "darwin":
		return exec.Command("open", url).Start()
	case "linux":
		return exec.Command("xdg-open", url).Start()
	default:
		return fmt.Errorf("nem támogatott operációs rendszer: %s", runtime.GOOS)
	}
}

func printStartupBanner(browserURL, boundAddr, dataDir string, lanMode bool) {
	modeLabel := "Asztali mód (csak helyi gép – 127.0.0.1)"
	if lanMode {
		modeLabel = "Hálózati / LAN mód (" + boundAddr + ")"
	}
	fmt.Println("============================================================")
	fmt.Printf("  FusionBeat Web Station Manager v%s\n", version)
	fmt.Println("============================================================")
	fmt.Printf("  Megnyitás böngészőben : %s\n", browserURL)
	fmt.Printf("  Hálózati mód          : %s\n", modeLabel)
	fmt.Printf("  Munkaterület (staging): %s\n", dataDir)
	fmt.Println("  Kilépés               : Ctrl+C vagy ennek az ablaknak a bezárása")
	fmt.Println("============================================================")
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
