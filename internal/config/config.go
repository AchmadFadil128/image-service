package config

import (
	"os"
	"strconv"
	"strings"
)

const (
	defaultPort           = "8090"
	defaultUploadDir      = "./uploads"
	defaultMaxFileSize    = int64(5 * 1024 * 1024) // 5MB
	defaultAllowedMIMEs   = "image/jpeg,image/png,image/gif,image/webp"
	defaultBaseURLPrefix  = "http://localhost:"
	defaultAllowedOrigins = "*" // Allow all origins by default for development
	envPort               = "PORT"
	envUploadDir          = "UPLOAD_DIR"
	envMaxFileSize        = "MAX_FILE_SIZE"
	envAllowedMIMETypes   = "ALLOWED_MIME_TYPES"
	envPublicBaseURL      = "BASE_URL"
	envAllowedOrigins     = "ALLOWED_ORIGINS"
)

// Config holds the runtime configuration for the image service.
type Config struct {
	Port             string
	UploadDir        string
	MaxFileSize      int64
	AllowedMIMETypes map[string]struct{}
	BaseURL          string
	AllowedOrigins   string
}

// Load reads the necessary configuration from environment variables, applying defaults when absent or invalid.
func Load() Config {
	port := getString(envPort, defaultPort)
	uploadDir := getString(envUploadDir, defaultUploadDir)
	maxFileSize := getInt64(envMaxFileSize, defaultMaxFileSize)
	baseURL := strings.TrimSpace(os.Getenv(envPublicBaseURL))
	if baseURL == "" {
		baseURL = defaultBaseURLPrefix + port
	}

	allowedMIMETypesRaw := getString(envAllowedMIMETypes, defaultAllowedMIMEs)
	allowed := make(map[string]struct{})
	for _, mime := range strings.Split(allowedMIMETypesRaw, ",") {
		mime = strings.TrimSpace(mime)
		if mime == "" {
			continue
		}
		allowed[strings.ToLower(mime)] = struct{}{}
	}

	allowedOrigins := getString(envAllowedOrigins, defaultAllowedOrigins)

	return Config{
		Port:             port,
		UploadDir:        uploadDir,
		MaxFileSize:      maxFileSize,
		AllowedMIMETypes: allowed,
		BaseURL:          baseURL,
		AllowedOrigins:   allowedOrigins,
	}
}

func getString(key, fallback string) string {
	val := strings.TrimSpace(os.Getenv(key))
	if val == "" {
		return fallback
	}
	return val
}

func getInt64(key string, fallback int64) int64 {
	val := strings.TrimSpace(os.Getenv(key))
	if val == "" {
		return fallback
	}

	parsed, err := strconv.ParseInt(val, 10, 64)
	if err != nil || parsed <= 0 {
		return fallback
	}
	return parsed
}
