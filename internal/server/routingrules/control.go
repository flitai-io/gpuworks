package routingrules

// ControlMode is how an administrator has the gateway treat one replica.
type ControlMode string

const (
	// ModeNormal: routed by the deployment's policy, up to its run slots.
	ModeNormal ControlMode = "normal"
	// ModeLimit: at most Control.Limit concurrent requests; when it is full
	// the others take the request.
	ModeLimit ControlMode = "limit"
	// ModePause: no new requests; those in flight finish.
	ModePause ControlMode = "pause"
)

// LimitMax bounds a limit when the replica's run slots are unknown.
const LimitMax = 4096

// Control is an administrator's routing control of one replica. It lives
// with the instance and ends with it: a replica replaced or moved to another
// node is a new instance and starts in ModeNormal.
type Control struct {
	Mode  ControlMode `json:"mode"`
	Limit int         `json:"limit,omitempty"`
}

// Validate reports a mode it does not know or a limit out of 1..runSlots
// (1..LimitMax when the run slots are unknown).
func (c Control) Validate(runSlots int) error {
	switch c.Mode {
	case ModeNormal, ModePause:
		return nil
	case ModeLimit:
		upper := LimitMax
		if runSlots > 0 {
			upper = runSlots
		}
		if c.Limit < 1 || c.Limit > upper {
			return &FieldError{Field: "limit", Min: 1, Max: float64(upper)}
		}
		return nil
	}
	return &FieldError{Field: "mode", Values: []string{string(ModeNormal), string(ModeLimit), string(ModePause)}}
}

// Stored is the two instance columns c is kept in: paused, and the limit
// (0 for none).
func (c Control) Stored() (paused bool, limit int) {
	switch c.Mode {
	case ModePause:
		return true, 0
	case ModeLimit:
		return false, c.Limit
	}
	return false, 0
}

// ControlOf is the control stored as paused and limit.
func ControlOf(paused bool, limit int) Control {
	switch {
	case paused:
		return Control{Mode: ModePause}
	case limit > 0:
		return Control{Mode: ModeLimit, Limit: limit}
	}
	return Control{Mode: ModeNormal}
}
