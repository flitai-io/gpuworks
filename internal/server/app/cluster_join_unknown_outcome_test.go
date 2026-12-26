//go:build linux && dqlite

package app

import (
	"crypto/tls"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/cluster/identity"
	"gpuworks.ai/gpuworks/internal/server/enrollment"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// claimAnswer is one answer of the enrollment routes; status 201 or 200
// issues the certificate of the request's key.
type claimAnswer struct {
	status int
	code   string
}

var (
	claimUnknown  = claimAnswer{http.StatusInternalServerError, messages.ErrorClusterWriteOutcomeUnknown}
	claimRejected = claimAnswer{http.StatusForbidden, api.ErrorClusterAdmissionRejected}
	claimIssued   = claimAnswer{status: http.StatusCreated}
)

// claimServer answers claims with claims in order, the last one repeated,
// and every recovery with recovery. claimed counts the claims.
func claimServer(t *testing.T, claims []claimAnswer, recovery claimAnswer) (client *enrollment.Client, claimed func() int) {
	t.Helper()
	clusterID := strings.Repeat("7", 32)
	now := time.Now().UTC()
	caCert, caKey, err := identity.NewAuthority(clusterID, now)
	if err != nil {
		t.Fatal(err)
	}
	pin, err := identity.CertificateFingerprint(caCert)
	if err != nil {
		t.Fatal(err)
	}
	authority, err := identity.LoadAuthority(caCert, caKey, clusterID, pin, now)
	if err != nil {
		t.Fatal(err)
	}
	key, csr := claimKey(t)
	fingerprint, err := identity.CSRKeyFingerprint(csr)
	if err != nil {
		t.Fatal(err)
	}
	certificate, err := authority.IssueMemberCertificate(csr, fingerprint, "127.0.0.1:9001", "127.0.0.1", now)
	if err != nil {
		t.Fatal(err)
	}
	pair, err := tls.X509KeyPair(append(append([]byte(nil), certificate...), caCert...), key)
	if err != nil {
		t.Fatal(err)
	}
	answer := func(w http.ResponseWriter, given claimAnswer, csrPEM, address string) {
		if given.code != "" {
			w.WriteHeader(given.status)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": given.code})
			return
		}
		fp, err := authority.CSRKeyFingerprint([]byte(csrPEM))
		if err != nil {
			http.Error(w, "bad csr", http.StatusBadRequest)
			return
		}
		issued, err := authority.IssueMemberCertificate([]byte(csrPEM), fp, address, "", time.Now().UTC())
		if err != nil {
			http.Error(w, "not issued", http.StatusBadRequest)
			return
		}
		w.WriteHeader(given.status)
		_ = json.NewEncoder(w).Encode(dto.ClusterCertificateResponse{
			ClusterID: clusterID, Protocol: proto.ClusterProtocolVersion, KeyFingerprint: fp, Address: address,
			CACertificatePEM: string(caCert), CertificatePEM: string(issued),
		})
	}
	seen := make(chan struct{}, 1<<16)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/cluster/enrollment/certificate", func(w http.ResponseWriter, r *http.Request) {
		var req dto.ClusterCertificateRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		// The client claims one at a time, so the count is this claim's place.
		given := claims[min(len(seen), len(claims)-1)]
		seen <- struct{}{}
		answer(w, given, req.CSRPEM, req.Address)
	})
	mux.HandleFunc("/api/v1/cluster/enrollment/certificate/recover", func(w http.ResponseWriter, r *http.Request) {
		var req dto.ClusterCertificateRecoveryRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		answer(w, recovery, req.CSRPEM, "127.0.0.1:9002")
	})
	srv := httptest.NewUnstartedServer(mux)
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{pair}, ClientAuth: tls.RequestClientCert}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	client, err = enrollment.NewClient(srv.URL+"/api/v1/cluster/enrollment/certificate", clusterID, pin, proto.ClusterProtocolVersion)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	return client, func() int { return len(seen) }
}

func claimKey(t *testing.T) (key, csr []byte) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "keys")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	key, err := identity.CreateMemberKey(filepath.Join(dir, "member.key"))
	if err != nil {
		t.Fatal(err)
	}
	if csr, err = identity.NewMemberCSR(key); err != nil {
		t.Fatal(err)
	}
	return key, csr
}

// Once the server released the previous admission, whatever fails in the
// claim is answered 500 CLUSTER_WRITE_OUTCOME_UNKNOWN, a leader change
// included. The join asks recovery and claims again within its window.
func TestAClaimWithAnUnknownOutcomeIsMadeAgain(t *testing.T) {
	window, interval := joinRotationClockSkewWindow, joinRotationRetryInterval
	t.Cleanup(func() { joinRotationClockSkewWindow, joinRotationRetryInterval = window, interval })
	joinRotationRetryInterval = 10 * time.Millisecond

	for _, tc := range []struct {
		name       string
		window     time.Duration
		claims     []claimAnswer
		recovery   claimAnswer
		wantClaims int // zero: more than one
		wantStatus int // zero: a certificate
		wantCode   string
	}{
		{"unknown once, nothing claimed", time.Minute, []claimAnswer{claimUnknown, claimIssued}, claimRejected, 2, 0, ""},
		{"unknown, and the claim had committed", time.Minute, []claimAnswer{claimUnknown}, claimAnswer{status: http.StatusOK}, 1, 0, ""},
		{"unknown past the window", 100 * time.Millisecond, []claimAnswer{claimUnknown}, claimRejected, 0,
			http.StatusInternalServerError, messages.ErrorClusterWriteOutcomeUnknown},
		// The first claim may have consumed the invitation: its refusal is not
		// final while recovery gives no verdict.
		{"unknown, then rejected without a recovery", 100 * time.Millisecond, []claimAnswer{claimUnknown, claimRejected},
			claimAnswer{http.StatusServiceUnavailable, api.ErrorClusterUnavailable}, 0,
			http.StatusServiceUnavailable, api.ErrorClusterUnavailable},
		{"another 500", time.Minute, []claimAnswer{{http.StatusInternalServerError, api.ErrorClusterUnavailable}}, claimRejected, 1,
			http.StatusInternalServerError, api.ErrorClusterUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			joinRotationClockSkewWindow = tc.window
			client, claimed := claimServer(t, tc.claims, tc.recovery)
			key, _ := claimKey(t)
			certificate, err := claimWithClockSkewBackoff(t.Context(), client, "token", key, ClusterJoinInfo{ClusterJoinTarget: ClusterJoinTarget{Address: "127.0.0.1:9002"}})
			if got := claimed(); (tc.wantClaims != 0 && got != tc.wantClaims) || (tc.wantClaims == 0 && got < 2) {
				t.Errorf("claimed %d times, want %d (0: more than once)", got, tc.wantClaims)
			}
			if tc.wantStatus == 0 {
				if err != nil || certificate.CertificatePEM == "" {
					t.Fatalf("no certificate: %v", err)
				}
				return
			}
			var status *enrollment.StatusError
			if !errors.As(err, &status) || status.Code != tc.wantStatus || status.ProductCode != tc.wantCode {
				t.Fatalf("err = %v (%+v), want %d %s", err, status, tc.wantStatus, tc.wantCode)
			}
			// What decides that the staging key is kept for the next run.
			if !isRetryableRotationStatus(err) {
				t.Fatalf("%v would drop the staging key", err)
			}
		})
	}
}
