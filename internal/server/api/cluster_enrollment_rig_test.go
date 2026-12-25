package api

import (
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	clusteridentity "gpuworks.ai/gpuworks/internal/server/cluster/identity"
	"gpuworks.ai/gpuworks/internal/server/store"
)

const (
	invitationsPath = "/api/v1/cluster/invitations"
	certificatePath = "/api/v1/cluster/enrollment/certificate"
	recoverPath     = "/api/v1/cluster/enrollment/certificate/recover"
)

// enrollmentRig is a member's enrollment listener over a store, reached as
// over a completed HTTPS handshake, and one joining member's CSR.
type enrollmentRig struct {
	h         http.Handler
	clusterID string
	csr       string
}

func newEnrollmentRig(t *testing.T, st *store.Store, signer *auth.TokenSigner, tweak func(*ClusterEnrollmentDeps)) *enrollmentRig {
	t.Helper()
	now := time.Now()
	rig := &enrollmentRig{clusterID: strings.Repeat("c", 32)}
	ca, caKey, err := clusteridentity.NewAuthority(rig.clusterID, now)
	if err != nil {
		t.Fatal(err)
	}
	pin, err := clusteridentity.CertificateFingerprint(ca)
	if err != nil {
		t.Fatal(err)
	}
	authority, err := clusteridentity.LoadAuthority(ca, caKey, rig.clusterID, pin, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.InitializeClusterIdentity(t.Context(), store.ClusterIdentity{ClusterID: rig.clusterID, CAFingerprint: pin, Protocol: store.ClusterProtocolVersion}); err != nil {
		t.Fatal(err)
	}
	deps := ClusterEnrollmentDeps{Store: st, Signer: signer, Issuer: authority, PublicURL: "https://127.0.0.1:9910"}
	if tweak != nil {
		tweak(&deps)
	}
	router, err := ClusterEnrollmentRouter(t.Context(), deps)
	if err != nil {
		t.Fatal(err)
	}
	rig.h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.TLS = &tls.ConnectionState{HandshakeComplete: true}
		router.ServeHTTP(w, r)
	})
	key, err := clusteridentity.NewMemberKey()
	if err != nil {
		t.Fatal(err)
	}
	csr, err := clusteridentity.NewMemberCSR(key)
	if err != nil {
		t.Fatal(err)
	}
	rig.csr = string(csr)
	return rig
}

func (r *enrollmentRig) post(path, bearer, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+bearer)
	rec := httptest.NewRecorder()
	r.h.ServeHTTP(rec, req)
	return rec
}

func (r *enrollmentRig) invite(t *testing.T, session string) string {
	t.Helper()
	rec := r.post(invitationsPath, session, `{}`)
	var invitation dto.ClusterInvitationResponse
	if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &invitation) != nil || invitation.Token == "" {
		t.Fatalf("invitation: %d", rec.Code)
	}
	return invitation.Token
}

// claim asks for the joining member's certificate with an invitation.
func (r *enrollmentRig) claim(t *testing.T, invitation string) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(dto.ClusterCertificateRequest{ClusterID: r.clusterID, Protocol: store.ClusterProtocolVersion, Address: "192.0.2.10:9001", CSRPEM: r.csr})
	if err != nil {
		t.Fatal(err)
	}
	return r.post(certificatePath, invitation, string(body))
}

func (r *enrollmentRig) recover(t *testing.T) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(dto.ClusterCertificateRecoveryRequest{ClusterID: r.clusterID, Protocol: store.ClusterProtocolVersion, CSRPEM: r.csr})
	if err != nil {
		t.Fatal(err)
	}
	return r.post(recoverPath, "", string(body))
}

// enrollmentAnswer is a product answer's status and code, with the code an
// unknown outcome replaced.
type enrollmentAnswer struct {
	status        int
	code, refused string
	retry         bool
}

func codeOf(t *testing.T, rec *httptest.ResponseRecorder) enrollmentAnswer {
	t.Helper()
	var body struct {
		Code   string `json:"code"`
		Retry  bool   `json:"retry"`
		Params struct {
			Refused string `json:"refused_code"`
		} `json:"params"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("answer %d is not JSON: %v", rec.Code, err)
	}
	return enrollmentAnswer{rec.Code, body.Code, body.Params.Refused, body.Retry}
}
