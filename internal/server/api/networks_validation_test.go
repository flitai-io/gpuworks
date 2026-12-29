package api

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/netplan"
)

func TestNetworksAPIRejectsReservedManagementName(t *testing.T) {
	n := newNetworkAPI(t)

	existing := n.expect(n.admin, http.MethodPost, "/api/v1/networks",
		`{"name":"storage-a","roles":["compute"],"type":"host_ethernet","cidr":"10.13.0.0/24"}`, http.StatusCreated)
	idPath := fmt.Sprintf("/api/v1/networks/%d", int(existing["id"].(float64)))

	for _, reserved := range []string{netplan.ManagementName, strings.ToUpper(netplan.ManagementName), "Management", " management "} {
		body := fmt.Sprintf(`{"name":%q,"roles":["compute"],"type":"host_ethernet","cidr":"10.13.0.0/24"}`, reserved)
		n.expectCode(http.MethodPost, "/api/v1/networks", body, http.StatusConflict, ErrorNetworkNameTaken)
		n.expectCode(http.MethodPut, idPath, body, http.StatusConflict, ErrorNetworkNameTaken)
	}
	// Updating a non-existent network keeps 404 precedence.
	n.expectCode(http.MethodPut, "/api/v1/networks/999",
		`{"name":"management","roles":["compute"],"type":"host_ethernet"}`, http.StatusNotFound, ErrorNetworkNotFound)

	list := n.expect(n.admin, http.MethodGet, "/api/v1/networks", "", http.StatusOK)
	items := list["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("expected builtin management + storage-a only, got %d items: %v", len(items), items)
	}
	mgmt := items[0].(map[string]any)
	other := items[1].(map[string]any)
	if mgmt["builtin"] != true || mgmt["name"] != netplan.ManagementName || other["name"] != "storage-a" {
		t.Fatalf("unexpected network list items: %v", items)
	}
}

func TestNetworksAPIConcurrentDuplicateCreateAndRename(t *testing.T) {
	n := newNetworkAPI(t)

	const (
		rounds  = 8
		workers = 4
	)
	for round := range rounds {
		name := fmt.Sprintf("ut-race-n%d", round)
		body := fmt.Sprintf(`{"name":%q,"roles":["compute"],"type":"host_ethernet","cidr":"10.77.%d.0/24"}`, name, round)
		type outcome struct {
			status int
			body   map[string]any
		}
		out := make([]outcome, workers)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for w := range workers {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-start
				status, resp := n.do(n.admin, http.MethodPost, "/api/v1/networks", body)
				out[idx] = outcome{status: status, body: resp}
			}(w)
		}
		close(start)
		wg.Wait()

		var created, conflicts int
		for _, res := range out {
			switch res.status {
			case http.StatusCreated:
				created++
			case http.StatusConflict:
				if res.body["code"] != ErrorNetworkNameTaken {
					t.Fatalf("round %d conflict code = %v, want %s (%v)", round, res.body["code"], ErrorNetworkNameTaken, res.body)
				}
				conflicts++
			default:
				t.Fatalf("round %d unexpected status %d body=%v", round, res.status, res.body)
			}
		}
		if created != 1 || conflicts != workers-1 {
			t.Fatalf("round %d: created=%d conflicts=%d, want 1 and %d", round, created, conflicts, workers-1)
		}
	}

	// Concurrent PUT renames of distinct networks to the same target name.
	a := n.expect(n.admin, http.MethodPost, "/api/v1/networks", `{"name":"rename-a","roles":["compute"],"type":"host_ethernet"}`, http.StatusCreated)
	b := n.expect(n.admin, http.MethodPost, "/api/v1/networks", `{"name":"rename-b","roles":["compute"],"type":"host_ethernet"}`, http.StatusCreated)
	paths := []string{
		fmt.Sprintf("/api/v1/networks/%d", int(a["id"].(float64))),
		fmt.Sprintf("/api/v1/networks/%d", int(b["id"].(float64))),
	}
	const renameBody = `{"name":"rename-shared","roles":["compute"],"type":"host_ethernet"}`
	type outcome struct {
		status int
		body   map[string]any
	}
	results := make([]outcome, len(paths))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i, path := range paths {
		wg.Add(1)
		go func(idx int, p string) {
			defer wg.Done()
			<-start
			status, resp := n.do(n.admin, http.MethodPut, p, renameBody)
			results[idx] = outcome{status: status, body: resp}
		}(i, path)
	}
	close(start)
	wg.Wait()

	var ok, conflicts int
	for _, res := range results {
		switch res.status {
		case http.StatusOK:
			ok++
		case http.StatusConflict:
			if res.body["code"] != ErrorNetworkNameTaken {
				t.Fatalf("rename conflict code = %v, want %s (%v)", res.body["code"], ErrorNetworkNameTaken, res.body)
			}
			conflicts++
		default:
			t.Fatalf("rename unexpected status %d body=%v", res.status, res.body)
		}
	}
	if ok != 1 || conflicts != 1 {
		t.Fatalf("concurrent rename: ok=%d conflicts=%d, want 1 and 1", ok, conflicts)
	}
}
