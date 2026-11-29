// Package cubesandbox adapts the public CubeSandbox lifecycle and envd APIs.
package cubesandbox

import (
	"context"
	"io"
	"time"
)

const ContractVersion = "v1"

// Scope is mandatory on every operation; the provider checks sandbox metadata.
type Scope struct{ WorkspaceID, OwnerID string }
type Deployment struct {
	AgentKind                                  string
	InstanceEpoch                              string
	ID, Endpoint, Model, APIKey, GatewayOrigin string
	ContextWindow, MaxTokens                   int
}
type CreateRequest struct {
	Scope
	OperationID, TemplateID, VolumeID string
	StorageKind, ExistingSandboxID    string
	AllowGatewayReuse                 bool
	GatewayReuseUntil                 int64
	Deployment                        Deployment
	CPUCount, MemoryMiB               int
	TimeoutSeconds                    int
}
type Sandbox struct {
	AgentKind                                                          string
	StorageKind                                                        string
	ID, WorkspaceID, OwnerID, OperationID, VolumeID, State, GatewayURL string
	GatewayToken                                                       string `json:"-"`
	TrafficToken                                                       string `json:"-"`
	Known, Running, TaskActive                                         bool
}
type ExecRequest struct {
	Command        string
	TimeoutSeconds int
}
type ExecResult struct {
	ExitCode       int
	Stdout, Stderr string
}
type File struct {
	Path, Name string
	Size       int64
	IsDir      bool
}
type PersistResult struct {
	Confirmed                       bool
	SandboxID, SnapshotID, VolumeID string
	SavedAt                         time.Time
}
type Metrics struct {
	SandboxID, Source, Scope           string
	ObservedAt                         time.Time
	CPUUsagePercent                    float64
	CPUCount                           int
	MemoryUsageBytes, MemoryLimitBytes uint64
	Available                          bool
}

// NotCreatedError proves this Create call did not allocate a sandbox. An
// independently created persistent volume may remain and must not be deleted.
// Untyped errors do not grant permission to retry a non-idempotent Create.
type NotCreatedError struct{ Err error }

func (e *NotCreatedError) Error() string {
	return "CubeSandbox sandbox was not created: " + e.Err.Error()
}
func (e *NotCreatedError) Unwrap() error { return e.Err }
func notCreated(err error) error         { return &NotCreatedError{Err: err} }

// UnknownOutcomeError means the request may have committed; reconcile by the
// original operation ID instead of creating another resource.
type UnknownOutcomeError struct {
	OperationID string
	Err         error
}

func (e *UnknownOutcomeError) Error() string {
	return "CubeSandbox operation outcome unknown: " + e.OperationID + ": " + e.Err.Error()
}
func (e *UnknownOutcomeError) Unwrap() error { return e.Err }

type Provider interface {
	Create(context.Context, CreateRequest) (Sandbox, error)
	Observe(context.Context, Scope, string) (Sandbox, error)
	Exec(context.Context, Scope, string, ExecRequest) (ExecResult, error)
	Files(context.Context, Scope, string, string) ([]File, error)
	ReadFile(context.Context, Scope, string, string) ([]byte, error)
	WriteFile(context.Context, Scope, string, string, []byte) error
	Persist(context.Context, Scope, string) (PersistResult, error)
	Stop(context.Context, Scope, string, PersistResult) error
	Delete(context.Context, Scope, string) error
	Metrics(context.Context, Scope, string) (Metrics, error)
	Reconcile(context.Context, Scope, string) (Sandbox, error)
}

// AccessProvider intentionally hydrates credentials and may resume the sandbox.
// Call only after holding the workspace lifecycle activity lease. Observers and
// resource monitors must use the read-only Provider.Observe method.
type AccessProvider interface {
	Access(context.Context, Scope, string) (Sandbox, error)
}

// AttachmentWriter installs an immutable upload through the public binary file
// transport. It is optional so older providers cannot silently accept uploads.
type AttachmentWriter interface {
	WriteAttachment(context.Context, Scope, string, string, io.Reader, int64, string) error
}

const MaxAttachmentBytes int64 = 32 << 20
