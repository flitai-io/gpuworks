package store

import (
	"fmt"
	"testing"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// appDeleteCases are the deleteCases of the app platform's resources
// (TestEveryDeleteFollowsTheRule), kept beside their set functions.
var appDeleteCases = map[string]deleteCase{
	"app": {
		keyed: true,
		seed: func(t *testing.T, s *Store, n int) ([]string, []string) {
			var keys []string
			for i := range n + 1 {
				name := fmt.Sprintf("rule-app-%d", i)
				seedRows(t, s,
					&InstalledApp{Name: name, Source: approw.SourceImported},
					&AppVersion{App: name, Digest: fmt.Sprintf("%064d", i), Compose: "name: " + name, Origin: approw.OriginImport, InstalledAt: time.Now()},
					&AppGrant{App: name, Capability: "gpu"},
					&AppStorageMountGrant{App: name, StorageID: 1, PathPrefix: "data"},
				)
				keys = append(keys, name)
			}
			// The first one has an instance, which keeps it.
			seedRows(t, s, &AppInstance{ID: "app-000000000000", Name: "rule-in-use", App: keys[0], NodeID: 1, Desired: approw.DesiredRunning, State: approw.StatePending})
			return keys[1:], keys[:1]
		},
		del: func(s *Store, keys []string) ([]error, error) {
			var deleted []string
			var outcomes map[string]error
			if err := s.db.Transaction(func(tx *gorm.DB) error {
				var err error
				deleted, outcomes, err = deleteAppsTx(tx, keys, approw.SourceImported)
				return err
			}); err != nil {
				return nil, err
			}
			for _, name := range deleted {
				s.publishApp(approw.CatalogKey(name), approw.ChangeRemoved)
			}
			return outcomesOf(keys, outcomes), nil
		},
		topics:   []string{approw.Topic},
		refusals: map[error]string{ErrAppInUse: messages.ErrorAppInUse},
	},
	"app_repository": {
		keyed: true,
		seed: func(t *testing.T, s *Store, n int) ([]string, []string) {
			var keys []string
			for i := range n {
				name := fmt.Sprintf("rule-repo-%d", i)
				seedRows(t, s, &AppRepository{Name: name, Kind: approw.RepositoryKindExtra, URL: "https://apps.example/" + name + "/index.json"})
				keys = append(keys, name)
			}
			return keys, nil
		},
		del: func(s *Store, keys []string) ([]error, error) {
			var deleted []string
			var outcomes map[string]error
			if err := s.db.Transaction(func(tx *gorm.DB) error {
				var err error
				deleted, outcomes, err = deleteAppRepositoriesTx(tx, keys)
				return err
			}); err != nil {
				return nil, err
			}
			for _, name := range deleted {
				s.publishApp(appRepositoryKey(name), approw.ChangeRemoved)
			}
			return outcomesOf(keys, outcomes), nil
		},
		topics: []string{approw.Topic},
	},
	"app_instance": {
		keyed: true,
		seed: func(t *testing.T, s *Store, n int) ([]string, []string) {
			node, err := s.RegisterNode("rule-node", HashToken("rule"), "rule-node")
			if err != nil {
				t.Fatal(err)
			}
			seedRows(t, s, &InstalledApp{Name: "rule", Source: approw.SourceImported})
			var keys []string
			for i := range n + 2 {
				key := APIKey{TenantID: DefaultTenantID, Name: fmt.Sprintf("app:rule-%d", i), Prefix: fmt.Sprintf("gw-rule%04d", i), Hash: "x"}
				seedRows(t, s, &key)
				id := fmt.Sprintf("app-%012x", i)
				seedRows(t, s, &AppInstance{ID: id, Name: fmt.Sprintf("rule-%d", i), App: "rule", NodeID: node.ID, Desired: approw.DesiredRunning,
					State: approw.StatePending, GatewayKeyID: key.ID})
				state := proto.AppJobSucceeded
				if i == 0 {
					state = proto.AppJobRunning // keeps its instance
				}
				seedAppJobRun(t, s, fmt.Sprintf("jobrun-%012x", i), id, node.ID, i, state)
				keys = append(keys, id)
			}
			// The second one has a workspace, which keeps it.
			seedRows(t, s, &AppWorkspace{ID: "ws-rule-kept", InstanceID: keys[1], App: "rule", Name: "kept", NodeID: node.ID,
				Desired: proto.WorkspaceDesiredRunning, State: proto.WorkspaceRunning, Image: "example/dev:1"})
			return keys[2:], keys[:2]
		},
		del: func(s *Store, keys []string) ([]error, error) {
			var gone appInstanceDeletion
			var outcomes map[string]error
			if err := s.db.Transaction(func(tx *gorm.DB) error {
				var err error
				gone, outcomes, err = deleteAppInstancesTx(tx, keys, time.Now().UTC())
				return err
			}); err != nil {
				return nil, err
			}
			s.publishDeletedAppInstances(gone)
			return outcomesOf(keys, outcomes), nil
		},
		topics:   []string{approw.Topic, "apikey"},
		refusals: map[error]string{approw.ErrInstanceHasActiveRuns: messages.ErrorAppInstanceHasActiveRuns},
	},
	"app_job_run": {
		keyed: true,
		seed: func(t *testing.T, s *Store, n int) ([]string, []string) {
			node, err := s.RegisterNode("rule-node", HashToken("rule"), "rule-node")
			if err != nil {
				t.Fatal(err)
			}
			var keys []string
			for i := range n + 1 {
				state := proto.AppJobFailed
				if i == 0 {
					state = proto.AppJobRunning // has not ended: kept
				}
				id := fmt.Sprintf("jobrun-%012x", i)
				seedAppJobRun(t, s, id, "app-000000000001", node.ID, i, state)
				keys = append(keys, id)
			}
			return keys[1:], keys[:1]
		},
		del: func(s *Store, keys []string) ([]error, error) {
			var gone appJobRunDeletion
			var outcomes map[string]error
			if err := s.db.Transaction(func(tx *gorm.DB) error {
				var err error
				gone, outcomes, err = deleteAppJobRunsTx(tx, keys)
				return err
			}); err != nil {
				return nil, err
			}
			s.publishDeletedAppJobRuns(gone)
			return outcomesOf(keys, outcomes), nil
		},
		topics:   []string{approw.Topic},
		refusals: map[error]string{approw.ErrJobRunActive: messages.ErrorAppJobRunActive},
	},
	"app_workspace": {
		keyed: true,
		seed: func(t *testing.T, s *Store, n int) ([]string, []string) {
			node, err := s.RegisterNode("rule-node", HashToken("rule"), "rule-node")
			if err != nil {
				t.Fatal(err)
			}
			var keys []string
			for i := range n {
				id := fmt.Sprintf("ws-%012x", i)
				seedRows(t, s,
					&AppWorkspace{ID: id, InstanceID: "app-000000000001", App: "rule", Name: fmt.Sprintf("rule-%d", i), NodeID: node.ID,
						Desired: proto.WorkspaceDesiredDeleted, State: proto.WorkspaceDeleting, Image: "example/dev:1"},
					&AppWorkspaceArg{WorkspaceID: id, List: workspaceArgCommand, Pos: 0, Value: "/bin/sh"},
					&AppWorkspaceEnv{WorkspaceID: id, Name: "A", Value: "1"},
					&AppWorkspaceLabel{WorkspaceID: id, Key: "team", Value: "ml"},
					&AppWorkspaceMount{WorkspaceID: id, Pos: 0, Kind: approw.MountData, SourcePath: "home", Target: "/home/dev"},
					&AppWorkspacePort{WorkspaceID: id, Name: "ssh", Port: 22, Protocol: approw.PortTCP, NodeID: node.ID},
					&AppJobRunCard{RunID: id, GPUIndex: i, NodeID: node.ID, Holder: approw.HolderWorkspace},
				)
				keys = append(keys, id)
			}
			return keys, nil
		},
		del: func(s *Store, keys []string) ([]error, error) {
			var gone []AppWorkspace
			if err := s.db.Transaction(func(tx *gorm.DB) error {
				var err error
				gone, err = deleteAppWorkspacesTx(tx, keys)
				return err
			}); err != nil {
				return nil, err
			}
			s.publishDeletedAppWorkspaces(gone)
			return make([]error, len(keys)), nil
		},
		topics: []string{approw.Topic},
	},
}

func init() {
	for resource, c := range appDeleteCases {
		deleteCases[resource] = c
	}
}

// seedRows creates rows as they are.
func seedRows(t *testing.T, s *Store, rows ...any) {
	t.Helper()
	for _, row := range rows {
		if err := s.DB().Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
}

// seedAppJobRun makes run id of instance in state on node, with a row in
// every table its deletion removes; card is its card's index.
func seedAppJobRun(t *testing.T, s *Store, id, instance string, node uint, card int, state string) {
	t.Helper()
	value := 1.0
	seedRows(t, s,
		&AppJobRun{ID: id, InstanceID: instance, App: "rule", Job: "burn", State: state, NodeID: node, GPUCount: 1},
		&AppJobRunParam{RunID: id, Name: "DURATION", Value: "60"},
		&AppJobRunRank{RunID: id, NodeID: node, State: state},
		&AppJobRunCard{RunID: id, GPUIndex: card, NodeID: node, Held: !proto.AppJobRunFinal(state), Holder: approw.HolderJobRun},
		&AppJobRunProgressMetric{RunID: id, Seq: 0, Name: "loss", Value: value},
		&AppJobRunModel{RunID: id, Param: "MODEL", ModelID: 1, ModelName: "tiny"},
		&AppJobRunResult{RunID: id, NodeID: node, Verdict: "pass", Consistent: true},
		&AppJobRunCheck{RunID: id, Seq: 0, NodeID: node, CheckID: "burn", Status: proto.CheckPass},
		&AppJobRunCheckValue{RunID: id, CheckSeq: 0, Kind: checkValueMetric, Seq: 0, Name: "tflops", Number: &value},
	)
}

// outcomesOf is each key's outcome, in order.
func outcomesOf(keys []string, outcomes map[string]error) []error {
	out := make([]error, len(keys))
	for i, k := range keys {
		out[i] = outcomes[k]
	}
	return out
}
