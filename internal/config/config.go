package config

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// MountConfig defines a single virtual/local mount root accessible in SuperSSS.
type MountConfig struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Path string `json:"path"`
}

// Config holds runtime configuration for SuperSSS.
type Config struct {
	ListenAddr       string
	Mounts           []MountConfig
	DataDir          string
	TempDir          string
	Username         string
	Password         string
	PasswordHash     string
	StaticAPIKey     string
	CORSOrigins      []string
	CacheTTL         time.Duration
	ChunkSizeBytes   int64
	MaxSearchDepth   int
	MaxDownloads     int
	AllowPrivateURLs bool
	SecureCookie     string // "auto", "true", "false"
	SessionTTL       time.Duration
	BaseURL          string
}

// Parse builds Config from environment variables and CLI flags.
func Parse(args []string) (*Config, error) {
	cfg := &Config{
		ListenAddr:       envOr("SUPERSSS_LISTEN", ":8080"),
		DataDir:          envOr("SUPERSSS_DATA_DIR", "./data"),
		TempDir:          envOr("SUPERSSS_TEMP_DIR", filepath.Join(os.TempDir(), "supersss-staging")),
		Username:         envOr("SUPERSSS_USER", "admin"),
		Password:         os.Getenv("SUPERSSS_PASS"),
		PasswordHash:     os.Getenv("SUPERSSS_PASS_HASH"),
		StaticAPIKey:     os.Getenv("SUPERSSS_API_KEY"),
		CacheTTL:         envDuration("SUPERSSS_CACHE_TTL", 15*time.Second),
		ChunkSizeBytes:   int64(envInt("SUPERSSS_CHUNK_MB", 8)) * 1024 * 1024,
		MaxSearchDepth:   envInt("SUPERSSS_MAX_SEARCH_DEPTH", 5),
		MaxDownloads:     envInt("SUPERSSS_MAX_DOWNLOADS", 3),
		AllowPrivateURLs: envBool("SUPERSSS_ALLOW_PRIVATE_URLS", false),
		SecureCookie:     envOr("SUPERSSS_SECURE_COOKIE", "auto"),
		SessionTTL:       envDuration("SUPERSSS_SESSION_TTL", 7*24*time.Hour),
		BaseURL:          strings.TrimRight(os.Getenv("SUPERSSS_BASE_URL"), "/"),
	}

	rootSpec := envOr("SUPERSSS_ROOTS", envOr("SUPERSSS_ROOT", ""))
	corsSpec := envOr("SUPERSSS_CORS_ORIGINS", "chrome-extension://*,moz-extension://*")
	chunkMB := int(cfg.ChunkSizeBytes / (1024 * 1024))

	fs := flag.NewFlagSet("supersss", flag.ContinueOnError)
	fs.StringVar(&cfg.ListenAddr, "listen", cfg.ListenAddr, "HTTP listen address (e.g. :8080)")
	fs.StringVar(&rootSpec, "root", rootSpec, "Mount root(s): '/mnt/gdrive' or 'GDrive=/mnt/gdrive,Media=/mnt/gdrive2'")
	fs.StringVar(&cfg.DataDir, "data-dir", cfg.DataDir, "Directory for persistent JSON metadata and keys")
	fs.StringVar(&cfg.TempDir, "temp-dir", cfg.TempDir, "Local VPS staging directory for uploads, downloads, and extraction")
	fs.StringVar(&cfg.Username, "username", cfg.Username, "Admin login username")
	fs.StringVar(&cfg.Password, "password", cfg.Password, "Admin plain password (dev/quick start)")
	fs.StringVar(&cfg.PasswordHash, "password-hash", cfg.PasswordHash, "Admin PBKDF2 password hash (recommended for production)")
	fs.StringVar(&cfg.StaticAPIKey, "api-key", cfg.StaticAPIKey, "Optional static Bearer API key for external clients")
	fs.StringVar(&corsSpec, "cors-origins", corsSpec, "Comma-separated allowed CORS origins (supports wildcard *)")
	fs.DurationVar(&cfg.CacheTTL, "cache-ttl", cfg.CacheTTL, "Directory listing TTL cache for FUSE mounts")
	fs.IntVar(&chunkMB, "chunk-mb", chunkMB, "Chunk size in MB for resumable uploads")
	fs.IntVar(&cfg.MaxSearchDepth, "max-search-depth", cfg.MaxSearchDepth, "Max recursive depth for FUSE-safe search")
	fs.IntVar(&cfg.MaxDownloads, "max-downloads", cfg.MaxDownloads, "Max concurrent remote downloader workers")
	fs.BoolVar(&cfg.AllowPrivateURLs, "allow-private-urls", cfg.AllowPrivateURLs, "Allow downloader to fetch private/localhost URLs")
	fs.StringVar(&cfg.SecureCookie, "secure-cookie", cfg.SecureCookie, "Session cookie Secure attribute: auto|true|false")
	fs.DurationVar(&cfg.SessionTTL, "session-ttl", cfg.SessionTTL, "Session lifetime")
	fs.StringVar(&cfg.BaseURL, "base-url", cfg.BaseURL, "Optional public base URL for generated share links")

	if err := fs.Parse(args); err != nil {
		return nil, err
	}

	if chunkMB < 1 {
		chunkMB = 1
	}
	if chunkMB > 64 {
		chunkMB = 64
	}
	cfg.ChunkSizeBytes = int64(chunkMB) * 1024 * 1024

	if cfg.MaxDownloads < 1 {
		cfg.MaxDownloads = 1
	}
	if cfg.MaxSearchDepth < 1 {
		cfg.MaxSearchDepth = 1
	}

	if rootSpec == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return nil, fmt.Errorf("resolve working dir: %w", err)
		}
		rootSpec = cwd
	}

	mounts, err := ParseMounts(rootSpec)
	if err != nil {
		return nil, err
	}
	cfg.Mounts = mounts

	cfg.CORSOrigins = parseCSV(corsSpec)

	absData, err := filepath.Abs(cfg.DataDir)
	if err != nil {
		return nil, fmt.Errorf("resolve data-dir: %w", err)
	}
	cfg.DataDir = absData

	absTemp, err := filepath.Abs(cfg.TempDir)
	if err != nil {
		return nil, fmt.Errorf("resolve temp-dir: %w", err)
	}
	cfg.TempDir = absTemp

	if cfg.Password == "" && cfg.PasswordHash == "" {
		cfg.Password = "admin"
	}

	return cfg, nil
}

// ParseMounts parses comma-separated mount specs:
//   - "/mnt/gdrive"
//   - "GDrive=/mnt/gdrive,Media=/mnt/media"
func ParseMounts(spec string) ([]MountConfig, error) {
	parts := parseCSV(spec)
	if len(parts) == 0 {
		return nil, errors.New("at least one mount root is required")
	}
	seen := make(map[string]int)
	mounts := make([]MountConfig, 0, len(parts))

	for idx, raw := range parts {
		name := ""
		pathStr := raw
		// Support Name=Path (be careful with Windows drive letters like C:\path)
		if eq := strings.IndexByte(raw, '='); eq > 0 {
			name = strings.TrimSpace(raw[:eq])
			pathStr = strings.TrimSpace(raw[eq+1:])
		}
		if pathStr == "" {
			return nil, fmt.Errorf("empty path in mount spec %q", raw)
		}
		absPath, err := filepath.Abs(pathStr)
		if err != nil {
			return nil, fmt.Errorf("resolve mount path %q: %w", pathStr, err)
		}
		if name == "" {
			base := filepath.Base(absPath)
			if base == "" || base == string(filepath.Separator) || base == "." {
				name = fmt.Sprintf("Drive %d", idx+1)
			} else {
				name = base
			}
		}
		id := slugify(name)
		if id == "" {
			id = fmt.Sprintf("mount-%d", idx+1)
		}
		seen[id]++
		if seen[id] > 1 {
			id = fmt.Sprintf("%s-%d", id, seen[id])
		}
		mounts = append(mounts, MountConfig{
			ID:   id,
			Name: name,
			Path: absPath,
		})
	}
	return mounts, nil
}

func slugify(s string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

func parseCSV(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envInt(key string, fallback int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return fallback
	}
	return n
}

func envBool(key string, fallback bool) bool {
	v := strings.TrimSpace(strings.ToLower(os.Getenv(key)))
	if v == "" {
		return fallback
	}
	return v == "1" || v == "true" || v == "yes"
}

func envDuration(key string, fallback time.Duration) time.Duration {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return fallback
	}
	return d
}
