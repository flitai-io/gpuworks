package computecontainer

import (
	"testing"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
)

type entryAt struct {
	noEntry
	http *dto.ComputeContainerDoorState
}

func (e entryAt) State() dto.ComputeContainerEntryState {
	return dto.ComputeContainerEntryState{HTTP: e.http}
}

func TestHTTPPortsUnderTheConsolesHostNameAreReported(t *testing.T) {
	at := func(host string) *dto.ComputeContainerDoorState {
		return &dto.ComputeContainerDoorState{Host: host, Port: "20000"}
	}
	for name, tc := range map[string]struct {
		http   *dto.ComputeContainerDoorState
		origin string
		same   bool
	}{
		"no entry":                         {nil, "http://gpu.example.com:8800", false},
		"the same name on another port":    {at("gpu.example.com"), "https://GPU.example.com:8800", true},
		"another name":                     {at("apps.example.com"), "https://gpu.example.com", false},
		"a wildcard domain":                {at("*.gpu.example.com"), "https://gpu.example.com", false},
		"the same IPv6 address":            {at("fd00::1"), "http://[fd00::1]:8800", true},
		"a console asked without a header": {at("gpu.example.com"), "http://", false},
	} {
		s := &Service{Config: Config{Entry: entryAt{http: tc.http}}}
		if got := s.EntryState(tc.origin).HTTPOnConsoleHost; got != tc.same {
			t.Errorf("%s: %v", name, got)
		}
	}
}
