package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// fakeTasks records what the handler asked and answers with fixed pages or
// the errors package tasks returns (matched by their behaviour, as the
// handler matches them).
type fakeTasks struct {
	req      dto.TaskListRequest
	userID   uint
	admin    bool
	node     string
	page     dto.TaskPage
	occupied dto.NodeOccupants
	err      error
}

func (f *fakeTasks) List(_ context.Context, userID uint, admin bool, req dto.TaskListRequest) (dto.TaskPage, error) {
	f.req, f.userID, f.admin = req, userID, admin
	return f.page, f.err
}

func (f *fakeTasks) NodeOccupants(_ context.Context, userID uint, admin bool, node string) (dto.NodeOccupants, error) {
	f.userID, f.admin, f.node = userID, admin, node
	return f.occupied, f.err
}

type filterErr struct{ name, value string }

func (e filterErr) Error() string                { return "bad filter" }
func (e filterErr) ListFilter() (string, string) { return e.name, e.value }

type flagErr struct{ notFound, forbidden bool }

func (e flagErr) Error() string   { return "flag" }
func (e flagErr) NotFound() bool  { return e.notFound }
func (e flagErr) Forbidden() bool { return e.forbidden }

// taskRigUser adds a user account and signs it in.
func taskRigUser(t *testing.T, rig *tokenRig, name string) string {
	t.Helper()
	admin, err := rig.st.AuthenticateUser("admin", "gpuworks-test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	if err := rig.st.DB().Create(&store.User{TenantID: store.DefaultTenantID, Username: name, PasswordHash: admin.PasswordHash, Role: "user"}).Error; err != nil {
		t.Fatal(err)
	}
	rec := rig.do("", http.MethodPost, "/api/v1/auth/login", fmt.Sprintf(`{"username":%q,"password":"gpuworks-test-password-2026"}`, name))
	var body struct {
		Token string `json:"token"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &body) != nil || body.Token == "" {
		t.Fatalf("login=%d %s", rec.Code, rec.Body)
	}
	return body.Token
}

// The wire shape of one task row, key for key: the console reads these.
func TestTaskWireShape(t *testing.T) {
	started := time.Date(2026, 12, 2, 8, 0, 5, 0, time.UTC)
	outcome := dto.TaskOutcomeFailed
	task := dto.Task{
		Kind: "app_job_run", KindLabel: dto.LabelText{EN: "Job run", ZH: "任务执行"}, ID: "jobrun-0123456789ab", Title: "acceptance / gpu-burn",
		Link: "/tasks/job-runs/jobrun-0123456789ab", Parent: &dto.TaskRef{Kind: "app_instance", ID: "app-1", Name: "acceptance-1"},
		NodeUUID: "n-1", NodeName: "gpu-a", Phase: "ended", StateRaw: "failed", StateLabel: dto.LabelText{EN: "Failed", ZH: "失败"},
		Outcome: &outcome, Failure: &dto.TaskFailure{Code: "APP_JOB_EXITED", Params: map[string]string{"exit_code": "1"}, Message: "exited 1"},
		Progress: &dto.TaskProgress{Done: 1, Total: 2, Unit: "points"},
		Result:   &dto.TaskResult{Verdict: "fail", Headline: &dto.TaskResultHeadline{Label: dto.LabelText{EN: "Pairs passed", ZH: "通过的节点对"}, Value: 4, Unit: "/6"}},
		Cards:    []dto.TaskCard{{NodeUUID: "n-1", GPUIndex: 0}}, CreatedBy: &dto.TaskUser{ID: 7, Username: "alice"}, Group: "suite-1",
		CreatedAt: started.Add(-5 * time.Second), StartedAt: &started, EndedAt: nil, Actions: []string{"open", "retry", "delete"},
	}
	page := dto.TaskPage{Items: []dto.Task{task}, Next: "abc", Kinds: []dto.TaskKindInfo{{Kind: "batch", Label: dto.LabelText{EN: "Batch", ZH: "批处理任务"}}}, Unavailable: []string{}}
	raw, err := json.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"items":[{"kind":"app_job_run","kind_label":{"en":"Job run","zh":"任务执行"},"id":"jobrun-0123456789ab","title":"acceptance / gpu-burn",` +
		`"link":"/tasks/job-runs/jobrun-0123456789ab","parent":{"kind":"app_instance","id":"app-1","name":"acceptance-1"},"node_uuid":"n-1","node_name":"gpu-a",` +
		`"phase":"ended","state_raw":"failed","state_label":{"en":"Failed","zh":"失败"},"outcome":"failed",` +
		`"failure":{"code":"APP_JOB_EXITED","params":{"exit_code":"1"},"message":"exited 1"},"progress":{"done":1,"total":2,"unit":"points"},` +
		`"result":{"verdict":"fail","headline":{"label":{"en":"Pairs passed","zh":"通过的节点对"},"value":4,"unit":"/6"}},` +
		`"cards":[{"node_uuid":"n-1","gpu_index":0}],"created_by":{"id":7,"username":"alice"},"group":"suite-1","created_at":"2026-12-02T08:00:00Z",` +
		`"started_at":"2026-12-02T08:00:05Z","ended_at":null,"actions":["open","retry","delete"]}],` +
		`"next":"abc","kinds":[{"kind":"batch","label":{"en":"Batch","zh":"批处理任务"}}],"unavailable":[]}`
	if string(raw) != want {
		t.Fatalf("wire:\n%s\nwant:\n%s", raw, want)
	}
	var back dto.TaskPage
	if err := json.Unmarshal(raw, &back); err != nil || back.Items[0].Result.Headline.Value != 4 || *back.Items[0].Outcome != "failed" {
		t.Fatalf("round trip = %+v, %v", back, err)
	}
	// Optional fields are null, not absent.
	empty, _ := json.Marshal(dto.Task{Actions: []string{}, Cards: []dto.TaskCard{}})
	var m map[string]any
	_ = json.Unmarshal(empty, &m)
	for _, key := range []string{"parent", "outcome", "failure", "progress", "result", "created_by", "started_at", "ended_at"} {
		if v, ok := m[key]; !ok || v != nil {
			t.Errorf("%s = %v (present %v), want null", key, v, ok)
		}
	}
}

func TestOccupantWireShape(t *testing.T) {
	at := time.Date(2026, 12, 2, 8, 0, 0, 0, time.UTC)
	raw, _ := json.Marshal(dto.NodeOccupants{Items: []dto.NodeOccupant{{
		Kind: "app_instance", ID: "app-1", Name: "hello", Link: "/apps/instances/app-1", Parent: &dto.TaskRef{Kind: "app", ID: "hello", Name: "Hello"},
		Cards: []int{}, Ports: []int{28200, 28201}, State: "running", StateLabel: dto.LabelText{EN: "Running", ZH: "运行中"}, StartedAt: &at,
	}}, Unavailable: []string{"app_job_run"}})
	want := `{"items":[{"kind":"app_instance","id":"app-1","name":"hello","link":"/apps/instances/app-1","parent":{"kind":"app","id":"hello","name":"Hello"},` +
		`"cards":[],"ports":[28200,28201],"state":"running","state_label":{"en":"Running","zh":"运行中"},"started_at":"2026-12-02T08:00:00Z"}],"unavailable":["app_job_run"]}`
	if string(raw) != want {
		t.Fatalf("wire:\n%s\nwant:\n%s", raw, want)
	}
}

func TestListTasksDecodesTheQuery(t *testing.T) {
	fake := &fakeTasks{page: dto.TaskPage{Items: []dto.Task{}, Kinds: []dto.TaskKindInfo{}, Unavailable: []string{}}}
	rig := newTokenRig(t, func(d *Deps) { d.Tasks = fake })
	t.Cleanup(func() { _ = rig.st.Close() })

	rec := rig.do(rig.session, http.MethodGet, "/api/v1/tasks?category=system&kind=batch,app_job_run&kind=batch&phase=running&node=n-1&q=%20qwen%20&since=2026-11-25T00:00:00Z&limit=20&cursor=c1", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d %s", rec.Code, rec.Body)
	}
	if rec.Body.String() != `{"items":[],"next":"","kinds":[],"unavailable":[]}`+"\n" && rec.Body.String() != `{"items":[],"next":"","kinds":[],"unavailable":[]}` {
		t.Fatalf("body = %q", rec.Body.String())
	}
	got := fake.req
	if got.Category != "system" || fmt.Sprint(got.Kinds) != "[batch app_job_run]" || fmt.Sprint(got.Phases) != "[running]" || got.NodeUUID != "n-1" ||
		got.Query != "qwen" || got.Since == nil || !got.Since.Equal(time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)) || got.Limit != 20 || got.Cursor != "c1" || !fake.admin {
		t.Fatalf("request = %+v admin=%v", got, fake.admin)
	}
	for _, bad := range []string{"limit=0", "limit=101", "limit=x", "since=yesterday"} {
		if rec := rig.do(rig.session, http.MethodGet, "/api/v1/tasks?"+bad, ""); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d", bad, rec.Code)
		}
	}
	if rec := rig.do("", http.MethodGet, "/api/v1/tasks", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous: %d", rec.Code)
	}
	if rec := rig.do(rig.session, http.MethodPost, "/api/v1/tasks", "{}"); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST: %d", rec.Code)
	}
}

func TestListTasksMapsErrors(t *testing.T) {
	fake := &fakeTasks{}
	rig := newTokenRig(t, func(d *Deps) { d.Tasks = fake })
	t.Cleanup(func() { _ = rig.st.Close() })
	for _, tc := range []struct {
		err  error
		code int
		key  string
	}{
		{filterErr{"kind", "nope"}, http.StatusBadRequest, ErrorListFilterInvalid},
		{flagErr{forbidden: true}, http.StatusForbidden, ErrorAdministratorRequired},
		{flagErr{notFound: true}, http.StatusNotFound, ""},
		{fmt.Errorf("boom"), http.StatusInternalServerError, ""},
	} {
		fake.err = tc.err
		rec := rig.do(rig.session, http.MethodGet, "/api/v1/tasks", "")
		if rec.Code != tc.code {
			t.Errorf("%v: status %d %s", tc.err, rec.Code, rec.Body)
			continue
		}
		if tc.key != "" {
			var body struct {
				Code   string         `json:"code"`
				Params map[string]any `json:"params"`
			}
			_ = json.Unmarshal(rec.Body.Bytes(), &body)
			if body.Code != tc.key {
				t.Errorf("%v: code %q", tc.err, body.Code)
			}
			if tc.key == ErrorListFilterInvalid && (body.Params["name"] != "kind" || body.Params["value"] != "nope") {
				t.Errorf("params = %v", body.Params)
			}
		}
	}
}

// A user's request names them and not an administrator; the task center
// decides what they see.
func TestTasksForAUser(t *testing.T) {
	fake := &fakeTasks{page: dto.TaskPage{Items: []dto.Task{}}, occupied: dto.NodeOccupants{Items: []dto.NodeOccupant{}, Unavailable: []string{}}}
	rig := newTokenRig(t, func(d *Deps) { d.Tasks = fake })
	t.Cleanup(func() { _ = rig.st.Close() })
	user := taskRigUser(t, rig, "task-user")
	if rec := rig.do(user, http.MethodGet, "/api/v1/tasks", ""); rec.Code != http.StatusOK || fake.admin || fake.userID == 0 {
		t.Fatalf("user list: %d admin=%v user=%d", rec.Code, fake.admin, fake.userID)
	}
	if rec := rig.do(user, http.MethodGet, "/api/v1/nodes/n-7/occupants", ""); rec.Code != http.StatusOK || fake.admin || fake.node != "n-7" {
		t.Fatalf("user occupants: %d admin=%v node=%q", rec.Code, fake.admin, fake.node)
	}
}

func TestNodeOccupantsRoute(t *testing.T) {
	fake := &fakeTasks{occupied: dto.NodeOccupants{Items: []dto.NodeOccupant{}, Unavailable: []string{}}}
	rig := newTokenRig(t, func(d *Deps) { d.Tasks = fake })
	t.Cleanup(func() { _ = rig.st.Close() })
	rec := rig.do(rig.session, http.MethodGet, "/api/v1/nodes/n-1/occupants", "")
	if rec.Code != http.StatusOK || fake.node != "n-1" || !fake.admin {
		t.Fatalf("status %d node %q admin %v", rec.Code, fake.node, fake.admin)
	}
	fake.err = flagErr{notFound: true}
	if rec := rig.do(rig.session, http.MethodGet, "/api/v1/nodes/n-404/occupants", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown node: %d", rec.Code)
	}
	if rec := rig.do("", http.MethodGet, "/api/v1/nodes/n-1/occupants", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous: %d", rec.Code)
	}
}

func TestTasksWithoutService(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	for _, path := range []string{"/api/v1/tasks", "/api/v1/nodes/n-1/occupants"} {
		if rec := rig.do(rig.session, http.MethodGet, path, ""); rec.Code != http.StatusServiceUnavailable {
			t.Errorf("%s: %d", path, rec.Code)
		}
	}
}

// listValues of the task list: repeatable, comma-separated, blanks dropped,
// each once.
func TestTaskListValues(t *testing.T) {
	q := map[string][]string{"kind": {"a, b", "", "a", " c "}}
	if got := fmt.Sprint(taskListValues(q, "kind")); got != "[a b c]" {
		t.Fatalf("values = %s", got)
	}
}
