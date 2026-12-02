package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// ---- the platform API: starting its own job runs ----

// platform is where the resident service reaches the platform API for its
// own instance ($GPUWORKS_PLATFORM_URL, $GPUWORKS_PLATFORM_TOKEN); url is
// empty off the platform.
type platform struct {
	url, token string
	client     *http.Client
}

// greetGroup starts n runs of the job "greet" as one run group, each on
// one idle card picked by the platform, on behalf of the user whose
// identity header (as the entry signed it) the request carried. It returns
// the group's name.
func (p platform) greetGroup(identity string, n int) (string, error) {
	client := p.client
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	group := "greet-" + time.Now().UTC().Format("20060102-150405")
	body, _ := json.Marshal(map[string]any{
		"job": "greet", "group": group,
		"gpus": map[string]any{"rule": "count", "count": 1},
	})
	for i := 0; i < n; i++ {
		req, err := http.NewRequest(http.MethodPost, p.url+"/v1/job-runs", bytes.NewReader(body))
		if err != nil {
			return "", err
		}
		req.Header.Set("Authorization", "Bearer "+p.token)
		req.Header.Set("Content-Type", "application/json")
		if identity != "" {
			req.Header.Set("X-GPUWorks-On-Behalf-Of", identity)
		}
		resp, err := client.Do(req)
		if err != nil {
			return "", err
		}
		answer, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		if resp.StatusCode != http.StatusCreated {
			// The platform answers a stable code, e.g. APP_JOB_CARDS_SHORT
			// when no idle card is left for this greeting.
			return "", fmt.Errorf("greeting %d of %d: %s %s", i+1, n, resp.Status, answer)
		}
	}
	return group, nil
}

// ---- the result file ----

// writeResultFile writes the platform's result file for the run, when the
// platform asks for one ($GPUWORKS_RESULT_FILE): the verdict, the steps
// done as the headline, and one check of the node. The exit code stays
// the run's verdict; this is what the console shows beside it.
func writeResultFile(getenv func(string) string, r result, passed bool) {
	path := getenv("GPUWORKS_RESULT_FILE")
	if path == "" {
		return
	}
	verdict, status := "pass", "pass"
	if !passed {
		verdict, status = "fail", "fail"
	}
	file := map[string]any{
		"schema": 1, "verdict": verdict,
		"headline": map[string]any{"label": map[string]string{"en": "Greetings", "zh": "问候次数"}, "value": r.Done},
		"checks": []map[string]any{{"id": "greet", "status": status, "entity": map[string]string{"kind": "node"},
			"metrics": []map[string]any{{"name": "steps", "value": r.Done}}}},
	}
	b, _ := json.Marshal(file)
	// Whole or not at all: a temporary file, then a rename.
	tmp := filepath.Join(filepath.Dir(path), ".result.tmp")
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "writing the result file:", err)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		fmt.Fprintln(os.Stderr, "writing the result file:", err)
	}
}
