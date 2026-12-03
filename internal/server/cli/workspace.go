package cli

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/coder/websocket"
)

// The workspace commands (docs/reference/cli.md "gpuworks workspace"):
// reach a tcp port of a workspace through the platform's tunnel
// (GET /api/v1/app-workspaces/{id}/tunnel/{port}), as an administrator's API
// key. proxy joins stdin and stdout to the port (an SSH ProxyCommand);
// forward listens on a local port and carries each connection.

const workspaceUsage = `  gpuworks workspace proxy [--server URL] [--token TOKEN] [--insecure] WORKSPACE PORT
                          join stdin/stdout to a tcp port of a workspace (an SSH ProxyCommand)
  gpuworks workspace forward [--server URL] [--token TOKEN] [--insecure] [--listen ADDR] WORKSPACE PORT [LOCAL_PORT]
                          carry connections to 127.0.0.1:LOCAL_PORT to a tcp port of a workspace
                          (--server and --token default to $GPUWORKS_SERVER and $GPUWORKS_TOKEN)`

// workspaceCommand runs `gpuworks workspace ...`: 0 done, 1 the tunnel
// failed, 2 a usage error.
func workspaceCommand(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage:\n"+workspaceUsage)
		return 2
	}
	switch args[0] {
	case "proxy":
		return workspaceProxy(ctx, args[1:], stdin, stdout, stderr)
	case "forward":
		return workspaceForward(ctx, args[1:], stdout, stderr)
	case "help", "-h", "--help":
		fmt.Fprintln(stderr, "usage:\n"+workspaceUsage)
		return 0
	default:
		fmt.Fprintf(stderr, "unknown workspace subcommand %q\nusage:\n%s\n", args[0], workspaceUsage)
		return 2
	}
}

// tunnelTarget is where a workspace command connects.
type tunnelTarget struct {
	url      string
	token    string
	insecure bool
}

// workspaceFlags reads the flags both commands take; the positional
// arguments come back after them.
func workspaceFlags(name string, args []string, stderr io.Writer, listen *string) (tunnelTarget, []string, int) {
	fs := flag.NewFlagSet("workspace "+name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	server := fs.String("server", os.Getenv("GPUWORKS_SERVER"), "the server's address (https://host:8800)")
	token := fs.String("token", os.Getenv("GPUWORKS_TOKEN"), "an administrator's API key")
	insecure := fs.Bool("insecure", false, "accept a server certificate that does not verify")
	if listen != nil {
		fs.StringVar(listen, "listen", "127.0.0.1", "the local address to listen on")
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return tunnelTarget{}, nil, 0
		}
		return tunnelTarget{}, nil, 2
	}
	rest := fs.Args()
	if len(rest) < 2 {
		fmt.Fprintln(stderr, "usage:\n"+workspaceUsage)
		return tunnelTarget{}, nil, 2
	}
	u, err := tunnelURL(*server, rest[0], rest[1])
	if err != nil {
		fmt.Fprintln(stderr, err)
		return tunnelTarget{}, nil, 2
	}
	if strings.TrimSpace(*token) == "" {
		fmt.Fprintln(stderr, "a token is required: --token or $GPUWORKS_TOKEN (an administrator's API key)")
		return tunnelTarget{}, nil, 2
	}
	return tunnelTarget{url: u, token: strings.TrimSpace(*token), insecure: *insecure}, rest, -1
}

// tunnelURL is the WebSocket address of port of workspace id on server.
func tunnelURL(server, id, port string) (string, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(server), "/"))
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("--server %q is not a server address (https://host:8800)", server)
	}
	switch u.Scheme {
	case "https":
		u.Scheme = "wss"
	case "http":
		u.Scheme = "ws"
	default:
		return "", fmt.Errorf("--server %q must be an http or https address", server)
	}
	if id == "" || port == "" || strings.ContainsAny(id+port, "/?#") {
		return "", errors.New("the workspace and the port are a workspace ID and a port name")
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/api/v1/app-workspaces/" + url.PathEscape(id) + "/tunnel/" + url.PathEscape(port)
	return u.String(), nil
}

// dial opens one tunnel connection.
func (t tunnelTarget) dial(ctx context.Context) (net.Conn, error) {
	opts := &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + t.token}}}
	if t.insecure {
		opts.HTTPClient = &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}} //nolint:gosec // asked for with --insecure
	}
	c, resp, err := websocket.Dial(ctx, t.url, opts)
	if err != nil {
		if resp != nil {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			return nil, fmt.Errorf("the server refused the tunnel (%s): %s", resp.Status, strings.TrimSpace(string(body)))
		}
		return nil, err
	}
	c.SetReadLimit(1 << 20)
	return websocket.NetConn(ctx, c, websocket.MessageBinary), nil
}

func workspaceProxy(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	target, _, code := workspaceFlags("proxy", args, stderr, nil)
	if code >= 0 {
		return code
	}
	conn, err := target.dial(ctx)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	pipe(conn, stdin, stdout)
	return 0
}

// pipe copies stdin to conn and conn to stdout until conn ends (or stdin
// ends and the far side closes).
func pipe(conn net.Conn, in io.Reader, out io.Writer) {
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(conn, in)
		// The far end may still answer after our side is done: keep
		// reading until it closes.
		close(done)
	}()
	_, _ = io.Copy(out, conn)
	_ = conn.Close()
	select {
	case <-done:
	default:
	}
}

func workspaceForward(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	listen := ""
	target, rest, code := workspaceFlags("forward", args, stderr, &listen)
	if code >= 0 {
		return code
	}
	local := "0"
	if len(rest) > 2 {
		if n, err := strconv.Atoi(rest[2]); err != nil || n < 0 || n > 65535 {
			fmt.Fprintf(stderr, "local port %q is not a port\n", rest[2])
			return 2
		}
		local = rest[2]
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(listen, local))
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fmt.Fprintf(stdout, "forwarding %s to port %s of %s\n", ln.Addr(), rest[1], rest[0])
	return serveForward(ctx, ln, target, stderr)
}

// serveForward carries every connection ln accepts until ctx ends.
func serveForward(ctx context.Context, ln net.Listener, target tunnelTarget, stderr io.Writer) int {
	stop := context.AfterFunc(ctx, func() { _ = ln.Close() })
	defer stop()
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		local, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return 0
			}
			fmt.Fprintln(stderr, err)
			return 1
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer local.Close()
			remote, err := target.dial(ctx)
			if err != nil {
				fmt.Fprintln(stderr, err)
				return
			}
			go func() {
				_, _ = io.Copy(remote, local)
				_ = remote.Close()
			}()
			_, _ = io.Copy(local, remote)
			_ = remote.Close()
		}()
	}
}
