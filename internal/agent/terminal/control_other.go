//go:build !unix

package terminal

import (
	"context"
	"errors"
)

const ControlSocketName = "agent.sock"

func ControlSocketPath(stateDir string) string { return "" }

func StartControlServer(context.Context, string, *Policy, PersistFunc) error { return nil }

func SendControlRequest(string, ControlRequest) (ControlResponse, error) {
	return ControlResponse{}, errors.New("local web-terminal control socket is only supported on Unix systems")
}
