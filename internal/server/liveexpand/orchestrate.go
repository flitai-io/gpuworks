package liveexpand

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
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

func (o *orchestrator) Adopt(ctx context.Context, req AdoptRequest) (AdoptResponse, error) {
	caps := o.Capabilities(ctx)
	if !caps.OnlineExpand {
		return AdoptResponse{}, ErrUnavailable
	}
	if caps.HasClusterIdentity {
		return AdoptResponse{}, &StatusError{
			Status: http.StatusConflict,
			Code:   "ALREADY_ADOPTED",
			Err:    errors.New("single-member database already has a cluster identity"),
		}
	}
	if o.adopt.ValidateTier != nil {
		if err := o.adopt.ValidateTier(req.StorageTier); err != nil {
			return AdoptResponse{}, &StatusError{Status: http.StatusBadRequest, Code: "INVALID_REQUEST", Err: err}
		}
	}
	dbHost, err := ValidateAdoptAddress(req.DatabaseAddress, req.Listen, o.adopt.HTTPAddr)
	if err != nil {
		return AdoptResponse{}, &StatusError{Status: http.StatusBadRequest, Code: "INVALID_REQUEST", Err: err}
	}
	var backupBytes int64
	if req.BackupImagePath != "" {
		img, err := o.adopt.Snapshot(ctx)
		if err != nil {
			return AdoptResponse{}, fmt.Errorf("snapshot single-member database: %w", err)
		}
		backupBytes, err = WriteBackupImage(req.BackupImagePath, img)
		if err != nil {
			return AdoptResponse{}, fmt.Errorf("write snapshot backup: %w", err)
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

func (o *orchestrator) Promote(ctx context.Context, req PromoteRequest) (PromoteResponse, error) {
	if o.promote.Promote == nil {
		return PromoteResponse{}, ErrUnavailable
	}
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

// ValidateAdoptAddress verifies databaseAddr is a valid host:port whose port
// does not collide with the enrollment or HTTP listener ports.
func ValidateAdoptAddress(databaseAddr, enrollmentListen, httpAddr string) (string, error) {
	host, port, err := net.SplitHostPort(databaseAddr)
	if err != nil || host == "" {
		return "", errors.New("database_address requires host:port")
	}
	num, err := strconv.Atoi(port)
	if err != nil || num < 1 || num > 65535 {
		return "", errors.New("invalid database_address port")
	}
	for _, listener := range []string{enrollmentListen, httpAddr} {
		if _, p, err := net.SplitHostPort(listener); err == nil && p == port {
			return "", errors.New("database port must differ from enrollment and HTTP ports")
		}
	}
	return host, nil
}
