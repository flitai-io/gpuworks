package liveexpand

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
)

// RegisterHandlers attaches the live-expansion endpoints to r. Mutating calls
// (/expand/adopt, /expand/promote) are gated via a non-blocking atomic flag so
// no mutex is held across blocking I/O and concurrent calls fail fast with 409.
func RegisterHandlers(r RouteRegistrar, hooks Hooks) {
	if r == nil || hooks == nil {
		return
	}
	var opBusy atomic.Bool
	r.Get("/expand/capabilities", func(w http.ResponseWriter, r *http.Request) {
		WriteJSON(w, http.StatusOK, hooks.Capabilities(r.Context()))
	})
	r.Post("/expand/adopt", func(w http.ResponseWriter, r *http.Request) {
		var req AdoptRequest
		if err := decodeStrictJSON(w, r.Body, &req); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_REQUEST", err.Error())
			return
		}
		req.Listen = strings.TrimSpace(req.Listen)
		req.PublicURL = strings.TrimSpace(req.PublicURL)
		req.DatabaseAddress = strings.TrimSpace(req.DatabaseAddress)
		req.StorageTier = strings.TrimSpace(req.StorageTier)
		req.BackupImagePath = strings.TrimSpace(req.BackupImagePath)
		if req.Listen == "" || req.PublicURL == "" || req.DatabaseAddress == "" {
			writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "listen, public_url, and database_address are required")
			return
		}
		if !opBusy.CompareAndSwap(false, true) {
			writeError(w, http.StatusConflict, "LIVE_EXPAND_IN_PROGRESS", "another live expansion operation is already in progress")
			return
		}
		defer opBusy.Store(false)
		resp, err := hooks.Adopt(r.Context(), req)
		if err != nil {
			writeHookError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, resp)
	})
	r.Post("/expand/promote", func(w http.ResponseWriter, r *http.Request) {
		var req PromoteRequest
		if r.Body != nil {
			if err := decodeStrictJSONAllowEmpty(w, r.Body, &req); err != nil {
				writeError(w, http.StatusBadRequest, "INVALID_REQUEST", err.Error())
				return
			}
		}
		if !opBusy.CompareAndSwap(false, true) {
			writeError(w, http.StatusConflict, "LIVE_EXPAND_IN_PROGRESS", "another live expansion operation is already in progress")
			return
		}
		defer opBusy.Store(false)
		resp, err := hooks.Promote(r.Context(), req)
		if err != nil {
			writeHookError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, resp)
	})
}

// WriteBackupImage atomically writes a live consistent SQLite snapshot image
// to path without overwriting an existing file or following symlinks anywhere
// along its ancestor directory chain.
func WriteBackupImage(path string, image []byte) (int64, error) {
	if strings.TrimSpace(path) == "" {
		return 0, errors.New("backup image path is required")
	}
	if len(image) == 0 {
		return 0, errors.New("backup image is empty")
	}
	clean := filepath.Clean(path)
	if !filepath.IsAbs(clean) {
		return 0, fmt.Errorf("backup image path must be absolute: %s", path)
	}
	if _, err := os.Lstat(clean); err == nil {
		return 0, fmt.Errorf("backup image path already exists: %s", clean)
	} else if !errors.Is(err, os.ErrNotExist) {
		return 0, err
	}
	dir := filepath.Dir(clean)
	if err := checkNoAncestorSymlinks(dir); err != nil {
		return 0, err
	}
	tmp, err := os.CreateTemp(dir, ".gpuworks-expand-snapshot-*")
	if err != nil {
		return 0, err
	}
	tmpPath := tmp.Name()
	cleanup := func(cause error) (int64, error) {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return 0, cause
	}
	if err := tmp.Chmod(0o600); err != nil {
		return cleanup(err)
	}
	n, err := tmp.Write(image)
	if err != nil {
		return cleanup(err)
	}
	if err := tmp.Sync(); err != nil {
		return cleanup(err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return 0, err
	}
	if err := os.Link(tmpPath, clean); err != nil {
		_ = os.Remove(tmpPath)
		return 0, err
	}
	_ = os.Remove(tmpPath)
	if parent, err := os.Open(dir); err == nil {
		_ = parent.Sync()
		_ = parent.Close()
	}
	return int64(n), nil
}

func checkNoAncestorSymlinks(dir string) error {
	for cur := filepath.Clean(dir); ; cur = filepath.Dir(cur) {
		info, err := os.Lstat(cur)
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("backup image parent must not contain symlinks: %s", cur)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return nil
		}
	}
}

func decodeStrictJSON(w http.ResponseWriter, body io.ReadCloser, dst any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, body, 16<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("unexpected trailing JSON content")
	}
	return nil
}

func decodeStrictJSONAllowEmpty(w http.ResponseWriter, body io.ReadCloser, dst any) error {
	raw, err := io.ReadAll(io.LimitReader(http.MaxBytesReader(w, body, 16<<10), 16<<10))
	if err != nil {
		return err
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("unexpected trailing JSON content")
	}
	return nil
}

// WriteJSON encodes payload as no-store JSON with status.
func WriteJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	WriteJSON(w, status, ErrorBody{Code: code, Error: message})
}

func writeHookError(w http.ResponseWriter, err error) {
	var se *StatusError
	if errors.As(err, &se) && se.Status >= 400 && se.Status < 600 {
		writeError(w, se.Status, se.Code, se.Error())
		return
	}
	if errors.Is(err, ErrUnavailable) {
		writeError(w, http.StatusConflict, "LIVE_EXPAND_UNAVAILABLE", err.Error())
		return
	}
	writeError(w, http.StatusInternalServerError, "LIVE_EXPAND_FAILED", err.Error())
}
