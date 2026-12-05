package hermes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

const HistoryPageSize = 500
const MaxHistoryMessages = 10000

// historyPage mirrors pinned v0.22.6's public messages endpoint. The server
// resolves the requested session to its continuation tip and includes verified
// compression ancestors; it does not expand explicit fork/reset lineages.
type historyPage struct {
	Object     string            `json:"object"`
	SessionID  string            `json:"session_id"`
	Data       []json.RawMessage `json:"data"`
	Pagination struct {
		Limit    int    `json:"limit"`
		Offset   int    `json:"offset"`
		Order    string `json:"order"`
		Returned int    `json:"returned"`
	} `json:"pagination"`
	Complete bool `json:"complete"`
	Total    int  `json:"total"`
}

// History exports the public display transcript oldest-first, including archived
// compaction rows. Every native message remains raw JSON (tool-call pairing and
// structured content are preserved). Completion means pagination reached EOF,
// not a transactional snapshot: callers should export an idle workspace. A tip
// change, malformed page, timeout or size/count limit fails the whole export.
func (c *Client) History(ctx context.Context, gateway, token, traffic, session string) (json.RawMessage, error) {
	if !identity.MatchString(session) {
		return nil, errors.New("invalid Hermes session identity")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var result historyPage
	result.Object = "list"
	result.Data = make([]json.RawMessage, 0)
	remaining := MaxHistoryJSONBytes
	for offset := 0; ; offset += HistoryPageSize {
		path := fmt.Sprintf("/api/sessions/%s/messages?include_compacted=true&inline_images=false&order=oldest&limit=%d&offset=%d", session, HistoryPageSize, offset)
		response, err := c.request(ctx, gateway, token, traffic, "GET", path, nil, nil, false)
		if err != nil {
			return nil, err
		}
		data, err := boundedBody(response, remaining)
		if err != nil {
			return nil, err
		}
		remaining -= len(data)
		var page historyPage
		if json.Unmarshal(data, &page) != nil || page.Object != "list" || page.SessionID == "" || len(page.SessionID) > 1024 || page.Data == nil || page.Pagination.Offset != offset || page.Pagination.Limit != HistoryPageSize || page.Pagination.Order != "oldest" || page.Pagination.Returned != len(page.Data) || len(page.Data) > HistoryPageSize {
			return nil, errors.New("invalid Hermes session history page")
		}
		if result.SessionID != "" && result.SessionID != page.SessionID {
			return nil, errors.New("Hermes session continuation changed during history export; retry when idle")
		}
		result.SessionID = page.SessionID
		if len(result.Data)+len(page.Data) > MaxHistoryMessages {
			return nil, ErrResponseLimit
		}
		for _, message := range page.Data {
			var row map[string]json.RawMessage
			if json.Unmarshal(message, &row) != nil || row == nil {
				return nil, errors.New("invalid Hermes history message")
			}
		}
		result.Data = append(result.Data, page.Data...)
		if len(page.Data) < HistoryPageSize {
			break
		}
		if remaining <= 0 {
			return nil, ErrResponseLimit
		}
	}
	result.Complete = true
	result.Total = len(result.Data)
	result.Pagination.Limit = MaxHistoryMessages
	result.Pagination.Order = "oldest"
	result.Pagination.Returned = result.Total
	data, err := json.Marshal(result)
	if err != nil {
		return nil, errors.New("cannot encode Hermes history export")
	}
	if len(data) > MaxHistoryJSONBytes {
		return nil, ErrResponseLimit
	}
	return data, nil
}
