package suite

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/kit"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/platformapi"
)

// PresetsFile is the name of the editable presets in the app's data
// directory.
const PresetsFile = "presets.json"

//go:embed presets.json
var builtinPresets []byte

// Presets are the suite presets: data, not code. The app ships them in
// presets.json and copies that file into the app's data directory on first
// start, where an administrator may edit it; the edited copy is read when
// a suite form is drawn.
type Presets struct {
	Schema  int      `json:"schema"`
	Presets []Preset `json:"presets"`
}

// Preset is one named list of steps.
type Preset struct {
	Name            string           `json:"name"`
	Title           platformapi.Text `json:"title"`
	Description     platformapi.Text `json:"description"`
	BusyWaitMinutes int              `json:"busy_wait_minutes"`
	Steps           []PresetStep     `json:"steps"`
}

// PresetStep is one step of a preset; ID defaults to the test's name.
type PresetStep struct {
	ID             string            `json:"id,omitempty"`
	Test           string            `json:"test"`
	Params         map[string]string `json:"params"`
	Scope          Scope             `json:"scope"`
	Needs          []string          `json:"needs,omitempty"`
	StopNodeOnFail bool              `json:"stop_node_on_fail"`
}

// StepID is the step's ID.
func (s PresetStep) StepID() string {
	if s.ID != "" {
		return s.ID
	}
	return s.Test
}

var presetName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// Builtin is the presets the app ships.
func Builtin() Presets {
	var p Presets
	if err := json.Unmarshal(builtinPresets, &p); err != nil {
		panic("built-in presets: " + err.Error())
	}
	return p
}

// ParsePresets reads a presets file and checks its shape: schema 1, named
// presets (unique), each with at least one step of a scope the app knows.
// Whether the tests exist is checked against the platform's catalog when a
// suite is made from a preset.
func ParsePresets(raw []byte) (Presets, error) {
	var p Presets
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return Presets{}, err
	}
	var errs []error
	if p.Schema != 1 {
		errs = append(errs, fmt.Errorf("schema %d, want 1", p.Schema))
	}
	seen := map[string]bool{}
	for i, pr := range p.Presets {
		switch {
		case !presetName.MatchString(pr.Name):
			errs = append(errs, fmt.Errorf("preset %d: name %q", i+1, pr.Name))
		case seen[pr.Name]:
			errs = append(errs, fmt.Errorf("preset %s twice", pr.Name))
		case pr.Title.EN == "" || pr.Title.ZH == "":
			errs = append(errs, fmt.Errorf("preset %s: title in en and zh", pr.Name))
		case len(pr.Steps) == 0:
			errs = append(errs, fmt.Errorf("preset %s: no step", pr.Name))
		}
		seen[pr.Name] = true
		for j, st := range pr.Steps {
			if st.Scope != PerNode && st.Scope != Cluster {
				errs = append(errs, fmt.Errorf("preset %s step %d: scope %q (per_node or cluster)", pr.Name, j+1, st.Scope))
			}
		}
	}
	if len(p.Presets) == 0 {
		errs = append(errs, errors.New("no preset"))
	}
	return p, errors.Join(errs...)
}

// LoadPresets reads the editable presets in dataDir, writing the shipped
// ones there first when the file is missing. A file that does not parse
// leaves the shipped presets in use, and the error says why.
func LoadPresets(dataDir string) (Presets, error) {
	path := filepath.Join(dataDir, PresetsFile)
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		// Best effort: a read-only data directory keeps the shipped ones.
		_ = os.WriteFile(path, builtinPresets, 0o644)
		return Builtin(), nil
	}
	if err != nil {
		return Builtin(), fmt.Errorf("read %s: %w", PresetsFile, err)
	}
	p, err := ParsePresets(raw)
	if err != nil {
		return Builtin(), fmt.Errorf("%s: %s; the shipped presets are used", PresetsFile, kit.ErrorText(err))
	}
	return p, nil
}

// Preset is the preset named name.
func (p Presets) Preset(name string) (Preset, bool) {
	for _, pr := range p.Presets {
		if pr.Name == name {
			return pr, true
		}
	}
	return Preset{}, false
}

// SuiteSteps makes the suite steps of a preset over the catalog. A step of a
// test the catalog lacks is an error.
func (pr Preset) SuiteSteps(cat Catalog) ([]Step, error) {
	var out []Step
	for _, st := range pr.Steps {
		t, ok := cat.Test(st.Test)
		if !ok {
			return nil, fmt.Errorf("preset %s: unknown test %s", pr.Name, st.Test)
		}
		step := StepFor(t, st.StepID(), copyParams(st.Params), append([]string(nil), st.Needs...), st.StopNodeOnFail)
		step.Scope = st.Scope
		out = append(out, step)
	}
	return out, nil
}

func copyParams(p map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range p {
		out[k] = v
	}
	return out
}
