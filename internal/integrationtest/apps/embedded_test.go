package apps_test

import (
	"io/fs"
	"testing"

	"gpuworks.ai/gpuworks/internal/appindex"
	"gpuworks.ai/gpuworks/internal/server/appsnapshot"
)

// embeddedCompose is the compose file of a built-in app as the server
// embeds it (internal/server/appsnapshot, pinned by apps.lock): the file
// the server preinstalls, read without the apps repository.
func embeddedCompose(t *testing.T, name string) []byte {
	t.Helper()
	files := appsnapshot.FS()
	raw, err := fs.ReadFile(files, appindex.FileName)
	if err != nil {
		t.Fatal(err)
	}
	x, err := appindex.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	app, ok := x.Find(name)
	if !ok {
		t.Fatalf("the server embeds no app %s", name)
	}
	compose, err := fs.ReadFile(files, app.Versions[0].Compose.Path)
	if err != nil {
		t.Fatal(err)
	}
	return compose
}
