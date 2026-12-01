package runkit

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
)

// ParamType is the type of a job parameter, the same vocabulary as the
// params a job declares in its compose file.
type ParamType string

// Parameter types.
const (
	ParamString ParamType = "string"
	ParamInt    ParamType = "int"
	ParamNumber ParamType = "number"
	ParamBool   ParamType = "bool"
	ParamEnum   ParamType = "enum"
)

// Param is one parameter a job reads from the environment variable of the
// same name. The table of a job's Params is the code side of the params its
// compose file declares; each app's tests compare the two name by name.
type Param struct {
	Name    string
	Type    ParamType
	Default string
	// Min and Max bound an int or number.
	Min, Max *float64
	// Options are the values of an enum.
	Options []string
	// Check further validates a value that parsed as Type.
	Check func(string) error
}

// Bound returns a pointer to f, for Param.Min and Param.Max.
func Bound(f float64) *float64 { return &f }

// Values are a job's validated parameters, by name, defaults filled in.
type Values map[string]string

// String is the value of the parameter name.
func (v Values) String(name string) string { return v[name] }

// Int is the value of the int parameter name; ReadParams has validated it.
func (v Values) Int(name string) int {
	n, _ := strconv.Atoi(v[name])
	return n
}

// Bool is the value of the bool parameter name.
func (v Values) Bool(name string) bool { return v[name] == "true" }

// ParamError says why the value of one parameter was refused.
type ParamError struct {
	Name   string
	Value  string
	Reason string
}

func (e *ParamError) Error() string {
	return fmt.Sprintf("parameter %s=%q: %s", e.Name, e.Value, e.Reason)
}

// ReadParams reads every parameter through lookup (os.LookupEnv in
// production). An unset or empty variable takes the declared default, the
// way compose substitutes ${NAME:-default}. Every refused value is reported,
// joined into one error of *ParamError values.
func ReadParams(params []Param, lookup func(string) (string, bool)) (Values, error) {
	out := Values{}
	var errs []error
	for _, p := range params {
		raw, ok := lookup(p.Name)
		if !ok || raw == "" {
			raw = p.Default
		}
		v, reason := p.validate(strings.TrimSpace(raw))
		if reason != "" {
			errs = append(errs, &ParamError{Name: p.Name, Value: raw, Reason: reason})
			continue
		}
		out[p.Name] = v
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return out, nil
}

// validate returns the canonical value, or why v is refused.
func (p Param) validate(v string) (string, string) {
	if v == "" {
		return "", "a value is required"
	}
	switch p.Type {
	case ParamString:
	case ParamInt:
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return "", "not an integer"
		}
		if r := p.checkRange(float64(n)); r != "" {
			return "", r
		}
		v = strconv.FormatInt(n, 10)
	case ParamNumber:
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return "", "not a number"
		}
		if r := p.checkRange(f); r != "" {
			return "", r
		}
	case ParamBool:
		if v != "true" && v != "false" {
			return "", "must be true or false"
		}
	case ParamEnum:
		if !slices.Contains(p.Options, v) {
			return "", "must be one of " + strings.Join(p.Options, ", ")
		}
	default:
		return "", "unknown parameter type " + string(p.Type)
	}
	if p.Check != nil {
		if err := p.Check(v); err != nil {
			return "", err.Error()
		}
	}
	return v, ""
}

func (p Param) checkRange(f float64) string {
	if p.Min != nil && f < *p.Min {
		return "below the minimum " + strconv.FormatFloat(*p.Min, 'f', -1, 64)
	}
	if p.Max != nil && f > *p.Max {
		return "above the maximum " + strconv.FormatFloat(*p.Max, 'f', -1, 64)
	}
	return ""
}

// ErrorText is err as one line: the errors joined in it separated by "; ".
func ErrorText(err error) string {
	var joined interface{ Unwrap() []error }
	if errors.As(err, &joined) {
		var parts []string
		for _, e := range joined.Unwrap() {
			parts = append(parts, e.Error())
		}
		return strings.Join(parts, "; ")
	}
	return err.Error()
}
