//go:build linux

// Package sshd is the SSH server of a compute container (ADR 0173): shells,
// commands, sftp, port and agent forwarding, for the keys the node put into
// the container. It listens on the container's loopback, where the platform's
// gateway reaches it, and for a container on its node's network on the address
// its peers use.
package sshd

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"strconv"
	"time"

	"golang.org/x/crypto/ssh"

	"gpuworks.ai/gpuworks/internal/proto"
)

const (
	// handshakeTimeout bounds a connection that has not logged in.
	handshakeTimeout = 30 * time.Second
	// maxAuthTries lets a client offer every key of a well-filled agent.
	maxAuthTries = 20
)

// Config says who may log in and as what the server shows itself.
type Config struct {
	// AuthorizedKeys and HostKey are files, the first read at every login.
	AuthorizedKeys string
	HostKey        string
	// Address is where it listens besides the loopback, "" for nowhere. Only the
	// container's peers log in there, with the private key in the file PeerKey
	// that they all have: users come through the platform's gateway, which
	// checks their accounts.
	Address string
	PeerKey string
	// SFTP is the command that runs ServeSFTP. It is a process of its own,
	// so that it has the rights of the user who logged in.
	SFTP []string
	// SCP is the command that runs ServeSCP, with the client's arguments after
	// it, as the user's shell starts it. Empty leaves scp to the image.
	SCP []string
	// Started is told of every process started for a user; nil is nobody.
	Started func(pid int)
	Log     *slog.Logger
}

// Serve serves until the listener on the loopback fails, which the platform's
// gateway uses. The other one is for containers that belong together; without it
// this one is reached all the same.
func Serve(cfg Config) error {
	port := strconv.Itoa(proto.ComputeContainerSSHPort)
	l, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", port))
	if err != nil {
		return err
	}
	if cfg.Address != "" {
		more, err := net.Listen("tcp", net.JoinHostPort(cfg.Address, port))
		if err != nil {
			cfg.Log.Warn("other containers cannot log in to this one", "err", err)
		} else {
			go func() {
				if err := serve(more, cfg, cfg.peer); err != nil {
					cfg.Log.Warn("other containers cannot log in to this one any more", "err", err)
				}
			}()
		}
	}
	return serve(l, cfg, cfg.user)
}

// serve lets in at l whose key allowed has no error for.
func serve(l net.Listener, cfg Config, allowed func(offered ssh.PublicKey) error) error {
	defer l.Close()
	pem, err := os.ReadFile(cfg.HostKey)
	if err != nil {
		return err
	}
	key, err := ssh.ParsePrivateKey(pem)
	if err != nil {
		return fmt.Errorf("read the host key: %w", err)
	}
	config := &ssh.ServerConfig{
		MaxAuthTries:  maxAuthTries,
		ServerVersion: "SSH-2.0-GPUWorks",
		PublicKeyCallback: func(meta ssh.ConnMetadata, offered ssh.PublicKey) (*ssh.Permissions, error) {
			if err := allowed(offered); err != nil {
				return nil, err
			}
			_, err := lookup(meta.User())
			return nil, err
		},
		AuthLogCallback: func(meta ssh.ConnMetadata, method string, err error) {
			var missing unknownUserError
			if errors.As(err, &missing) {
				cfg.Log.Warn("ssh login refused", "err", err)
			}
		},
	}
	config.AddHostKey(key)
	for {
		c, err := l.Accept()
		if err != nil {
			return err
		}
		go login(c, config, cfg)
	}
}

var errNotAllowed = errors.New("the key may not log in here")

// peer: offered belongs to the private key the container's peers have.
func (c Config) peer(offered ssh.PublicKey) error {
	pem, err := os.ReadFile(c.PeerKey)
	if err != nil {
		return err
	}
	key, err := ssh.ParsePrivateKey(pem)
	if err != nil {
		return err
	}
	if !bytes.Equal(key.PublicKey().Marshal(), offered.Marshal()) {
		return errNotAllowed
	}
	return nil
}

// user: the file of keys has offered.
func (c Config) user(offered ssh.PublicKey) error {
	list, err := os.ReadFile(c.AuthorizedKeys)
	if err != nil {
		return err
	}
	want := offered.Marshal()
	for len(list) > 0 {
		key, _, _, rest, err := ssh.ParseAuthorizedKey(list)
		if err != nil {
			break // no further key
		}
		if bytes.Equal(key.Marshal(), want) {
			return nil
		}
		list = rest
	}
	return errNotAllowed
}

func login(c net.Conn, config *ssh.ServerConfig, cfg Config) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(handshakeTimeout))
	conn, channels, requests, err := ssh.NewServerConn(c, config)
	if err != nil {
		return
	}
	_ = c.SetDeadline(time.Time{})
	defer conn.Close()
	user, err := lookup(conn.User())
	if err != nil {
		return
	}
	client := &client{conn: conn, user: user, cfg: cfg, listeners: map[string]net.Listener{}}
	defer client.stopListening()
	go client.globalRequests(requests)
	for nch := range channels {
		switch nch.ChannelType() {
		case "session":
			go client.session(nch)
		case "direct-tcpip":
			go client.dialTCP(nch)
		case "direct-streamlocal@openssh.com":
			go client.dialUnix(nch)
		default:
			_ = nch.Reject(ssh.UnknownChannelType, "unsupported channel type")
		}
	}
}
