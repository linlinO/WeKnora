package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/Tencent/WeKnora/internal/clisidecar"
)

func main() {
	addr := flag.String("addr", envOrDefault("CLI_SIDECAR_ADDR", ":8318"), "HTTP listen address")
	authDir := flag.String("auth-dir", envOrDefault("CLI_SIDECAR_AUTH_DIR", "/data/cli-auth"), "persistent CLI auth directory")
	secret := flag.String("secret", strings.TrimSpace(os.Getenv("CLI_SIDECAR_SECRET")), "shared secret required on API endpoints")
	allowOnlineLogin := flag.Bool("allow-online-login", envBool("CLI_SIDECAR_ALLOW_ONLINE_LOGIN", false), "allow headless online login flows")
	allowedProvidersRaw := flag.String("allowed-providers", envOrDefault("CLI_SIDECAR_ALLOWED_PROVIDERS", "codex,agy,claude"), "comma-separated allowed providers")
	flag.Parse()

	var allowed []string
	for _, p := range strings.Split(*allowedProvidersRaw, ",") {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			allowed = append(allowed, trimmed)
		}
	}

	catalog := clisidecar.NewModelCatalog(2 * time.Minute)
	authMgr := clisidecar.NewAuthManager(clisidecar.AuthManagerConfig{
		AuthDir:          *authDir,
		AllowOnlineLogin: *allowOnlineLogin,
		AllowedProviders: allowed,
		Version:          "1.0.0",
		Catalog:          catalog,
	})
	catalog.SetAuthManager(authMgr)
	runner := clisidecar.NewRunner(authMgr)

	srv := &http.Server{
		Addr:              *addr,
		Handler:           clisidecar.NewServer(clisidecar.ServerConfig{Secret: *secret, AuthMgr: authMgr, Catalog: catalog, Runner: runner}),
		ReadHeaderTimeout: 30 * time.Second,
	}

	go func() {
		log.Printf("[weknora-cli-sidecar] listening on %s (auth_dir=%s allow_online_login=%v allowed=%v)",
			*addr, *authDir, *allowOnlineLogin, allowed)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("[weknora-cli-sidecar] listen failed: %v", err)
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh

	log.Printf("[weknora-cli-sidecar] shutting down...")
	authMgr.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
}

func envOrDefault(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func envBool(key string, def bool) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return def
	}
}
