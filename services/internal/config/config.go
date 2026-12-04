// Package config reads service configuration from the environment
// (README §Configuration, .env.example).
package config

import (
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"
)

func Str(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func Int(key string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(key)); err == nil {
		return v
	}
	return def
}

func Float(key string, def float64) float64 {
	if v, err := strconv.ParseFloat(os.Getenv(key), 64); err == nil {
		return v
	}
	return def
}

func Bool(key string, def bool) bool {
	if v, err := strconv.ParseBool(os.Getenv(key)); err == nil {
		return v
	}
	return def
}

func Duration(key string, def time.Duration) time.Duration {
	if v, err := time.ParseDuration(os.Getenv(key)); err == nil {
		return v
	}
	return def
}

func List(key string, def []string) []string {
	v := Str(key, "")
	if v == "" {
		return def
	}
	var out []string
	for _, p := range strings.Split(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// Logger returns a JSON logger tagged with the service name.
func Logger(svc string) *slog.Logger {
	level := slog.LevelInfo
	if Bool("UNPILOT_DEBUG", false) {
		level = slog.LevelDebug
	}
	return slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: level})).With("svc", svc)
}

// DevSecret is used only when UNPILOT_SECRET is unset AND dev login is on.
const DevSecret = "unpilot-dev-secret-do-not-use-in-production!"

// Secret returns UNPILOT_SECRET, falling back to DevSecret in dev mode.
func Secret(log *slog.Logger) string {
	s := Str("UNPILOT_SECRET", "")
	if s == "" && Bool("UNPILOT_DEV_LOGIN", false) {
		log.Warn("UNPILOT_SECRET not set; using the built-in development secret")
		return DevSecret
	}
	return s
}
