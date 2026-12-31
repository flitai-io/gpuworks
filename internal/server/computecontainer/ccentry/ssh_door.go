package ccentry

import (
	"context"
	"net"
	"slices"
	"sync"

	"golang.org/x/crypto/ssh"

	"gpuworks.ai/gpuworks/internal/server/sshgateway"
)

// sshDoor is the SSH gateway on its addresses.
type sshDoor struct {
	listeners
	addrs   []string
	gateway *sshgateway.Gateway
}

func (d *Doors) newSSHDoor(addrs []string) *sshDoor {
	access := SSHAccess{Containers: d.containers, Accounts: d.Accounts, Record: d.Record}
	key, err := HostKey(d.Master)
	var gateway *sshgateway.Gateway
	if err == nil {
		gateway, err = sshgateway.New(sshgateway.Config{HostKey: key, Access: access, Begin: access.begin, Log: d.Log})
	}
	if err != nil {
		d.Log.Error("ssh gateway not started", "err", err)
		return nil
	}
	d.Log.Info("ssh gateway for compute containers", "addrs", addrs, "host_key", ssh.FingerprintSHA256(key.PublicKey()))
	return &sshDoor{listeners: listeners{log: d.Log}, addrs: slices.Clone(addrs), gateway: gateway}
}

func (s *sshDoor) serve(ctx context.Context) {
	var wg sync.WaitGroup
	for _, addr := range s.addrs {
		wg.Go(func() {
			s.keep(ctx, addr, func(l net.Listener) error { return s.gateway.Serve(ctx, l) })
		})
	}
	wg.Wait()
}

func (s *sshDoor) recheck(_ context.Context, container string) {
	if container == "" {
		s.gateway.Recheck()
	}
}
