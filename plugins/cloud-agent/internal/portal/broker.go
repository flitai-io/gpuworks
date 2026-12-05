package portal

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"gpuworks.ai/cloud-agent/internal/app"
	"gpuworks.ai/cloud-agent/internal/store"
	"gpuworks.ai/gpuworks/pkg/extapi"
)

// Broker has no configurable upstream. Credentials bind one active workspace
// generation, and Host revalidates the immutable deployment epoch per request.
type Broker struct {
	HostClient          *http.Client
	HostToken           string
	Store               *store.Store
	Secret              []byte
	Life                *app.Lifecycle
	bufferToolResponses atomic.Bool
}

func (b *Broker) Token(workspace store.Workspace) string {
	lease, err := b.Store.Lease(context.Background(), workspace.ID)
	if err != nil {
		return ""
	}
	return b.tokenForLease(workspace, lease)
}

func (b *Broker) tokenForLease(workspace store.Workspace, lease store.Lease) string {
	digest := hmac.New(sha256.New, b.Secret)
	_, _ = digest.Write([]byte(workspace.UserID + "\x00" + workspace.ID + "\x00" + lease.BrokerGeneration))
	return workspace.ID + "." + hex.EncodeToString(digest.Sum(nil))
}

func (b *Broker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" || r.URL.Path != "/v1/chat/completions" {
		http.NotFound(w, r)
		return
	}
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	workspaceID, _, valid := strings.Cut(token, ".")
	if !valid {
		fail(w, 401, errors.New("invalid broker credential"))
		return
	}

	// Read the bounded request before authorization. A lease can be revoked while
	// a sender stalls its body; no stale pre-read check grants dispatch authority.
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(time.Now().Add(10 * time.Second))
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8<<20))
	_ = controller.SetReadDeadline(time.Time{})
	if err != nil {
		fail(w, 400, err)
		return
	}
	workspace, err := b.Store.WorkspaceByID(r.Context(), workspaceID)
	if err != nil || b.Life == nil {
		fail(w, 401, errors.New("invalid broker credential"))
		return
	}
	_, release, err := b.Life.RunningActivity(r.Context(), workspace, func(lease store.Lease) error {
		if lease.BrokerGeneration == "" || lease.BrokerExpiresAt <= time.Now().Unix() || !hmac.Equal([]byte(token), []byte(b.tokenForLease(workspace, lease))) {
			return errors.New("inactive or expired broker credential")
		}
		return nil
	})
	if err != nil {
		fail(w, 403, errors.New("sandbox lease is inactive or its credential was revoked"))
		return
	}
	defer release()

	var request map[string]json.RawMessage
	if err = json.Unmarshal(body, &request); err != nil {
		fail(w, 400, err)
		return
	}
	if request == nil {
		fail(w, 400, errors.New("inference request must be a JSON object"))
		return
	}
	if workspace.AgentKind == "hermes" {
		if err = boundHermesOutput(request, workspace.Model); err != nil {
			fail(w, 400, err)
			return
		}
	}
	bufferedMode, includeUsage, err := toolBufferRequest(request, b.bufferToolResponses.Load())
	if err != nil {
		fail(w, 400, err)
		return
	}
	request["model"], _ = json.Marshal(workspace.Model.Model)
	body, err = json.Marshal(request)
	if err != nil {
		fail(w, 400, err)
		return
	}
	upstream, err := http.NewRequestWithContext(r.Context(), "POST", "http://host/v1/deployments/"+workspace.DeploymentID+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		fail(w, 500, err)
		return
	}
	upstream.Header.Set(extapi.HeaderInstanceEpoch, workspace.Model.InstanceEpoch)
	upstream.Header.Set(extapi.HeaderHostInstance, workspace.Model.ID)
	upstream.Header.Set("Content-Type", "application/json")
	upstream.Header.Set("Authorization", "Bearer "+b.HostToken)
	response, err := b.HostClient.Do(upstream)
	if err != nil {
		fail(w, 502, err)
		return
	}
	defer response.Body.Close()
	if bufferedMode {
		bufferedToolResponse(w, response, includeUsage)
		return
	}
	w.Header().Set("Content-Type", response.Header.Get("Content-Type"))
	w.WriteHeader(response.StatusCode)
	buffer := make([]byte, 32768)
	for {
		size, readErr := response.Body.Read(buffer)
		if size > 0 {
			if _, err = w.Write(buffer[:size]); err != nil {
				return
			}
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
		}
		if readErr != nil {
			return
		}
	}
}

func (b *Broker) SetBufferToolResponses(enabled bool) { b.bufferToolResponses.Store(enabled) }
