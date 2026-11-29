package hermes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func writeHistoryPage(w http.ResponseWriter, session string, offset int, rows []json.RawMessage) {
	page := historyPage{Object: "list", SessionID: session, Data: rows}
	page.Pagination.Limit = HistoryPageSize
	page.Pagination.Offset = offset
	page.Pagination.Order = "oldest"
	page.Pagination.Returned = len(rows)
	json.NewEncoder(w).Encode(page)
}
func historyRows(offset, count int) []json.RawMessage {
	rows := make([]json.RawMessage, count)
	for i := range rows {
		rows[i] = json.RawMessage(fmt.Sprintf(`{"id":%d,"session_id":"root","role":"user","content":"row"}`, offset+i+1))
	}
	return rows
}

func TestHistoryExportsAllOldestPagesAndNativeToolPairing(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/api/sessions/root/messages" || r.URL.Query().Get("limit") != "500" || r.URL.Query().Get("order") != "oldest" || r.URL.Query().Get("include_compacted") != "true" {
			t.Error("incorrect native history request")
		}
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		if offset == 0 {
			writeHistoryPage(w, "continuation", offset, historyRows(offset, HistoryPageSize))
			return
		}
		if offset != 500 {
			t.Error("unexpected page offset")
		}
		writeHistoryPage(w, "continuation", offset, []json.RawMessage{
			json.RawMessage(`{"id":501,"role":"assistant","content":"","tool_calls":[{"id":"call1","type":"function","function":{"name":"terminal","arguments":"{\"command\":\"ls\"}"}}]}`),
			json.RawMessage(`{"id":502,"role":"tool","tool_call_id":"call1","tool_name":"terminal","content":"中文 binary.txt","reasoning_content":"native"}`),
		})
	}))
	defer server.Close()
	data, err := (&Client{HTTP: server.Client()}).History(context.Background(), server.URL, "token", "traffic", "root")
	if err != nil {
		t.Fatal(err)
	}
	var result historyPage
	if json.Unmarshal(data, &result) != nil || !result.Complete || result.Total != 502 || len(result.Data) != 502 || result.SessionID != "continuation" || result.Pagination.Order != "oldest" || result.Pagination.Returned != 502 || calls.Load() != 2 {
		t.Fatal("complete export contract violated")
	}
	if !strings.Contains(string(result.Data[500]), `"tool_calls":[`) || !strings.Contains(string(result.Data[501]), `"tool_call_id":"call1"`) || !strings.Contains(string(result.Data[501]), "中文") {
		t.Fatal("native tool pairing or structured rows were rewritten")
	}
}

func TestHistoryRejectsUnstableMalformedAndUnboundedPages(t *testing.T) {
	for _, mode := range []string{"tip-changed", "offset", "missing-pagination", "count", "null-message", "max-count", "total-bytes"} {
		t.Run(mode, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
				rows := historyRows(offset, HistoryPageSize)
				tip := "tip"
				switch mode {
				case "tip-changed":
					if offset > 0 {
						tip = "new_tip"
					}
				case "offset":
					offset++
				case "missing-pagination":
					fmt.Fprint(w, `{"object":"list","session_id":"tip","data":[]}`)
					return
				case "count":
					fmt.Fprint(w, `{"object":"list","session_id":"tip","data":[],"pagination":{"limit":500,"offset":0,"order":"oldest","returned":1}}`)
					return
				case "null-message":
					rows = []json.RawMessage{json.RawMessage(`null`)}
				case "total-bytes":
					for i := range rows {
						rows[i] = json.RawMessage(`{"content":"` + strings.Repeat("x", 10000) + `"}`)
					}
				}
				writeHistoryPage(w, tip, offset, rows)
			}))
			defer server.Close()
			_, err := (&Client{HTTP: server.Client()}).History(context.Background(), server.URL, "token", "traffic", "root")
			if err == nil {
				t.Fatal("partial or invalid export silently accepted")
			}
			if (mode == "max-count" || mode == "total-bytes") && !errors.Is(err, ErrResponseLimit) {
				t.Fatal("wrong export limit error", err)
			}
			if calls.Load() > MaxHistoryMessages/HistoryPageSize+1 {
				t.Fatal("history pagination exceeded bounded request count")
			}
		})
	}
}

func TestHistoryExactPageBoundaryRequiresEOFAndCancellationStopsPaging(t *testing.T) {
	var calls atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call := calls.Add(1)
		if call == 1 {
			writeHistoryPage(w, "tip", 0, historyRows(0, HistoryPageSize))
			return
		}
		cancel()
		<-r.Context().Done()
	}))
	defer server.Close()
	started := time.Now()
	_, err := (&Client{HTTP: server.Client()}).History(ctx, server.URL, "token", "traffic", "root")
	if err == nil || calls.Load() != 2 || time.Since(started) > 2*time.Second {
		t.Fatal("cancelled export was accepted or did not stop promptly")
	}
}

func TestHistoryFullPageIsNotMistakenForEOF(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		if offset == 0 {
			writeHistoryPage(w, "tip", 0, historyRows(0, HistoryPageSize))
		} else {
			writeHistoryPage(w, "tip", offset, []json.RawMessage{})
		}
	}))
	defer server.Close()
	data, err := (&Client{HTTP: server.Client()}).History(context.Background(), server.URL, "token", "traffic", "root")
	var result historyPage
	if err != nil || json.Unmarshal(data, &result) != nil || !result.Complete || result.Total != HistoryPageSize || calls.Load() != 2 {
		t.Fatal("exact native page boundary did not require an EOF read", err)
	}
}
