// Command gpuworks-llama-omni wraps OpenBMB's llama-omni-server for GPUWorks
// Apple Silicon deployments, exposing OpenAI-compatible /health, /v1/models,
// /v1/chat/completions (text + image + audio + video), and /v1/realtime
// (full-duplex voice/video with barge-in).
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

type omniBridge struct {
	servedModel string
	backendAddr string
	ready       atomic.Bool
	sessionSem  sync.Mutex
}

func (b *omniBridge) isReady() bool        { return b.ready.Load() }
func (b *omniBridge) backendWSURL() string { return "ws://" + b.backendAddr + "/backend" }
func (b *omniBridge) backendHTTP(path string) string {
	return "http://" + b.backendAddr + path
}

func (b *omniBridge) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", b.handleHealth)
	mux.HandleFunc("/healthz", b.handleHealth)
	mux.HandleFunc("/v1/models", b.handleModels)
	mux.HandleFunc("/v1/chat/completions", b.handleChatCompletions)
	mux.HandleFunc("/v1/realtime", b.handleRealtime)
	return mux
}

func (b *omniBridge) handleHealth(w http.ResponseWriter, _ *http.Request) {
	if !b.isReady() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "loading"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "engine": "llama-omni"})
}

func (b *omniBridge) handleModels(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"object": "list",
		"data": []map[string]any{{
			"id":       b.servedModel,
			"object":   "model",
			"created":  time.Now().Unix(),
			"owned_by": "openbmb",
		}},
	})
}

func main() {
	var (
		host         = flag.String("host", "127.0.0.1", "HTTP/WS listen host")
		port         = flag.Int("port", 8000, "HTTP/WS listen port")
		servedModel  = flag.String("served-model-name", "MiniCPM-o-5_5", "Served model ID")
		modelPath    = flag.String("model", "", "Path to primary LLM GGUF file")
		visionDir    = flag.String("vision-dir", "", "Optional directory containing vision GGUF")
		audioDir     = flag.String("audio-dir", "", "Optional directory containing audio GGUF")
		ttsDir       = flag.String("tts-dir", "", "Optional directory containing TTS + projector GGUFs")
		token2wavDir = flag.String("token2wav-dir", "", "Optional directory containing token2wav GGUFs")
		backendBin   = flag.String("backend-bin", "", "Path to llama-omni-server binary (defaults to sibling)")
		backendPort  = flag.Int("backend-port", 0, "Internal port for llama-omni-server (0 = auto)")
		prewarm      = flag.Bool("prewarm", true, "Preload all omni weights via /v1/stream/omni_init before /health returns 200")
		visionBE     = flag.String("vision-backend", "metal", "Vision backend for omni_init (metal|coreml)")
	)
	flag.Parse()
	extraArgs := flag.Args()

	if *modelPath == "" {
		log.Fatal("--model is required")
	}

	effectiveModel, cleanupDir, err := prepareModelLayout(*modelPath, *visionDir, *audioDir, *ttsDir, *token2wavDir)
	if err != nil {
		log.Fatalf("prepare model layout: %v", err)
	}
	if cleanupDir != "" {
		defer os.RemoveAll(cleanupDir)
	}

	bin := *backendBin
	if bin == "" {
		exe, err := os.Executable()
		if err != nil {
			log.Fatalf("resolve executable: %v", err)
		}
		bin = filepath.Join(filepath.Dir(exe), "llama-omni-server")
	}

	bPort := *backendPort
	if bPort == 0 {
		p, err := pickFreePort()
		if err != nil {
			log.Fatalf("pick backend port: %v", err)
		}
		bPort = p
	}
	backendAddr := fmt.Sprintf("127.0.0.1:%d", bPort)

	cmdArgs := append([]string{
		"-m", effectiveModel,
		"--host", "127.0.0.1",
		"--port", fmt.Sprintf("%d", bPort),
	}, extraArgs...)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cmd := exec.CommandContext(ctx, bin, cmdArgs...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		log.Fatalf("start llama-omni-server: %v", err)
	}
	cmdDone := make(chan error, 1)
	go func() { cmdDone <- cmd.Wait() }()

	bridge := &omniBridge{
		servedModel: *servedModel,
		backendAddr: backendAddr,
	}

	srv := &http.Server{
		Addr:              fmt.Sprintf("%s:%d", *host, *port),
		Handler:           bridge.routes(),
		ReadHeaderTimeout: 30 * time.Second,
	}
	go func() {
		log.Printf("gpuworks-llama-omni listening on %s (backend=%s, model=%s)", srv.Addr, backendAddr, *servedModel)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("http listen: %v", err)
		}
	}()

	// Wait for backend HTTP liveness and optionally preload weights via omni_init.
	go func() {
		if err := bridge.waitAndPrewarm(ctx, *prewarm, *visionBE); err != nil {
			log.Printf("backend prewarm failed: %v", err)
			stop()
			return
		}
		bridge.ready.Store(true)
		log.Printf("gpuworks-llama-omni ready (all omni weights loaded)")
	}()

	select {
	case <-ctx.Done():
	case err := <-cmdDone:
		log.Printf("llama-omni-server exited: %v", err)
	}

	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_ = srv.Shutdown(shutCtx)
	cancel()
	if cmd.Process != nil {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-cmdDone:
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
		}
	}
}

func (b *omniBridge) waitAndPrewarm(ctx context.Context, prewarm bool, visionBE string) error {
	client := &http.Client{Timeout: 5 * time.Second}
	deadline := time.Now().Add(5 * time.Minute)
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		resp, err := client.Get(b.backendHTTP("/health"))
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				break
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for llama-omni-server /health")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	if !prewarm {
		return nil
	}
	outDir, err := os.MkdirTemp("", "gpuworks-omni-out-*")
	if err != nil {
		return err
	}
	payload, _ := json.Marshal(map[string]any{
		"media_type":               2,
		"duplex_mode":              true,
		"use_tts":                  true,
		"fc_mode":                  false,
		"vision_backend":           visionBE,
		"vision_coreml_model_path": "",
		"output_dir":               outDir,
	})
	initClient := &http.Client{Timeout: 10 * time.Minute}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.backendHTTP("/v1/stream/omni_init"), bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := initClient.Do(req)
	if err != nil {
		return fmt.Errorf("POST /v1/stream/omni_init: %w", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("omni_init HTTP %d: %s", resp.StatusCode, string(body))
	}
	return nil
}

// prepareModelLayout ensures vision/, audio/, tts/, token2wav-gguf/ sit beside
// the primary GGUF file (creating a symlink-only staging directory when GPUWorks
// mounts auxiliary components separately).
func prepareModelLayout(modelPath, visionDir, audioDir, ttsDir, t2wDir string) (string, string, error) {
	if visionDir == "" && audioDir == "" && ttsDir == "" && t2wDir == "" {
		return modelPath, "", nil
	}
	stage, err := os.MkdirTemp("", "gpuworks-omni-model-*")
	if err != nil {
		return "", "", err
	}
	absModel, err := filepath.Abs(modelPath)
	if err != nil {
		os.RemoveAll(stage)
		return "", "", err
	}
	stagedModel := filepath.Join(stage, filepath.Base(absModel))
	if err := os.Symlink(absModel, stagedModel); err != nil {
		os.RemoveAll(stage)
		return "", "", err
	}
	linkDir := func(src, name string) error {
		if src == "" {
			return nil
		}
		// GPUWorks subfolder mounts may place the subfolder inside mount_path
		// (e.g. /models/vision/vision). Prefer nested match if present.
		candidate := src
		if fi, err := os.Stat(filepath.Join(src, name)); err == nil && fi.IsDir() {
			candidate = filepath.Join(src, name)
		}
		abs, err := filepath.Abs(candidate)
		if err != nil {
			return err
		}
		return os.Symlink(abs, filepath.Join(stage, name))
	}
	for _, pair := range [][2]string{
		{visionDir, "vision"},
		{audioDir, "audio"},
		{ttsDir, "tts"},
		{t2wDir, "token2wav-gguf"},
	} {
		if err := linkDir(pair[0], pair[1]); err != nil {
			os.RemoveAll(stage)
			return "", "", err
		}
	}
	return stagedModel, stage, nil
}

func pickFreePort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func newID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return prefix + "_" + hex.EncodeToString(b[:])
}

func stripDataURL(s string) string {
	if idx := strings.Index(s, ","); idx >= 0 && strings.Contains(s[:idx], "base64") {
		return s[idx+1:]
	}
	return s
}

func asInt(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	default:
		return 0, false
	}
}
