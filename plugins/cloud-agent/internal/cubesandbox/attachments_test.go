package cubesandbox

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func attachmentFixture(t *testing.T) (string, string, func(attachmentRequest, []byte) (bool, string)) {
	t.Helper()
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}
	root := t.TempDir()
	workspace := filepath.Join(root, "workspace")
	stageDir := filepath.Join(root, "stage")
	os.Mkdir(workspace, 0700)
	os.Mkdir(stageDir, 0700)
	components, _ := json.Marshal(strings.Split(strings.TrimPrefix(workspace, "/"), "/"))
	template := strings.Replace(installAttachment, "['root','.openclaw','workspace']", string(components), 1)
	template = strings.Replace(template, "os.open('/tmp',flags)", "os.open("+fmt.Sprintf("%q", stageDir)+",flags)", 1)
	var sequence int
	return workspace, stageDir, func(r attachmentRequest, data []byte) (bool, string) {
		t.Helper()
		sequence++
		r.Stage = fmt.Sprintf(".cloud-attachment-%032x", sequence)
		if err := os.WriteFile(filepath.Join(stageDir, r.Stage), data, 0600); err != nil {
			t.Fatal(err)
		}
		payload, _ := json.Marshal(r)
		script := fmt.Sprintf(template, base64.StdEncoding.EncodeToString(payload))
		if len(script) > 32768 {
			t.Fatal("binary payload leaked into installer argv")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		raw, err := exec.CommandContext(ctx, python, "-c", script).CombinedOutput()
		if err != nil {
			t.Fatalf("installer: %v %s", err, raw)
		}
		var response struct {
			Installed bool   `json:"installed"`
			Error     string `json:"error"`
		}
		if err = json.Unmarshal(raw, &response); err != nil {
			t.Fatalf("installer response %v", err)
		}
		return response.Installed, response.Error
	}
}

func TestAttachmentBinaryUnicodeIdempotencyAndConflict(t *testing.T) {
	workspace, _, install := attachmentFixture(t)
	data := bytes.Repeat([]byte{0, 255, 10, 128, 65}, 40000)
	digest := sha256.Sum256(data)
	r := attachmentRequest{ID: strings.Repeat("a", 64), Name: "附件 数据.bin", Size: int64(len(data)), SHA256: hex.EncodeToString(digest[:])}
	for range 2 {
		if ok, err := install(r, data); !ok || err != "" {
			t.Fatal("binary/idempotent installation rejected", err)
		}
	}
	target := filepath.Join(workspace, "uploads", r.ID, r.Name)
	actual, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(actual, data) {
		t.Fatal("binary attachment changed")
	}
	other := []byte("different")
	hash := sha256.Sum256(other)
	conflict := r
	conflict.Size = int64(len(other))
	conflict.SHA256 = hex.EncodeToString(hash[:])
	if ok, _ := install(conflict, other); ok {
		t.Fatal("existing attachment was overwritten")
	}
	actual, _ = os.ReadFile(target)
	if !bytes.Equal(actual, data) {
		t.Fatal("conflict changed existing bytes")
	}
}

func TestAttachmentInstallerRejectsSymlinksAndDigestMismatch(t *testing.T) {
	for _, attack := range []string{"uploads", "id", "destination", "digest", "size"} {
		t.Run(attack, func(t *testing.T) {
			workspace, _, install := attachmentFixture(t)
			outside := t.TempDir()
			secret := filepath.Join(outside, "secret")
			os.WriteFile(secret, []byte("private"), 0600)
			id := strings.Repeat("b", 64)
			uploadDir := filepath.Join(workspace, "uploads")
			targetDir := filepath.Join(uploadDir, id)
			switch attack {
			case "uploads":
				os.Symlink(outside, uploadDir)
			case "id":
				os.Mkdir(uploadDir, 0700)
				os.Symlink(outside, targetDir)
			case "destination":
				os.MkdirAll(targetDir, 0700)
				os.Symlink(secret, filepath.Join(targetDir, "file"))
			}
			data := []byte("content")
			sum := sha256.Sum256(data)
			r := attachmentRequest{ID: id, Name: "file", Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:])}
			if attack == "digest" {
				r.SHA256 = strings.Repeat("0", 64)
			}
			if attack == "size" {
				r.Size++
			}
			if ok, _ := install(r, data); ok {
				t.Fatal("unsafe attachment accepted")
			}
			actual, _ := os.ReadFile(secret)
			if string(actual) != "private" {
				t.Fatal("outside file changed")
			}
		})
	}
}

func TestAttachmentMaximum32MiBUsesBoundedBinaryStage(t *testing.T) {
	workspace, _, install := attachmentFixture(t)
	data := bytes.Repeat([]byte{0, 255, 1, 128}, int(MaxAttachmentBytes)/4)
	sum := sha256.Sum256(data)
	r := attachmentRequest{ID: strings.Repeat("c", 64), Name: "maximum.bin", Size: MaxAttachmentBytes, SHA256: hex.EncodeToString(sum[:])}
	if ok, err := install(r, data); !ok {
		t.Fatal(err)
	}
	file, err := os.Open(filepath.Join(workspace, "uploads", r.ID, r.Name))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	hash := sha256.New()
	if _, err = io.Copy(hash, file); err != nil {
		t.Fatal(err)
	}
	if hex.EncodeToString(hash.Sum(nil)) != r.SHA256 {
		t.Fatal("maximum attachment digest changed")
	}
}

func TestAttachmentTargetRejectsTraversalAndPreservesValidName(t *testing.T) {
	valid := "/workspace/uploads/" + strings.Repeat("d", 64) + "/中文 name.bin"
	if _, name, err := attachmentTarget(valid); err != nil || name != "中文 name.bin" {
		t.Fatal("valid filename changed")
	}
	for _, bad := range []string{valid + "/../escape", "/workspace/uploads/not-an-id/file", "/root/secret", strings.Replace(valid, "中文 name.bin", "..", 1), strings.Replace(valid, "中文 name.bin", "bad\\name", 1), valid + "\x00"} {
		if _, _, err := attachmentTarget(bad); err == nil {
			t.Fatal("invalid attachment path accepted")
		}
	}
}
