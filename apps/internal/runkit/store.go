package runkit

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"unicode/utf8"
)

// ErrRunNotFound is returned for an id that is malformed or names no run.
var ErrRunNotFound = errors.New("run not found")

// Entry is one run directory as the viewer sees it. Result is nil while the
// run has not written its record yet (running, or killed before it could).
type Entry[R any] struct {
	ID     string
	Header *Header
	Result *R
}

// Finished reports whether the run wrote its record.
func (e Entry[R]) Finished() bool { return e.Result != nil }

// Store reads the run records under a data directory. Every access goes
// through an os.Root opened on that directory, so neither an id nor a
// symbolic link inside it can reach a file outside.
type Store[R any] struct {
	DataDir string
	// App, when set, keeps only the records this app wrote; another app's
	// records in the same directory would not decode into R.
	App string
	// Logf reports run directories that were skipped; nil discards.
	Logf func(format string, args ...any)
}

func (s Store[R]) logf(format string, args ...any) {
	if s.Logf != nil {
		s.Logf(format, args...)
	}
}

func (s Store[R]) open() (*os.Root, error) { return os.OpenRoot(s.DataDir) }

// List returns the runs newest first. A run directory whose result.json
// cannot be read or decoded is skipped and reported, not fatal; a data
// directory with no runs yet is an empty list.
func (s Store[R]) List() ([]Entry[R], error) {
	root, err := s.open()
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	dir, err := root.Open(RunsDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	names, err := dir.Readdirnames(-1)
	_ = dir.Close()
	if err != nil {
		return nil, err
	}
	slices.Sort(names)
	slices.Reverse(names)
	var out []Entry[R]
	for _, id := range names {
		if !ValidRunID(id) {
			continue
		}
		e, err := s.read(root, id)
		if err != nil {
			s.logf("skip run %s: %v", id, err)
			continue
		}
		out = append(out, e)
	}
	return out, nil
}

// Get returns the run id. A malformed id is ErrRunNotFound before any file
// is opened.
func (s Store[R]) Get(id string) (Entry[R], error) {
	if !ValidRunID(id) {
		return Entry[R]{}, ErrRunNotFound
	}
	root, err := s.open()
	if err != nil {
		return Entry[R]{}, ErrRunNotFound
	}
	defer root.Close()
	e, err := s.read(root, id)
	if err != nil {
		// A corrupt record is not shown, the same as in the list.
		if !errors.Is(err, fs.ErrNotExist) {
			s.logf("run %s: %v", id, err)
		}
		return Entry[R]{}, ErrRunNotFound
	}
	return e, nil
}

func (s Store[R]) read(root *os.Root, id string) (Entry[R], error) {
	dir := path.Join(RunsDir, id)
	info, err := root.Lstat(dir)
	if err != nil {
		return Entry[R]{}, err
	}
	if !info.IsDir() {
		return Entry[R]{}, fs.ErrNotExist
	}
	data, err := readFile(root, path.Join(dir, ResultFile), maxResultBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return Entry[R]{ID: id}, nil
	}
	if err != nil {
		return Entry[R]{}, err
	}
	var h Header
	if err := json.Unmarshal(data, &h); err != nil {
		return Entry[R]{}, err
	}
	if h.ID != id || h.Status == "" {
		return Entry[R]{}, errors.New("result.json does not describe this run")
	}
	if s.App != "" && h.App != s.App {
		return Entry[R]{}, errors.New("result.json is a record of app " + h.App)
	}
	var r R
	if err := json.Unmarshal(data, &r); err != nil {
		return Entry[R]{}, err
	}
	return Entry[R]{ID: id, Header: &h, Result: &r}, nil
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

// LogTail returns up to maxLines last lines of the run's output.log, read
// from at most its last maxBytes. A line the tool rewrote with '\r' shows
// as its last rewrite, the way a terminal would show it. Invalid UTF-8 is
// replaced.
func (s Store[R]) LogTail(id string, maxBytes int64, maxLines int) ([]string, error) {
	if !ValidRunID(id) {
		return nil, ErrRunNotFound
	}
	root, err := s.open()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.Open(path.Join(RunsDir, id, LogFile))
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
