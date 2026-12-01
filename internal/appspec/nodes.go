package appspec

import "strconv"

// MaxJobNodes bounds x-gpuworks.job.nodes.max.
const MaxJobNodes = 64

// NodeRange is how many nodes a run of a job may span. A job without
// x-gpuworks.job.nodes is {1, 1}.
type NodeRange struct {
	Min, Max int
}

// MultiNode reports whether a run of the job may span several nodes: the
// job is then given the rank variables.
func (j *Job) MultiNode() bool { return j.Nodes.Max > 1 }

// parseNodes reads x-gpuworks.job.nodes: {min, max}. An absent min is 1 and
// an absent max is min. d.nodesBad is set when the range is unusable, so
// what depends on it is not reported a second time.
func (p *parser) parseNodes(d *serviceDraft, j *Job, f keyValue) {
	kvs, ok := p.mapping(f.value, f.path)
	if !ok {
		d.nodesBad = true
		return
	}
	lo, hi := 1, 0
	maxAt := f
	hasMax := false
	good := true
	for _, kv := range kvs {
		switch kv.key {
		case "min":
			v, ok := p.integer(kv.value, kv.path)
			if !ok {
				good = false
				continue
			}
			if v < 1 {
				p.add(kv.value, kv.path, CodeNodesMin, "min must be 1 or more, not "+strconv.Itoa(v), "min", strconv.Itoa(v))
				good = false
			}
			lo = v
		case "max":
			v, ok := p.integer(kv.value, kv.path)
			if !ok {
				good = false
				continue
			}
			hasMax, hi, maxAt = true, v, kv
			if v > MaxJobNodes {
				p.add(kv.value, kv.path, CodeNodesMax, "max must be at most "+strconv.Itoa(MaxJobNodes)+", not "+strconv.Itoa(v),
					"max", strconv.Itoa(v), "limit", strconv.Itoa(MaxJobNodes))
				good = false
			}
		default:
			p.unknownKey(kv, "min, max")
			good = false
		}
	}
	if good && !hasMax {
		hi = lo
	}
	if good && hi < lo {
		p.add(maxAt.value, maxAt.path, CodeNodesRange, "max ("+strconv.Itoa(hi)+") is below min ("+strconv.Itoa(lo)+")",
			"min", strconv.Itoa(lo), "max", strconv.Itoa(hi))
		good = false
	}
	if !good {
		d.nodesBad = true
		return
	}
	j.Nodes = NodeRange{Min: lo, Max: hi}
}
