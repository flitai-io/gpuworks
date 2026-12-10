package messages

// Product error codes of the gateway routing rules and replica routing
// controls (internal/server/gatewayrouting).
const (
	// ErrorRoutingValueOutOfRange: {field} must be between {min} and {max}.
	ErrorRoutingValueOutOfRange = "ROUTING_VALUE_OUT_OF_RANGE"
	// ErrorRoutingValueInvalid: {field} must be one of {values}.
	ErrorRoutingValueInvalid = "ROUTING_VALUE_INVALID"
	// ErrorRoutingNotApplicable: the deployment {deployment} is not routed
	// across replicas by these rules: it has one replica, multi-node
	// replicas, or is prefill/decode disaggregated.
	ErrorRoutingNotApplicable = "ROUTING_NOT_APPLICABLE"
	// ErrorRoutingLastReplica: pausing {instance} would leave no replica of
	// its deployment taking requests, which would then wait as for a
	// sleeping deployment; the request may say force to pause anyway.
	ErrorRoutingLastReplica = "ROUTING_LAST_REPLICA"
)
