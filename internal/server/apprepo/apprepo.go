// Package apprepo keeps the indexes of app repositories on the server's disk
// and fetches them (docs/reference/app-index.md): an index verified once is
// stored as a bundle named by the sha256 of its bytes, which the store's
// app_repositories row records, and read back (and kept parsed in memory)
// whenever the catalog lists what is available. It fetches an added
// repository's index.json and every file it lists over HTTP, through the
// client the server reaches the outside with (its proxy settings), and
// checks each file against the index before anything is stored.
//
// The package does no database work and knows no app: package apps decides
// what is installed.
package apprepo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"sync"

	"gpuworks.ai/gpuworks/internal/appindex"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Codes of a repository that could not be read (messages.ErrorApp*).
const (
	CodeUnreachable = messages.ErrorAppRepositoryUnreachable
	CodeNotCached   = messages.ErrorAppRepositoryNotCached
)

// Error is a repository that could not be read: a stable code and its
// parameters.
type Error struct {
	Code    string
	Params  map[string]string
	Message string
}

func (e *Error) Error() string { return e.Message }

// Loaded is a verified index with its files.
type Loaded struct {
	Digest string
	Index  *appindex.Index
	Files  appindex.MemFS
}

// Cache keeps verified index bundles below root, by digest, and the ones
// read recently parsed in memory.
type Cache struct {
	root  string
	known []string

	mu     sync.Mutex
	loaded map[string]*Loaded
}

// maxLoaded bounds the parsed indexes kept in memory: a server reads a
// handful of repositories.
const maxLoaded = 16

// NewCache keeps bundles below root (created as needed); known are the
// accelerator vendors the files are linted with.
func NewCache(root string, known []string) (*Cache, error) {
	root = filepath.Clean(root)
	if root == "." || root == string(filepath.Separator) {
		return nil, errors.New("the app index cache needs a directory of its own")
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, fmt.Errorf("create the app index cache: %w", err)
	}
	return &Cache{root: root, known: known, loaded: map[string]*Loaded{}}, nil
}

var digestRE = regexp.MustCompile(`^[0-9a-f]{64}$`)

func (c *Cache) path(digest string) string { return filepath.Join(c.root, digest+".tar.gz") }

// Put verifies files as an index and stores them; it returns the bundle's
// digest and the parsed index. The same files give the same digest.
func (c *Cache) Put(files appindex.MemFS) (*Loaded, error) {
	x, err := appindex.ParseFiles(files, c.known)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := appindex.WriteBundle(&buf, files); err != nil {
		return nil, err
	}
	digest := appindex.Digest(buf.Bytes())
	target := c.path(digest)
	if _, err := os.Stat(target); err != nil {
		tmp, err := os.CreateTemp(c.root, ".bundle-*")
		if err != nil {
			return nil, err
		}
		_, werr := tmp.Write(buf.Bytes())
		if cerr := tmp.Close(); werr == nil {
			werr = cerr
		}
		if werr == nil {
			werr = os.Rename(tmp.Name(), target)
		}
		if werr != nil {
			_ = os.Remove(tmp.Name())
			return nil, werr
		}
	}
	l := &Loaded{Digest: digest, Index: x, Files: files}
	c.remember(l)
	return l, nil
}

// Load returns the stored index of digest; a digest this server holds no
// bundle for is CodeNotCached for repository.
func (c *Cache) Load(repository, digest string) (*Loaded, error) {
	if !digestRE.MatchString(digest) {
		return nil, notCached(repository)
	}
	c.mu.Lock()
	l, ok := c.loaded[digest]
	c.mu.Unlock()
	if ok {
		return l, nil
	}
	f, err := os.Open(c.path(digest))
	if errors.Is(err, os.ErrNotExist) {
		return nil, notCached(repository)
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	files, err := appindex.ReadBundle(f)
	if err != nil {
		return nil, err
	}
	x, err := appindex.ParseFiles(files, c.known)
	if err != nil {
		return nil, err
	}
	l = &Loaded{Digest: digest, Index: x, Files: files}
	c.remember(l)
	return l, nil
}

// Remove deletes a stored bundle no repository names any more.
func (c *Cache) Remove(digest string) {
	if !digestRE.MatchString(digest) {
		return
	}
	c.mu.Lock()
	delete(c.loaded, digest)
	c.mu.Unlock()
	_ = os.Remove(c.path(digest))
}

func (c *Cache) remember(l *Loaded) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.loaded) >= maxLoaded {
		for k := range c.loaded {
			delete(c.loaded, k)
			break
		}
	}
	c.loaded[l.Digest] = l
}

func notCached(repository string) error {
	return &Error{Code: CodeNotCached, Params: map[string]string{"repository": repository},
		Message: "this server holds no copy of repository " + repository + "'s index; refresh it"}
}

// LoadEmbedded parses the index embedded in the server binary.
func LoadEmbedded(files appindex.MemFS, known []string) (*Loaded, error) {
	x, err := appindex.ParseFiles(files, known)
	if err != nil {
		return nil, err
	}
	return &Loaded{Index: x, Files: files}, nil
}

// Fetch reads the index at indexURL and every file it lists (relative to
// it), each within its size limit, and verifies them; nothing is stored.
// A transport failure or a status other than 200 is CodeUnreachable; a
// file that does not verify is the index's own code (appindex.Error).
func Fetch(ctx context.Context, client *http.Client, indexURL string) (appindex.MemFS, error) {
	base, err := url.Parse(indexURL)
	if err != nil {
		return nil, unreachable(indexURL, err.Error())
	}
	raw, err := get(ctx, client, base, appindex.MaxIndexBytes)
	if err != nil {
		return nil, err
	}
	x, err := appindex.Parse(raw)
	if err != nil {
		return nil, err
	}
	files := appindex.MemFS{appindex.FileName: raw}
	for _, a := range x.Apps {
		listed := []struct {
			f     appindex.File
			limit int64
		}{}
		if a.Icon != nil {
			listed = append(listed, struct {
				f     appindex.File
				limit int64
			}{*a.Icon, appindex.MaxIconBytes})
		}
		for _, v := range a.Versions {
			listed = append(listed, struct {
				f     appindex.File
				limit int64
			}{v.Compose, appindex.MaxComposeBytes})
		}
		for _, item := range listed {
			ref, err := url.Parse(item.f.Path)
			if err != nil {
				return nil, unreachable(item.f.Path, err.Error())
			}
			data, err := get(ctx, client, base.ResolveReference(ref), item.limit)
			if err != nil {
				return nil, err
			}
			files[item.f.Path] = data
		}
	}
	return files, nil
}

// get reads one URL, refusing a body over limit.
func get(ctx context.Context, client *http.Client, u *url.URL, limit int64) ([]byte, error) {
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, unreachable(u.String(), "only http and https are read")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, unreachable(u.String(), err.Error())
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, unreachable(u.String(), err.Error())
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, unreachable(u.String(), "HTTP "+strconv.Itoa(resp.StatusCode))
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, unreachable(u.String(), err.Error())
	}
	if int64(len(data)) > limit {
		return nil, &appindex.Error{Code: appindex.CodeLimit, Params: map[string]string{"what": "file_bytes", "max": strconv.FormatInt(limit, 10)},
			Message: u.String() + " is larger than " + strconv.FormatInt(limit, 10) + " bytes"}
	}
	return data, nil
}

func unreachable(u, detail string) error {
	return &Error{Code: CodeUnreachable, Params: map[string]string{"url": u, "detail": detail},
		Message: "the app repository at " + u + " could not be read: " + detail}
}
