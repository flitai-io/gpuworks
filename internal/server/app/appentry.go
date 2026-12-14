package app

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"net/http"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/appentry"
	"gpuworks.ai/gpuworks/internal/server/apps"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// appsAPI is apps as the management API sees them: the service, with the
// web entry's ticket and path entry beside it.
type appsAPI struct {
	*apps.Service
	entry *appentry.Service
}

func (x appsAPI) Ticket(ctx context.Context, id, consoleOrigin, sessionHash string, userID uint) (dto.AppTicket, error) {
	return x.entry.Ticket(ctx, id, consoleOrigin, sessionHash, userID)
}

func (x appsAPI) ServeAppPath(w http.ResponseWriter, r *http.Request, user auth.Claims) {
	x.entry.ServePath(w, r, appentry.User{ID: user.UserID, Username: user.Username, Role: appEntryRole(user.Role, user.TenantID)})
}

func (x appsAPI) ServeAppDirectory(w http.ResponseWriter, r *http.Request, user auth.Claims) {
	x.entry.ServeAdminDirectory(w, r, appentry.User{ID: user.UserID, Username: user.Username, Role: appEntryRole(user.Role, user.TenantID)})
}

func (x appsAPI) ServeAppCall(w http.ResponseWriter, r *http.Request, user auth.Claims, rest string) {
	x.entry.ServeAdminCall(w, r, appentry.User{ID: user.UserID, Username: user.Username, Role: appEntryRole(user.Role, user.TenantID)}, rest)
}

// appEntryRole is the role an account has toward apps: an administrator
// only for a platform administrator (an administrator of the default
// tenant). An administrator of another tenant reaches no app: apps are
// platform data (ADR 0094 decision 9), and the role travels to the app in
// the identity header.
func appEntryRole(role string, tenant uint) string {
	if auth.PlatformAdministrator(role, tenant == 0 || tenant == auth.DefaultTenantID) {
		return auth.RoleAdmin
	}
	return "user"
}

// storeSessions answers for a management session by the same lookup the
// console's authentication uses.
type storeSessions struct{ st *store.Store }

func (s storeSessions) SessionUser(hash string) (appentry.User, bool) {
	if hash == "" {
		return appentry.User{}, false
	}
	u, _, err := s.st.ManagementSessionByHash(hash)
	if err != nil {
		return appentry.User{}, false
	}
	return appentry.User{ID: u.ID, Username: u.Username, Role: appEntryRole(u.Role, uint(u.TenantID))}, true
}

// entryCookieKey derives the entry cookies' key from the master secret, so
// cookies survive restarts and no other use of the secret shares the key.
func entryCookieKey(master string) []byte {
	m := hmac.New(sha256.New, []byte(master))
	m.Write([]byte("gpuworks app entry cookie key"))
	return m.Sum(nil)
}

// serveAppEntry serves the entry ports (apps_listen) until ctx ends, with
// the console's TLS when it has one. A port that cannot be bound leaves the
// entry closed and says so: the console keeps running.
func (a *App) serveAppEntry(ctx context.Context) {
	tlsConfig, err := a.cfg.listenerTLS()
	if err == nil {
		err = a.apps.entry.Serve(ctx, a.apps.entryAddrs, tlsConfig)
	}
	if err != nil {
		a.log.Error("app entry ports not served", "addrs", a.apps.entryAddrs, "err", err)
	}
}
