package store

import (
	"encoding/json"
	"log/slog"
	"slices"
	"sort"
	"sync"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/imagecatalog/pullref"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// imageReferenceBatch bounds one IN list. SQLite allows 32766 parameters; a
// fixed, much smaller batch keeps every statement cheap and the plan stable.
const imageReferenceBatch = 500

// ImageReferenceCounts counts, per image ref, the deployments that name it,
// the instances not yet finished with it, the models bound to its catalog
// row, and the workspaces that run it (apps' job runs and instances too,
// appImageReferenceCounts). Refs with no reference are absent from the map.
func (s *Store) ImageReferenceCounts(refs []string) (map[string]int, error) {
	return imageReferenceCounts(s.db, refs)
}

// ImageReferenceCounts is Store.ImageReferenceCounts for a caller of the
// tenant: the tenant's own deployments and unfinished instances that name
// each ref, and the models bound to its catalog row, which are the
// platform's catalog and the same for every tenant. Another tenant's
// deployments and instances are not counted, so the count a tenant reads
// tells it nothing about the others (ADR 0099 decision 6).
func (t *TenantStore) ImageReferenceCounts(refs []string) (map[string]int, error) {
	return referenceTotals(imageReferenceKindsIn(t.imageReferenceScope(), refs))
}

// imageReferenceScope is the tenant's deployments and instances and the
// platform's models.
func (t *TenantStore) imageReferenceScope() imageReferenceScope {
	return imageReferenceScope{
		deployments: func() *gorm.DB { return t.deployments(t.reader()) },
		instances:   func() *gorm.DB { return t.instances(t.reader()) },
		models:      func() *gorm.DB { return t.reader().Table("models") },
	}
}

func imageReferenceCounts(db *gorm.DB, refs []string) (map[string]int, error) {
	return referenceTotals(imageReferenceKinds(db, refs))
}

// referenceTotals is the sum of each ref's references by kind.
func referenceTotals(kinds map[string]imageReferences, err error) (map[string]int, error) {
	if err != nil {
		return nil, err
	}
	out := make(map[string]int, len(kinds))
	for ref, k := range kinds {
		out[ref] = k.Deployments + k.Instances + k.Models + k.Apps
	}
	return out, nil
}

// imageReferences are an image ref's references by kind. Apps counts the
// workspaces, the app job runs that have not ended and the app instances
// whose version runs the image: platform data (ADR 0094 decision 9), counted
// only over every tenant.
type imageReferences struct{ Deployments, Instances, Models, Apps int }

// imageReferenceScope is where the counts read: the deployments, the
// instances and the models tables, each a fresh query, and the app tables
// when apps is set (the platform scope).
type imageReferenceScope struct {
	deployments, instances, models func() *gorm.DB
	apps                           func() *gorm.DB
}

// imageReferenceKinds is imageReferenceCounts by kind, over every tenant: the
// same three grouped queries per batch of refs.
func imageReferenceKinds(db *gorm.DB, refs []string) (map[string]imageReferences, error) {
	return imageReferenceKindsIn(platformImageReferenceScope(db), refs)
}

// platformImageReferenceScope is every tenant's deployments and instances
// and the models.
func platformImageReferenceScope(db *gorm.DB) imageReferenceScope {
	return imageReferenceScope{
		deployments: func() *gorm.DB { return acrossTenants(db).db.Table("deployments") },
		instances:   func() *gorm.DB { return acrossTenants(db).db.Table("instances") },
		models:      func() *gorm.DB { return acrossTenants(db).db.Table("models") },
		apps:        func() *gorm.DB { return db },
	}
}

// imageReferenceQueries are the grouped counts of batch in scope, one per
// kind: deployments, unfinished instances, models.
func imageReferenceQueries(scope imageReferenceScope, batch []string) []*gorm.DB {
	return []*gorm.DB{
		scope.deployments().Select("image AS ref, COUNT(*) AS n").Where("image IN ?", batch).Group("image"),
		scope.instances().Select("image AS ref, COUNT(*) AS n").
			Where("image IN ? AND state NOT IN ?", batch, proto.InstanceFinishedStates()).Group("image"),
		scope.models().Select("image_versions.image_ref AS ref, COUNT(*) AS n").
			Joins("JOIN image_versions ON image_versions.id = models.image_id").
			Where("image_versions.image_ref IN ?", batch).Group("image_versions.image_ref"),
	}
}

// imageReferenceKindsIn counts refs by kind in scope.
func imageReferenceKindsIn(scope imageReferenceScope, refs []string) (map[string]imageReferences, error) {
	out := map[string]imageReferences{}
	type refCount struct {
		Ref   string `gorm:"column:ref"`
		Count int    `gorm:"column:n"`
	}
	for start := 0; start < len(refs); start += imageReferenceBatch {
		batch := refs[start:min(start+imageReferenceBatch, len(refs))]
		queries := imageReferenceQueries(scope, batch)
		if scope.apps != nil {
			// Every workspace uses its image while it exists, stopped
			// ones too: its container was created from it (ADR 0153); one
			// whose node was deleted (node_id 0) has no container left.
			queries = append(queries, scope.apps().Table("app_workspaces").Select("image AS ref, COUNT(*) AS n").Where("image IN ? AND node_id <> 0", batch).Group("image"))
		}
		for kind, query := range queries {
			var rows []refCount
			if err := query.Scan(&rows).Error; err != nil {
				return nil, err
			}
			for _, row := range rows {
				k := out[row.Ref]
				switch kind {
				case 0:
					k.Deployments += row.Count
				case 1:
					k.Instances += row.Count
				case 2:
					k.Models += row.Count
				default:
					k.Apps += row.Count
				}
				out[row.Ref] = k
			}
		}
	}
	if scope.apps != nil {
		if err := appImageReferenceCounts(scope.apps(), refs, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// appImageReferenceCounts adds to out, per image ref of refs, the app job
// runs that have not ended with it and the app instances whose version runs
// it. An instance's images are read from its version's compose file: the
// instances are counted per distinct version (one grouped read), and each
// file's images are parsed once per process (appVersionImages, by digest).
func appImageReferenceCounts(db *gorm.DB, refs []string, out map[string]imageReferences) error {
	if len(refs) == 0 {
		return nil
	}
	wanted := make(map[string]bool, len(refs))
	for _, ref := range refs {
		wanted[ref] = true
	}
	type runCount struct {
		Ref   string `gorm:"column:ref"`
		Count int    `gorm:"column:n"`
	}
	var runs []runCount
	if err := db.Table("app_job_runs").Select("image AS ref, COUNT(*) AS n").Where("state IN ? AND image <> ''", appJobActiveStates).
		Group("image").Scan(&runs).Error; err != nil {
		return err
	}
	for _, r := range runs {
		if wanted[r.Ref] {
			k := out[r.Ref]
			k.Apps += r.Count
			out[r.Ref] = k
		}
	}
	type versionCount struct {
		Digest string `gorm:"column:digest"`
		Count  int    `gorm:"column:n"`
	}
	var versions []versionCount
	if err := db.Table("app_instances").Select("app_versions.digest AS digest, COUNT(*) AS n").
		Joins("JOIN app_versions ON app_versions.id = app_instances.version_id").Group("app_versions.digest").Scan(&versions).Error; err != nil {
		return err
	}
	for _, v := range versions {
		images, err := appVersionImages(db, v.Digest)
		if err != nil {
			return err
		}
		for _, ref := range images {
			if wanted[ref] {
				k := out[ref]
				k.Apps += v.Count
				out[ref] = k
			}
		}
	}
	return nil
}

// appImagesByDigest caches the images of a compose file by its digest:
// the content never changes under a digest.
var appImagesByDigest sync.Map // digest -> []string

// appVersionImages are the distinct images of the services of the kept
// version whose file has digest; a file that no longer parses has none.
func appVersionImages(db *gorm.DB, digest string) ([]string, error) {
	if cached, ok := appImagesByDigest.Load(digest); ok {
		return cached.([]string), nil
	}
	var compose string
	if err := db.Model(&AppVersion{}).Where("digest = ?", digest).Limit(1).Pluck("compose", &compose).Error; err != nil {
		return nil, err
	}
	var images []string
	if spec, problems := appspec.Parse([]byte(compose)); len(problems) == 0 {
		for _, svc := range spec.Services {
			if svc.Image != "" && !slices.Contains(images, svc.Image) {
				images = append(images, svc.Image)
			}
		}
	}
	appImagesByDigest.Store(digest, images)
	return images, nil
}

// ReconcileMissingOfficialImages applies the catalog's removal rule to the
// system rows a manifest no longer lists (every official row whose ref is not
// in seen): a row nothing references and no node holds is deleted together
// with its node presence rows and, when it was the last one, its series; a
// referenced row, or one some node holds, is kept as an older version
// (deprecated) so the deployments using it keep working and an image a node
// already pulled stays visible until it is removed there. The writes are one
// transaction.
func (s *Store) ReconcileMissingOfficialImages(seen map[string]struct{}, since string) (deleted, deprecated int, err error) {
	// System rows are bounded by the manifest size, so reading them all and
	// taking the difference in memory beats a NOT IN over every seen ref.
	var official []Image
	if err := s.db.Select("id", "image_ref", "series_id", "deprecated", "deprecated_since", "auto_select", "registry_sources", "vllm_omni", "registry_digest").Where("source = ?", "official").Find(&official).Error; err != nil {
		return 0, 0, err
	}
	missing := make([]Image, 0, len(official))
	refs := make([]string, 0, len(official))
	for _, row := range official {
		if _, ok := seen[row.ImageRef]; ok {
			continue
		}
		missing = append(missing, row)
		refs = append(refs, row.ImageRef)
	}
	if len(missing) == 0 {
		return 0, 0, nil
	}
	counts, err := s.ImageReferenceCounts(refs)
	if err != nil {
		return 0, 0, err
	}
	held, err := imageVersionsPresentOnNodes(s.db, missing)
	if err != nil {
		return 0, 0, err
	}
	// Installed template packages update independently of the image catalog.
	// Keep the row and its other mirrors while a spec names the canonical
	// reference or one of those mirrors. Read this set once per reconciliation.
	var templateRefs []struct{ Image, Source string }
	if err := s.db.Model(&InferenceSpecRow{}).Distinct("image", "source").Scan(&templateRefs).Error; err != nil {
		return 0, 0, err
	}
	// Upstream template packages can still require a withdrawn release in the
	// picker. A user template retains its sources for explicit use, following
	// the same deprecation rule as a deployment that already uses the image.
	upstreamPins := map[string]bool{}
	userPins := map[string]bool{}
	for _, spec := range templateRefs {
		key := pullref.RefKey(spec.Image)
		if spec.Source == "upstream" {
			upstreamPins[key] = true
		} else {
			userPins[key] = true
		}
	}
	var retained []uint
	var retainedRefs []string
	var deprecateIDs, deleteIDs, withdrawnEvidence []uint
	var deprecatedRefs, deletedRefs []string
	seriesIDs := map[uint]struct{}{}
	for _, row := range missing {
		if row.VLLMOmni != nil || row.RegistryDigest != "" {
			withdrawnEvidence = append(withdrawnEvidence, row.ID)
		}
		var mirrors []string
		if row.RegistrySources != "" {
			if err := json.Unmarshal([]byte(row.RegistrySources), &mirrors); err != nil {
				slog.Warn("skipping missing official image with invalid registry_sources", "image_id", row.ID, "error", err)
				continue
			}
		}
		key := pullref.RefKey(row.ImageRef)
		upstream, user := upstreamPins[key], userPins[key]
		for _, ref := range mirrors {
			if pullref.IsArchiveURL(ref) {
				continue
			}
			k := pullref.RefKey(ref)
			upstream = upstream || upstreamPins[k]
			user = user || userPins[k]
		}
		if upstream {
			if row.AutoSelect != "manual" {
				retained = append(retained, row.ID)
				retainedRefs = append(retainedRefs, row.ImageRef)
			}
			continue
		}
		if user || counts[row.ImageRef] > 0 || held[row.ID] {
			// Already deprecated by an earlier catalog: keep the version that
			// first dropped it.
			if row.Deprecated && row.DeprecatedSince != "" {
				continue
			}
			deprecateIDs = append(deprecateIDs, row.ID)
			deprecatedRefs = append(deprecatedRefs, row.ImageRef)
			continue
		}
		deleteIDs = append(deleteIDs, row.ID)
		deletedRefs = append(deletedRefs, row.ImageRef)
		seriesIDs[row.SeriesID] = struct{}{}
	}
	affectedSeries := make([]uint, 0, len(seriesIDs))
	for id := range seriesIDs {
		affectedSeries = append(affectedSeries, id)
	}
	sort.Slice(affectedSeries, func(i, j int) bool { return affectedSeries[i] < affectedSeries[j] })
	var deletedSeries []string
	err = s.db.Transaction(func(tx *gorm.DB) error {
		for start := 0; start < len(retained); start += imageReferenceBatch {
			if err := tx.Model(&Image{}).Where("id IN ?", retained[start:min(start+imageReferenceBatch, len(retained))]).Update("auto_select", "manual").Error; err != nil {
				return err
			}
		}
		for start := 0; start < len(deprecateIDs); start += imageReferenceBatch {
			batch := deprecateIDs[start:min(start+imageReferenceBatch, len(deprecateIDs))]
			if err := tx.Model(&Image{}).Where("id IN ?", batch).Updates(map[string]any{"deprecated": true, "deprecated_since": since}).Error; err != nil {
				return err
			}
		}
		for start := 0; start < len(deleteIDs); start += imageReferenceBatch {
			batch := deleteIDs[start:min(start+imageReferenceBatch, len(deleteIDs))]
			if err := tx.Where("image_version_id IN ?", batch).Delete(&ImageNode{}).Error; err != nil {
				return err
			}
			if err := tx.Where("id IN ?", batch).Delete(&Image{}).Error; err != nil {
				return err
			}
		}
		// Withdrawn releases may still be resolvable by tag for existing users.
		// Their Omni evidence belongs to the previous catalog.
		for start := 0; start < len(withdrawnEvidence); start += imageReferenceBatch {
			batch := withdrawnEvidence[start:min(start+imageReferenceBatch, len(withdrawnEvidence))]
			if err := tx.Model(&Image{}).Where("id IN ?", batch).Updates(map[string]any{"vllm_omni": nil, "registry_digest": ""}).Error; err != nil {
				return err
			}
		}
		if len(affectedSeries) == 0 {
			return nil
		}
		empty := tx.Model(&ImageSeries{}).
			Where("source = ? AND id IN ?", "official", affectedSeries).
			Where("NOT EXISTS (SELECT 1 FROM image_versions WHERE image_versions.series_id = image_series.id)")
		if err := empty.Pluck("name", &deletedSeries).Error; err != nil {
			return err
		}
		if len(deletedSeries) == 0 {
			return nil
		}
		return tx.Where("source = ? AND name IN ?", "official", deletedSeries).Delete(&ImageSeries{}).Error
	})
	if err != nil {
		return 0, 0, err
	}
	for _, ref := range deletedRefs {
		s.Bus.PublishChange("image", ref, "deleted")
	}
	for _, name := range deletedSeries {
		s.Bus.PublishChange("image", name, "series_deleted")
	}
	for _, ref := range append(deprecatedRefs, retainedRefs...) {
		s.Bus.PublishChange("image", ref, "updated")
	}
	return len(deleteIDs), len(deprecateIDs), nil
}

// imageVersionsPresentOnNodes reports which of rows some node holds (an image
// node row in state present). It only keeps a row the catalog dropped; it is
// not a reference for deletion, which a node holding the image never blocks.
func imageVersionsPresentOnNodes(db *gorm.DB, rows []Image) (map[uint]bool, error) {
	out := map[uint]bool{}
	for start := 0; start < len(rows); start += imageReferenceBatch {
		batch := rows[start:min(start+imageReferenceBatch, len(rows))]
		ids := make([]uint, 0, len(batch))
		for _, row := range batch {
			ids = append(ids, row.ID)
		}
		var held []uint
		if err := db.Model(&ImageNode{}).Distinct("image_version_id").
			Where("image_version_id IN ? AND state = ?", ids, ImageStatePresent).Pluck("image_version_id", &held).Error; err != nil {
			return nil, err
		}
		for _, id := range held {
			out[id] = true
		}
	}
	return out, nil
}

// imageInUse is IMAGE_IN_USE for the references of one or more image refs,
// summed by kind; nil when there are none.
func imageInUse(kinds map[string]imageReferences) *InUseError {
	var sum imageReferences
	for _, k := range kinds {
		sum.Deployments += k.Deployments
		sum.Instances += k.Instances
		sum.Models += k.Models
		sum.Apps += k.Apps
	}
	if sum == (imageReferences{}) {
		return nil
	}
	referrers := []ReferrerGroup{
		{Kind: "deployment", Count: sum.Deployments}, {Kind: "instance", Count: sum.Instances}, {Kind: "model", Count: sum.Models},
	}
	if sum.Apps > 0 {
		// An app's workspaces, job runs and instances: listed only when
		// there are some, so the usual three groups read as before.
		referrers = append(referrers, ReferrerGroup{Kind: "app", Count: sum.Apps})
	}
	return &InUseError{Code: messages.ErrorImageInUse, Referrers: referrers,
		Fallback: "The image is still referenced by a deployment, an unfinished instance, a model or an app. Delete those references first.", Err: ErrReferenced}
}
