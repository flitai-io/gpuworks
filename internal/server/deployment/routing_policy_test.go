package deployment

import (
	"errors"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

func TestValidateReplicaShapeNormalizesRoutingPolicy(t *testing.T) {
	req := &dto.DeployRequest{RoutingPolicy: " failover "}
	if err := ValidateReplicaShape(req); err != nil {
		t.Fatal(err)
	}
	if req.RoutingPolicy != deploy.Failover {
		t.Fatalf("routing policy=%q, want %q", req.RoutingPolicy, deploy.Failover)
	}
	defaultReq := &dto.DeployRequest{}
	if err := ValidateReplicaShape(defaultReq); err != nil {
		t.Fatal(err)
	}
	if defaultReq.RoutingPolicy != deploy.LeastRequest {
		t.Fatalf("empty routing policy=%q, want %q", defaultReq.RoutingPolicy, deploy.LeastRequest)
	}
}

func TestValidateReplicaShapeRejectsNegativeNNodesAndDefaultsZero(t *testing.T) {
	omitted := &dto.DeployRequest{}
	if err := ValidateReplicaShape(omitted); err != nil {
		t.Fatalf("omitted nnodes failed: %v", err)
	}
	if omitted.NNodes != 1 {
		t.Fatalf("omitted nnodes = %d, want 1", omitted.NNodes)
	}

	neg := &dto.DeployRequest{NNodes: -2}
	err := ValidateReplicaShape(neg)
	var pe *messages.ProductError
	if !errors.As(err, &pe) || pe.Code() != messages.ErrorFieldInvalid || pe.Params()["field"] != "nnodes" {
		t.Fatalf("ValidateReplicaShape(nnodes=-2) = %v, want FIELD_INVALID on nnodes", err)
	}
	if neg.NNodes != -2 {
		t.Fatalf("ValidateReplicaShape mutated negative nnodes to %d", neg.NNodes)
	}
}
