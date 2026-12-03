package apps

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/appindex"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apprepo"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Repositories (docs/how-to/run-apps.md "Available apps and repositories"):
// the apps the server can install come from indexes - the one embedded in
// the server binary (repository builtin), the official repository (read
// from the distribution channel or uploaded as a bundle) and repositories
// an administrator adds by URL. An index is verified before it is kept;
// nothing is installed or upgraded by reading one. Apps from an added
// repository are never granted anything by the platform.

type repoError = apprepo.Error

// indexSource is one repository's index as the catalog reads it.
type indexSource struct {
	name   string
	kind   string
	row    approw.Repository
	loaded *apprepo.Loaded
	err    error
}

// embeddedIndex is the index embedded in the server with the apps of it
// the server only offers: the ones its copy of apps.lock marks
// "preinstall": false (SeedBuiltin).
type embeddedIndex struct {
	loaded          *apprepo.Loaded
	notPreinstalled map[string]bool
}

// SetEmbedded parses the index embedded in the server binary (index.json
// with one version of each built-in app, and the copy of apps.lock that
// says which of them are preinstalled; without one, all are). A server
// that does not seed still lists it as the repository builtin.
func (s *Service) SetEmbedded(files fs.FS) error {
	mem, err := memFiles(files)
	if err != nil {
		return err
	}
	loaded, err := apprepo.LoadEmbedded(mem, accelerator.KnownVendors())
	if err != nil {
		return err
	}
	e := &embeddedIndex{loaded: loaded, notPreinstalled: map[string]bool{}}
	lock, err := appindex.SnapshotLock(mem)
	if err != nil {
		return err
	}
	if lock != nil {
		e.notPreinstalled = lock.NotPreinstalled()
	}
	s.embedded.Store(e)
	return nil
}

// memFiles copies the regular files of fsys into memory.
func memFiles(fsys fs.FS) (appindex.MemFS, error) {
	if mem, ok := fsys.(appindex.MemFS); ok {
		return mem, nil
	}
	out := appindex.MemFS{}
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		out[p] = data
		return nil
	})
	return out, err
}

func (s *Service) embeddedIndex() *apprepo.Loaded {
	if e, _ := s.embedded.Load().(*embeddedIndex); e != nil {
		return e.loaded
	}
	return nil
}

// embeddedPreinstalled is whether the embedded index's app is preinstalled.
func (s *Service) embeddedPreinstalled(app string) bool {
	e, _ := s.embedded.Load().(*embeddedIndex)
	return e == nil || !e.notPreinstalled[app]
}

// availableIndexes reads every repository's index: the embedded one first,
// then each repository's last verified index from this server's cache.
func (s *Service) availableIndexes(context.Context) []indexSource {
	var out []indexSource
	if l := s.embeddedIndex(); l != nil {
		out = append(out, indexSource{name: approw.RepositoryEmbedded, kind: approw.RepositoryEmbedded, loaded: l})
	}
	rows, err := s.store.AppRepositories()
	if err != nil {
		s.log.Warn("list app repositories", "err", err)
		return out
	}
	for _, row := range rows {
		src := indexSource{name: row.Name, kind: row.Kind, row: row}
		if row.IndexDigest != "" && s.indexes != nil {
			src.loaded, src.err = s.indexes.Load(row.Name, row.IndexDigest)
		}
		out = append(out, src)
	}
	return out
}

// updateSources are the repositories an installed app's newer versions are
// looked for in: the one its current version came from, and for a built-in
// app the embedded and the official ones. A hand-imported app has none.
func updateSources(app approw.App) []string {
	switch {
	case app.Source == approw.SourceBuiltin:
		return []string{approw.RepositoryEmbedded, approw.RepositoryOfficial}
	case app.Origin == approw.OriginIndex && app.Repository != "":
		return []string{app.Repository}
	case app.Origin == approw.OriginBuiltin:
		return []string{approw.RepositoryEmbedded, approw.RepositoryOfficial}
	}
	return nil
}

// updateAvailable is the newest version above the installed one that the
// app's update sources offer and this platform can install; nil when there
// is none, or the installed version names none.
func (s *Service) updateAvailable(app approw.App, sources []indexSource) *dto.AppUpdate {
	if app.Version == "" {
		return nil
	}
	var best *dto.AppUpdate
	for _, name := range updateSources(app) {
		for _, src := range sources {
			if src.name != name || src.loaded == nil {
				continue
			}
			a, ok := src.loaded.Index.Find(app.Name)
			if !ok {
				continue
			}
			for _, v := range a.Versions {
				if appindex.Compatible(a.Name, v, s.platform) != nil || versionKind(app.Version, v.Version) != versionUpgrade {
					continue
				}
				if best == nil || versionKind(best.Version, v.Version) == versionUpgrade {
					best = &dto.AppUpdate{Version: v.Version, Repository: src.name}
				}
				break
			}
		}
	}
	return best
}

// Available lists what every repository offers, by repository then name,
// with what is installed of each app; a repository whose index this server
// cannot read is listed among the errors.
func (s *Service) Available(ctx context.Context) (dto.AppAvailableList, error) {
	installed, err := s.store.ListApps()
	if err != nil {
		return dto.AppAvailableList{}, err
	}
	byName := map[string]approw.App{}
	for _, app := range installed {
		byName[app.Name] = app
	}
	out := dto.AppAvailableList{Items: []dto.AppAvailable{}, Errors: []dto.AppRepositoryProblem{}}
	for _, src := range s.availableIndexes(ctx) {
		if src.err != nil {
			out.Errors = append(out.Errors, repositoryProblem(src.name, src.err))
			continue
		}
		if src.loaded == nil {
			continue
		}
		for _, a := range src.loaded.Index.Apps {
			item := dto.AppAvailable{Repository: src.name, Name: a.Name, Title: dto.AppText{EN: a.Title.EN, ZH: a.Title.ZH},
				Description: dto.AppText{EN: a.Description.EN, ZH: a.Description.ZH}, Versions: []dto.AppAvailableVersion{}}
			if app, ok := byName[a.Name]; ok {
				item.Installed = &dto.AppAvailableInstalled{Version: app.Version, Source: app.Source, Origin: app.Origin, Repository: app.Repository}
			}
			for _, v := range a.Versions {
				item.Versions = append(item.Versions, s.availableVersion(a.Name, v))
			}
			item.Action, item.Target = availableAction(item)
			out.Items = append(out.Items, item)
		}
	}
	return out, nil
}

// availableAction is what can be done with an available app: install its
// newest installable version when nothing of its name is installed, upgrade
// to it when it is above the installed version.
func availableAction(item dto.AppAvailable) (string, string) {
	for _, v := range item.Versions {
		if !v.Installable {
			continue
		}
		switch {
		case item.Installed == nil:
			return "install", v.Version
		case versionKind(item.Installed.Version, v.Version) == versionUpgrade:
			return "upgrade", v.Version
		}
		break
	}
	return "none", ""
}

func (s *Service) availableVersion(app string, v appindex.Version) dto.AppAvailableVersion {
	out := dto.AppAvailableVersion{Version: v.Version, Requires: v.Requires.Platform, Installable: true,
		Capabilities: append([]string{}, v.Capabilities...), Changelog: dto.AppText{EN: v.Changelog.EN, ZH: v.Changelog.ZH},
		ReleasedAt: v.ReleasedAt, Images: []dto.AppAvailableImage{}}
	for _, img := range v.Images {
		out.Images = append(out.Images, dto.AppAvailableImage{Ref: img.Ref, Digest: img.Digest, Sources: append([]string{}, img.Sources...), SizeBytes: img.SizeBytes})
	}
	if err := appindex.Compatible(app, v, s.platform); err != nil {
		out.Installable = false
		out.Reason = reasonOf(err)
	}
	return out
}

// reasonOf is an index error as a code with its parameters.
func reasonOf(err error) *dto.AppReason {
	var ie *appindex.Error
	if errors.As(err, &ie) {
		return &dto.AppReason{Code: ie.Code, Params: ie.Params, Message: ie.Message}
	}
	var re *repoError
	if errors.As(err, &re) {
		return &dto.AppReason{Code: re.Code, Params: re.Params, Message: re.Message}
	}
	return &dto.AppReason{Code: messages.ErrorAppRepositoryInvalid, Params: map[string]string{"field": "index", "reason": "unreadable"}, Message: err.Error()}
}

func repositoryProblem(name string, err error) dto.AppRepositoryProblem {
	r := reasonOf(err)
	return dto.AppRepositoryProblem{Repository: name, Code: r.Code, Params: r.Params, Message: r.Message}
}

// indexVersion finds a version in a repository's index with the files to
// read it from.
func (s *Service) indexVersion(ctx context.Context, repository, app, version string) (*apprepo.Loaded, appindex.Version, error) {
	for _, src := range s.availableIndexes(ctx) {
		if src.name != repository {
			continue
		}
		if src.err != nil {
			return nil, appindex.Version{}, productOf(src.err)
		}
		if src.loaded == nil {
			break
		}
		a, ok := src.loaded.Index.Find(app)
		if !ok {
			break
		}
		v, ok := a.Find(version)
		if !ok && version == "" && len(a.Versions) > 0 {
			v, ok = &a.Versions[0], true
		}
		if !ok {
			break
		}
		return src.loaded, *v, nil
	}
	if !s.repositoryKnown(repository) {
		return nil, appindex.Version{}, repositoryNotFound(repository)
	}
	return nil, appindex.Version{}, messages.NewProductError(messages.ErrorAppIndexVersionNotFound,
		"repository "+repository+" offers no "+strings.TrimSpace(app+" "+version),
		map[string]any{"repository": repository, "app": app, "version": version})
}

func (s *Service) repositoryKnown(name string) bool {
	if name == approw.RepositoryEmbedded {
		return s.embeddedIndex() != nil
	}
	_, err := s.store.AppRepository(name)
	return err == nil
}

// indexCompose reads, verifies and lints a version's compose file.
func indexCompose(l *apprepo.Loaded, app string, v appindex.Version, platform string) (string, error) {
	if err := appindex.Compatible(app, v, platform); err != nil {
		return "", productOf(err)
	}
	data, _, err := appindex.Compose(l.Files, app, v, accelerator.KnownVendors())
	if err != nil {
		return "", productOf(err)
	}
	return string(data), nil
}

// Install installs a version a repository offers, or moves the installed
// app (or one of its instances) to it: an install of that version's
// compose file with the request's grants (install.go), recording where it
// came from. An app installed from the embedded index anew is a built-in
// app again, which the next start keeps at least at the embedded version.
func (s *Service) Install(ctx context.Context, req dto.AppInstallRequest) (dto.AppImportResult, []dto.AppProblem, error) {
	loaded, v, err := s.indexVersion(ctx, req.Repository, req.App, req.Version)
	if err != nil {
		return dto.AppImportResult{}, nil, err
	}
	compose, err := indexCompose(loaded, req.App, v, s.platform)
	if err != nil {
		return dto.AppImportResult{}, nil, err
	}
	ir := installRequest{compose: compose, grants: req.Grants, origin: approw.OriginIndex, repository: req.Repository,
		byIndex: true, force: req.Force, instance: req.Instance, actor: req.Actor}
	if req.Repository == approw.RepositoryEmbedded {
		ir.origin, ir.repository, ir.source = approw.OriginBuiltin, "", approw.SourceBuiltin
	}
	result, problems, err := s.install(ctx, ir)
	if err == nil && len(problems) == 0 && req.Repository == approw.RepositoryEmbedded && result.App.Source == approw.SourceBuiltin {
		if err := s.store.SetAppBuiltinRemoved(req.App, false); err != nil {
			s.log.Warn("record a built-in app installed again", "app", req.App, "err", err)
		}
	}
	return result, problems, err
}

// Repositories lists the repositories: the embedded one, the official one,
// then the added ones.
func (s *Service) Repositories(ctx context.Context) ([]dto.AppRepository, error) {
	out := []dto.AppRepository{}
	for _, src := range s.availableIndexes(ctx) {
		item := dto.AppRepository{Name: src.name, Kind: src.kind, URL: src.row.URL, Serial: src.row.Serial, RefreshedAt: src.row.RefreshedAt,
			Cached: src.loaded != nil}
		if src.loaded != nil {
			item.Apps = len(src.loaded.Index.Apps)
			if src.kind == approw.RepositoryEmbedded {
				item.Serial = src.loaded.Index.Serial
			}
		}
		if src.row.ErrorCode != "" {
			item.Error = &dto.AppReason{Code: src.row.ErrorCode, Params: map[string]string{"repository": src.name}, Message: src.row.ErrorMessage}
		} else if src.err != nil {
			item.Error = reasonOf(src.err)
		}
		out = append(out, item)
	}
	return out, nil
}

var repoNameRE = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)

// AddRepository adds a repository by the URL of its index.json (http or
// https) and reads it once; a failed first read is recorded on the
// repository, not refused.
func (s *Service) AddRepository(ctx context.Context, req dto.AppRepositoryCreateRequest) (dto.AppRepository, error) {
	name, raw := strings.TrimSpace(req.Name), strings.TrimSpace(req.URL)
	if !repoNameRE.MatchString(name) || name == approw.RepositoryEmbedded || name == approw.RepositoryOfficial {
		return dto.AppRepository{}, repositoryInvalid("name", "invalid")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || len(raw) > 1024 {
		return dto.AppRepository{}, repositoryInvalid("url", "invalid")
	}
	if _, err := s.store.CreateAppRepository(name, raw); errors.Is(err, approw.ErrRepositoryExists) {
		return dto.AppRepository{}, messages.NewProductError(messages.ErrorAppRepositoryExists, "a repository named "+name+" or at "+raw+" exists",
			map[string]any{"repository": name})
	} else if err != nil {
		return dto.AppRepository{}, err
	}
	_, _ = s.RefreshRepository(ctx, name)
	return s.repositoryDTO(ctx, name)
}

func (s *Service) repositoryDTO(ctx context.Context, name string) (dto.AppRepository, error) {
	repos, err := s.Repositories(ctx)
	if err != nil {
		return dto.AppRepository{}, err
	}
	for _, r := range repos {
		if r.Name == name {
			return r, nil
		}
	}
	return dto.AppRepository{}, repositoryNotFound(name)
}

// DeleteRepository removes an added repository and its kept index; apps
// installed from it stay installed.
func (s *Service) DeleteRepository(ctx context.Context, name string) error {
	row, err := s.store.AppRepository(name)
	if err != nil || row.Kind != approw.RepositoryKindExtra {
		return repositoryNotFound(name)
	}
	if err := s.store.DeleteAppRepository(name); err != nil {
		if errors.Is(err, approw.ErrNotFound) {
			return repositoryNotFound(name)
		}
		return err
	}
	s.dropUnusedBundle(row.IndexDigest)
	return nil
}

// RefreshRepository reads an added repository's index again over HTTP
// through the server's outbound client (its proxy settings). The official
// repository is read from the distribution channel by the caller, which
// hands the bundle to ApplyRepositoryBundle.
func (s *Service) RefreshRepository(ctx context.Context, name string) (dto.AppRepository, error) {
	row, err := s.store.AppRepository(name)
	if err != nil {
		return dto.AppRepository{}, repositoryNotFound(name)
	}
	if row.Kind != approw.RepositoryKindExtra || s.httpClient == nil {
		return dto.AppRepository{}, repositoryInvalid("repository", "not_fetched_by_url")
	}
	files, err := apprepo.Fetch(ctx, s.httpClient, row.URL)
	if err != nil {
		return dto.AppRepository{}, s.repositoryFailed(name, err)
	}
	if err := s.applyFiles(row, files); err != nil {
		return dto.AppRepository{}, err
	}
	return s.repositoryDTO(ctx, name)
}

// ApplyRepositoryBundle keeps a bundle (a tar, optionally gzip-compressed,
// of index.json and its files) as a repository's index after verifying it:
// what the official repository's "check for updates" downloads, or a
// bundle an administrator uploads for a site that cannot reach it.
func (s *Service) ApplyRepositoryBundle(ctx context.Context, name string, raw []byte) (dto.AppRepository, error) {
	row, err := s.store.AppRepository(name)
	if err != nil {
		return dto.AppRepository{}, repositoryNotFound(name)
	}
	files, err := appindex.ReadBundle(bytes.NewReader(raw))
	if err != nil {
		return dto.AppRepository{}, s.repositoryFailed(name, err)
	}
	if err := s.applyFiles(row, files); err != nil {
		return dto.AppRepository{}, err
	}
	return s.repositoryDTO(ctx, name)
}

// applyFiles verifies and keeps files as row's index. An index whose serial
// is below the one the repository has is refused (APP_INDEX_SERIAL_OLDER):
// a source must not hand an older index back.
func (s *Service) applyFiles(row approw.Repository, files appindex.MemFS) error {
	if s.indexes == nil {
		return repositoryInvalid("repository", "no_cache")
	}
	loaded, err := s.indexes.Put(files)
	if err != nil {
		return s.repositoryFailed(row.Name, err)
	}
	if row.IndexDigest != "" && loaded.Index.Serial < row.Serial {
		err := messages.NewProductError(messages.ErrorAppIndexSerialOlder,
			"the index of repository "+row.Name+" has serial "+strconv.FormatUint(loaded.Index.Serial, 10)+", below the "+strconv.FormatUint(row.Serial, 10)+" it has",
			map[string]any{"repository": row.Name, "serial": loaded.Index.Serial, "have": row.Serial})
		_ = s.store.SetAppRepositoryError(row.Name, messages.ErrorAppIndexSerialOlder, err.Error())
		if loaded.Digest != row.IndexDigest {
			s.dropUnusedBundle(loaded.Digest)
		}
		return err
	}
	if err := s.store.SetAppRepositoryIndex(row.Name, loaded.Digest, loaded.Index.Serial); err != nil {
		return err
	}
	if row.IndexDigest != loaded.Digest {
		s.dropUnusedBundle(row.IndexDigest)
	}
	return nil
}

// repositoryFailed records why a repository could not be read and returns
// it as a product error.
func (s *Service) repositoryFailed(name string, err error) error {
	r := reasonOf(err)
	if serr := s.store.SetAppRepositoryError(name, r.Code, r.Message); serr != nil {
		s.log.Warn("record an app repository's failure", "repository", name, "err", serr)
	}
	return productOf(err)
}

// dropUnusedBundle removes a kept bundle no repository names any more.
func (s *Service) dropUnusedBundle(digest string) {
	if digest == "" || s.indexes == nil {
		return
	}
	rows, err := s.store.AppRepositories()
	if err != nil {
		return
	}
	for _, r := range rows {
		if r.IndexDigest == digest {
			return
		}
	}
	s.indexes.Remove(digest)
}

func repositoryNotFound(name string) error {
	return messages.NewProductError(messages.ErrorAppRepositoryNotFound, "no app repository "+name, map[string]any{"repository": name})
}

func repositoryInvalid(field, reason string) error {
	return messages.NewProductError(messages.ErrorAppRepositoryInvalid, "the repository's "+field+" is "+reason,
		map[string]any{"field": field, "reason": reason})
}
