//go:build unix

package terminal

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"
)

// ControlSocketName is the 0600 local Unix domain socket under the agent's
// state directory used by `gpuworks-agent web-terminal`.
const ControlSocketName = "agent.sock"

// ControlSocketPath returns the path to the local agent control socket.
func ControlSocketPath(stateDir string) string {
	return filepath.Join(stateDir, ControlSocketName)
}

// StartControlServer binds <stateDir>/agent.sock with permissions 0600 and
// serves local policy status/update requests until ctx is cancelled.
func StartControlServer(ctx context.Context, stateDir string, policy *Policy, persist PersistFunc) error {
	if stateDir == "" || policy == nil {
		return nil
	}
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return err
	}
	sockPath := ControlSocketPath(stateDir)
	_ = os.Remove(sockPath)

	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		return fmt.Errorf("listen local control socket %s: %w", sockPath, err)
	}
	if err := os.Chmod(sockPath, 0o600); err != nil {
		_ = ln.Close()
		_ = os.Remove(sockPath)
		return fmt.Errorf("chmod %s 0600: %w", sockPath, err)
	}

	go func() {
		<-ctx.Done()
		_ = ln.Close()
		_ = os.Remove(sockPath)
	}()

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				if errors.Is(err, net.ErrClosed) || ctx.Err() != nil {
					return
				}
				continue
			}
			go handleControlConn(c, policy, persist)
		}
	}()
	return nil
}

func handleControlConn(c net.Conn, policy *Policy, persist PersistFunc) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))

	var req ControlRequest
	scanner := bufio.NewScanner(c)
	scanner.Buffer(make([]byte, 4096), 64*1024)
	if !scanner.Scan() {
		return
	}
	if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
		writeControlResp(c, ControlResponse{Error: "invalid request: " + err.Error()})
		return
	}
	switch req.Op {
	case "status":
		writeControlResp(c, ControlResponse{OK: true, Status: policy.Status()})
	case "update":
		st, err := policy.Apply(req, persist)
		if err != nil {
			writeControlResp(c, ControlResponse{Error: err.Error()})
			return
		}
		writeControlResp(c, ControlResponse{OK: true, Status: st})
	default:
		writeControlResp(c, ControlResponse{Error: "unknown op " + req.Op})
	}
}

func writeControlResp(c net.Conn, resp ControlResponse) {
	b, err := json.Marshal(resp)
	if err != nil {
		return
	}
	b = append(b, '\n')
	_, _ = c.Write(b)
}

// SendControlRequest connects to the running agent's local control socket and
// executes req. If the socket does not exist or refuses connection, the error
// wraps os.ErrNotExist / net.OpError so callers can detect a stopped agent.
func SendControlRequest(stateDir string, req ControlRequest) (ControlResponse, error) {
	sockPath := ControlSocketPath(stateDir)
	conn, err := net.DialTimeout("unix", sockPath, 3*time.Second)
	if err != nil {
		return ControlResponse{}, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))

	payload, err := json.Marshal(req)
	if err != nil {
		return ControlResponse{}, err
	}
	payload = append(payload, '\n')
	if _, err := conn.Write(payload); err != nil {
		return ControlResponse{}, err
	}
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 4096), 64*1024)
	if !scanner.Scan() {
		if err := scanner.Err(); err != nil {
			return ControlResponse{}, err
		}
		return ControlResponse{}, errors.New("agent closed control socket without reply")
	}
	var resp ControlResponse
	if err := json.Unmarshal(scanner.Bytes(), &resp); err != nil {
		return ControlResponse{}, err
	}
	if !resp.OK {
		return resp, errors.New(resp.Error)
	}
	return resp, nil
}
