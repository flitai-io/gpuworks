package suite

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/kit"
)

// Store keeps each suite's state as suites/<id>.json in the instance's
// data directory: the suite is the instance's (its runs are the
// instance's run group), so another instance of the app does not see it.
type Store struct {
	Dir string
}

// SuitesDir is the directory below the instance data directory.
const SuitesDir = "suites"

var idPattern = regexp.MustCompile(`^acc-[0-9]{8}-[0-9]{6}-[0-9a-f]{6}$`)

// ValidID reports whether id has the shape NewID makes (it is also a run
// group name the platform accepts).
func ValidID(id string) bool { return idPattern.MatchString(id) }

// NewID is "acc-<UTC date>-<time>-<6 hex>".
func NewID(now time.Time, random io.Reader) (string, error) {
	b := make([]byte, 3)
	if _, err := io.ReadFull(random, b); err != nil {
		return "", err
	}
	return "acc-" + now.UTC().Format("20060102-150405") + "-" + hex.EncodeToString(b), nil
}

// NewIDNow is NewID with the system's randomness.
func NewIDNow(now time.Time) (string, error) { return NewID(now, rand.Reader) }

func (s Store) path(id string) string { return filepath.Join(s.Dir, SuitesDir, id+".json") }

// ErrNotFound is returned for a suite that does not exist.
var ErrNotFound = errors.New("suite not found")

// Save writes the state atomically.
func (s Store) Save(st State) error {
	if !ValidID(st.Def.ID) {
		return fmt.Errorf("suite id %q", st.Def.ID)
	}
	if err := os.MkdirAll(filepath.Join(s.Dir, SuitesDir), 0o755); err != nil {
		return err
	}
	return kit.WriteJSONAtomic(s.path(st.Def.ID), st)
}

// Load reads one suite.
func (s Store) Load(id string) (State, error) {
	if !ValidID(id) {
		return State{}, ErrNotFound
	}
	raw, err := os.ReadFile(s.path(id))
	if errors.Is(err, os.ErrNotExist) {
		return State{}, ErrNotFound
	}
	if err != nil {
		return State{}, err
	}
	var st State
	if err := json.Unmarshal(raw, &st); err != nil {
		return State{}, fmt.Errorf("suite %s: %w", id, err)
	}
	if st.Def.ID != id {
		return State{}, fmt.Errorf("suite %s: the file describes %s", id, st.Def.ID)
	}
	return st, nil
}

// List reads every suite, newest first; files that do not read are
// reported through logf and passed over.
func (s Store) List(logf func(string, ...any)) ([]State, error) {
	entries, err := os.ReadDir(filepath.Join(s.Dir, SuitesDir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []State
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || !ValidID(id) {
			continue
		}
		st, err := s.Load(id)
		if err != nil {
			if logf != nil {
				logf("skip suite %s: %v", id, err)
			}
			continue
		}
		out = append(out, st)
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].Def.CreatedAt.After(out[b].Def.CreatedAt) })
	return out, nil
}
