package cubesandbox

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func (c *Client) deletePublic(ctx context.Context, id string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, strings.TrimRight(c.cfg.SDK.APIURL, "/")+"/sandboxes/"+url.PathEscape(id), nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-API-Key", c.cfg.SDK.APIKey)
	client := &http.Client{Timeout: 60 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return &UnknownOutcomeError{OperationID: id, Err: err}
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNotFound {
		c.mu.Lock()
		delete(c.credentials, id)
		delete(c.handles, id)
		c.mu.Unlock()
		return nil
	}
	return fmt.Errorf("CubeSandbox DELETE returned HTTP %d", resp.StatusCode)
}
