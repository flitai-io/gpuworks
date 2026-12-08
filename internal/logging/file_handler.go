package logging

import (
	"context"
	"io"
	"log/slog"
)

// fileDebugHandler sends debug records to the rotating file while higher
// levels use the ordinary outputs, formatting each record only once.
type fileDebugHandler struct {
	common slog.Handler
	debug  slog.Handler
}

func newFileHandler(common, file io.Writer, level slog.Leveler) slog.Handler {
	ordinary := slog.NewTextHandler(common, &slog.HandlerOptions{Level: level})
	if level != nil {
		return ordinary
	}
	return fileDebugHandler{ordinary, slog.NewTextHandler(file, &slog.HandlerOptions{Level: slog.LevelDebug})}
}

func (h fileDebugHandler) Enabled(_ context.Context, level slog.Level) bool {
	return level >= slog.LevelDebug
}

func (h fileDebugHandler) Handle(ctx context.Context, r slog.Record) error {
	if r.Level < slog.LevelInfo {
		return h.debug.Handle(ctx, r)
	}
	return h.common.Handle(ctx, r)
}

func (h fileDebugHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return fileDebugHandler{h.common.WithAttrs(attrs), h.debug.WithAttrs(attrs)}
}

func (h fileDebugHandler) WithGroup(name string) slog.Handler {
	return fileDebugHandler{h.common.WithGroup(name), h.debug.WithGroup(name)}
}
