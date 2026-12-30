package api

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"

	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestBenchmarkReportDownloadAPI(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, "benchmark_report_api"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	run, err := st.InTenant(store.DefaultTenantID).CreateBenchmarkRun(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), &store.BenchmarkRun{
		Name: "Agentic 80K", State: "done", Mode: "grid", Model: "glm-5.2",
		Dataset: `{"kind":"agentic","turns":13,"mean_input_tokens":79998,"output_tokens":220,"design_prefix_reuse_rate":0.92,"workload_fingerprint":"agentic-80k-v1-test"}`,
		Search:  `{"sessions_per_point":{"4":8}}`, TargetSnapshot: `{"engine":"sglang","env":{"API_KEY":"secret"}}`, Warnings: `["BENCHMARK_AGENTIC_LENGTH_DRIFT"]`,
	}, store.BenchmarkConflictStart)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.InTenant(store.DefaultTenantID).UpsertBenchmarkPoint(&store.BenchmarkPoint{RunID: run.ID, Seq: 1, State: "done", Concurrency: 4, Success: 104, ActualISL: 80001, ActualOSL: 220, OutputTput: 400, TotalTput: 500, RequestTput: 3, P50TTFT: 20, P99TTFT: 40, P50TPOT: 4, P99TPOT: 7, LongTail: `{"KVHitRate":0.91,"CacheReportCoverage":1,"PeakInputTokens":85800}`}); err != nil {
		t.Fatal(err)
	}
	signer, _ := auth.NewTokenSigner("benchmark-report-api", time.Hour)
	token, _ := managementSessionTestToken(t, st, signer, auth.Claims{UserID: 1, Username: "admin", Role: "admin"})
	handler := Router(Deps{Store: st, Bus: bus.New(), AuthSigner: signer})
	basePath := "/api/v1/benchmarks/" + strconv.FormatUint(uint64(run.ID), 10)
	path := basePath + "/report"

	unauthorized := httptest.NewRecorder()
	handler.ServeHTTP(unauthorized, httptest.NewRequest(http.MethodGet, path+"?format=csv", nil))
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized status=%d body=%s", unauthorized.Code, unauthorized.Body.String())
	}

	for _, tc := range []struct {
		format, contentType, extension, contains string
	}{
		{"markdown", "text/markdown", ".md", "actual_peak_isl"},
		{"csv", "text/csv", ".csv", "interactivity_tok_s_user"},
		{"html", "text/html", ".html", "<svg"},
	} {
		req := httptest.NewRequest(http.MethodGet, path+"?format="+tc.format, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), tc.contentType) || !strings.Contains(rec.Header().Get("Content-Disposition"), tc.extension) || !strings.Contains(rec.Body.String(), tc.contains) {
			t.Fatalf("format=%s status=%d headers=%v body=%s", tc.format, rec.Code, rec.Header(), rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "secret") {
			t.Fatalf("format=%s leaked sensitive environment value", tc.format)
		}
		if tc.format != "csv" && !strings.Contains(rec.Body.String(), "http://example.com/evaluations/"+strconv.FormatUint(uint64(run.ID), 10)) {
			t.Fatalf("format=%s is missing the evaluation link: %s", tc.format, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "BENCHMARK_AGENTIC_LENGTH_DRIFT") {
			t.Fatalf("format=%s retained a legacy warning below the current threshold", tc.format)
		}
	}

	// The report reads the run's admission and states the observed wait.
	stored, err := st.GetBenchmarkRun(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DB().Model(&store.BenchmarkRun{}).Where("id = ?", run.ID).Update("admitted_at", stored.CreatedAt.Add(2*time.Second)).Error; err != nil {
		t.Fatal(err)
	}
	waitReq := httptest.NewRequest(http.MethodGet, path+"?format=markdown", nil)
	waitReq.Header.Set("Authorization", "Bearer "+token)
	waitRec := httptest.NewRecorder()
	handler.ServeHTTP(waitRec, waitReq)
	if waitRec.Code != http.StatusOK || !strings.Contains(waitRec.Body.String(), "| Queue wait | 2.000 s (observed;") {
		t.Fatalf("report without the observed queue wait: status=%d body=%s", waitRec.Code, waitRec.Body.String())
	}

	detailReq := httptest.NewRequest(http.MethodGet, basePath, nil)
	detailReq.Header.Set("Authorization", "Bearer "+token)
	detailRec := httptest.NewRecorder()
	handler.ServeHTTP(detailRec, detailReq)
	if detailRec.Code != http.StatusOK || strings.Contains(detailRec.Body.String(), "BENCHMARK_AGENTIC_LENGTH_DRIFT") {
		t.Fatalf("detail retained a legacy warning below the current threshold: status=%d body=%s", detailRec.Code, detailRec.Body.String())
	}

	req := httptest.NewRequest(http.MethodGet, path+"?format=pdf", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid format status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestBenchmarkWarmupFailureReportWithoutPoints(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, "benchmark_report_warmup_failure"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	run, err := st.InTenant(store.DefaultTenantID).CreateBenchmarkRun(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), &store.BenchmarkRun{Name: "warmup-only failure", LoadOrigin: "server", Model: "m", Dataset: `{"kind":"random"}`, Search: `{"warmup_requests":1}`}, store.BenchmarkConflictStart)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.ApplyBenchmarkStatus(0, proto.BenchmarkStatus{ID: run.ID, State: "failed", Message: "warmup recovery exhausted: engine restarting", StopReason: proto.BenchmarkStopFatal, Warmup: json.RawMessage(`[{"version":1,"point_seq":0,"session_id":"warmup-1","attempt":2,"http_status":503,"error_stage":"http","error_text":"engine restarting"}]`)}); err != nil {
		t.Fatal(err)
	}
	signer, _ := auth.NewTokenSigner("warmup-report-api", time.Hour)
	token, _ := managementSessionTestToken(t, st, signer, auth.Claims{UserID: 1, Username: "admin", Role: "admin"})
	handler := Router(Deps{Store: st, Bus: bus.New(), AuthSigner: signer})
	for _, format := range []string{"markdown", "html", "csv"} {
		request := httptest.NewRequest(http.MethodGet, "/api/v1/benchmarks/"+strconv.Itoa(int(run.ID))+"/report?format="+format, nil)
		request.Header.Set("Authorization", "Bearer "+token)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != 200 || !strings.Contains(response.Body.String(), "engine restarting") || !strings.Contains(response.Body.String(), "warmup-1") {
			t.Fatalf("%s report missing real failure evidence: %d %s", format, response.Code, response.Body.String())
		}
	}
}

func TestWarmupEscapedErrorIsSafeInPersistedAPIAndExports(t *testing.T) {
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		_, _ = w.Write([]byte(`{"error":{"message":"engine failed https:\/\/api-user:api-password@host.test\/?access_token=API_QUERY_SECRET"}}`))
	}))
	defer fixture.Close()
	st, err := store.Open(memdb.DSN(t, "benchmark_warmup_safe_api"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	tokenizerPath := filepath.Join(t.TempDir(), "tokenizer.json")
	if err := os.WriteFile(tokenizerPath, []byte(`{"model":{"vocab":{"a":0,"b":1}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	run, err := st.InTenant(store.DefaultTenantID).CreateBenchmarkRun(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), &store.BenchmarkRun{Name: "safe warmup", LoadOrigin: "server", Model: "m", BaseURL: fixture.URL, TokenizerRef: tokenizerPath, Dataset: `{"kind":"random"}`, Search: `{"concurrency":1,"warmup_requests":1,"isl":[8],"osl":[1]}`}, store.BenchmarkConflictStart)
	if err != nil {
		t.Fatal(err)
	}
	handlers := &apiHandlers{d: Deps{Store: st, Outside: OutsideSources{AllowPrivateHosts: []string{"127.0.0.1"}}}}
	handlers.runServerBenchmark(context.Background(), run)
	persisted, err := st.GetBenchmarkRun(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if persisted.State != "failed" || !strings.Contains(persisted.Error, "HTTP 400, stage http: engine failed") {
		t.Fatalf("safe failure lost diagnostic: %s", persisted.Error)
	}
	texts := []string{persisted.Error, persisted.Progress}
	signer, _ := auth.NewTokenSigner("warmup-safe-api", time.Hour)
	token, _ := managementSessionTestToken(t, st, signer, auth.Claims{UserID: 1, Username: "admin", Role: "admin"})
	handler := Router(Deps{Store: st, Bus: bus.New(), AuthSigner: signer})
	for _, suffix := range []string{"", "/report?format=markdown", "/report?format=html", "/report?format=csv"} {
		request := httptest.NewRequest(http.MethodGet, "/api/v1/benchmarks/"+strconv.Itoa(int(run.ID))+suffix, nil)
		request.Header.Set("Authorization", "Bearer "+token)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != 200 {
			t.Fatalf("%s returned %d", suffix, response.Code)
		}
		texts = append(texts, response.Body.String())
	}
	for _, text := range texts {
		for _, secret := range []string{"api-user", "api-password", "API_QUERY_SECRET"} {
			if strings.Contains(text, secret) {
				t.Fatal("decoded warmup diagnostic leaked across persistence/API/export")
			}
		}
	}
}

// Exported benchmark reports redact every value of a multi-value credential
// flag (--api-key K1 K2) and prefixed credential flags (--hf-token) for every
// caller, including administrators and write-scope tokens. Callers who may not
// edit deployments also have non-credential-named environment values hidden.
func TestBenchmarkReportRedactsMultiValueAndPrefixedFlagsForAllCallers(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	run, err := rig.st.InTenant(store.DefaultTenantID).CreateBenchmarkRun(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), &store.BenchmarkRun{
		Name: "multi-key report", TargetKind: "instance", Model: "m", LoadOrigin: "server", State: "done",
		TargetSnapshot: `{"engine":"vllm","entrypoint":["vllm"],"argv":["serve","/model","--foo","--api-key","CANARY_KEY1_R2_9a7","CANARY_KEY2_R2_9a7","--hf-token","CANARY_HF_R2_9a7","--port","8123"],"env":{"HF_TOKEN":"CANARY_ENV_R2_9a7","MY_CRED":"CANARY_NONSEC_R2_9a7"}}`,
	}, store.BenchmarkConflictStart)
	if err != nil {
		t.Fatal(err)
	}
	if err := rig.st.InTenant(store.DefaultTenantID).UpsertBenchmarkPoint(&store.BenchmarkPoint{
		RunID: run.ID, Seq: 1, State: "done", Concurrency: 1, Success: 4, ActualISL: 128, ActualOSL: 32, OutputTput: 50, TotalTput: 70, RequestTput: 1,
	}); err != nil {
		t.Fatal(err)
	}
	secrets := []string{"CANARY_KEY1_R2_9a7", "CANARY_KEY2_R2_9a7", "CANARY_HF_R2_9a7", "CANARY_ENV_R2_9a7"}
	for _, caller := range launchCallers(rig) {
		for _, format := range []string{"md", "html", "csv"} {
			rec := rig.do(caller.bearer, http.MethodGet, fmt.Sprintf("/api/v1/benchmarks/%d/report?format=%s", run.ID, format), "")
			body := rec.Body.String()
			if rec.Code != http.StatusOK {
				t.Fatalf("%s %s report = %d %s", caller.name, format, rec.Code, body)
			}
			if !strings.Contains(body, "8123") || !strings.Contains(body, "--foo") {
				t.Errorf("%s %s report lost benign launch args:\n%s", caller.name, format, body)
			}
			for _, secret := range secrets {
				if strings.Contains(body, secret) {
					t.Errorf("%s %s report leaked %s", caller.name, format, secret)
				}
			}
			if !caller.edits && strings.Contains(body, "CANARY_NONSEC_R2_9a7") {
				t.Errorf("%s %s report leaked non-credential env value", caller.name, format)
			}
			if format == "csv" {
				records, err := csv.NewReader(strings.NewReader(body)).ReadAll()
				if err != nil || len(records) < 2 {
					t.Fatalf("%s csv parse err=%v rows=%d", caller.name, err, len(records))
				}
				ctxCol := -1
				for i, h := range records[0] {
					if h == "report_context_json" {
						ctxCol = i
						break
					}
				}
				if ctxCol < 0 {
					t.Fatalf("%s csv missing report_context_json column", caller.name)
				}
				var ctx struct {
					TargetSnapshot struct {
						Argv []string `json:"argv"`
					} `json:"target_snapshot"`
				}
				if err := json.Unmarshal([]byte(records[1][ctxCol]), &ctx); err != nil {
					t.Fatalf("%s csv report_context_json invalid: %v", caller.name, err)
				}
				if len(ctx.TargetSnapshot.Argv) != 10 {
					t.Fatalf("%s csv argv = %q", caller.name, ctx.TargetSnapshot.Argv)
				}
			}
		}
	}
}

func TestBenchmarkReportRedactsAllCanariesForBothAdminAndReadOnly(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	snapshot, err := json.Marshal(map[string]any{
		"target_kind": "instance",
		"engine":      "vllm",
		"base_url":    "https://ghp_SECRET123456@github.com/org/repo?token=QUERY_SECRET",
		"entrypoint":  []string{"vllm", "--api-key", "E1", "E2"},
		"argv": []string{
			"serve", "/model",
			"--api-key", "K1", "K2",
			"--hf-token", "hf_secret",
			"--extra", "sk-canary1234567890abcdef",
			"--hdr", "Bearer bearer_tok_123",
			"--port", "8123",
		},
		"docker_args": []string{
			"-e", "HTTP_PROXY=http://u:dock_pass@host:8080",
			"-e", "AUTHORIZATION=Bearer dock_tok",
		},
		"env": map[string]string{
			"HTTP_PROXY":      "http://u:env_pass@host:8080",
			"AUTHORIZATION":   "Bearer env_tok",
			"PRIVATE_KEY_PEM": "pem_secret",
			"OTHER":           "sk-canary1234567890abcdef",
			"PLAIN":           "plain_nonsec_val",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	run, err := rig.st.InTenant(store.DefaultTenantID).CreateBenchmarkRun(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), &store.BenchmarkRun{
		Name: "canary report", TargetKind: "instance", Model: "m", LoadOrigin: "server", State: "done",
		TargetSnapshot: string(snapshot),
	}, store.BenchmarkConflictStart)
	if err != nil {
		t.Fatal(err)
	}
	if err := rig.st.InTenant(store.DefaultTenantID).UpsertBenchmarkPoint(&store.BenchmarkPoint{
		RunID: run.ID, Seq: 1, State: "done", Concurrency: 1, Success: 4, ActualISL: 128, ActualOSL: 32, OutputTput: 50, TotalTput: 70, RequestTput: 1,
	}); err != nil {
		t.Fatal(err)
	}
	secrets := []string{
		"ghp_SECRET123456", "QUERY_SECRET", "E1", "E2", "K1", "K2",
		"hf_secret", "sk-canary1234567890abcdef", "bearer_tok_123",
		"dock_pass", "dock_tok", "env_pass", "env_tok", "pem_secret",
	}
	for _, caller := range launchCallers(rig) {
		for _, format := range []string{"md", "html", "csv"} {
			rec := rig.do(caller.bearer, http.MethodGet, fmt.Sprintf("/api/v1/benchmarks/%d/report?format=%s", run.ID, format), "")
			body := rec.Body.String()
			if rec.Code != http.StatusOK {
				t.Fatalf("%s %s report = %d %s", caller.name, format, rec.Code, body)
			}
			for _, secret := range secrets {
				if strings.Contains(body, secret) {
					t.Errorf("%s %s report leaked %q", caller.name, format, secret)
				}
			}
			if !caller.edits && strings.Contains(body, "plain_nonsec_val") {
				t.Errorf("%s %s report leaked non-secret env value to read-only caller", caller.name, format)
			}
			if caller.edits && format == "csv" && !strings.Contains(body, "plain_nonsec_val") {
				t.Errorf("%s %s report lost non-secret env value for editor caller", caller.name, format)
			}
			if !strings.Contains(body, "8123") {
				t.Errorf("%s %s report lost benign port 8123", caller.name, format)
			}
		}
	}
}
