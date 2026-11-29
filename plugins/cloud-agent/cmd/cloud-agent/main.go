package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"gpuworks.ai/cloud-agent/internal/app"
	"gpuworks.ai/cloud-agent/internal/attachments"
	"gpuworks.ai/cloud-agent/internal/store"
	"gpuworks.ai/gpuworks/pkg/extapi"
	"gpuworks.ai/gpuworks/pkg/pluginsdk"
)

func secret(path string) (string, error) {
	b, e := os.ReadFile(path)
	if e == nil {
		return strings.TrimSpace(string(b)), nil
	}
	if !errors.Is(e, os.ErrNotExist) {
		return "", e
	}
	b = make([]byte, 32)
	if _, e = rand.Read(b); e != nil {
		return "", e
	}
	value := hex.EncodeToString(b)
	f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return "", e
	}
	_, e = f.WriteString(value)
	closeErr := f.Close()
	if e != nil {
		return "", e
	}
	return value, closeErr
}
func run() error {
	manifest, digest, err := installedManifest()
	if err != nil {
		return err
	}
	state, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	process, stopProcess := context.WithCancel(ctx)
	var current atomic.Pointer[manager]
	admin := adminRoutes(manifest.ID, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		manager := current.Load()
		if manager == nil {
			http.Error(w, "service starting", http.StatusServiceUnavailable)
			return
		}
		manager.admin().ServeHTTP(w, r)
	}))
	routes := http.NewServeMux()
	routes.Handle("/", admin)
	routes.HandleFunc("POST "+extapi.PathMaintenance, func(w http.ResponseWriter, r *http.Request) {
		manager := current.Load()
		if manager == nil {
			http.Error(w, "service starting", http.StatusServiceUnavailable)
			return
		}
		if err := manager.prepareMaintenance(r.Context()); err != nil {
			log.Printf("maintenance deferred: %v", err)
			http.Error(w, "hosted work is not ready for maintenance", http.StatusConflict)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	// Initialization prepares the saved service before the host can count
	// this process as healthy. Only Start can open admission for its work.
	var mu sync.Mutex
	var startService func(context.Context, *pluginsdk.Plugin) error
	var cleanup func()
	defer func() {
		cancel()
		stopProcess()
		mu.Lock()
		defer mu.Unlock()
		if cleanup != nil {
			cleanup()
		}
	}()
	init := func(initCtx context.Context, plugin *pluginsdk.Plugin) error {
		mu.Lock()
		defer mu.Unlock()
		if err := ctx.Err(); err != nil {
			return err
		}
		manager, closeService, err := prepareService(initCtx, process, state, plugin)
		if err != nil {
			return err
		}
		cleanup = closeService
		listener, err := portalListener(state)
		if err != nil {
			return err
		}
		cleanup = func() {
			listener.Close()
			closeService()
		}
		startRunner, err := loadConfig(initCtx, manager)
		if err != nil {
			if os.Getenv(extapi.EnvStartupMode) != extapi.StartupInstalled {
				return err
			}
			manager.setupError = err.Error()
		}
		startService = func(ctx context.Context, plugin *pluginsdk.Plugin) error {
			return servePortal(ctx, plugin, manager, &current, listener, startRunner)
		}
		return nil
	}
	start := func(startCtx context.Context, plugin *pluginsdk.Plugin) error {
		mu.Lock()
		if ctx.Err() != nil {
			mu.Unlock()
			return ctx.Err()
		}
		closeService := cleanup
		cleanup = nil // Start now owns the initialized service.
		mu.Unlock()
		stopWithHost := context.AfterFunc(startCtx, stopProcess)
		defer stopWithHost()
		defer closeService()
		return startService(startCtx, plugin)
	}
	err = gwxServe(ctx, manifest, digest, routes, init, start)
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

func prepareService(ctx, process context.Context, state string, plugin *pluginsdk.Plugin) (*manager, func(), error) {
	key, err := secret(filepath.Join(state, "secret"))
	if err != nil {
		return nil, nil, err
	}
	db, err := store.Open(filepath.Join(state, "cloud-agent.db"))
	if err != nil {
		return nil, nil, err
	}
	if err := db.EnsureRecoverySchema(ctx); err != nil {
		db.DB.Close()
		return nil, nil, err
	}
	uploads, err := attachments.New(process, filepath.Join(state, "attachments"), db)
	if err != nil {
		db.DB.Close()
		return nil, nil, err
	}
	m := &manager{state: state, key: key, db: db, host: app.NewGwxHost(plugin.HostClient()), shutdown: process, uploads: uploads}
	return m, func() {
		if active := m.active.Load(); active != nil {
			_ = active.runner.Stop(context.Background())
			active.runtime.Close()
		}
		uploads.Close()
		db.DB.Close()
	}, nil
}

func loadConfig(ctx context.Context, m *manager) (func(), error) {
	data, err := os.ReadFile(filepath.Join(m.state, "config.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	var cfg config
	if err == nil {
		err = json.Unmarshal(data, &cfg)
	}
	var startRunner func()
	if err == nil {
		err = m.configure(ctx, cfg, false, func(start func()) { startRunner = start })
	}
	if err != nil {
		return nil, fmt.Errorf("saved configuration: %w", err)
	}
	return startRunner, nil
}

func portalListener(state string) (net.Listener, error) {
	// Keep the standalone portal behind an operator-managed reverse proxy.
	// The optional private listen file lets the operator select a dedicated IP.
	listen := "127.0.0.1:28842"
	if raw, err := os.ReadFile(filepath.Join(state, "portal.listen")); err == nil {
		listen = strings.TrimSpace(string(raw))
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if host, _, err := net.SplitHostPort(listen); err != nil || host == "" {
		return nil, errors.New("portal.listen requires an explicit host and port")
	}
	return net.Listen("tcp", listen)
}

func servePortal(ctx context.Context, plugin *pluginsdk.Plugin, manager *manager, current *atomic.Pointer[manager], listener net.Listener, startRunner func()) error {
	defer current.Store(nil)
	if err := waitForActivation(ctx, plugin); err != nil {
		return err
	}
	if startRunner != nil {
		startRunner()
	}
	public := &http.Server{Handler: manager, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 15 * time.Second, IdleTimeout: 2 * time.Minute}
	defer public.Close()
	errs := make(chan error, 1)
	go func() { errs <- public.Serve(listener) }()
	current.Store(manager)
	initialRecovery := time.NewTimer(0)
	defer initialRecovery.Stop()
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case e := <-errs:
			if !errors.Is(e, http.ErrServerClosed) {
				return e
			}
			return nil
		case <-initialRecovery.C:
			recoveryCtx, stop := context.WithTimeout(ctx, 45*time.Second)
			manager.reconcilePending(recoveryCtx)
			stop()
		case <-ticker.C:
			if active := manager.active.Load(); active != nil {
				reapCtx, stop := context.WithTimeout(ctx, 45*time.Second)
				manager.reconcilePending(reapCtx)
				if e := active.service.Life.Reap(reapCtx); e != nil {
					log.Printf("idle reconciliation: %v", e)
				}
				stop()
			}
		case <-ctx.Done():
			shutdown, stop := context.WithTimeout(context.Background(), 15*time.Second)
			defer stop()
			if active := manager.active.Load(); active != nil {
				if active.runner != nil {
					_ = active.runner.Stop(context.Background())
				}
				if !manager.maintenance.Load() {
					if e := active.service.Life.Drain(shutdown); e != nil {
						log.Printf("shutdown retains runtime leases: %v", e)
					}
				}
			}
			_ = public.Shutdown(shutdown)
			return nil
		}
	}
}
func main() {
	if e := run(); e != nil {
		log.Fatal(e)
	}
}
