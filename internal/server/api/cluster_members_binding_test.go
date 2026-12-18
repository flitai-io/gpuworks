package api

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

func TestClusterMembershipDecimalStringWireJSONAndRemoveValidation(t *testing.T) {
	// Literal wire JSON round-trip for high-bit uint64 decimal strings (> 2^53).
	const highID = "18446744073709551615"
	rawReq := `{"member_id":"` + highID + `","force":true}`
	var decoded dto.ClusterMemberRemoveRequest
	if err := json.Unmarshal([]byte(rawReq), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.MemberID != highID || !decoded.Force || decoded.KeyFingerprint != "" {
		t.Fatalf("decoded = %+v", decoded)
	}
	out, err := json.Marshal(dto.ClusterMemberLeaveRequest{OwnID: highID})
	if err != nil || string(out) != `{"own_id":"18446744073709551615"}` {
		t.Fatalf("leave wire JSON = %s (%v)", out, err)
	}
	out, err = json.Marshal(dto.ClusterClearAddressRequest{MemberID: highID})
	if err != nil || string(out) != `{"member_id":"18446744073709551615"}` {
		t.Fatalf("clear-address wire JSON = %s (%v)", out, err)
	}
	out, err = json.Marshal(dto.ClusterAdmissionMemberIDRequest{MemberID: highID})
	if err != nil || string(out) != `{"member_id":"18446744073709551615"}` {
		t.Fatalf("admission/member-id wire JSON = %s (%v)", out, err)
	}

	windowEnd := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	respJSON, err := json.Marshal(dto.ClusterMembersResponse{
		ClusterID: "c1",
		Leader:    highID,
		Members: []dto.ClusterMember{{
			ID:                     highID,
			Address:                "10.0.0.1:9001",
			Role:                   "voter",
			KeyFingerprint:         strings.Repeat("a", 64),
			Admission:              "active",
			ReplacesKeyFingerprint: strings.Repeat("b", 64),
		}},
		AdmissionsOutsideMembership: []dto.ClusterAdmissionOutsideMembership{{
			KeyFingerprint:         strings.Repeat("c", 64),
			Address:                "10.0.0.2:9001",
			ReplacesKeyFingerprint: strings.Repeat("d", 64),
			ReadWindowEndsAt:       &windowEnd,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	wire := string(respJSON)
	for _, want := range []string{
		`"leader":"18446744073709551615"`,
		`"id":"18446744073709551615"`,
		`"replaces_key_fingerprint":"` + strings.Repeat("b", 64) + `"`,
		`"admissions_outside_membership":[{`,
		`"read_window_ends_at":"2026-12-18T12:00:00Z"`,
	} {
		if !strings.Contains(wire, want) {
			t.Fatalf("wire JSON missing %s:\n%s", want, wire)
		}
	}

	// Handler validation: both or neither of key_fingerprint and member_id -> 400.
	var received []dto.ClusterMemberRemoveRequest
	h := &clusterMembers{membership: &removeStubClusterMembership{
		remove: func(_ context.Context, req dto.ClusterMemberRemoveRequest) (dto.ClusterMembershipChangeResponse, error) {
			received = append(received, req)
			return dto.ClusterMembershipChangeResponse{Steps: []string{"left_membership"}}, nil
		},
	}}
	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/cluster/members/remove", bytes.NewBufferString(body))
		req.TLS = &tls.ConnectionState{HandshakeComplete: true}
		rec := httptest.NewRecorder()
		h.remove(rec, req)
		return rec
	}
	for _, bad := range []string{
		`{}`,
		`{"key_fingerprint":"` + strings.Repeat("a", 64) + `","member_id":"1"}`,
		`{"member_id":"0"}`,
		`{"member_id":"01"}`,
		`{"member_id":"not-a-number"}`,
	} {
		if rec := post(bad); rec.Code != http.StatusBadRequest {
			t.Errorf("remove %s: status=%d want 400 body=%s", bad, rec.Code, rec.Body.String())
		}
	}
	if rec := post(`{"member_id":"` + highID + `"}`); rec.Code != http.StatusOK || len(received) != 1 || received[0].MemberID != highID {
		t.Fatalf("valid member_id remove: status=%d received=%+v body=%s", rec.Code, received, rec.Body.String())
	}

	// Error mapping: CLUSTER_MEMBER_REMOVE_BY_ID_REFUSED -> 409 Conflict.
	rec := httptest.NewRecorder()
	writeClusterMembershipError(rec, messages.NewProductError(messages.ErrorClusterMemberRemoveByIDRefused, "use key", map[string]any{"reason": messages.RemoveByIDUseKey}))
	if rec.Code != http.StatusConflict {
		t.Fatalf("remove_by_id_refused status = %d, want 409", rec.Code)
	}
}

type removeStubClusterMembership struct {
	remove func(context.Context, dto.ClusterMemberRemoveRequest) (dto.ClusterMembershipChangeResponse, error)
}

func (s *removeStubClusterMembership) Members(context.Context) (dto.ClusterMembersResponse, error) {
	return dto.ClusterMembersResponse{}, nil
}

func (s *removeStubClusterMembership) Remove(ctx context.Context, req dto.ClusterMemberRemoveRequest) (dto.ClusterMembershipChangeResponse, error) {
	return s.remove(ctx, req)
}

func (s *removeStubClusterMembership) Replace(context.Context, dto.ClusterMemberReplaceRequest) (dto.ClusterMembershipChangeResponse, error) {
	return dto.ClusterMembershipChangeResponse{}, nil
}
