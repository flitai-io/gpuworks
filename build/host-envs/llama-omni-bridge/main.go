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

	semOnce    sync.Once
	sessionSem chan struct{}
}

func newOmniBridge(servedModel, backendAddr string) *omniBridge {
	return &omniBridge{
		servedModel: servedModel,
		backendAddr: backendAddr,
		sessionSem:  make(chan struct{}, 1),
	}
}

func (b *omniBridge) sem() chan struct{} {
	b.semOnce.Do(func() {
		if b.sessionSem == nil {
			b.sessionSem = make(chan struct{}, 1)
		}
	})
	return b.sessionSem
}

func (b *omniBridge) acquireSession(ctx context.Context) bool {
	select {
	case b.sem() <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

func (b *omniBridge) tryAcquireSession() bool {
	select {
	case b.sem() <- struct{}{}:
		return true
	default:
		return false
	}
}

func (b *omniBridge) releaseSession() {
	<-b.sem()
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
	mux.HandleFunc("/v1/info", b.handleInfo)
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
	os.Exit(run())
}

func run() int {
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
		log.Print("--model is required")
		return 1
	}

	effectiveModel, cleanupDir, err := prepareModelLayout(*modelPath, *visionDir, *audioDir, *ttsDir, *token2wavDir)
	if err != nil {
		log.Printf("prepare model layout: %v", err)
		return 1
	}
	if cleanupDir != "" {
		defer os.RemoveAll(cleanupDir)
	}

	bin := *backendBin
	if bin == "" {
		exe, err := os.Executable()
		if err != nil {
			log.Printf("resolve executable: %v", err)
			return 1
		}
		bin = filepath.Join(filepath.Dir(exe), "llama-omni-server")
	}

	bPort := *backendPort
	if bPort == 0 {
		p, err := pickFreePort()
		if err != nil {
			log.Printf("pick backend port: %v", err)
			return 1
		}
		bPort = p
	}
	backendAddr := fmt.Sprintf("127.0.0.1:%d", bPort)

	bridge := newOmniBridge(*servedModel, backendAddr)
	listenAddr := fmt.Sprintf("%s:%d", *host, *port)
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		log.Printf("http listen %s: %v", listenAddr, err)
		return 1
	}

	cmdArgs := append([]string{
		"-m", effectiveModel,
		"--host", "127.0.0.1",
		"--port", fmt.Sprintf("%d", bPort),
	}, extraArgs...)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// Use plain exec.Command (not CommandContext) so SIGTERM drains HTTP first
	// and gives llama-omni-server a clean SIGTERM grace window before SIGKILL.
	cmd := exec.Command(bin, cmdArgs...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		_ = ln.Close()
		log.Printf("start llama-omni-server: %v", err)
		return 1
	}

	var cmdWaitErr error
	cmdDone := make(chan struct{})
	go func() {
		cmdWaitErr = cmd.Wait()
		close(cmdDone)
	}()

	srv := &http.Server{
		Addr:              listenAddr,
		Handler:           bridge.routes(),
		ReadHeaderTimeout: 30 * time.Second,
	}
	srvErrCh := make(chan error, 1)
	go func() {
		log.Printf("gpuworks-llama-omni listening on %s (backend=%s, model=%s)", listenAddr, backendAddr, *servedModel)
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			srvErrCh <- err
		}
	}()

	var (
		outDirMu sync.Mutex
		outDir   string
	)
	prewarmErrCh := make(chan error, 1)
	go func() {
		dir, err := bridge.waitAndPrewarm(ctx, *prewarm, *visionBE)
		if dir != "" {
			outDirMu.Lock()
			outDir = dir
			outDirMu.Unlock()
		}
		if err != nil {
			prewarmErrCh <- err
			return
		}
		bridge.ready.Store(true)
		log.Printf("gpuworks-llama-omni ready (all omni weights loaded)")
	}()

	exitCode := 0
	select {
	case <-ctx.Done():
	case err := <-srvErrCh:
		log.Printf("http serve error: %v", err)
		exitCode = 1
	case err := <-prewarmErrCh:
		if ctx.Err() == nil {
			log.Printf("backend prewarm failed: %v", err)
			exitCode = 1
		}
	case <-cmdDone:
		log.Printf("llama-omni-server exited: %v", cmdWaitErr)
		exitCode = 1
	}
	stop()

	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_ = srv.Shutdown(shutCtx)
	cancel()

	select {
	case <-cmdDone:
	default:
		if cmd.Process != nil {
			_ = cmd.Process.Signal(syscall.SIGTERM)
			select {
			case <-cmdDone:
			case <-time.After(5 * time.Second):
				_ = cmd.Process.Kill()
				<-cmdDone
			}
		}
	}

	outDirMu.Lock()
	dirToClean := outDir
	outDirMu.Unlock()
	if dirToClean != "" {
		_ = os.RemoveAll(dirToClean)
	}
	return exitCode
}

func (b *omniBridge) waitAndPrewarm(ctx context.Context, prewarm bool, visionBE string) (string, error) {
	client := &http.Client{Timeout: 5 * time.Second}
	deadline := time.Now().Add(5 * time.Minute)
	for {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.backendHTTP("/health"), nil)
		if err != nil {
			return "", err
		}
		resp, err := client.Do(req)
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				break
			}
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("timed out waiting for llama-omni-server /health")
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	if !prewarm {
		return "", nil
	}
	outDir, err := os.MkdirTemp("", "gpuworks-omni-out-*")
	if err != nil {
		return "", err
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
		return outDir, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := initClient.Do(req)
	if err != nil {
		return outDir, fmt.Errorf("POST /v1/stream/omni_init: %w", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return outDir, fmt.Errorf("omni_init HTTP %d: %s", resp.StatusCode, string(body))
	}
	return outDir, nil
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
