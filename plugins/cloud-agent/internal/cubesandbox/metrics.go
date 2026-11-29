package cubesandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	sdk "github.com/tencentcloud/CubeSandbox/sdk/go"
	"time"
)

// Each CubeSandbox is a dedicated MicroVM kernel. Reading guest /proc measures
// that sandbox's actual CPU time and used memory, rather than node totals or
// CPU/memory quotas. Sampling does not run for paused sandboxes, since connect
// would wake them. Paused means Cube completed resource release.
const sampleCommand = `python3 - <<'PY'
import json,time,os

def cpu():
    v=list(map(int,open('/proc/stat').readline().split()[1:9]))
    return sum(v),v[3]+v[4]
a,ai=cpu();time.sleep(0.2);b,bi=cpu()
m={}
for line in open('/proc/meminfo'):
    k,v=line.split(':',1);m[k]=int(v.strip().split()[0])*1024
print(json.dumps({'cpu':100*(1-(bi-ai)/(b-a)) if b>a else 0,'cpu_count':max(1,os.cpu_count() or 1),'used':m['MemTotal']-m['MemAvailable'],'total':m['MemTotal']}))
PY`

func (c *Client) Metrics(ctx context.Context, s Scope, id string) (Metrics, error) {
	v, err := c.Observe(ctx, s, id)
	if err != nil {
		return Metrics{}, err
	}
	if !v.Known {
		return Metrics{}, errors.New("sandbox absent or ownership mismatch")
	}
	m := Metrics{SandboxID: id, Source: "CubeSandbox guest kernel /proc", Scope: "sandbox", ObservedAt: time.Now().UTC()}
	if v.State == "paused" {
		m.Available = true
		m.Source = "CubeAPI paused state (MicroVM resources released)"
		return m, nil
	}
	if !v.Running {
		return m, nil
	}
	c.mu.Lock()
	handle := c.handles[id]
	c.mu.Unlock()
	if handle == nil {
		return m, nil
	}
	// Never Connect from a monitor. The plugin disables proxy auto-resume, so
	// a pause racing this read fails the sample rather than waking the VM.
	out, err := handle.Commands().Run(ctx, sampleCommand, sdk.CommandOptions{Timeout: 5 * time.Second})
	if err != nil {
		return m, err
	}
	if out.ExitCode != 0 {
		return m, fmt.Errorf("sandbox metrics sampler exited %d", out.ExitCode)
	}
	if err = m.setMeasuredSample([]byte(out.Stdout)); err != nil {
		return m, err
	}
	return m, nil
}

// CPUCount comes from this MicroVM's guest kernel, not the selected template
// quota. /proc/stat yields an average across vCPUs; expose its sum so 100 percent
// consistently means one fully occupied vCPU.
func (m *Metrics) setMeasuredSample(raw []byte) error {
	var sample struct {
		CPU      float64 `json:"cpu"`
		CPUCount int     `json:"cpu_count"`
		Used     uint64  `json:"used"`
		Total    uint64  `json:"total"`
	}
	if err := json.Unmarshal(raw, &sample); err != nil {
		return fmt.Errorf("decode sandbox metrics: %w", err)
	}
	if sample.Total == 0 || sample.Used > sample.Total || sample.CPUCount < 1 || sample.CPU < 0 || sample.CPU > 100 {
		return errors.New("invalid sandbox resource sample")
	}
	m.Available = true
	// Docker-style CPU usage: 100 percent means one fully occupied vCPU.
	m.CPUCount = sample.CPUCount
	m.CPUUsagePercent = sample.CPU * float64(sample.CPUCount)
	m.MemoryUsageBytes = sample.Used
	m.MemoryLimitBytes = sample.Total
	return nil
}
