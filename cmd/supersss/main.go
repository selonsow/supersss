package main

import (
	"bufio"
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"supersss/extensions"
	"supersss/internal/auth"
	"supersss/internal/config"
	"supersss/internal/download"
	"supersss/internal/events"
	"supersss/internal/fsops"
	"supersss/internal/server"
	"supersss/internal/share"
	"supersss/internal/upload"
	"supersss/web"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "hash-password" {
		runHashPassword(os.Args[2:])
		return
	}

	cfg, err := config.Parse(os.Args[1:])
	if err != nil {
		log.Fatalf("config error: %v", err)
	}

	mounts, err := fsops.NewMountRegistry(cfg.Mounts)
	if err != nil {
		log.Fatalf("mounts error: %v", err)
	}
	for _, m := range mounts.List() {
		if _, err := os.Stat(m.RootPath); err != nil {
			log.Printf("WARNING: mount %q (%s) is not currently accessible: %v", m.Name, m.RootPath, err)
		}
	}

	hub := events.NewHub()

	sessions, err := auth.NewSessionManager(cfg.DataDir, cfg.Username, cfg.Password, cfg.PasswordHash, cfg.SessionTTL, cfg.SecureCookie)
	if err != nil {
		log.Fatalf("auth init error: %v", err)
	}
	apiKeys, err := auth.NewAPIKeyStore(cfg.DataDir, cfg.StaticAPIKey)
	if err != nil {
		log.Fatalf("api keys init error: %v", err)
	}

	fsSvc := fsops.NewService(mounts, cfg.CacheTTL, cfg.TempDir, cfg.MaxSearchDepth, hub)

	upMgr, err := upload.NewManager(fsSvc, cfg.TempDir, cfg.ChunkSizeBytes, hub)
	if err != nil {
		log.Fatalf("upload manager error: %v", err)
	}
	defer upMgr.Close()

	dlMgr, err := download.NewManager(fsSvc, cfg.DataDir, cfg.TempDir, cfg.MaxDownloads, cfg.AllowPrivateURLs, hub)
	if err != nil {
		log.Fatalf("download manager error: %v", err)
	}
	defer dlMgr.Close()

	shareStore, err := share.NewStore(cfg.DataDir)
	if err != nil {
		log.Fatalf("share store error: %v", err)
	}

	webFS, err := web.StaticFS()
	if err != nil {
		log.Fatalf("web assets error: %v", err)
	}
	extFS, err := extensions.BrowserFS()
	if err != nil {
		log.Fatalf("extension assets error: %v", err)
	}

	srv := server.New(server.Deps{
		Cfg:         cfg,
		Sessions:    sessions,
		APIKeys:     apiKeys,
		FS:          fsSvc,
		Uploads:     upMgr,
		Downloads:   dlMgr,
		Shares:      shareStore,
		Hub:         hub,
		WebFS:       webFS,
		ExtensionFS: extFS,
	})

	httpServer := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv,
		ReadHeaderTimeout: 15 * time.Second,
	}

	go func() {
		log.Printf("SuperSSS listening on %s", cfg.ListenAddr)
		for _, m := range mounts.List() {
			log.Printf("  mount [%s] %s -> %s", m.ID, m.Name, m.RootPath)
		}
		caps := dlMgr.Capabilities()
		log.Printf("  downloader: direct HTTP + native HLS (.m3u8) | yt-dlp=%v ffmpeg=%v", caps.HasYtDlp, caps.HasFfmpeg)
		if cfg.PasswordHash == "" && cfg.Password == "admin" {
			log.Printf("  WARNING: using default password 'admin'; set SUPERSSS_PASS_HASH for production")
		}
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("http server error: %v", err)
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh

	log.Println("shutting down SuperSSS...")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(ctx)
}

func runHashPassword(args []string) {
	var pw string
	if len(args) > 0 {
		pw = args[0]
	} else {
		fmt.Fprint(os.Stderr, "Enter password: ")
		sc := bufio.NewScanner(os.Stdin)
		if sc.Scan() {
			pw = strings.TrimSpace(sc.Text())
		}
	}
	if pw == "" {
		log.Fatal("password cannot be empty")
	}
	hash, err := auth.HashPassword(pw)
	if err != nil {
		log.Fatalf("hash error: %v", err)
	}
	fmt.Println(hash)
}
