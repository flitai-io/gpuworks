package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/api"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/serverconfig"
)

// A listen update may not take a port the app entry pool (apps_listen)
// already uses: both would bind it.
func TestListenUpdateCannotTakeAnAppEntryPort(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), serverconfig.FileName)
	before := []byte("listen:\n  console: [127.0.0.2:8800]\napps_listen: [\"127.0.0.2:28801-28802\"]\n")
	if err := os.WriteFile(configPath, before, 0o600); err != nil {
		t.Fatal(err)
	}
	s := newServerSettings(Config{ConfigPath: configPath, AppsListen: []string{"127.0.0.2:28801-28802"}}, nil, nil)
	_, err := s.UpdateListen(dto.ServerListenUpdate{Console: []string{"127.0.0.2:28802"}}, "127.0.0.1:8800")
	var settingsErr *api.ServerSettingsError
	if !errors.As(err, &settingsErr) || settingsErr.Code != api.ErrorServerListenInvalid || !strings.Contains(settingsErr.Fallback, "28802") {
		t.Fatalf("listen on an entry port: %v", err)
	}
	if after, err := os.ReadFile(configPath); err != nil || string(after) != string(before) {
		t.Fatalf("rejected listen was saved: %s %v", after, err)
	}
}

// The entry cookie key is derived from the master secret alone: the same
// across restarts, different per server.
func TestEntryCookieKey(t *testing.T) {
	a, b := entryCookieKey("master-a"), entryCookieKey("master-b")
	if len(a) != 32 || string(a) != string(entryCookieKey("master-a")) || string(a) == string(b) {
		t.Fatalf("keys %x %x", a, b)
	}
}
