package main

import (
	"log/slog"
	"os"
)

// diag is the service's one diagnostic channel. Every refusal, verdict,
// and lifecycle event emits through it as a structured JSON log line.
// It never logs request bodies, room codes, or room secrets.
var diag = slog.New(slog.NewJSONHandler(os.Stdout, nil)).With(
	slog.String("service", ServiceName),
	slog.String("version", Version),
)

// roomTag returns a short, safe correlation tag for a room id. The id
// itself is never logged in full; six characters are enough to line up
// an open line with its close line.
func roomTag(id string) string {
	if len(id) > 6 {
		return id[:6]
	}
	return id
}
