//go:build !linux

package netnsdial

import (
	"context"
	"net"
)

func dial(context.Context, int, string, Verify) (net.Conn, error) { return nil, ErrUnsupported }
