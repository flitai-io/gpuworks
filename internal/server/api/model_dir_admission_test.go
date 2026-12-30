package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/pkg/model/modelmetadata"
)

// inspectionAnswer is a node's model.inspect_dir answer for report: the
// findings are the report's own plus disk, as modelscan.InspectDir sends them.
func inspectionAnswer(t *testing.T, path string, size int64, report modelmetadata.Report, disk ...modelmetadata.Finding) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(modelmetadata.DirInspection{Path: path, SizeBytes: size, Report: report, Findings: append(disk, report.Findings()...)})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

var (
	recognizedReport = modelmetadata.Report{Entries: []modelmetadata.Entry{{Path: ".", Format: "transformers"}}, ConfigRaw: `{"model_type":"qwen3","architectures":["Qwen3ForCausalLM"]}`}
	// A pipeline component GPUWorks has no contract for (GWKS-199).
	unverifiedReport = modelmetadata.Report{Entries: []modelmetadata.Entry{{Path: ".", Format: "diffusers", Incomplete: true}},
		Issues: []modelmetadata.Issue{{Path: "text_encoder", Code: "unverified_component", Detail: "no local validation contract is available for component class transformers.Qwen3VLForConditionalGeneration"}}, ConfigRaw: `{"model_type":"qwen3_vl"}`}
	// The same pipeline, after an agent has checked the actual declarations.
	checkedReport = modelmetadata.Report{Entries: []modelmetadata.Entry{{Path: ".", Format: "diffusers", Incomplete: true, DeclaredFilesPresent: true}}, Issues: unverifiedReport.Issues}
	// A shard the model's own index lists is absent.
	declaredMissingReport = modelmetadata.Report{Entries: []modelmetadata.Entry{{Path: ".", Format: "transformers", Incomplete: true, Missing: []string{"model-00002-of-00002.safetensors"}}}}
	unfinished            = modelmetadata.Finding{Check: modelmetadata.CheckUnfinishedDownload, Path: "model.safetensors.part"}
	empty                 = modelmetadata.Finding{Check: modelmetadata.CheckEmptyModelDir}
)

// Ordinary registration needs a model and its declared files. Force still refuses directories
// named by forceRefuses and reports other findings as warnings.
func TestAdmissionByMode(t *testing.T) {
	for _, c := range []struct {
		name           string
		report         modelmetadata.Report
		disk           []modelmetadata.Finding
		strict, forced bool // admitted
	}{
		{"complete", recognizedReport, nil, true, true},
		{"complete with an advisory", modelmetadata.Report{Entries: recognizedReport.Entries, Issues: []modelmetadata.Issue{{Code: "unknown_task"}}}, nil, true, true},
		{"declared files with only an advisory", modelmetadata.Report{Entries: checkedReport.Entries, Issues: []modelmetadata.Issue{{Code: "unknown_task"}}}, nil, true, true},
		{"checked declarations", checkedReport, nil, true, true},
		{"checked but unfinished", checkedReport, []modelmetadata.Finding{unfinished}, false, false},
		{"checked but empty", checkedReport, []modelmetadata.Finding{empty}, false, false},
		{"unverified component", unverifiedReport, nil, false, true},
		{"known component", modelmetadata.Report{Component: true}, nil, false, false},
		{"nothing recognized", modelmetadata.Report{}, nil, false, true},
		{"several models", modelmetadata.Report{Entries: []modelmetadata.Entry{{Path: "a"}, {Path: "b"}}}, nil, false, true},
		{"contract file missing", modelmetadata.Report{Entries: []modelmetadata.Entry{{Path: ".", Incomplete: true, Missing: []string{"vae/config.json"}, ContractMissing: []string{"vae/config.json"}}}}, nil, false, true},
		{"declared file missing", declaredMissingReport, nil, false, true},
		{"unreadable metadata", modelmetadata.Report{Issues: []modelmetadata.Issue{{Path: "config.json", Code: "metadata_unreadable", Detail: "permission denied"}}}, nil, false, true},
		{"unfinished download beside a complete model", recognizedReport, []modelmetadata.Finding{unfinished}, false, false},
		{"a newer agent's check", modelmetadata.Report{Issues: []modelmetadata.Issue{{Path: "x", Code: "future_check"}}}, nil, false, true},
		{"empty directory", modelmetadata.Report{}, []modelmetadata.Finding{empty}, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			var in modelmetadata.DirInspection
			if err := json.Unmarshal(inspectionAnswer(t, "/models/x", 10, c.report, c.disk...), &in); err != nil {
				t.Fatal(err)
			}
			for mode, want := range map[admissionMode]bool{admitStrict: c.strict, admitForced: c.forced} {
				findings, err := admitModelDir(in, mode)
				if (err == nil) != want {
					t.Fatalf("mode %d: admitted=%v want %v (%v)", mode, err == nil, want, err)
				}
				if err != nil {
					var refusal *messages.ProductError
					if !errors.As(err, &refusal) || refusal.Code() != messages.ErrorModelDirectoryRejected {
						t.Fatalf("refusal without its code: %v", err)
					}
					if got, want := refusal.Params()["forceable"], mode == admitStrict && c.forced; got != want {
						t.Fatalf("mode %d: forceable=%v, want %v", mode, got, want)
					}
					listed, _ := refusal.Params()["findings"].([]dto.ModelDirFinding)
					if c.name == "unverified component" || c.name == "contract file missing" {
						if len(listed) == 0 || listed[len(listed)-1].Check != checkAgentUpgradeRecommended || listed[len(listed)-1].Status != proto.CheckWarn {
							t.Fatalf("missing upgrade hint: %+v", listed)
						}
						listed = listed[:len(listed)-1]
					}
					if len(listed) != len(in.Findings) {
						t.Fatalf("refusal lists %d of %d findings", len(listed), len(in.Findings))
					}
					continue
				}
				wantWarnings := 0
				if !c.strict || (mode == admitForced && c.name == "checked declarations") {
					wantWarnings = len(in.Findings)
				}
				if len(findings) != wantWarnings {
					t.Fatalf("mode %d warnings=%+v", mode, findings)
				}
				for _, f := range findings {
					if f.Status != proto.CheckWarn {
						t.Fatalf("an admitted finding is %s", f.Status)
					}
				}
			}
		})
	}
}

func TestForcedAdmissionWarnsOnlyWhenItPassesFindings(t *testing.T) {
	var logs bytes.Buffer
	h := apiHandlers{d: Deps{Log: slog.New(slog.NewJSONHandler(&logs, nil))}}
	in := modelmetadata.DirInspection{Path: "/models/custom", Report: unverifiedReport, Findings: unverifiedReport.Findings()}
	if _, err := h.admitInspectedDir("gpu-a", in, admitStrict); err == nil {
		t.Fatal("strict registration accepted an incomplete model")
	}
	complete := modelmetadata.DirInspection{Path: in.Path, Report: recognizedReport, Findings: []modelmetadata.Finding{{Check: "unknown_task"}}}
	if _, err := h.admitInspectedDir("gpu-a", complete, admitForced); err != nil {
		t.Fatal(err)
	}
	if logs.Len() != 0 {
		t.Fatalf("unexpected registration log: %s", &logs)
	}
	if _, err := h.admitInspectedDir("gpu-a", in, admitForced); err != nil {
		t.Fatal(err)
	}
	var record struct{ Level, Node, Path, Checks string }
	if err := json.Unmarshal(logs.Bytes(), &record); err != nil {
		t.Fatal(err)
	}
	if record.Level != "WARN" || record.Node != "gpu-a" || record.Path != in.Path || record.Checks != "unverified_component" {
		t.Fatalf("admission warning = %+v", record)
	}
}

// Adding a check to forceRefuses is all it takes to refuse it under force.
func TestForceRefusesWhatItsListNames(t *testing.T) {
	in := modelmetadata.DirInspection{Report: declaredMissingReport, Findings: declaredMissingReport.Findings()}
	if _, err := admitModelDir(in, admitForced); err != nil {
		t.Fatalf("an unlisted check refused: %v", err)
	}
	forceRefuses[modelmetadata.CheckDeclaredFileMissing] = true
	t.Cleanup(func() { delete(forceRefuses, modelmetadata.CheckDeclaredFileMissing) })
	if _, err := admitModelDir(in, admitForced); err == nil {
		t.Fatal("a listed check was admitted")
	}
}

func TestInspectingWithAnOlderAgentAsksForAnUpgrade(t *testing.T) {
	r := newSaveToRig(t)
	r.h.d.CallNode = func(_ context.Context, _, method string, _ any) (json.RawMessage, error) {
		return nil, proto.UnknownRPCMethod(method)
	}
	_, err := r.h.inspectModelDir(context.Background(), r.node.UUID, "/models/x", 0)
	var upgrade *messages.ProductError
	if !errors.As(err, &upgrade) || upgrade.Code() != messages.ErrorAgentUpgradeRequired {
		t.Fatalf("err=%v", err)
	}
}

func TestAdmissionOldPipelineReport(t *testing.T) {
	// Captured from the v26.13.0 parser on Qwen-Image-2.1-Turbo. Keep the
	// literal wire shape independent of this server's DirInspection type.
	const old = `{"path":"/review","size_bytes":123,"report":{"issues":[{"path":"model_index.json","code":"metadata_unreadable","detail":"sample_sigmas: component library and class must be non-empty strings"}]},"findings":[{"check":"no_model_entry"},{"check":"metadata_unreadable","path":"model_index.json","detail":"sample_sigmas: component library and class must be non-empty strings"}]}`
	for _, tc := range []struct {
		name, raw string
		upgrade   bool
	}{
		{"old pipeline", old, true},
		{"old modular", strings.ReplaceAll(old, "model_index.json", "modular_model_index.json"), true},
		{"other metadata", strings.ReplaceAll(old, "model_index.json", "config.json"), false},
		{"current pipeline", `{"checks_component_declarations":true,` + old[1:], false},
		{"missing shard", `{"report":{"entries":[{"path":".","incomplete":true}]},"findings":[{"check":"declared_file_missing","path":"part"}]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var in modelmetadata.DirInspection
			if err := json.Unmarshal([]byte(tc.raw), &in); err != nil {
				t.Fatal(err)
			}
			_, err := admitModelDir(in, admitStrict)
			findings := requireDirError(t, err, messages.ErrorModelDirectoryRejected)
			for _, original := range in.Findings {
				requireFailedFinding(t, findings, original.Check, original.Path, original.Detail)
			}
			last := findings[len(findings)-1]
			if (last.Check == checkAgentUpgradeRecommended && last.Status == proto.CheckWarn) != tc.upgrade {
				t.Errorf("upgrade=%v, got %+v", tc.upgrade, findings)
			}
			var refusal *messages.ProductError
			if !errors.As(err, &refusal) || refusal.Params()["forceable"] != true {
				t.Fatalf("lost force option: %v", err)
			}
			forced, err := admitModelDir(in, admitForced)
			if err != nil || len(forced) != len(in.Findings) {
				t.Fatalf("force changed: %+v %v", forced, err)
			}
		})
	}
}

// Each manual entry point admits through the same check: force registers a
// directory the check objects to, with its real size, and still refuses an
// empty one.
func TestEntryPointsAdmitThroughTheDirectoryCheck(t *testing.T) {
	for _, c := range []struct {
		name   string
		report modelmetadata.Report
		disk   []modelmetadata.Finding
		force  bool
		admit  bool
		// forceable is the refusal's literal wire param.
		forceable string
	}{
		{"ordinary checked declarations", checkedReport, nil, false, true, ""},
		{"forced checked declarations", checkedReport, nil, true, true, ""},
		{"ordinary unverified component", unverifiedReport, nil, false, false, `"forceable":true`},
		{"forced unverified component", unverifiedReport, nil, true, true, ""},
		{"forced empty directory", modelmetadata.Report{}, []modelmetadata.Finding{empty}, true, false, `"forceable":false`},
	} {
		for _, entrance := range []string{"local", "path", "storage"} {
			t.Run(c.name+"/"+entrance, func(t *testing.T) {
				r := newSaveToRig(t)
				r.nfsState(t, proto.StorageStateReady, true)
				calls := 0
				r.h.d.CallNode = func(_ context.Context, _, method string, params any) (json.RawMessage, error) {
					if method != proto.RPCModelInspectDir {
						t.Fatalf("unexpected call %s", method)
					}
					if _, sent := params.(map[string]any)["force"]; sent {
						t.Fatal("the registration policy was sent to the agent")
					}
					calls++
					return inspectionAnswer(t, "/models/custom", 4096, c.report, c.disk...), nil
				}
				before, _ := r.st.ListModels()
				force := ""
				if c.force {
					force = `,"force":true`
				}
				body := `{"node_uuid":"gpu-a","path":"/models/custom"` + force + `}`
				id := r.model.ID
				if entrance == "storage" {
					body, id = `{"items":[{"rel_path":"custom"`+force+`}]}`, r.nfs.ID
				}
				req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
				req = req.WithContext(chiRouteContext(req.Context(), map[string]string{"id": fmt.Sprint(id)}))
				w := httptest.NewRecorder()
				switch entrance {
				case "local":
					r.h.registerLocalModel(w, req)
				case "path":
					r.h.registerModelPath(w, req)
				case "storage":
					r.h.importStorageModels(w, req)
				}
				if calls != 1 {
					t.Fatalf("inspected %d times", calls)
				}
				refused := w.Code >= 400 || strings.Contains(w.Body.String(), `"failed":[{`)
				if refused == c.admit {
					t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
				}
				if refused {
					if !strings.Contains(w.Body.String(), `"code":"`+messages.ErrorModelDirectoryRejected+`"`) || !strings.Contains(w.Body.String(), c.forceable) {
						t.Fatalf("refusal without its code or %s: %s", c.forceable, w.Body.String())
					}
					after, _ := r.st.ListModels()
					files, _ := r.st.ModelFilesForModel(r.model.ID)
					if len(after) != len(before) || len(files) != 0 {
						t.Fatal("a refused registration wrote records")
					}
					return
				}
				if c.force != strings.Contains(w.Body.String(), `"registration_findings":[{"check":"unverified_component","status":"warn"`) {
					t.Fatalf("findings lost: %s", w.Body.String())
				}
				models, _ := r.st.ListModels()
				sized := false
				for _, m := range models {
					files, _ := r.st.ModelFilesForModel(m.ID)
					for _, f := range files {
						sized = sized || f.SizeBytes == 4096
					}
				}
				if !sized {
					t.Fatal("registration lost the directory's size")
				}
			})
		}
	}
}

// Forcing past a finding never replaces what an earlier registration
// committed about the model.
func TestForcedRegistrationKeepsExistingMetadata(t *testing.T) {
	for name, report := range map[string]modelmetadata.Report{"checked": checkedReport, "unchecked": unverifiedReport} {
		t.Run(name, func(t *testing.T) {
			testForcedMetadata(t, report)
		})
	}
}

func testForcedMetadata(t *testing.T, report modelmetadata.Report) {
	r := newSaveToRig(t)
	r.h.d.CallNode = func(_ context.Context, _ string, method string, _ any) (json.RawMessage, error) {
		if method != proto.RPCModelInspectDir {
			t.Fatalf("unexpected RPC %s", method)
		}
		return inspectionAnswer(t, "/models/custom", 4096, report), nil
	}
	old, err := r.st.UpsertModel(&store.Model{Source: "local", SourceID: "custom", Revision: "local", Name: "existing", Meta: `{"model_type":"kept"}`, Arch: "kept", WeightBytes: 123})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		w := httptest.NewRecorder()
		r.h.registerLocalModel(w, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"node_uuid":"gpu-a","path":"/models/custom","force":true}`)))
		if w.Code != http.StatusCreated {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
	}
	got, _ := r.st.GetModel(old.ID)
	files, _ := r.st.ModelFilesForModel(old.ID)
	if got.Meta != old.Meta || got.Arch != old.Arch || got.WeightBytes != old.WeightBytes || len(files) != 1 {
		t.Fatalf("metadata/identity changed: %+v %+v", got, files)
	}
}

func TestForcedRegistrationOfCompleteDirectoryRefreshesExistingMetadata(t *testing.T) {
	testForcedMetadataRefresh(t, recognizedReport, "Qwen3ForCausalLM")
}

func TestForcedRegistrationWithOnlyUnknownTaskRefreshesExistingMetadata(t *testing.T) {
	testForcedMetadataRefresh(t, modelmetadata.Report{
		Entries:   []modelmetadata.Entry{{Path: ".", Format: "dsw", Incomplete: true, DeclaredFilesPresent: true}},
		Issues:    []modelmetadata.Issue{{Path: ".", Code: "unknown_task"}},
		ConfigRaw: `{"architectures":["CustomNetwork"]}`,
	}, "CustomNetwork")
}

func testForcedMetadataRefresh(t *testing.T, report modelmetadata.Report, wantArch string) {
	t.Helper()
	for _, entrance := range []string{"local", "storage"} {
		t.Run(entrance, func(t *testing.T) {
			r := newSaveToRig(t)
			old, err := r.st.UpsertModel(&store.Model{Source: "local", SourceID: "custom", Revision: "local", Name: "custom", Meta: `{"model_type":"old"}`, Arch: "old", WeightBytes: 123})
			if err != nil {
				t.Fatal(err)
			}
			r.h.d.CallNode = func(_ context.Context, _ string, method string, params any) (json.RawMessage, error) {
				if method != proto.RPCModelInspectDir {
					t.Fatalf("unexpected RPC %s", method)
				}
				return inspectionAnswer(t, params.(map[string]any)["path"].(string), 4096, report), nil
			}
			w := httptest.NewRecorder()
			if entrance == "storage" {
				r.nfsState(t, proto.StorageStateReady, true)
				req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"items":[{"rel_path":"custom","force":true}]}`))
				req = req.WithContext(chiRouteContext(req.Context(), map[string]string{"id": fmt.Sprint(r.nfs.ID)}))
				r.h.importStorageModels(w, req)
				if w.Code != http.StatusOK {
					t.Fatalf("import: %d %s", w.Code, w.Body)
				}
				var result dto.StorageImportResult
				if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || len(result.Imported) != 1 || result.Imported[0].ModelID != old.ID {
					t.Fatalf("import response: %s (%v)", w.Body, err)
				}
			} else {
				r.h.registerLocalModel(w, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"node_uuid":"gpu-a","path":"/models/custom","force":true}`)))
				if w.Code != http.StatusCreated {
					t.Fatalf("register: %d %s", w.Code, w.Body)
				}
			}
			got, err := r.st.GetModel(old.ID)
			if err != nil || got.Meta != report.ConfigRaw || got.Arch != wantArch || got.WeightBytes != 4096 {
				t.Fatalf("refreshed model = %+v, err = %v", got, err)
			}
		})
	}
}
