//go:build linux && dqlite

package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"gpuworks.ai/gpuworks/internal/server/api"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/liveexpand"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

const (
	adminSessionSocketName   = liveexpand.SocketName
	LocalAdminSessionTTL     = 15 * time.Minute
	adminSessionWriteTimeout = 10 * time.Second
	adminSessionCookieName   = "gpuworks_session"
)

// LocalAdminSessionResult is the credential returned by `gpuworks admin-session`.
type LocalAdminSessionResult struct {
	Token      string    `json:"token"`
	CookieName string    `json:"cookie_name"`
	User       string    `json:"user"`
	ExpiresAt  time.Time `json:"expires_at"`
}

type localAdminSessionRequest struct {
	User  string `json:"user"`
	Actor string `json:"actor"`
}

var (
	adminSessionRootCheck   = func() bool { return os.Geteuid() == 0 }
	adminSessionPeerAllowed = func(uid uint32) bool { return uid == 0 }
)

type adminSessionServer struct{ srv liveexpand.PeerCredServer }

func startAdminSessionServer(dataDir string, st *store.Store, memberLabel string, closure func() *messages.Refusal, log *slog.Logger) (*adminSessionServer, error) {
	return startAdminSessionServerWithExpand(dataDir, st, func() string { return memberLabel }, nil, closure, nil, log)
}

func startAdminSessionServerWithExpand(dataDir string, st *store.Store, memberLabel func() string, isMember func() bool, closure func() *messages.Refusal, hooks liveexpand.Hooks, log *slog.Logger) (*adminSessionServer, error) {
	if strings.TrimSpace(dataDir) == "" || st == nil {
		return nil, nil
	}
	r := chi.NewRouter()
	r.Post("/admin-session", adminSessionHandler(st, memberLabel, isMember, closure, log))
	if hooks != nil {
		liveexpand.RegisterHandlers(r, hooks)
	}
	timeout := adminSessionWriteTimeout + 5*time.Second
	if hooks != nil {
		timeout = 2 * time.Minute
	}
	srv, err := liveexpand.StartPeerCredServer(dataDir, adminSessionSocketName, adminSessionPeerAllowed, r, timeout, log)
	if err != nil {
		return nil, err
	}
	return &adminSessionServer{srv: srv}, nil
}

func (s *adminSessionServer) Close() error {
	if s == nil || s.srv == nil {
		return nil
	}
	return s.srv.Close()
}

func adminSessionHandler(st *store.Store, memberLabel func() string, isMember func() bool, closure func() *messages.Refusal, log *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if isMember != nil && !isMember() {
			writeLocalAdminSessionError(w, http.StatusForbidden, messages.ErrorAdminSessionNotAMember, "server is not a cluster member; use gpuworks reset-password on a standalone server", nil)
			return
		}
		if closure != nil {
			if refusal := closure(); refusal != nil {
				messages.WriteRefusal(w, refusal)
				return
			}
		}
		var req localAdminSessionRequest
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			writeLocalAdminSessionError(w, http.StatusBadRequest, api.ErrorClusterRequestInvalid, "invalid admin-session request", nil)
			return
		}
		username := strings.TrimSpace(req.User)
		if username == "" {
			username = "admin"
		}
		actor := strings.TrimSpace(req.Actor)
		if actor == "" {
			actor = "root"
		}
		reqCtx, cancel := context.WithTimeout(r.Context(), adminSessionWriteTimeout)
		defer cancel()

		user, err := st.InTenant(store.DefaultTenantID).UserByUsernameContext(reqCtx, username)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeLocalAdminSessionError(w, http.StatusForbidden, messages.ErrorAdminSessionUserRefused, "account not found", map[string]any{"reason": messages.AdminSessionUserNotFound})
				return
			}
			writeLocalAdminSessionError(w, http.StatusServiceUnavailable, api.ErrorClusterUnavailable, "cluster database is unavailable", nil)
			return
		}
		if err := store.AccountRefusalWithLock(user, store.AccountUseSignIn, time.Now().UTC()); err != nil {
			writeLocalAdminAccountRefusal(w, err)
			return
		}
		claims := auth.Claims{UserID: user.ID, Username: user.Username, Role: user.Role, LocalAdmin: user.IsLocalAdmin(), TenantID: uint(user.TenantID)}
		if claims.Decide(auth.ActionServerConfigure) != auth.CeilingAllows {
			writeLocalAdminSessionError(w, http.StatusForbidden, messages.ErrorAdminSessionUserRefused, "account is not a platform administrator", map[string]any{"reason": messages.AdminSessionUserNotAdmin})
			return
		}
		by := store.SystemAudit(store.AuditSourceAdminSession, auth.AuditSignIn)
		raw, session, err := st.CreateManagementSession(reqCtx, by, user, LocalAdminSessionTTL, LocalAdminSessionTTL)
		if err != nil {
			st.AppendUnknownOutcome(reqCtx, by, store.UserAuditObject(user), err)
			if writeLocalAdminAccountRefusal(w, err) {
				return
			}
			if errors.Is(err, store.ErrNotFound) {
				writeLocalAdminSessionError(w, http.StatusForbidden, messages.ErrorAdminSessionUserRefused, "account not found", map[string]any{"reason": messages.AdminSessionUserNotFound})
				return
			}
			if errors.Is(err, store.ErrClusterAdmissionRejected) {
				writeLocalAdminSessionError(w, http.StatusServiceUnavailable, api.ErrorClusterUnavailable, "this member is no longer admitted", map[string]any{"reason": string(closeWriterRefused)})
				return
			}
			writeLocalAdminSessionError(w, http.StatusServiceUnavailable, api.ErrorClusterUnavailable, "cluster database could not commit the session within 10s", nil)
			return
		}
		label := ""
		if memberLabel != nil {
			label = memberLabel()
		}
		log.Info("local admin session issued", "audit", true, "action", "local_admin_session", "user", user.Username, "by", actor, "member", label, "expires_at", session.AbsoluteExpiresAt.UTC().Format(time.RFC3339))
		liveexpand.WriteJSON(w, http.StatusOK, LocalAdminSessionResult{Token: raw, CookieName: adminSessionCookieName, User: user.Username, ExpiresAt: session.AbsoluteExpiresAt.UTC()})
	}
}

func writeLocalAdminAccountRefusal(w http.ResponseWriter, err error) bool {
	if errors.Is(err, store.ErrUserDisabled) || errors.Is(err, store.ErrTenantDisabled) {
		writeLocalAdminSessionError(w, http.StatusForbidden, messages.ErrorAdminSessionUserRefused, "account is disabled", map[string]any{"reason": messages.AdminSessionUserDisabled})
		return true
	}
	var locked *store.AccountLockedError
	if errors.As(err, &locked) {
		writeLocalAdminSessionError(w, http.StatusForbidden, messages.ErrorAdminSessionUserRefused, "account is locked", map[string]any{"reason": messages.AdminSessionUserLocked})
		return true
	}
	return false
}

func writeLocalAdminSessionError(w http.ResponseWriter, status int, code, fallback string, params map[string]any) {
	liveexpand.WriteJSON(w, status, liveexpand.ErrorBody{Code: code, Error: fallback, Params: params})
}

func isClusterMemberDataDir(dataDir string) bool { return liveexpand.IsClusterMemberDataDir(dataDir) }

// RequestLocalAdminSession requests a short-lived platform admin session from
// the running local cluster member over <dataDir>/admin-session.sock (ADR 0109
// decision 19).
func RequestLocalAdminSession(ctx context.Context, dataDir, username, actor string) (LocalAdminSessionResult, error) {
	if !adminSessionRootCheck() {
		return LocalAdminSessionResult{}, messages.NewProductError(messages.ErrorAdminSessionRootRequired, "gpuworks admin-session must be run as root on the member host", nil)
	}
	if !isClusterMemberDataDir(dataDir) {
		return LocalAdminSessionResult{}, messages.NewProductError(messages.ErrorAdminSessionNotAMember, "data directory is not a cluster member; use gpuworks reset-password on a standalone server", nil)
	}
	status, body, absent, err := liveexpand.PostAdminSocketJSON(ctx, dataDir, adminSessionSocketName, "/admin-session", adminSessionWriteTimeout+5*time.Second, localAdminSessionRequest{User: username, Actor: actor})
	if err != nil {
		if absent {
			return LocalAdminSessionResult{}, messages.NewProductError(messages.ErrorAdminSessionServerNotRunning, "member server is not running or admin-session socket is unavailable", nil)
		}
		return LocalAdminSessionResult{}, messages.WrapProductError(api.ErrorClusterUnavailable, "failed to reach local admin-session socket", nil, err)
	}
	if status != http.StatusOK {
		var errBody liveexpand.ErrorBody
		if json.Unmarshal(body, &errBody) == nil && errBody.Code != "" {
			return LocalAdminSessionResult{}, messages.NewProductError(errBody.Code, errBody.Error, errBody.Params)
		}
		return LocalAdminSessionResult{}, messages.NewProductError(api.ErrorClusterUnavailable, fmt.Sprintf("local admin-session request failed: HTTP %d", status), nil)
	}
	var result LocalAdminSessionResult
	if err := json.Unmarshal(body, &result); err != nil || result.Token == "" {
		return LocalAdminSessionResult{}, messages.NewProductError(api.ErrorClusterUnavailable, "invalid admin-session response", nil)
	}
	return result, nil
}
