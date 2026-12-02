package kit

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// noEnv is an environment without the platform's variables: a run off the
// platform.
func noEnv(string) (string, bool) { return "", false }

func envOf(vars map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		v, ok := vars[name]
		return v, ok
	}
}

// On the platform a record is kept under the run's own ID, the one the
// console's result page opens with; a rank other than 0 of a run over
// several nodes adds -r<rank>; off the platform, or with an ID of another
// shape, the record gets an ID of its own.
func TestRunIDOnAndOffThePlatform(t *testing.T) {
	start := time.Date(2026, 12, 1, 2, 15, 30, 0, time.UTC)
	random := func() *bytes.Reader { return bytes.NewReader([]byte{0xde, 0xad, 0xbe, 0xef}) }
	for _, tc := range []struct {
		env  map[string]string
		want string
	}{
		{map[string]string{EnvJobRunID: "jobrun-0123456789ab"}, "jobrun-0123456789ab"},
		{map[string]string{EnvJobRunID: "jobrun-0123456789ab", "NODE_RANK": "0"}, "jobrun-0123456789ab"},
		{map[string]string{EnvJobRunID: "jobrun-0123456789ab", "NODE_RANK": "2"}, "jobrun-0123456789ab-r2"},
		{nil, "20261201T021530Z-deadbeef"},
		{map[string]string{EnvJobRunID: ""}, "20261201T021530Z-deadbeef"},
		{map[string]string{EnvJobRunID: "../../etc"}, "20261201T021530Z-deadbeef"},
		{map[string]string{EnvJobRunID: "jobrun-0123456789ab-r2"}, "20261201T021530Z-deadbeef"},
		{map[string]string{EnvJobRunID: "jobrun-0123456789ab", "NODE_RANK": "x/.."}, "20261201T021530Z-deadbeef"},
	} {
		id, err := RunID(envOf(tc.env), start, random())
		if err != nil || id != tc.want || !ValidRunID(id) {
			t.Errorf("env %v: id %q %v, want %q", tc.env, id, err, tc.want)
		}
	}
	for _, bad := range []string{"jobrun-0123456789ab-r0", "jobrun-0123456789AB", "jobrun-0123456789ab/..", "jobrun-0123456789ab-r"} {
		if ValidRunID(bad) {
			t.Errorf("ValidRunID(%q)", bad)
		}
	}
}

// A record kept under the platform's ID is found by it, and the list is
// newest first by start time whatever the IDs; the same run started again
// is refused rather than written over.
func TestRecordsUnderThePlatformRunID(t *testing.T) {
	data := t.TempDir()
	var out bytes.Buffer
	clock := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	now := func() time.Time { clock = clock.Add(time.Second); return clock }
	begin := func(env map[string]string) *Session {
		t.Helper()
		rec := &testRecord{}
		s, err := Begin(data, "app", "job", rec, &rec.Header, &out, now, envOf(env))
		if err != nil {
			t.Fatal(err)
		}
		s.End(StatusPassed, "", "")
		return s
	}
	older := begin(map[string]string{EnvJobRunID: "jobrun-ffffffffffff"})
	newer := begin(map[string]string{EnvJobRunID: "jobrun-000000000001"})
	local := begin(nil)
	if older.Run.ID != "jobrun-ffffffffffff" || newer.Run.ID != "jobrun-000000000001" {
		t.Fatalf("ids %s %s", older.Run.ID, newer.Run.ID)
	}
	store := Store{DataDir: data, Kinds: testKinds()}
	if got, err := store.Get("jobrun-000000000001"); err != nil || got.Header.ID != "jobrun-000000000001" {
		t.Fatalf("get = %+v %v", got, err)
	}
	list, err := store.List("")
	if err != nil || len(list) != 3 || list[0].ID != local.Run.ID || list[1].ID != newer.Run.ID || list[2].ID != older.Run.ID {
		ids := []string{}
		for _, e := range list {
			ids = append(ids, e.ID)
		}
		t.Fatalf("list = %v %v", ids, err)
	}
	rec := &testRecord{}
	if _, err := Begin(data, "app", "job", rec, &rec.Header, &out, now, envOf(map[string]string{EnvJobRunID: "jobrun-000000000001"})); err == nil {
		t.Fatal("the same run's record was started again")
	}
	if _, err := os.Stat(filepath.Join(data, RunsDir, "job", "jobrun-000000000001", ResultFile)); err != nil {
		t.Fatalf("the first record is gone: %v", err)
	}
}
