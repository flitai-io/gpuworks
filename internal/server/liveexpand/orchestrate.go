package liveexpand

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// AdoptDeps supplies the narrow callbacks from the running server needed to
// orchestrate online single-member adoption.
type AdoptDeps struct {
	HTTPAddr     string
	Capabilities func(context.Context) Capabilities
	ValidateTier func(string) error
	Snapshot     func(context.Context) ([]byte, error)
	Adopt        func(ctx context.Context, req AdoptRequest, dbHost string) (AdoptResult, error)
	Activate     func() error
	Audit        func(ctx context.Context, action, object string, err error)
}

// AdoptResult is returned by AdoptDeps.Adopt after online enrollment init and
// in-process database transport hot-swap complete.
type AdoptResult struct {
	ClusterID     string
	CAFingerprint string
	MemberID      uint64
	Address       string
}

// PromoteDeps supplies the narrow callbacks needed to promote an adopted
// single member into multi-member cluster mode and bind live console ports.
type PromoteDeps struct {
	Promote     func(context.Context) (int, error)
	BindConsole func(ctx context.Context, addr string) (string, error)
	Audit       func(ctx context.Context, action, object string, err error)
}

// NewOrchestrator constructs a Hooks implementation backed by narrow server
// callbacks so the server assembly layer stays thin.
func NewOrchestrator(adopt AdoptDeps, promote PromoteDeps) Hooks {
	return &orchestrator{adopt: adopt, promote: promote}
}

type orchestrator struct {
	adopt   AdoptDeps
	promote PromoteDeps
}

func (o *orchestrator) Capabilities(ctx context.Context) Capabilities {
	if o.adopt.Capabilities == nil {
		return Capabilities{}
	}
	return o.adopt.Capabilities(ctx)
}

func (o *orchestrator) Adopt(ctx context.Context, req AdoptRequest) (resp AdoptResponse, retErr error) {
	caps := o.Capabilities(ctx)
	if !caps.OnlineExpand {
		return AdoptResponse{}, ErrUnavailable
	}
	if caps.HasClusterIdentity && caps.RuntimeActive {
		return AdoptResponse{}, &StatusError{
			Status: http.StatusConflict,
			Code:   "ALREADY_ADOPTED",
			Err:    errors.New("single-member database already has an active cluster runtime"),
		}
	}
	if o.adopt.ValidateTier != nil {
		if err := o.adopt.ValidateTier(req.StorageTier); err != nil {
			return AdoptResponse{}, &StatusError{Status: http.StatusBadRequest, Code: "INVALID_REQUEST", Err: err}
		}
	}
	dbHost, sessionAddr, err := ValidateAdoptAddresses(req.DatabaseAddress, req.Listen, req.PublicURL, o.adopt.HTTPAddr)
	if err != nil {
		return AdoptResponse{}, &StatusError{Status: http.StatusBadRequest, Code: "INVALID_REQUEST", Err: err}
	}
	// Pre-probe listener bindability before taking backup or mutating disk/DB
	// state (skip probing addresses already bound by this server on partial retry).
	if !caps.RuntimeActive {
		var toProbe []string
		toProbe = append(toProbe, req.Listen, sessionAddr)
		if !caps.HasClusterIdentity && caps.DatabaseAddress != req.DatabaseAddress {
			toProbe = append(toProbe, req.DatabaseAddress)
		}
		for _, addr := range toProbe {
			ln, listenErr := net.Listen("tcp", addr)
			if listenErr != nil {
				return AdoptResponse{}, &StatusError{
					Status: http.StatusConflict,
					Code:   "PORT_IN_USE",
					Err:    fmt.Errorf("required cluster port %s is not bindable: %w", addr, listenErr),
				}
			}
			_ = ln.Close()
		}
	}
	defer func() {
		if o.adopt.Audit != nil {
			obj := req.DatabaseAddress
			if resp.ClusterID != "" {
				obj = resp.ClusterID
			}
			auditCtx := ctx
			var cancel context.CancelFunc
			if retErr == nil {
				auditCtx, cancel = context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				defer cancel()
			}
			o.adopt.Audit(auditCtx, "live_expand_adopt", obj, retErr)
		}
	}()
	var backupBytes int64
	if req.BackupImagePath != "" && !caps.HasClusterIdentity {
		cleanBackup := filepath.Clean(req.BackupImagePath)
		if !filepath.IsAbs(cleanBackup) {
			return AdoptResponse{}, &StatusError{Status: http.StatusBadRequest, Code: "INVALID_REQUEST", Err: errors.New("backup_image_path must be an absolute path")}
		}
		if err := checkNoAncestorSymlinks(filepath.Dir(cleanBackup)); err != nil {
			return AdoptResponse{}, &StatusError{Status: http.StatusBadRequest, Code: "INVALID_REQUEST", Err: fmt.Errorf("backup_image_path: %w", err)}
		}
		if info, statErr := os.Lstat(cleanBackup); statErr == nil && info.Mode().IsRegular() && info.Size() > 0 {
			backupBytes = info.Size()
		} else {
			img, err := o.adopt.Snapshot(ctx)
			if err != nil {
				return AdoptResponse{}, fmt.Errorf("snapshot single-member database: %w", err)
			}
			backupBytes, err = WriteBackupImage(cleanBackup, img)
			if err != nil {
				return AdoptResponse{}, fmt.Errorf("write snapshot backup: %w", err)
			}
		}
	}
	started := time.Now()
	res, err := o.adopt.Adopt(ctx, req, dbHost)
	if err != nil {
		return AdoptResponse{}, err
	}
	swapMS := time.Since(started).Milliseconds()
	if o.adopt.Activate != nil {
		if err := o.adopt.Activate(); err != nil {
			return AdoptResponse{}, fmt.Errorf("activate cluster member runtime: %w", err)
		}
	}
	return AdoptResponse{
		ClusterID:     res.ClusterID,
		CAFingerprint: res.CAFingerprint,
		MemberID:      res.MemberID,
		Address:       res.Address,
		SwapMS:        swapMS,
		BackupBytes:   backupBytes,
	}, nil
}

func (o *orchestrator) Promote(ctx context.Context, req PromoteRequest) (resp PromoteResponse, retErr error) {
	caps := o.Capabilities(ctx)
	if !caps.OnlineExpand || o.promote.Promote == nil {
		return PromoteResponse{}, ErrUnavailable
	}
	if !caps.HasClusterIdentity || !caps.RuntimeActive {
		return PromoteResponse{}, &StatusError{
			Status: http.StatusConflict,
			Code:   "NOT_ADOPTED",
			Err:    errors.New("cannot promote before cluster transport and member runtime are active"),
		}
	}
	defer func() {
		if o.promote.Audit != nil {
			auditCtx := ctx
			var cancel context.CancelFunc
			if retErr == nil {
				auditCtx, cancel = context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				defer cancel()
			}
			o.promote.Audit(auditCtx, "live_expand_promote", caps.DatabaseAddress, retErr)
		}
	}()
	count, err := o.promote.Promote(ctx)
	if err != nil {
		return PromoteResponse{}, err
	}
	var bound []string
	if o.promote.BindConsole != nil {
		for _, addr := range req.ListenConsole {
			added, err := o.promote.BindConsole(ctx, addr)
			if err != nil {
				return PromoteResponse{}, err
			}
			if added != "" {
				bound = append(bound, added)
			}
		}
	}
	return PromoteResponse{Promoted: true, MemberCount: count, BoundConsole: bound}, nil
}

// StartPeriodicLoop runs fn every interval until parent ends or the returned
// stop function is called, waiting for the goroutine to exit on stop.
func StartPeriodicLoop(parent context.Context, interval time.Duration, fn func(context.Context)) func() {
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				fn(ctx)
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

// ValidateAdoptAddresses verifies databaseAddr, enrollmentListen, and publicURL
// have valid host/ports, matching certificate hosts, and non-overlapping ports
// (including databasePort+1 for the member session route).
func ValidateAdoptAddresses(databaseAddr, enrollmentListen, publicURL, httpAddr string) (dbHost, sessionAddr string, err error) {
	host, port, err := net.SplitHostPort(databaseAddr)
	if err != nil || host == "" {
		return "", "", errors.New("database_address requires host:port")
	}
	num, err := strconv.Atoi(port)
	if err != nil || num < 1 || num >= 65535 {
		return "", "", errors.New("invalid database_address port")
	}
	parsedURL, err := url.Parse(publicURL)
	if err != nil || parsedURL.Scheme != "https" || parsedURL.Hostname() == "" {
		return "", "", errors.New("public_url must be a valid https URL")
	}
	if !strings.EqualFold(parsedURL.Hostname(), host) {
		return "", "", fmt.Errorf("database_address host %q must match public_url host %q", host, parsedURL.Hostname())
	}
	enrHost, enrPort, err := net.SplitHostPort(enrollmentListen)
	if err != nil {
		return "", "", errors.New("listen requires host:port")
	}
	_ = enrHost
	enrNum, err := strconv.Atoi(enrPort)
	if err != nil || enrNum < 1 || enrNum > 65535 {
		return "", "", errors.New("invalid listen port")
	}
	sessionPort := strconv.Itoa(num + 1)
	if enrNum == num || enrNum == num+1 {
		return "", "", errors.New("database and member session ports must differ from enrollment and HTTP ports")
	}
	if _, p, err := net.SplitHostPort(httpAddr); err == nil {
		if httpNum, err := strconv.Atoi(p); err == nil && (httpNum == num || httpNum == num+1) {
			return "", "", errors.New("database and member session ports must differ from enrollment and HTTP ports")
		}
	}
	return host, net.JoinHostPort(host, sessionPort), nil
}

// AnyListenerCovers reports whether any listener in lns already covers target.
func AnyListenerCovers[L interface{ Addr() net.Addr }](lns []L, target string) bool {
	for _, ln := range lns {
		if ListenerCovers(ln.Addr().String(), target) {
			return true
		}
	}
	return false
}

// StopStack records stop callbacks added at runtime and runs them in LIFO
// order once when StopAll is called.
type StopStack struct {
	mu      sync.Mutex
	stopped bool
	once    map[string]bool
	stops   []func()
}

// Add pushes fn onto the stop stack, or invokes fn immediately if StopAll was
// already called.
func (s *StopStack) Add(fn func()) {
	if fn == nil {
		return
	}
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		fn()
		return
	}
	s.stops = append(s.stops, fn)
	s.mu.Unlock()
}

// AddOnce starts fn only on the first call for key (unless already stopped)
// and pushes its stop func.
func (s *StopStack) AddOnce(key string, start func() func()) {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	if s.once == nil {
		s.once = make(map[string]bool)
	}
	if s.once[key] {
		s.mu.Unlock()
		return
	}
	s.once[key] = true
	s.mu.Unlock()
	if stop := start(); stop != nil {
		s.Add(stop)
	}
}

// StopAll pops and invokes all registered stop functions in reverse order.
func (s *StopStack) StopAll() {
	s.mu.Lock()
	s.stopped = true
	stops := s.stops
	s.stops = nil
	s.mu.Unlock()
	for i := len(stops) - 1; i >= 0; i-- {
		stops[i]()
	}
}
