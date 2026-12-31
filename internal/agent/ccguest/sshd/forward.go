//go:build linux

package sshd

import (
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

const dialTimeout = 10 * time.Second

// tcpChannel is the payload of a direct-tcpip and of a forwarded-tcpip channel
// (RFC 4254, 7.2).
type tcpChannel struct {
	Host       string
	Port       uint32
	OriginHost string
	OriginPort uint32
}

// dialTCP connects a client's -L or -D, or VS Code's server, to an address as
// the container reaches it.
func (c *client) dialTCP(nch ssh.NewChannel) {
	var m tcpChannel
	if ssh.Unmarshal(nch.ExtraData(), &m) != nil || m.Port > 65535 {
		_ = nch.Reject(ssh.Prohibited, "malformed request")
		return
	}
	c.dial(nch, "tcp", net.JoinHostPort(m.Host, strconv.Itoa(int(m.Port))))
}

func (c *client) dialUnix(nch ssh.NewChannel) {
	var m struct {
		Path, Reserved string
		Reserved2      uint32
	}
	if ssh.Unmarshal(nch.ExtraData(), &m) != nil {
		_ = nch.Reject(ssh.Prohibited, "malformed request")
		return
	}
	c.dial(nch, "unix", m.Path)
}

func (c *client) dial(nch ssh.NewChannel, network, address string) {
	conn, err := net.DialTimeout(network, address, dialTimeout)
	if err != nil {
		_ = nch.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	ch, requests, err := nch.Accept()
	if err != nil {
		_ = conn.Close()
		return
	}
	go ssh.DiscardRequests(requests)
	join(ch, conn)
}

type halfCloser interface{ CloseWrite() error }

// join copies both ways until both are done, passing on each end of input.
func join(ch ssh.Channel, conn net.Conn) {
	defer ch.Close()
	defer conn.Close()
	var both sync.WaitGroup
	one := func(to io.Writer, from io.Reader) {
		_, _ = io.Copy(to, from)
		if h, ok := to.(halfCloser); ok {
			_ = h.CloseWrite()
		}
	}
	both.Go(func() { one(conn, ch) })
	both.Go(func() { one(ch, conn) })
	both.Wait()
}

type tcpForward struct {
	Host string
	Port uint32
}

type unixForward struct{ Path string }

// globalRequests serves -R, and answers the rest, such as a client's keepalive,
// with a refusal, which is an answer too.
func (c *client) globalRequests(requests <-chan *ssh.Request) {
	for req := range requests {
		ok, answer := c.global(req)
		if req.WantReply {
			_ = req.Reply(ok, answer)
		}
	}
}

func (c *client) global(req *ssh.Request) (ok bool, answer []byte) {
	var tcp tcpForward
	var unix unixForward
	switch req.Type {
	case "tcpip-forward":
		if ssh.Unmarshal(req.Payload, &tcp) != nil || tcp.Port > 65535 {
			return false, nil
		}
		port, err := c.listenTCP(tcp)
		if err != nil {
			return false, nil
		}
		if tcp.Port == 0 {
			answer = ssh.Marshal(struct{ Port uint32 }{port})
		}
		return true, answer
	case "cancel-tcpip-forward":
		return ssh.Unmarshal(req.Payload, &tcp) == nil && c.cancel(tcp.name()), nil
	case "streamlocal-forward@openssh.com":
		return ssh.Unmarshal(req.Payload, &unix) == nil && c.listenUnix(unix) == nil, nil
	case "cancel-streamlocal-forward@openssh.com":
		return ssh.Unmarshal(req.Payload, &unix) == nil && c.cancel(unix.Path), nil
	}
	return false, nil
}

func (f tcpForward) name() string { return net.JoinHostPort(f.Host, strconv.Itoa(int(f.Port))) }

// listenTCP listens for the client on the container's loopback, whatever
// address it names, as a stock sshd does.
func (c *client) listenTCP(f tcpForward) (uint32, error) {
	l, err := net.Listen("tcp", net.JoinHostPort("localhost", strconv.Itoa(int(f.Port))))
	if err != nil {
		return 0, err
	}
	port := uint32(l.Addr().(*net.TCPAddr).Port)
	asked := f.Host
	f.Port = port
	return port, c.listen(f.name(), l, func(conn net.Conn) (string, []byte) {
		from, _ := conn.RemoteAddr().(*net.TCPAddr)
		return "forwarded-tcpip", ssh.Marshal(tcpChannel{Host: asked, Port: port, OriginHost: from.IP.String(), OriginPort: uint32(from.Port)})
	})
}

func (c *client) listenUnix(f unixForward) error {
	l, err := net.Listen("unix", f.Path)
	if err != nil {
		return err
	}
	if err := c.user.give(f.Path, 0o600); err != nil {
		_ = l.Close()
		return err
	}
	return c.listen(f.Path, l, func(net.Conn) (string, []byte) {
		return "forwarded-streamlocal@openssh.com", ssh.Marshal(struct{ Path, Reserved string }{Path: f.Path})
	})
}

// listen passes every connection l accepts to the client, until the client
// cancels it or leaves.
func (c *client) listen(name string, l net.Listener, channel func(net.Conn) (kind string, payload []byte)) error {
	c.mu.Lock()
	if _, taken := c.listeners[name]; taken || c.closed {
		c.mu.Unlock()
		_ = l.Close()
		return errors.New("not listening")
	}
	c.listeners[name] = l
	c.mu.Unlock()
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				kind, payload := channel(conn)
				ch, requests, err := c.conn.OpenChannel(kind, payload)
				if err != nil {
					_ = conn.Close()
					return
				}
				go ssh.DiscardRequests(requests)
				join(ch, conn)
			}()
		}
	}()
	return nil
}

func (c *client) cancel(name string) bool {
	c.mu.Lock()
	l, ok := c.listeners[name]
	delete(c.listeners, name)
	c.mu.Unlock()
	if ok {
		_ = l.Close()
	}
	return ok
}

func (c *client) stopListening() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	for _, l := range c.listeners {
		_ = l.Close()
	}
	clear(c.listeners)
}

// forwardAgent gives the session a socket to the client's SSH agent.
func (s *session) forwardAgent() bool {
	dir, err := os.MkdirTemp("", "ssh-")
	if err != nil {
		return false
	}
	path := filepath.Join(dir, "agent.sock")
	l, err := net.Listen("unix", path)
	if err != nil {
		_ = os.RemoveAll(dir)
		return false
	}
	s.closes = append(s.closes, func() { s.cancel(path); _ = os.RemoveAll(dir) })
	if s.user.give(path, 0o600) != nil || s.user.give(dir, 0o700) != nil {
		_ = l.Close()
		return false
	}
	if s.listen(path, l, func(net.Conn) (string, []byte) { return "auth-agent@openssh.com", nil }) != nil {
		return false
	}
	s.env = append(s.env, "SSH_AUTH_SOCK="+path)
	return true
}
