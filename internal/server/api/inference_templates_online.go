package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"net/http"
	"path"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/distribution"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func (a *apiHandlers) onlineTemplateRoutes(r chi.Router) {
	r.Get("/inference-templates/channels", a.templateChannels)
	r.Get("/inference-templates/channels/{channel}", a.listOnlineTemplates)
	r.Get("/inference-templates/channels/{channel}/spec", a.onlineTemplateDetail)
	r.Post("/inference-templates/channels/{channel}", a.importOnlineTemplate)
}

// The picker gets its choices from the publisher's registry. Selecting one
// does not change the distribution channel used for upgrades.
func (a *apiHandlers) templateChannels(w http.ResponseWriter, r *http.Request) {
	selected := a.channelName()
	if !distribution.KnownChannel(selected) {
		selected = distribution.Channels[0]
	}
	// This endpoint must work on the first boot of an air-gapped server.
	choices := dto.TemplateChannels{Channels: distribution.Channels, DefaultChannel: selected}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, choices)
}

type onlineCatalogFlight struct {
	publication distribution.TemplateCatalog
	done        chan struct{}
	cancel      context.CancelFunc
	waiters     int
	result      *onlineCatalogResult
}

// Browsing is an explicit request. Its index must not advance the system
// update clock or suppress the next automatic check's fleet report.
type onlineCatalogCache struct {
	index    distribution.CheckCache
	mu       sync.Mutex
	last     *onlineCatalogResult
	inflight map[distribution.TemplateCatalog]*onlineCatalogFlight
}

func (a *apiHandlers) templateChannel(channel string) *onlineCatalogCache {
	entry, _ := a.onlineCatalogs.LoadOrStore(channel, &onlineCatalogCache{})
	return entry.(*onlineCatalogCache)
}

// Each channel retains one immutable result. A different signed publication
// immediately supersedes both successful downloads and previous failures.
type onlineCatalogResult struct {
	publication distribution.TemplateCatalog
	archive     inferencecatalog.Archive
	list        dto.OnlineTemplateList
	failedAt    time.Time
	downloadErr error
	parseErr    error
}

func (a *apiHandlers) readOnlineCatalog(w http.ResponseWriter, r *http.Request, expected string) *onlineCatalogResult {
	channel := chi.URLParam(r, "channel")
	if !distribution.KnownChannel(channel) {
		writeProductError(w, http.StatusBadRequest, ErrorUpdateChannelInvalid, "unknown template channel", map[string]any{"channel": channel})
		return nil
	}
	client := a.d.Outside.channel()
	if !client.HasChannel() {
		// Only explicit spec requests use the community catalog. Keep the
		// server's outbound policy and leave its update client untouched.
		client = distribution.Community().Client(client.HTTP)
	}
	ctx, cancel := context.WithTimeout(r.Context(), updatesTimeout)
	defer cancel()

	cache := a.templateChannel(channel)
	fetched, err, _ := cache.index.Probe(ctx, client, channel, r.Method == http.MethodPost, nil)
	if err != nil {
		if ctx.Err() != nil {
			writeProductError(w, http.StatusGatewayTimeout, ErrorUpdateSourcesUnavailable, ctx.Err().Error(), map[string]any{"detail": ctx.Err().Error()})
			return nil
		}
		writeProductError(w, http.StatusBadGateway, ErrorUpdateSourcesUnavailable, "no distribution source served a valid index", map[string]any{"detail": err.Error()})
		return nil
	}
	publication := fetched.Index.TemplateCatalog
	if publication == nil {
		writeNotPublished(w, "template_catalog")
		return nil
	}
	if expected != "" && publication.PackageDigest != expected {
		writeProductError(w, http.StatusConflict, ErrorOnlineCatalogChanged, "the selected catalog changed; reload it before importing", nil)
		return nil
	}
	if publication.SchemaVersion > inferencecatalog.PackageSchemaVersion {
		writeProductError(w, http.StatusConflict, ErrorUpdateCatalogIncompatible, "the published inference template catalog needs a newer server",
			map[string]any{"schema_version": publication.SchemaVersion, "supported": inferencecatalog.PackageSchemaVersion})
		return nil
	}
	result := cache.load(ctx, client, fetched)
	if result.downloadErr != nil {
		if ctx.Err() != nil && (errors.Is(result.downloadErr, context.Canceled) || errors.Is(result.downloadErr, context.DeadlineExceeded)) {
			writeProductError(w, http.StatusGatewayTimeout, ErrorUpdateSourcesUnavailable, ctx.Err().Error(), map[string]any{"detail": ctx.Err().Error()})
			return nil
		}
		writeDownloadFailed(w, publication.File, result.downloadErr)
		return nil
	}
	if result.parseErr != nil {
		writeOfficialCatalogRejected(w, result.parseErr)
		return nil
	}
	return result
}

// load serves cached snapshots without blocking on network I/O and coalesces
// concurrent downloads per signed publication off-lock. Waiters abort promptly
// on ctx.Done() without cancelling another reader's download.
func (c *onlineCatalogCache) load(ctx context.Context, client *distribution.Client, fetched *distribution.Fetched) *onlineCatalogResult {
	publication := *fetched.Index.TemplateCatalog
	c.mu.Lock()
	if last := c.last; last != nil && last.publication == publication &&
		(last.failedAt.IsZero() || time.Since(last.failedAt) < distribution.FailedCheckTTL) {
		c.mu.Unlock()
		return last
	}
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return &onlineCatalogResult{publication: publication, downloadErr: err}
	}
	flight := c.inflight[publication]
	if flight == nil {
		if c.inflight == nil {
			c.inflight = make(map[distribution.TemplateCatalog]*onlineCatalogFlight)
		}
		loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), updatesTimeout)
		flight = &onlineCatalogFlight{
			publication: publication,
			done:        make(chan struct{}),
			cancel:      cancel,
			waiters:     1,
		}
		c.inflight[publication] = flight
		c.mu.Unlock()
		go c.runLoad(loadCtx, flight, client, fetched)
	} else {
		flight.waiters++
		c.mu.Unlock()
	}

	select {
	case <-flight.done:
		return flight.result
	case <-ctx.Done():
		c.mu.Lock()
		flight.waiters--
		if flight.waiters == 0 {
			if c.inflight[publication] == flight {
				delete(c.inflight, publication)
			}
			flight.cancel()
		}
		c.mu.Unlock()
		return &onlineCatalogResult{publication: publication, downloadErr: ctx.Err()}
	}
}

func (c *onlineCatalogCache) runLoad(loadCtx context.Context, flight *onlineCatalogFlight, client *distribution.Client, fetched *distribution.Fetched) {
	publication := flight.publication
	result := &onlineCatalogResult{publication: publication}
	completed := false
	defer func() {
		if !completed {
			result.downloadErr = errors.New("online catalog load panicked")
			result.failedAt = time.Now().UTC()
		}
		c.mu.Lock()
		if c.inflight[publication] == flight {
			delete(c.inflight, publication)
		}
		// A cancelled client says nothing about the publication.
		if completed && loadCtx.Err() == nil {
			c.last = result
		}
		flight.result = result
		close(flight.done)
		c.mu.Unlock()
		flight.cancel()
	}()

	raw, _, err := client.ReadFile(loadCtx, fetched, publication.File)
	if err != nil {
		result.downloadErr = err
	} else {
		result.archive, _, result.parseErr = inferencecatalog.ReadPackageArchiveTolerant(bytes.NewReader(raw))
	}
	if result.downloadErr != nil || result.parseErr != nil {
		result.failedAt = time.Now().UTC()
	} else {
		result.list = onlineTemplateList(result.archive)
	}
	completed = true
}

func onlineTemplateList(archive inferencecatalog.Archive) dto.OnlineTemplateList {
	var items []dto.OnlineTemplateSpec
	for _, model := range archive.Package.Catalog.Models {
		for _, spec := range model.Specs {
			items = append(items, dto.OnlineTemplateSpec{
				ModelID: model.ModelID, SpecName: spec.Name, Engine: spec.Engine,
				DisplayNameZHCN: spec.DisplayNameZHCN, DisplayNameEN: spec.DisplayNameEN,
			})
		}
	}
	return dto.NewList(items)
}

func (a *apiHandlers) listOnlineTemplates(w http.ResponseWriter, r *http.Request) {
	snapshot := a.readOnlineCatalog(w, r, "")
	if snapshot == nil {
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, dto.OnlineTemplates{
		Channel: chi.URLParam(r, "channel"), OnlineTemplateList: snapshot.list, CanImport: canRequest(r, auth.ActionTemplatesManage),
		Version: snapshot.publication.Version, PackageDigest: snapshot.publication.PackageDigest,
	})
}

type onlineSpecSelection struct {
	ModelID       string `json:"model_id"`
	SpecName      string `json:"spec_name"`
	PackageDigest string `json:"package_digest"`
	Overwrite     bool   `json:"overwrite"`
}

type onlineSpec struct {
	publication *distribution.TemplateCatalog
	rows        []store.InferenceModel
	files       fs.FS
}

// Details and imports resolve the exact same signed selection. A catalog
// replaced after the list was opened must be reviewed again.
func (a *apiHandlers) onlineSelection(w http.ResponseWriter, r *http.Request, req onlineSpecSelection) *onlineSpec {
	digest, err := hex.DecodeString(req.PackageDigest)
	if err != nil || len(digest) != sha256.Size || req.ModelID == "" || req.SpecName == "" {
		writeProductError(w, http.StatusBadRequest, ErrorOnlineSelectionRequired, "select a model and spec from an online catalog", nil)
		return nil
	}
	snapshot := a.readOnlineCatalog(w, r, req.PackageDigest)
	if snapshot == nil {
		return nil
	}
	catalog, tree, err := snapshot.archive.SelectSpec(req.ModelID, req.SpecName)
	if errors.Is(err, fs.ErrNotExist) {
		writeProductError(w, http.StatusNotFound, ErrorOnlineSpecUnavailable, "the selected spec is unavailable", nil)
		return nil
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, inferencecatalog.DocumentInvalid(err))
		return nil
	}
	rows, err := inferencecatalog.ToFlatStoreModels(catalog)
	if err != nil {
		writeErr(w, http.StatusBadRequest, inferencecatalog.DocumentInvalid(err))
		return nil
	}
	return &onlineSpec{publication: &snapshot.publication, rows: rows, files: tree}
}

func (a *apiHandlers) onlineTemplateDetail(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	selected := a.onlineSelection(w, r, onlineSpecSelection{ModelID: q.Get("model_id"), SpecName: q.Get("spec_name"), PackageDigest: q.Get("package_digest")})
	if selected == nil {
		return
	}
	model := inferenceTemplateView(selected.rows[0])
	for target, name := range map[*string]string{&model.ReadmeZHCNContent: model.ReadmeZHCN, &model.ReadmeENContent: model.ReadmeEN} {
		if name == "" {
			continue
		}
		data, err := fs.ReadFile(selected.files, path.Join("models", model.ModelID, name))
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		*target = string(data)
	}
	attachSpecGuides(&model)
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, model)
}

func (a *apiHandlers) importOnlineTemplate(w http.ResponseWriter, r *http.Request) {
	var req onlineSpecSelection
	if !decodeJSONBody(w, r, &req) {
		return
	}
	selected := a.onlineSelection(w, r, req)
	if selected == nil {
		return
	}
	spec := inferencecatalog.OnlineSpec{Rows: selected.rows, Files: selected.files, Channel: chi.URLParam(r, "channel"), Version: selected.publication.Version}
	templateID, err := a.auditedTemplateLibrary(r).ImportOnline(spec, req.Overwrite)
	if err != nil {
		writeTemplateLibraryErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, dto.OnlineTemplateImported{Channel: spec.Channel, TemplateID: templateID, SpecName: req.SpecName, Version: spec.Version})
}
