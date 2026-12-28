// Package logger installs the process-wide slog handler on import, writing
// logfmt records to stdout at INFO when ENV is "production" and DEBUG otherwise.
// Each record carries the file and line it came from. Import it for its side
// effect.
package logger

import (
	"log/slog"
	"os"
)

func init() {
	level := slog.LevelDebug
	if os.Getenv("ENV") == "production" {
		level = slog.LevelInfo
	}
	handler := slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
		AddSource: true,
		Level:     level,
	})
	slog.SetDefault(slog.New(handler))
}
