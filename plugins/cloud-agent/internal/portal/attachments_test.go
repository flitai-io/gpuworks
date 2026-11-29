package portal

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/cloud-agent/internal/attachments"
	"gpuworks.ai/cloud-agent/internal/auth"
	"gpuworks.ai/cloud-agent/internal/store"
)

func portalUploadFixture(t *testing.T, ctx context.Context) (*Server, *httptest.Server) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.DB.Close() })
	for _, owner := range []string{"owner", "other"} {
		if err = db.CreateUser(ctx, store.User{ID: owner, Email: owner + "@test", PasswordHash: []byte("hash")}); err != nil {
			t.Fatal(err)
		}
		if err = db.NewSession(ctx, auth.Hash(owner+"-cookie"), owner, time.Now().Add(time.Hour).Unix()); err != nil {
			t.Fatal(err)
		}
	}
	for _, ws := range []store.Workspace{{ID: "workspace", UserID: "owner"}, {ID: "second", UserID: "owner"}, {ID: "foreign", UserID: "other"}} {
		if err = db.CreateWorkspace(ctx, ws); err != nil {
			t.Fatal(err)
		}
	}
	manager, err := attachments.New(ctx, filepath.Join(t.TempDir(), "uploads"), db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { manager.Close() })
	// No Lifecycle or runtime exists: every attachment endpoint must work without
	// waking a sandbox or even requiring configured execution capacity.
	service := &Server{Store: db, Auth: &auth.Service{Store: db}, Uploads: manager, Shutdown: ctx}
	public := httptest.NewUnstartedServer(service.Handler())
	public.Config.ReadTimeout = 20 * time.Millisecond
	public.Start()
	t.Cleanup(public.Close)
	return service, public
}
func attachmentRequest(t *testing.T, client *http.Client, method, address, owner string, body io.Reader) (int, []byte, http.Header) {
	t.Helper()
	r, err := http.NewRequest(method, address, body)
	if err != nil {
		t.Fatal(err)
	}
	r.AddCookie(&http.Cookie{Name: auth.CookieName, Value: owner + "-cookie"})
	response, err := client.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, data, response.Header
}
func TestAttachmentHTTPPersistsWithoutSandboxAndPreservesBinary(t *testing.T) {
	s, public := portalUploadFixture(t, context.Background())
	base := public.URL + "/api/v1/workspaces/workspace/attachments"
	payload := bytes.Repeat([]byte{0, 128, 255, 'x'}, (4<<20)/4+17)
	status, data, _ := attachmentRequest(t, public.Client(), "POST", base+"?name="+url.QueryEscape("中文 空格.bin"), "owner", bytes.NewReader(payload))
	if status != 201 {
		t.Fatalf("upload status=%d body=%s", status, data)
	}
	var a store.Attachment
	if err := json.Unmarshal(data, &a); err != nil || a.State != "ready" || a.Name != "中文 空格.bin" || a.Size != int64(len(payload)) {
		t.Fatal("invalid upload receipt", err)
	}
	status, data, headers := attachmentRequest(t, public.Client(), "GET", base+"/"+a.ID, "owner", nil)
	if status != 200 || !bytes.Equal(data, payload) || headers.Get("Content-Type") != "application/octet-stream" || !strings.Contains(headers.Get("Content-Disposition"), "%E4%B8%AD") {
		t.Fatal("download bytes or safe filename headers lost")
	}
	status, data, _ = attachmentRequest(t, public.Client(), "GET", base, "owner", nil)
	var listing struct {
		Items  []store.Attachment `json:"items"`
		Limits attachmentLimits   `json:"limits"`
		Used   int64              `json:"used_workspace_bytes"`
	}
	if err := json.Unmarshal(data, &listing); err != nil || status != 200 || len(listing.Items) != 1 || listing.Used != a.Size || listing.Limits.MaxFileBytes != 32<<20 || listing.Limits.MaxTaskAttachments != 16 {
		t.Fatal("backend limits or quota unavailable", err)
	}
	for _, query := range []struct{ path, owner string }{{base + "/" + a.ID, "other"}, {public.URL + "/api/v1/workspaces/second/attachments/" + a.ID, "owner"}, {public.URL + "/api/v1/workspaces/foreign/attachments/" + a.ID, "other"}} {
		status, _, _ = attachmentRequest(t, public.Client(), "GET", query.path, query.owner, nil)
		if status != 404 {
			t.Fatalf("cross-scope download status=%d", status)
		}
	}
	if _, _, err := s.Store.SubmitRunWithAttachments(context.Background(), store.Task{ID: "run", WorkspaceID: "workspace"}, "key", "inspect", []string{a.ID}); err != nil {
		t.Fatal(err)
	}
	status, _, _ = attachmentRequest(t, public.Client(), "DELETE", base+"/"+a.ID, "owner", nil)
	if status != 409 {
		t.Fatal("bound file deleted over HTTP", status)
	}
	status, data, _ = attachmentRequest(t, public.Client(), "POST", base+"?name=delete.bin", "owner", strings.NewReader("delete"))
	if status != 201 {
		t.Fatal(status)
	}
	var unused store.Attachment
	json.Unmarshal(data, &unused)
	status, _, _ = attachmentRequest(t, public.Client(), "DELETE", base+"/"+unused.ID, "owner", nil)
	if status != 204 {
		t.Fatal("unused file deletion failed", status)
	}
}
func awaitReceiving(t *testing.T, s *Server) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		items, _, err := s.Store.Attachments(context.Background(), "owner", "workspace")
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range items {
			if a.State == "receiving" {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("HTTP receiver did not reserve pending receipt")
		}
		time.Sleep(time.Millisecond)
	}
}
func TestAttachmentHTTPOverridesShortServerReadTimeout(t *testing.T) {
	s, public := portalUploadFixture(t, context.Background())
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, "POST", public.URL+"/api/v1/workspaces/workspace/attachments?name=slow.bin", reader)
	if err != nil {
		t.Fatal(err)
	}
	request.AddCookie(&http.Cookie{Name: auth.CookieName, Value: "owner-cookie"})
	type outcome struct {
		response *http.Response
		err      error
	}
	done := make(chan outcome, 1)
	go func() { response, err := public.Client().Do(request); done <- outcome{response, err} }()
	awaitReceiving(t, s)
	// The old server-wide deadline has certainly elapsed; the attachment handler
	// must have replaced it before beginning the durable body copy.
	time.Sleep(60 * time.Millisecond)
	if _, err = writer.Write([]byte("late bytes")); err != nil {
		t.Fatal(err)
	}
	writer.Close()
	select {
	case out := <-done:
		if out.err != nil {
			t.Fatal(out.err)
		}
		defer out.response.Body.Close()
		if out.response.StatusCode != 201 {
			data, _ := io.ReadAll(out.response.Body)
			t.Fatalf("slow upload status=%d body=%s", out.response.StatusCode, data)
		}
	case <-ctx.Done():
		t.Fatal("upload did not finish")
	}
}
func TestAttachmentHTTPShutdownInterruptsBlockedReadAndReleasesQuota(t *testing.T) {
	process, cancelProcess := context.WithCancel(context.Background())
	defer cancelProcess()
	s, public := portalUploadFixture(t, process)
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	clientCtx, cancelClient := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelClient()
	request, err := http.NewRequestWithContext(clientCtx, "POST", public.URL+"/api/v1/workspaces/workspace/attachments?name=interrupted.bin", reader)
	if err != nil {
		t.Fatal(err)
	}
	request.AddCookie(&http.Cookie{Name: auth.CookieName, Value: "owner-cookie"})
	done := make(chan error, 1)
	go func() {
		response, err := public.Client().Do(request)
		if response != nil {
			io.Copy(io.Discard, response.Body)
			response.Body.Close()
		}
		done <- err
	}()
	awaitReceiving(t, s)
	cancelProcess()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("process shutdown did not interrupt active upload body read")
	}
	closed := make(chan error, 1)
	go func() { closed <- s.Uploads.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("receiver retained storage flock after shutdown")
	}
	_, used, err := s.Store.Attachments(context.Background(), "owner", "workspace")
	if err != nil || used != 0 {
		t.Fatal("cancelled HTTP upload retained quota", used, err)
	}
}
