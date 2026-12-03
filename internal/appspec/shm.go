package appspec

import (
	"regexp"
	"strconv"
	"strings"
)

// MaxShmBytes bounds shm_size: 64 GiB.
const MaxShmBytes int64 = 64 << 30

// maxShmText is MaxShmBytes as a problem's parameter.
const maxShmText = "64g"

var shmRE = regexp.MustCompile(`^([0-9]+)([A-Za-z]{0,2})$`)

var shmUnits = map[string]int64{
	"": 1, "b": 1,
	"k": 1 << 10, "kb": 1 << 10,
	"m": 1 << 20, "mb": 1 << 20,
	"g": 1 << 30, "gb": 1 << 30,
}

// ParseShmSize reads a size in shm_size's grammar outside a compose file
// (a workspace's shm_size): the bytes, or false when it is not a size or
// is not above 0 and at most MaxShmBytes.
func ParseShmSize(raw string) (int64, bool) {
	m := shmRE.FindStringSubmatch(strings.TrimSpace(raw))
	if m == nil {
		return 0, false
	}
	mult, ok := shmUnits[strings.ToLower(m[2])]
	if !ok {
		return 0, false
	}
	n, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil || n == 0 || n > MaxShmBytes/mult {
		return 0, false
	}
	return n * mult, true
}

// parseShmSize reads shm_size in compose's grammar: a whole number of bytes,
// or digits with one of the units b, k, m, g, kb, mb, gb (any case, binary
// multiples). The value is not interpolated.
func (p *parser) parseShmSize(d *serviceDraft, f keyValue) {
	raw, ok := p.scalar(f.value, f.path)
	if !ok {
		return
	}
	invalid := func() {
		p.add(f.value, f.path, CodeShmSizeInvalid,
			"shm_size "+strconv.Quote(raw)+" is not a size: write bytes, or a whole number with b, k, m, g, kb, mb or gb (1g, 512m)", "value", raw)
	}
	m := shmRE.FindStringSubmatch(raw)
	if m == nil {
		invalid()
		return
	}
	mult, ok := shmUnits[strings.ToLower(m[2])]
	if !ok {
		invalid()
		return
	}
	n, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil || n == 0 || n > MaxShmBytes/mult || n*mult > MaxShmBytes {
		p.add(f.value, f.path, CodeShmSizeRange,
			"shm_size "+strconv.Quote(raw)+" must be above 0 and at most "+maxShmText, "value", raw, "max", maxShmText)
		return
	}
	d.svc.ShmBytes = n * mult
}
