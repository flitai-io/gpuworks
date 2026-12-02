// Command fake-app stands in for an app's resident service in the apps L3
// cases (test/l3/docker_apps_*_test.go). The cases build it statically into a
// scratch image and run that as an app container, so what they exercise is
// what the platform gives a real app: the web port on the node's loopback
// (probed and, through the server, proxied), the environment (gateway URL and
// key, DOCKER_HOST, the proxy and time zone settings), the bound data
// directories and the restricted Docker API endpoint.
//
// It serves its control routes below an optional --base path, the way an app
// that works under a path entry does, and every answer that reports an upstream's reply is
// itself a 200 carrying {status, body}, so a case reads exactly what the
// platform said.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func main() {
	host := flag.String("host", "127.0.0.1", "address to listen on")
	port := flag.String("port", "", "port to listen on")
	base := flag.String("base", "", "path the app is served below (no trailing slash)")
	data := flag.String("data", "", "directory to write a marker file into at start")
	healthStatus := flag.Int("health-status", http.StatusOK, "status the health route answers (an app whose health path wants an identity answers 401)")
	flag.Parse()
	if *port == "" {
		log.Fatal("usage: fake-app --port P [--host H] [--base /path] [--data DIR]")
	}
	if *data != "" {
		// A bound storage directory: writing into it proves it is bound
		// and writable.
		marker := filepath.Join(*data, "fake-app.marker")
		if err := os.WriteFile(marker, []byte(os.Getenv("FAKE_APP_MARK")+"\n"), 0o644); err != nil {
			log.Fatalf("marker: %v", err)
		}
	}
	prefix := strings.TrimRight(*base, "/")
	mux := http.NewServeMux()
	// Control routes live below the base path; anything else is the page.
	handle := func(route string, fn http.HandlerFunc) { mux.HandleFunc(prefix+route, fn) }
	handle("/health", func(w http.ResponseWriter, _ *http.Request) {
		if *healthStatus != http.StatusOK {
			log.Printf("health check answered %d", *healthStatus)
		}
		w.WriteHeader(*healthStatus)
		_, _ = io.WriteString(w, "ok")
	})
	handle("/env", func(w http.ResponseWriter, _ *http.Request) {
		out := map[string]string{}
		for _, kv := range os.Environ() {
			k, v, _ := strings.Cut(kv, "=")
			out[k] = v
		}
		writeJSON(w, out)
	})
	handle("/write", writeProbe)
	handle("/read", func(w http.ResponseWriter, r *http.Request) {
		raw, err := os.ReadFile(r.URL.Query().Get("path"))
		if err != nil {
			writeJSON(w, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, map[string]any{"status": 200, "body": string(raw)})
	})
	handle("/exit", func(w http.ResponseWriter, r *http.Request) {
		code, _ := strconv.Atoi(r.URL.Query().Get("code"))
		_, _ = io.WriteString(w, "exiting")
		go func() {
			time.Sleep(100 * time.Millisecond)
			os.Exit(code)
		}()
	})
	handle("/gateway/get", gatewayGet)
	handle("/docker/ping", func(w http.ResponseWriter, _ *http.Request) { docker(w, http.MethodGet, "/_ping", nil) })
	handle("/docker/privileged", func(w http.ResponseWriter, r *http.Request) {
		docker(w, http.MethodPost, "/containers/create", map[string]any{"Image": r.URL.Query().Get("image"), "HostConfig": map[string]any{"Privileged": true}})
	})
	handle("/docker/run", dockerRun)
	handle("/docker/get", func(w http.ResponseWriter, r *http.Request) {
		docker(w, http.MethodGet, r.URL.Query().Get("path"), nil)
	})
	handle("/docker/delete", func(w http.ResponseWriter, r *http.Request) {
		docker(w, http.MethodDelete, r.URL.Query().Get("path"), nil)
	})
	mux.HandleFunc("/", page)

	addr := net.JoinHostPort(*host, *port)
	log.Printf("fake-app listening on %s (base %q)", addr, prefix)
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	log.Fatal(srv.ListenAndServe())
}

// page answers anything else with a page that echoes what reached the app,
// and sets cookies and a framing denial for an entry to filter.
func page(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: "app_session", Value: "fake-app", Path: "/"})
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprintf(w, "<html><body>fake-app page path=%s cookies=[%s] identity=[%s]</body></html>",
		path.Clean("/"+r.URL.Path), r.Header.Get("Cookie"), r.Header.Get("X-GPUWorks-Identity"))
}

// writeProbe tries to create a file in ?dir= and reports whether it could:
// a read-only bind refuses it.
func writeProbe(w http.ResponseWriter, r *http.Request) {
	name := filepath.Join(r.URL.Query().Get("dir"), "write-probe")
	err := os.WriteFile(name, []byte("probe"), 0o644)
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	_ = os.Remove(name)
	writeJSON(w, map[string]any{"ok": true})
}

// gatewayGet requests ?path= of the gateway the platform injected
// (OPENAI_BASE_URL) with the injected key unless ?key= overrides it.
func gatewayGet(w http.ResponseWriter, r *http.Request) {
	key := os.Getenv("OPENAI_API_KEY")
	if override, ok := r.URL.Query()["key"]; ok {
		key = override[0]
	}
	target := strings.TrimRight(os.Getenv("OPENAI_BASE_URL"), "/") + r.URL.Query().Get("path")
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, target, nil)
	if err != nil {
		writeJSON(w, map[string]any{"error": err.Error()})
		return
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := (&http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}}).Do(req)
	relay(w, resp, err, "")
}

func dockerClient() *http.Client {
	sock := strings.TrimPrefix(os.Getenv("DOCKER_HOST"), "unix://")
	return &http.Client{Timeout: 60 * time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", sock)
	}}}
}

func docker(w http.ResponseWriter, method, path string, body any) {
	if os.Getenv("DOCKER_HOST") == "" {
		writeJSON(w, map[string]any{"error": "DOCKER_HOST is not set"})
		return
	}
	var rd io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rd = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, "http://docker"+path, rd)
	if rd != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := dockerClient().Do(req)
	relay(w, resp, err, "")
}

// dockerRun creates and starts a long-running sandbox container, as an
// evaluation's code sandbox does.
func dockerRun(w http.ResponseWriter, r *http.Request) {
	raw, _ := json.Marshal(map[string]any{"Image": r.URL.Query().Get("image"), "Cmd": []string{"sleep", "3600"}})
	resp, err := dockerClient().Post("http://docker/containers/create", "application/json", bytes.NewReader(raw))
	if err != nil {
		writeJSON(w, map[string]any{"error": err.Error()})
		return
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		writeJSON(w, map[string]any{"status": resp.StatusCode, "body": string(body)})
		return
	}
	var created struct{ Id string }
	_ = json.Unmarshal(body, &created)
	start, _ := http.NewRequest(http.MethodPost, "http://docker/containers/"+created.Id+"/start", nil)
	resp, err = dockerClient().Do(start)
	relay(w, resp, err, created.Id)
}

// relay reports an upstream's answer as {status, body[, id]}.
func relay(w http.ResponseWriter, resp *http.Response, err error, id string) {
	if err != nil {
		writeJSON(w, map[string]any{"error": err.Error()})
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	writeJSON(w, map[string]any{"status": resp.StatusCode, "body": string(body), "id": id})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
