package main

import (
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"
)

// fatal logs a structured error and exits. Structured attributes (e.g. an
// "error" key) may be passed after the message, matching slog's variadic API.
func fatal(msg string, args ...any) {
	slog.Error(msg, args...)
	os.Exit(1)
}

// envPositiveInt reads a positive integer of the given bit size from the
// environment, falling back to def when the variable is unset, unparseable,
// out of range, or non-positive. A bad value logs a warning.
func envPositiveInt(key string, def int64, bitSize int) int64 {
	raw := os.Getenv(key)
	if raw == "" {
		return def
	}
	v, err := strconv.ParseInt(raw, 10, bitSize)
	if err != nil || v <= 0 {
		slog.Warn("Ignoring invalid environment value, using default",
			"key", key, "value", raw, "default", def)
		return def
	}
	return v
}

// envInt reads a positive integer from the environment, falling back to def
// when the variable is unset, unparseable, or non-positive. A bad value logs
// a warning and returns the default.
func envInt(key string, def int64) int64 {
	return envPositiveInt(key, def, 64)
}

// envIntNarrow is envInt for knobs consumed as a plain int, parsed at 32-bit
// width. Out-of-range, unparseable, and non-positive values keep the default.
func envIntNarrow(key string, def int) int {
	return int(envPositiveInt(key, int64(def), 32))
}

// envBoolWithLegacy reads a boolean feature switch, honouring a previous name
// for the same knob. Only the exact string "false" disables; the current name
// wins when both are set.
func envBoolWithLegacy(key, legacyKey string, def bool) bool {
	for _, k := range []string{key, legacyKey} {
		if v, ok := os.LookupEnv(k); ok && v != "" {
			if k == legacyKey {
				slog.Warn("environment variable is deprecated, use the current name",
					"deprecated", legacyKey, "use", key)
			}
			return v != "false"
		}
	}
	return def
}

// envBool reads a boolean feature switch. Only the exact string "false"
// disables; unset or empty keeps def.
func envBool(key string, def bool) bool {
	if v := os.Getenv(key); v != "" {
		return v != "false"
	}
	return def
}

// envDuration reads a Go duration (e.g. "24h", "60s") from the environment,
// keeping the default when the variable is unset, unparseable, or non-positive.
func envDuration(key string, def time.Duration) time.Duration {
	raw := os.Getenv(key)
	if raw == "" {
		return def
	}
	v, err := time.ParseDuration(raw)
	if err != nil || v <= 0 {
		slog.Warn("Ignoring invalid environment value, using default",
			"key", key, "value", raw, "default", def.String())
		return def
	}
	return v
}

// envOr returns the environment value for key, or def when it is unset or empty.
func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// splitTrim splits a comma-separated list and trims each entry.
func splitTrim(raw string) []string {
	parts := strings.Split(raw, ",")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}
