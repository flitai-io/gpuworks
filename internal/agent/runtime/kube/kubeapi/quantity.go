package kubeapi

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
)

const (
	// maxQuantityLen and maxQuantityExponent bound input size before
	// big.Rat.SetString so malformed/adversarial inputs like "1e999999999"
	// cannot allocate huge intermediate big.Int values.
	maxQuantityLen      = 128
	maxQuantityExponent = 1000
)

// ParseQuantityInt64 parses a Kubernetes resource.Quantity string (plain
// integers, decimals, scientific notation like "4e3", decimal SI suffixes
// n/u/m/k/M/G/T/P/E, and binary IEC suffixes Ki/Mi/Gi/Ti/Pi/Ei) into an int64.
// Non-integer values are rounded away from zero (matching Kubernetes'
// resource.Quantity.Value semantics). Uses only the Go standard library
// (ADR 0052).
func ParseQuantityInt64(raw string) (int64, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, errors.New("empty quantity")
	}
	if len(s) > maxQuantityLen {
		return 0, fmt.Errorf("invalid quantity %q: too long", raw)
	}

	// Split optional trailing suffix (letters only, except scientific e/E
	// followed by optional sign and digits).
	numPart, suffix := splitQuantitySuffix(s)
	if numPart == "" {
		return 0, fmt.Errorf("invalid quantity %q", raw)
	}

	// Kubernetes forbids combining scientific exponent with an SI/IEC suffix.
	if suffix != "" && strings.ContainsAny(numPart, "eE") {
		return 0, fmt.Errorf("invalid quantity %q: exponent with suffix", raw)
	}

	if !validQuantityNumber(numPart) {
		return 0, fmt.Errorf("invalid quantity %q", raw)
	}

	r, ok := new(big.Rat).SetString(numPart)
	if !ok {
		return 0, fmt.Errorf("invalid quantity %q", raw)
	}

	if suffix != "" {
		mul, ok := quantitySuffixMultiplier(suffix)
		if !ok {
			return 0, fmt.Errorf("invalid quantity suffix %q in %q", suffix, raw)
		}
		r.Mul(r, mul)
	}

	// Round away from zero if fractional (matches k8s Quantity.Value()).
	num := new(big.Int)
	rem := new(big.Int)
	num.QuoRem(r.Num(), r.Denom(), rem)
	if rem.Sign() != 0 {
		if r.Sign() > 0 {
			num.Add(num, big.NewInt(1))
		} else if r.Sign() < 0 {
			num.Sub(num, big.NewInt(1))
		}
	}
	if !num.IsInt64() {
		return 0, fmt.Errorf("quantity %q overflows int64", raw)
	}
	return num.Int64(), nil
}

// ParseQuantityInt parses a Kubernetes resource.Quantity string into an int.
func ParseQuantityInt(raw string) (int, error) {
	v, err := ParseQuantityInt64(raw)
	if err != nil {
		return 0, err
	}
	if v > math.MaxInt || v < math.MinInt {
		return 0, fmt.Errorf("quantity %q overflows int", raw)
	}
	return int(v), nil
}

// QuantityPositive reports whether raw parses as a Kubernetes resource.Quantity
// with a value greater than zero.
func QuantityPositive(raw string) bool {
	v, err := ParseQuantityInt64(raw)
	return err == nil && v > 0
}

func splitQuantitySuffix(s string) (numPart, suffix string) {
	i := len(s)
	for i > 0 {
		c := s[i-1]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			i--
			continue
		}
		break
	}
	return s[:i], s[i:]
}

func validQuantityNumber(s string) bool {
	if s == "" {
		return false
	}
	if s[0] == '+' || s[0] == '-' {
		s = s[1:]
	}
	if s == "" {
		return false
	}
	mantissa := s
	if idx := strings.IndexAny(s, "eE"); idx >= 0 {
		mantissa = s[:idx]
		exp := s[idx+1:]
		if exp == "" {
			return false
		}
		if exp[0] == '+' || exp[0] == '-' {
			exp = exp[1:]
		}
		if exp == "" {
			return false
		}
		for i := 0; i < len(exp); i++ {
			if exp[i] < '0' || exp[i] > '9' {
				return false
			}
		}
		expVal, err := strconv.Atoi(exp)
		if err != nil || expVal > maxQuantityExponent {
			return false
		}
	}
	if mantissa == "" {
		return false
	}
	digits := 0
	dots := 0
	for i := 0; i < len(mantissa); i++ {
		c := mantissa[i]
		switch {
		case c >= '0' && c <= '9':
			digits++
		case c == '.':
			dots++
			if dots > 1 {
				return false
			}
		default:
			return false
		}
	}
	return digits > 0
}

func quantitySuffixMultiplier(suffix string) (*big.Rat, bool) {
	switch suffix {
	case "n":
		return big.NewRat(1, 1_000_000_000), true
	case "u":
		return big.NewRat(1, 1_000_000), true
	case "m":
		return big.NewRat(1, 1_000), true
	case "k":
		return big.NewRat(1_000, 1), true
	case "M":
		return big.NewRat(1_000_000, 1), true
	case "G":
		return big.NewRat(1_000_000_000, 1), true
	case "T":
		return big.NewRat(1_000_000_000_000, 1), true
	case "P":
		return big.NewRat(1_000_000_000_000_000, 1), true
	case "E":
		return big.NewRat(1_000_000_000_000_000_000, 1), true
	case "Ki":
		return big.NewRat(1<<10, 1), true
	case "Mi":
		return big.NewRat(1<<20, 1), true
	case "Gi":
		return big.NewRat(1<<30, 1), true
	case "Ti":
		return big.NewRat(1<<40, 1), true
	case "Pi":
		return big.NewRat(1<<50, 1), true
	case "Ei":
		return big.NewRat(1<<60, 1), true
	default:
		return nil, false
	}
}
