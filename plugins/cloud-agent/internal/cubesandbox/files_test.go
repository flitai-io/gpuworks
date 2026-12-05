package cubesandbox

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAtomicWorkspaceFilesRejectSymlinksAndNeverWriteTheirTargets(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("Python3 required for workspace file regression")
	}
	root := t.TempDir()
	workspace := filepath.Join(root, "workspace")
	outside := filepath.Join(root, "outside")
	os.Mkdir(workspace, 0700)
	os.Mkdir(outside, 0700)
	secret := filepath.Join(outside, "secret")
	os.WriteFile(secret, []byte("outside-private-data"), 0600)
	os.Symlink(outside, filepath.Join(workspace, "escape"))
	os.Symlink(secret, filepath.Join(workspace, "link"))
	components, _ := json.Marshal(strings.Split(strings.TrimPrefix(workspace, "/"), "/"))
	scriptBase := strings.Replace(atomicFiles, "['root','.openclaw','workspace']", string(components), 1)
	run := func(request fileRequest) fileResponse {
		t.Helper()
		payload, _ := json.Marshal(request)
		script := fmt.Sprintf(scriptBase, base64.StdEncoding.EncodeToString(payload))
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		raw, e := exec.CommandContext(ctx, python, "-c", script).CombinedOutput()
		if e != nil {
			t.Fatalf("file helper: %v %s", e, raw)
		}
		var response fileResponse
		if e = json.Unmarshal(raw, &response); e != nil {
			t.Fatal(e)
		}
		return response
	}
	for _, p := range []string{"escape/secret", "link"} {
		if got := run(fileRequest{Operation: "read", Path: p}); got.Error == "" || len(got.Data) != 0 {
			t.Fatalf("symlink read accepted: %+v", got)
		}
	}
	if got := run(fileRequest{Operation: "write", Path: "escape/secret", Data: []byte("overwrite")}); got.Error == "" {
		t.Fatal("write through symlink directory accepted")
	}
	if got := run(fileRequest{Operation: "write", Path: "link", Data: []byte("workspace-data")}); got.Error != "" {
		t.Fatal(got.Error)
	}
	raw, err := os.ReadFile(secret)
	if err != nil || string(raw) != "outside-private-data" {
		t.Fatal("symlink target was modified")
	}
	got := run(fileRequest{Operation: "read", Path: "link"})
	if got.Error != "" || string(got.Data) != "workspace-data" {
		t.Fatalf("atomic replacement read: %+v", got)
	}
	if err = os.Link(secret, filepath.Join(workspace, "hardlink")); err != nil {
		t.Fatal(err)
	}
	if got = run(fileRequest{Operation: "read", Path: "hardlink"}); got.Error == "" {
		t.Fatal("external hardlink read accepted")
	}
	listing := run(fileRequest{Operation: "list"})
	if listing.Error != "" {
		t.Fatal(listing.Error)
	}
	for _, f := range listing.Files {
		if f.Name == "escape" {
			t.Fatal("symlink exposed in listing")
		}
	}
}

func TestStagedWorkspaceWriteExceedsSingleArgumentLimit(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("Python3 required for workspace file regression")
	}
	root := t.TempDir()
	workspace := filepath.Join(root, "workspace")
	staging := filepath.Join(root, "staging")
	os.Mkdir(workspace, 0700)
	os.Mkdir(staging, 0700)
	components, _ := json.Marshal(strings.Split(strings.TrimPrefix(workspace, "/"), "/"))
	scriptBase := strings.Replace(atomicFiles, "['root','.openclaw','workspace']", string(components), 1)
	scriptBase = strings.Replace(scriptBase, "os.open('/tmp',flags)", "os.open("+fmt.Sprintf("%q", staging)+",flags)", 1)
	data := bytes.Repeat([]byte("persistent-file-data\n"), 16384)
	payload, _ := json.Marshal(fileRequest{Operation: "write", Path: "large.txt", Data: data})
	digest := sha256.Sum256(payload)
	stage := ".cloud-payload-0123456789abcdef0123456789abcdef"
	if err = os.WriteFile(filepath.Join(staging, stage), payload, 0600); err != nil {
		t.Fatal(err)
	}
	wrapper, _ := json.Marshal(struct {
		Stage  string `json:"stage"`
		SHA256 string `json:"sha256"`
	}{stage, hex.EncodeToString(digest[:])})
	script := fmt.Sprintf(scriptBase, base64.StdEncoding.EncodeToString(wrapper))
	if len(script) > 32768 {
		t.Fatal("payload leaked into command argv")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	raw, err := exec.CommandContext(ctx, python, "-c", script).CombinedOutput()
	if err != nil {
		t.Fatalf("large staged write: %v %s", err, raw)
	}
	var response fileResponse
	if err = json.Unmarshal(raw, &response); err != nil || response.Error != "" {
		t.Fatalf("large staged write rejected: %s %v", raw, err)
	}
	actual, err := os.ReadFile(filepath.Join(workspace, "large.txt"))
	if err != nil || !bytes.Equal(actual, data) {
		t.Fatal("large file content differs")
	}
	if _, err = os.Stat(filepath.Join(staging, stage)); !os.IsNotExist(err) {
		t.Fatal("verified stage file was not removed")
	}
}
