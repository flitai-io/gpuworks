package debuglog

import (
	"fmt"
	"log/slog"
	"time"

	"gpuworks.ai/gpuworks/internal/commandlog"
)

const maxDebugLine = 64 << 10

func rollingAttr(groups []string, a slog.Attr) slog.Attr {
	if a.Key == slog.TimeKey && a.Value.Kind() == slog.KindTime {
		return slog.String(a.Key, a.Value.Time().UTC().Format(time.RFC3339Nano))
	}
	for _, group := range groups {
		if commandlog.DiagnosticSecretKey(group) {
			return slog.String(a.Key, commandlog.Redacted)
		}
	}
	if commandlog.DiagnosticSecretKey(a.Key) {
		return slog.String(a.Key, commandlog.Redacted)
	}
	switch a.Value.Kind() {
	case slog.KindString:
		return slog.String(a.Key, commandlog.DiagnosticText(a.Value.String()))
	case slog.KindAny:
		switch v := a.Value.Any().(type) {
		case slog.Level:
			return a
		case error:
			return slog.String(a.Key, commandlog.DiagnosticText(v.Error()))
		case fmt.Stringer:
			return slog.String(a.Key, commandlog.DiagnosticText(v.String()))
		case []string:
			return slog.String(a.Key, commandlog.DiagnosticText(commandlog.ShellWords(commandlog.RedactLaunchArgv(v))))
		default:
			return slog.String(a.Key, commandlog.Redacted)
		}
	}
	return a
}
