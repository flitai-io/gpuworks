package portal

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"gpuworks.ai/cloud-agent/internal/attachments"
	"gpuworks.ai/cloud-agent/internal/cubesandbox"
	"gpuworks.ai/cloud-agent/internal/store"
)

type attachmentRuntime struct {
	*executorRuntime
	target, hash string
	data         []byte
	fail         bool
}

func (r *attachmentRuntime) WriteAttachment(_ context.Context, scope cubesandbox.Scope, sandbox, target string, body io.Reader, size int64, digest string) error {
	if scope.WorkspaceID != "workspace" || scope.OwnerID != "owner" || sandbox != "sandbox" {
		return errors.New("scope mismatch")
	}
	if r.fail {
		return errors.New("injected transfer interruption")
	}
	data, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	if int64(len(data)) != size || hex.EncodeToString(sum[:]) != digest {
		return errors.New("content changed in transport")
	}
	r.target = target
	r.hash = digest
	r.data = data
	return nil
}
func TestRunTransfersBoundAttachmentsBeforeDispatch(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "ready", true: "transfer-failure"}[fail], func(t *testing.T) {
			ctx := context.Background()
			s, _, runtime := executorFixture(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("preparation dispatched model") }), false)
			if _, err := s.Store.DB.Exec(`UPDATE tasks SET state='failed' WHERE id='task'`); err != nil {
				t.Fatal(err)
			}
			uploads, err := attachments.New(ctx, filepath.Join(t.TempDir(), "private-inputs"), s.Store)
			if err != nil {
				t.Fatal(err)
			}
			defer uploads.Close()
			s.Uploads = uploads
			original := []byte{0, 255, 1, 128, 10, 13, 0}
			a, err := uploads.Receive(ctx, "owner", "workspace", "资料 image.bin", bytes.NewReader(original), int64(len(original)))
			if err != nil {
				t.Fatal(err)
			}
			task, _, err := s.Store.SubmitRunWithAttachments(ctx, store.Task{ID: "attached-task", WorkspaceID: "workspace"}, "attached-key", "read my file", []string{a.ID})
			if err != nil {
				t.Fatal(err)
			}
			writer := &attachmentRuntime{executorRuntime: runtime, fail: fail}
			s.Life.Runtime = writer
			prepared, err := (&runExecutor{server: s}).Prepare(ctx, task)
			if prepared != nil {
				defer prepared.Release()
			}
			if fail {
				if err == nil {
					t.Fatal("failed transfer admitted run")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			p := prepared.(*preparedRun)
			if writer.target != attachments.Target(a) || writer.hash != a.SHA256 || !bytes.Equal(writer.data, original) || !strings.Contains(p.input, writer.target) {
				t.Fatal("task did not receive its exact attachment")
			}
			raw, err := s.Store.RunInput(ctx, task.ID)
			if err != nil || raw != "read my file" {
				t.Fatal("attachment augmentation mutated durable idempotent input")
			}
		})
	}
}
