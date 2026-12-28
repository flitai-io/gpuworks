package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// Run with the tag the server's tests take:
//
//	CGO_ENABLED=0 go test -tags tenantguard -run 'WhoReaches|StayInTheirTenant|WithinTheTenant|StayWithTheirAccount' ./internal/server/api/

// lab is a second tenant.
func (s *computeContainerSite) lab() store.TenantID {
	s.t.Helper()
	made, err := s.st.CreateTenant(context.Background(), fixtureAudit(), store.NewTenant{Slug: "lab", Name: "lab"}, func() *store.TenantLimit { return nil })
	if err != nil {
		s.t.Fatal(err)
	}
	return made.Tenant.ID
}

// An account reaches its own containers only; a tenant administrator those of
// the tenant, a site administrator all of them, each with the owner's rights.
func TestWhoReachesAContainer(t *testing.T) {
	site := newComputeContainerSite(t)
	lab := site.lab()
	ann, bob := site.signIn(lab, "ann", "user"), site.signIn(lab, "bob", "user")
	labBoss, admin := site.signIn(lab, "boss", auth.RoleAdmin), site.session
	defaultUser := site.signIn(store.DefaultTenantID, "eve", "user")

	cc := site.create(ann, "train", 0, false)
	site.report(cc.ID, proto.ComputeContainerRunning)
	path := "/api/v1/compute-containers/" + cc.ID
	for name, session := range map[string]string{"another account": bob, "an account of another tenant": defaultUser} {
		for _, req := range [][2]string{{"GET", ""}, {"DELETE", ""}, {"GET", "/logs"}, {"POST", "/stop"}, {"POST", "/start"}, {"POST", "/restart"},
			{"POST", "/ports/8888/open"}} {
			if rec := site.do(session, req[0], path+req[1], `{}`); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "COMPUTE_CONTAINER_NOT_FOUND") {
				t.Errorf("%s: %s %s answered %d %s", name, req[0], req[1], rec.Code, rec.Body)
			}
		}
		if rec := site.do(session, "GET", "/api/v1/compute-containers", ""); strings.Contains(rec.Body.String(), cc.ID) {
			t.Errorf("%s sees it in the list", name)
		}
	}
	for name, session := range map[string]string{"the tenant's administrator": labBoss, "the site's administrator": admin} {
		shown := site.decode(site.do(session, "GET", path, ""), http.StatusOK)
		if shown.Owner != "ann" {
			t.Errorf("%s sees owner %q", name, shown.Owner)
		}
		if rec := site.do(session, "GET", "/api/v1/compute-containers", ""); !strings.Contains(rec.Body.String(), cc.ID) {
			t.Errorf("%s does not see it in the list: %s", name, rec.Body)
		}
		if rec := site.do(session, "GET", "/api/v1/compute-containers?mine=true", ""); strings.Contains(rec.Body.String(), cc.ID) {
			t.Errorf("%s sees it among their own", name)
		}
		site.decode(site.do(session, "POST", path+"/stop", ""), http.StatusOK)
		site.report(cc.ID, proto.ComputeContainerStopped)
		site.decode(site.do(session, "POST", path+"/start", `{}`), http.StatusOK)
		site.report(cc.ID, proto.ComputeContainerRunning)
	}
	if rec := site.do(labBoss, "PUT", "/api/v1/compute-container-policy", `{}`); rec.Code != http.StatusForbidden {
		t.Errorf("a tenant's administrator changed the site's policy: %d", rec.Code)
	}
}

func TestDataVolumesStayInTheirTenant(t *testing.T) {
	site := newComputeContainerSite(t)
	lab := site.lab()
	ann, labBoss := site.signIn(lab, "ann", "user"), site.signIn(lab, "boss", auth.RoleAdmin)
	eve := site.signIn(store.DefaultTenantID, "eve", "user")
	rec := site.do(ann, "POST", "/api/v1/compute-container-volumes", fmt.Sprintf(`{"name":"data","storage_id":%d}`, computeContainerStorage(t, site.st)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create a volume: %d %s", rec.Code, rec.Body)
	}
	id := answeredID(t, rec)
	path := "/api/v1/compute-container-volumes/" + id
	for _, req := range [][2]string{{"PATCH", `{"limit_bytes":1}`}, {"DELETE", ""}} {
		if rec := site.do(eve, req[0], path, req[1]); rec.Code != http.StatusNotFound {
			t.Errorf("another tenant's account: %s answered %d %s", req[0], rec.Code, rec.Body)
		}
	}
	mounts := fmt.Sprintf(`{"name":"thief","image":"ubuntu:24.04","gpu":{"count":0},"volume":{"id":%q}}`, id)
	if rec := site.do(eve, "POST", "/api/v1/compute-containers", mounts); rec.Code != http.StatusNotFound {
		t.Errorf("another tenant's account mounts the volume: %d %s", rec.Code, rec.Body)
	}
	for name, seen := range map[string]struct {
		session string
		want    bool
	}{"the owner": {ann, true}, "the tenant's administrator": {labBoss, true}, "the site's administrator": {site.session, true}, "another tenant's account": {eve, false}} {
		if rec := site.do(seen.session, "GET", "/api/v1/compute-container-volumes", ""); strings.Contains(rec.Body.String(), id) != seen.want {
			t.Errorf("%s: the volume is listed = %v, want %v: %s", name, !seen.want, seen.want, rec.Body)
		}
	}
}

func TestQuotasAreSetWithinTheTenant(t *testing.T) {
	site := newComputeContainerSite(t)
	lab := site.lab()
	site.signIn(lab, "ann", "user")
	labBoss := site.signIn(lab, "boss", auth.RoleAdmin)
	site.signIn(store.DefaultTenantID, "eve", "user")
	quota := func(name string) string {
		var u store.User
		if err := site.st.DB().Where("username = ?", name).First(&u).Error; err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("/api/v1/users/%d/compute-container-quota", u.ID)
	}
	const own = `{"max_gpus":1,"max_compute_containers":1}`
	if rec := site.do(labBoss, "PUT", quota("ann"), own); rec.Code != http.StatusOK {
		t.Errorf("a tenant's administrator sets a member's quota: %d %s", rec.Code, rec.Body)
	}
	for _, method := range []string{"GET", "PUT", "DELETE"} {
		if rec := site.do(labBoss, method, quota("eve"), own); rec.Code != http.StatusNotFound {
			t.Errorf("%s of an account of another tenant answered %d %s", method, rec.Code, rec.Body)
		}
	}
}

func TestSSHKeysStayWithTheirAccount(t *testing.T) {
	site := newComputeContainerSite(t)
	lab := site.lab()
	ann, labBoss := site.signIn(lab, "ann", "user"), site.signIn(lab, "boss", auth.RoleAdmin)
	rec := site.do(ann, "POST", "/api/v1/ssh-keys", `{"public_key":"`+testPublicKey+`"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("register a key: %d %s", rec.Code, rec.Body)
	}
	id := answeredID(t, rec)
	for name, session := range map[string]string{"an account of another tenant": site.signIn(store.DefaultTenantID, "eve", "user"), "the tenant's administrator": labBoss} {
		if rec := site.do(session, "GET", "/api/v1/ssh-keys", ""); strings.Contains(rec.Body.String(), "ssh-") {
			t.Errorf("%s sees the key: %s", name, rec.Body)
		}
		if rec := site.do(session, "DELETE", "/api/v1/ssh-keys/"+id, ""); rec.Code != http.StatusNotFound {
			t.Errorf("%s removes the key: %d %s", name, rec.Code, rec.Body)
		}
	}
	if rec := site.do(ann, "DELETE", "/api/v1/ssh-keys/"+id, ""); rec.Code != http.StatusNoContent {
		t.Errorf("the owner removes the key: %d %s", rec.Code, rec.Body)
	}
}
