package dto

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAPIKeyOwnershipWireKeepsAnExplicitZero(t *testing.T) {
	const wire = `{"id":81,"user_id":0,"name":"legacy","prefix":"gw-legacy000","created_at":"2026-11-18T00:00:00Z","all_deployments":true,"deployments":[],"priority":{"class":"","ceiling":"","policy":"within_ceiling"}}`
	for _, value := range []string{wire, strings.Replace(wire, `"user_id":0`, `"user_id":7`, 1)} {
		var key APIKey
		if err := json.Unmarshal([]byte(value), &key); err != nil {
			t.Fatal(err)
		}
		encoded, err := json.Marshal(key)
		if err != nil || string(encoded) != value {
			t.Fatalf("ownership wire=%s, err=%v, want %s", encoded, err, value)
		}
	}
}

func TestAPIKeyActionsAndUsageWire(t *testing.T) {
	const active = `{"id":23,"user_id":7,"name":"app","prefix":"gw-rotated00","created_at":"2026-11-18T00:00:00Z","can_rotate":true,"secret_version":2,"all_deployments":true,"deployments":[],"priority":{"class":"","ceiling":"","policy":"within_ceiling"}}`
	const revoked = `{"id":23,"user_id":7,"name":"app","prefix":"gw-rotated00","created_at":"2026-11-18T00:00:00Z","revoked_at":"2026-12-10T00:00:00Z","can_enable":true,"secret_version":2,"all_deployments":true,"deployments":[],"priority":{"class":"","ceiling":"","policy":"within_ceiling"}}`
	for _, wire := range []string{active, revoked} {
		var key APIKey
		if err := json.Unmarshal([]byte(wire), &key); err != nil {
			t.Fatal(err)
		}
		if key.CanRotate != (wire == active) || key.CanEnable != (wire == revoked) {
			t.Fatal("incorrect action flags")
		}
		if encoded, err := json.Marshal(key); err != nil || string(encoded) != wire {
			t.Fatalf("key metadata wire=%s err=%v", encoded, err)
		}
	}

	const counts = `{"requests":1,"no_usage":0,"prompt_tokens":7,"completion_tokens":3,"reasoning_tokens":0,"reasoning_reported":0,"cached_tokens":0,"cache_reported":0,"cache_reported_prompt":0}`
	const usage = `{"prefix":"gw-rotated00","today":` + counts + `,"last_7_days":` + counts + `,"api_key_id":23}`
	var row KeyUsage
	if err := json.Unmarshal([]byte(usage), &row); err != nil || row.APIKeyID != 23 {
		t.Fatalf("usage key id=%d err=%v", row.APIKeyID, err)
	}
	if encoded, err := json.Marshal(row); err != nil || string(encoded) != usage {
		t.Fatalf("usage wire=%s err=%v", encoded, err)
	}
}
