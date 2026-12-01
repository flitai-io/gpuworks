package appentry

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/messages"
)

func productCode(err error) string {
	var p *messages.ProductError
	if errors.As(err, &p) {
		return p.Code()
	}
	return ""
}

// The console's ticket endpoint gets the instance's entry port from the
// instances and a URL on it; refusals come back as product errors.
func TestTicketForTheConsole(t *testing.T) {
	h := newHarness(t, nil)
	ticket, err := h.svc.Ticket(t.Context(), testInst, "https://gpu.example.com:8800", testSession, testAdmin.ID)
	if err != nil || ticket.EntryPort != h.port || !strings.HasPrefix(ticket.URL, "https://gpu.example.com:"+strconv.Itoa(h.port)+"/?"+TicketParam+"=") {
		t.Fatalf("ticket = %+v, %v", ticket, err)
	}
	// Redeemed at the entry, it opens the app.
	u, _ := url.Parse(ticket.URL)
	resp := h.get("/?" + u.RawQuery)
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound || len(resp.Cookies()) != 1 {
		t.Fatalf("redeem: %d %v", resp.StatusCode, resp.Cookies())
	}

	// What the instances refuse is passed on.
	if _, err := h.svc.Ticket(t.Context(), "app-00000000dead", testConsole, testSession, testAdmin.ID); productCode(err) != messages.ErrorAppInstanceNotFound {
		t.Fatalf("missing instance: %v", err)
	}
	// An entry without ports.
	empty := h.newService(nil)
	if _, err := empty.Ticket(t.Context(), testInst, testConsole, testSession, testAdmin.ID); productCode(err) != messages.ErrorAppEntryNotConfigured {
		t.Fatalf("no ports: %v", err)
	}
	// A full ticket table.
	for i := 0; i < MaxTickets; i++ {
		if _, err := h.svc.IssueTicket(TicketRequest{InstanceID: testInst, EntryPort: h.port, ConsoleOrigin: testConsole, SessionHash: testSession, UserID: 7}); err != nil {
			break
		}
	}
	if _, err := h.svc.Ticket(t.Context(), testInst, testConsole, testSession, testAdmin.ID); productCode(err) != messages.ErrorAppEntryBusy {
		t.Fatalf("full table: %v", err)
	}
	// A console origin that is no origin.
	if _, err := empty.IssueTicket(TicketRequest{}); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("empty request: %v", err)
	}
	if _, err := h.newService([]int{h.port}).Ticket(t.Context(), testInst, "ftp://x", testSession, 7); err == nil || productCode(err) != "" {
		t.Fatalf("bad origin: %v", err)
	}
}

// In entry mode port too, an identity header the browser sends is replaced.
func TestPortEntryReplacesAClientIdentity(t *testing.T) {
	seen := make(chan []string, 1)
	h := newHarness(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Header.Values(IdentityHeader)
		w.WriteHeader(http.StatusNoContent)
	}))
	c := h.login()
	resp := getWith(t, h.base()+"/", http.Header{IdentityHeader: {"forged.value"}}, c)
	resp.Body.Close()
	got := <-seen
	if len(got) != 1 || got[0] == "forged.value" {
		t.Fatalf("identity headers %q", got)
	}
	if _, err := VerifyIdentity(got[0], NewIdentityKeys(testMaster).Secret(testInst), h.clock.now()); err != nil {
		t.Fatal(err)
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// Serve opens every entry address or none, serves the entry on each, and
// closes them, upgraded connections included, when its context ends.
func TestServeOpensAllPortsOrNone(t *testing.T) {
	h := newHarness(t, nil)
	a, b := freePort(t), freePort(t)
	svc := h.newService([]int{a, b})
	h.instances.setPort(a, portInstance(1, true))

	// One address taken: nothing is opened.
	taken, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", b))
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Serve(t.Context(), []string{fmt.Sprintf("127.0.0.1:%d", a), taken.Addr().String()}, nil); err == nil {
		t.Fatal("served with an address taken")
	}
	if conn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", a)); err == nil {
		conn.Close()
		t.Fatal("the free address was left open")
	}
	taken.Close()

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- svc.Serve(ctx, []string{fmt.Sprintf("127.0.0.1:%d", a), fmt.Sprintf("127.0.0.1:%d", b)}, nil)
	}()
	base := fmt.Sprintf("http://127.0.0.1:%d", a)
	var resp *http.Response
	deadline := time.Now().Add(5 * time.Second)
	for {
		req, _ := http.NewRequest(http.MethodGet, base+"/", nil)
		if resp, err = client().Do(req); err == nil || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("entry without a cookie: %d", resp.StatusCode)
	}
	// The other port has no instance.
	resp = getWith(t, fmt.Sprintf("http://127.0.0.1:%d/", b), nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("port without an instance: %d", resp.StatusCode)
	}
	// An open connection is closed with the entry.
	conn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", b))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	time.Sleep(50 * time.Millisecond)
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Read(make([]byte, 1)); err == nil {
		t.Fatal("connection left open")
	}
	if c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", a)); err == nil {
		c.Close()
		t.Fatal("listener left open")
	}
	if err := svc.Serve(t.Context(), nil, nil); err != nil {
		t.Fatalf("no addresses: %v", err)
	}
}
