package nccl

import (
	"errors"
	"regexp"
	"strconv"
	"strings"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/kit"
)

// Parameter names, the environment variables the job reads. The compose
// file declares the same names, types and defaults; a test holds the two
// together.
const (
	paramTest      = "TEST"
	paramMinBytes  = "MIN_BYTES"
	paramMaxBytes  = "MAX_BYTES"
	paramIters     = "ITERS"
	paramCheck     = "CHECK"
	paramMinBusBW  = "MIN_BUSBW_GBS"
	paramTransport = "TRANSPORT"
)

// collectives are the nccl-tests binaries (<name>_perf) the job offers. The
// pinned nccl-tests also builds alltoallv, scatter, gather and hypercube;
// they add nothing a fabric check needs beyond these.
var collectives = []string{"all_reduce", "all_gather", "reduce_scatter", "broadcast", "reduce", "alltoall", "sendrecv"}

// maxSizeBytes caps a message size: nccl-tests allocates buffers of it on
// every GPU, and 64 GiB is beyond any single GPU today.
const maxSizeBytes = 64 << 30

var testParams = []kit.Param{
	{Name: paramTest, Type: kit.ParamEnum, Default: "all_reduce", Options: collectives},
	{Name: paramMinBytes, Type: kit.ParamString, Default: "8", Check: checkSize},
	{Name: paramMaxBytes, Type: kit.ParamString, Default: "128M", Check: checkSize},
	{Name: paramIters, Type: kit.ParamInt, Default: "20", Min: kit.Bound(1), Max: kit.Bound(10000)},
	{Name: paramCheck, Type: kit.ParamBool, Default: "true"},
	{Name: paramMinBusBW, Type: kit.ParamNumber, Default: "0", Min: kit.Bound(0), Max: kit.Bound(100000)},
}

// Transports nccl-nic forces NCCL onto.
const (
	TransportIB     = "ib"
	TransportSocket = "socket"
)

// transportParam is nccl-nic's choice of network path: InfiniBand/RoCE
// adapters (the node must have one) or TCP sockets.
var transportParam = kit.Param{Name: paramTransport, Type: kit.ParamEnum, Default: TransportIB, Options: []string{TransportIB, TransportSocket}}

// Params are the job's parameters as the run record keeps them.
type Params struct {
	Test     string `json:"test"`
	MinBytes string `json:"min_bytes"`
	MaxBytes string `json:"max_bytes"`
	Iters    int    `json:"iters"`
	Check    bool   `json:"check"`
	// MinBusBWGBs is the least average bus bandwidth that passes; 0 only
	// reports it.
	MinBusBWGBs float64 `json:"min_busbw_gbs"`
	// Transport is nccl-nic's forced path; empty for the other jobs.
	Transport string `json:"transport,omitempty"`
}

var sizePattern = regexp.MustCompile(`^([0-9]{1,12})([KMGkmg]?)$`)

// ParseSize reads a message size the way nccl-tests' -b/-e read it, limited
// to a whole number with an optional binary unit: 8, 512K, 128M, 1G.
func ParseSize(s string) (int64, error) {
	m := sizePattern.FindStringSubmatch(s)
	if m == nil {
		return 0, errors.New("want a whole number of bytes with an optional K, M or G (binary units), like 8, 512K or 128M")
	}
	n, _ := strconv.ParseInt(m[1], 10, 64)
	shift := map[string]uint{"": 0, "K": 10, "M": 20, "G": 30}[strings.ToUpper(m[2])]
	if n < 1 || n > maxSizeBytes>>shift {
		return 0, errors.New("must be between 1 byte and 64G")
	}
	return n << shift, nil
}

func checkSize(s string) error {
	_, err := ParseSize(s)
	return err
}

// readParams reads and checks the parameters, including that MIN_BYTES is
// not above MAX_BYTES.
func readParams(table []kit.Param, lookup func(string) (string, bool)) (Params, error) {
	v, err := kit.ReadParams(table, lookup)
	if err != nil {
		return Params{}, err
	}
	p := Params{
		Test:      v.String(paramTest),
		MinBytes:  v.String(paramMinBytes),
		MaxBytes:  v.String(paramMaxBytes),
		Iters:     v.Int(paramIters),
		Check:     v.Bool(paramCheck),
		Transport: v.String(paramTransport),
	}
	p.MinBusBWGBs, _ = strconv.ParseFloat(v.String(paramMinBusBW), 64)
	lo, _ := ParseSize(p.MinBytes)
	hi, _ := ParseSize(p.MaxBytes)
	if lo > hi {
		return Params{}, &kit.ParamError{Name: paramMinBytes, Value: p.MinBytes, Reason: "is above MAX_BYTES " + p.MaxBytes}
	}
	return p, nil
}
