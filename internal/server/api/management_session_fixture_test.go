package api

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/store"
)

var (
	testPasswordHashesMu sync.Mutex
	testPasswordHashes   = map[string]string{}
)

// testPasswordHash returns a real argon2id hash for pw, computed once per
// distinct password in this test process. Handlers that verify passwords still
// exercise real argon2id verification without paying 64 MiB of hashing on every
// fixture setup.
func testPasswordHash(t *testing.T, pw string) string {
	t.Helper()
	testPasswordHashesMu.Lock()
	hash, ok := testPasswordHashes[pw]
	testPasswordHashesMu.Unlock()
	if ok {
		return hash
	}
	computed, err := auth.HashPassword(pw)
	if err != nil {
		t.Fatal(err)
	}
	testPasswordHashesMu.Lock()
	if existing, ok := testPasswordHashes[pw]; ok {
		hash = existing
	} else {
		testPasswordHashes[pw] = computed
		hash = computed
	}
	testPasswordHashesMu.Unlock()
	return hash
}

// ensureTestAdmin returns the default tenant's admin user, creating it with a
// cached real argon2id hash when the store has no users yet.
func ensureTestAdmin(t *testing.T, st *store.Store, username, password string) *store.User {
	t.Helper()
	var admin store.User
	err := st.DB().Where("tenant_id = ? AND username = ?", store.DefaultTenantID, username).First(&admin).Error
	if err == nil {
		return &admin
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatal(err)
	}
	var count int64
	if err := st.DB().Model(&store.User{}).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count > 0 {
		t.Fatalf("no %q user in store with %d existing users", username, count)
	}
	admin = store.User{
		TenantID:     store.DefaultTenantID,
		Username:     username,
		PasswordHash: testPasswordHash(t, password),
		Role:         auth.RoleAdmin,
		LocalAdmin:   true,
	}
	if err := st.DB().Create(&admin).Error; err != nil {
		t.Fatal(err)
	}
	return &admin
}

func managementSessionTestStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open("file:"+filepath.Join(t.TempDir(), "auth")+"?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// Management authentication fixtures use the same persisted sessions and
// current user roles that the real router checks. Different roles get distinct
// users rather than relying on JWT claims to override a stored user's role.
func managementSessionTestToken(t *testing.T, st *store.Store, signer *auth.TokenSigner, claims auth.Claims) (string, error) {
	t.Helper()
	var user store.User
	err := st.DB().Where("username = ?", claims.Username).First(&user).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		user = store.User{TenantID: store.DefaultTenantID, Username: claims.Username, Role: claims.Role, PasswordHash: testPasswordHash(t, "password")}
		if err := st.DB().Create(&user).Error; err != nil {
			t.Fatal(err)
		}
	} else if err != nil {
		t.Fatal(err)
	}
	if user.Role != claims.Role {
		t.Fatalf("fixture user %q role = %q, want %q", user.Username, user.Role, claims.Role)
	}
	_, session, err := st.CreateManagementSession(context.Background(), store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), &user, time.Hour, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	claims.UserID = user.ID
	claims.SessionID = session.TokenHash
	return signer.Sign(claims)
}
