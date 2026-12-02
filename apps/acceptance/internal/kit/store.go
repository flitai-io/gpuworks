package kit

import (
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// ErrRunNotFound is returned for an id that is malformed or names no run.
var ErrRunNotFound = errors.New("run not found")

// ErrUnknownKind is returned for a kind no job of the app writes.
var ErrUnknownKind = errors.New("unknown kind of run")

// Entry is one run directory as the viewer sees it. Result is nil while the
// run has not written its record yet (running, or killed before it could).
type Entry struct {
	ID string
	// Kind is the job whose directory holds the run.
	Kind   *Kind
	Header *Header
	// Result is the record as the kind decoded it (a pointer to its type).
	Result any
	// Started is when the run started: its record's, or, before it wrote
	// one, when its directory was made. The list is ordered by it.
	Started time.Time
}

// Finished reports whether the run wrote its record.
func (e Entry) Finished() bool { return e.Result != nil }

// Store reads the run records under a data directory, the records of each
// kind in runs/<job>/. Anything else below runs/ (a directory no kind
// owns, a stray file) is not a run of this app and is passed over. Every
// access goes through an os.Root opened on the data directory, so neither
// an id nor a symbolic link inside it can reach a file outside.
type Store struct {
	DataDir string
	// App, when set, keeps only the records this app wrote.
	App   string
	Kinds []*Kind
	// Logf reports run directories that were skipped; nil discards.
	Logf func(format string, args ...any)
}

func (s Store) logf(format string, args ...any) {
	if s.Logf != nil {
		s.Logf(format, args...)
	}
}

func (s Store) open() (*os.Root, error) { return os.OpenRoot(s.DataDir) }

// Kind returns the kind of job's records.
func (s Store) Kind(job string) (*Kind, bool) {
	for _, k := range s.Kinds {
		if k.Job == job {
			return k, true
		}
	}
	return nil, false
}

// List returns the runs of the kind job ("" for every kind) newest first.
// A run directory whose result.json cannot be read or decoded is skipped
// and reported, not fatal; a data directory with no runs yet is an empty
// list.
func (s Store) List(job string) ([]Entry, error) {
	kinds := s.Kinds
	if job != "" {
		k, ok := s.Kind(job)
		if !ok {
			return nil, ErrUnknownKind
		}
		kinds = []*Kind{k}
	}
	root, err := s.open()
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	var out []Entry
	for _, k := range kinds {
		dir, err := root.Open(path.Join(RunsDir, k.Job))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		names, err := dir.Readdirnames(-1)
		_ = dir.Close()
		if err != nil {
			return nil, err
		}
		for _, id := range names {
			if !ValidRunID(id) {
				continue
			}
			e, err := s.read(root, k, id)
			if err != nil {
				s.logf("skip run %s/%s: %v", k.Job, id, err)
				continue
			}
			out = append(out, e)
		}
	}
	// Newest first across kinds, by when each run started: a platform run
	// ID (GPUWORKS_JOB_RUN_ID) says nothing of time, unlike the IDs made
	// off the platform.
	slices.SortStableFunc(out, func(a, b Entry) int {
		if c := b.Started.Compare(a.Started); c != 0 {
			return c
		}
		return cmp.Compare(b.ID, a.ID)
	})
	return out, nil
}

// Get returns the run id, whichever kind it is. A malformed id is
// ErrRunNotFound before any file is opened.
func (s Store) Get(id string) (Entry, error) {
	if !ValidRunID(id) {
		return Entry{}, ErrRunNotFound
	}
	root, err := s.open()
	if err != nil {
		return Entry{}, ErrRunNotFound
	}
	defer root.Close()
	for _, k := range s.Kinds {
		e, err := s.read(root, k, id)
		if err == nil {
			return e, nil
		}
		// A corrupt record is not shown, the same as in the list.
		if !errors.Is(err, fs.ErrNotExist) {
			s.logf("run %s/%s: %v", k.Job, id, err)
		}
	}
	return Entry{}, ErrRunNotFound
}

func (s Store) read(root *os.Root, k *Kind, id string) (Entry, error) {
	dir := path.Join(RunsDir, k.Job, id)
	info, err := root.Lstat(dir)
	if err != nil {
		return Entry{}, err
	}
	if !info.IsDir() {
		return Entry{}, fs.ErrNotExist
	}
	data, err := readFile(root, path.Join(dir, ResultFile), maxResultBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return Entry{ID: id, Kind: k, Started: info.ModTime().UTC()}, nil
	}
	if err != nil {
		return Entry{}, err
	}
	var h Header
	if err := json.Unmarshal(data, &h); err != nil {
		return Entry{}, err
	}
	if h.ID != id || h.Status == "" {
		return Entry{}, errors.New("result.json does not describe this run")
	}
	if s.App != "" && h.App != s.App {
		return Entry{}, errors.New("result.json is a record of app " + h.App)
	}
	if h.Job != k.Job {
		return Entry{}, errors.New("result.json is a record of job " + h.Job)
	}
	r, err := k.decode(data)
	if err != nil {
		return Entry{}, err
	}
	return Entry{ID: id, Kind: k, Header: &h, Result: r, Started: h.StartedAt}, nil
}

// maxResultBytes bounds result.json; a bigger one is treated as corrupt.
const maxResultBytes = 8 << 20

func readFile(root *os.Root, name string, limit int64) ([]byte, error) {
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New(name + " is too large")
	}
	return data, nil
}

// LogTail returns up to maxLines last lines of the output.log of run id of
// the kind job, read from at most its last maxBytes. A line the tool
// rewrote with '\r' shows as its last rewrite, the way a terminal would
// show it. Invalid UTF-8 is replaced.
func (s Store) LogTail(job, id string, maxBytes int64, maxLines int) ([]string, error) {
	if _, ok := s.Kind(job); !ok || !ValidRunID(id) {
		return nil, ErrRunNotFound
	}
	root, err := s.open()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.Open(path.Join(RunsDir, job, id, LogFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	offset := max(info.Size()-maxBytes, 0)
	data, err := io.ReadAll(io.NewSectionReader(f, offset, info.Size()-offset))
	if err != nil {
		return nil, err
	}
	text := string(data)
	if offset > 0 {
		// The first line was cut by the window; drop it.
		if i := strings.IndexByte(text, '\n'); i >= 0 {
			text = text[i+1:]
		}
	}
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	if !utf8.ValidString(text) {
		text = strings.ToValidUTF8(text, "�")
	}
	var lines []string
	for _, l := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
		if i := strings.LastIndexByte(strings.TrimRight(l, "\r"), '\r'); i >= 0 {
			l = l[i+1:]
		}
		lines = append(lines, strings.TrimRight(l, "\r"))
	}
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return lines, nil
}
