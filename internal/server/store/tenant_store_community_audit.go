package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/store/marketstate"
)

// CommitCommunityMutationAudited publishes a private model or retires the
// visible community copy pointer and records its audit event atomically in the
// same transaction. An idempotent retry marks the request unchanged.
func (t *TenantStore) CommitCommunityMutationAudited(ctx context.Context, by Audit, a CopyMutation, clone *InferenceModel) (CopyResult, error) {
	var out CopyResult
	err := t.s.auditedTx(ctx, by, txOn(t.s.db), func(tx *gorm.DB, rec *auditTx) error {
		old, err := t.copyRetry(tx, a)
		if err != nil {
			return err
		}
		if old != nil {
			out = *old
			rec.unchanged()
			return nil
		}
		rel, err := currentCopy(tx, a)
		if err != nil {
			return err
		}
		var copyRow CommunityCopy
		if err := tx.Where("copy_id = ?", a.CopyID).Take(&copyRow).Error; err != nil {
			return err
		}
		if a.Delete {
			if err = retireCommunityCopy(tx, rel); err != nil {
				return err
			}
			tid := rel.TemplateID
			rec.afterCommit(func() { t.s.publishTemplate(0, tid) })
			if err := rec.ok(CommunityCopyAuditObject(&copyRow)); err != nil {
				return err
			}
		} else {
			if clone == nil || len(clone.Specs) != 1 || clone.Specs[0].Name != rel.OriginalSpecName {
				return ErrCommunityConflict
			}
			out, err = t.insertDerived(tx, a.Account, *clone, PrivateOrigin{LocalReleaseID: rel.ID})
			if err != nil {
				return err
			}
			tid, owner := out.TemplateID, t.id
			rec.afterCommit(func() { t.s.publishTemplate(owner, tid) })
			if err := rec.ok(PrivateInferenceTemplateAuditObject(&InferenceModel{ID: out.TemplateID, ModelID: clone.ModelID})); err != nil {
				return err
			}
		}
		result, err := json.Marshal(out)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		if err := t.mark(tx).Where("tenant_id = ?", t.id).Where("operation = ? AND expires_at <= ?", a.operation(), now).Delete(&CommunityOperation{}).Error; err != nil {
			return err
		}
		return t.mark(tx).Create(&CommunityOperation{
			TenantID: t.id, OwnerAccountID: a.Account, Operation: a.operation(),
			ObjectID: a.CopyID, IdempotencyKey: a.Key, RequestSHA: a.fingerprint(),
			Result: result, ConsumedAt: now, ExpiresAt: now.Add(24 * time.Hour),
		}).Error
	})
	return out, err
}

// CommitCommunityImportAudited commits a verified community import or stage
// together with its audit event in the same transaction.
func (t *TenantStore) CommitCommunityImportAudited(ctx context.Context, by Audit, guard marketstate.ImportGuard, in VerifiedCommunitySpec, clock func() time.Time) (marketstate.ImportResult, error) {
	var result marketstate.ImportResult
	if guard.HubID != in.HubID || guard.PlanID != in.PlanID || guard.Revision != in.ExpectedRevision || (guard.Next != "copies" && guard.Next != "configure" && guard.Next != "deploy_only") {
		return result, ErrCommunityConflict
	}
	if guard.Target.HubID != in.HubID || guard.Target.ReleaseID != in.ReleaseID || guard.Target.ManifestSHA != in.ManifestSHA ||
		guard.Trust == marketstate.ReleaseTrust && guard.Next != "copies" {
		return result, ErrCommunityConflict
	}
	err := t.s.auditedTx(ctx, by, txOn(t.s.db), func(tx *gorm.DB, rec *auditTx) error {
		now := clock().UTC()
		cached, err := t.importResult(tx, guard.Attempt, now)
		if err != nil {
			return err
		}
		if cached != nil {
			result = *cached
			rec.unchanged()
			return nil
		}
		if !now.Before(guard.ExpiresAt) {
			return marketstate.ErrPreview
		}
		if err = checkCommunityImport(tx, guard); err != nil {
			return err
		}
		in.DeploymentOnly = guard.Next == "deploy_only"
		release, reused, err := storeCommunitySpec(tx, in)
		if err != nil {
			return err
		}
		result = marketstate.ImportResult{CopyID: release.CopyID, ReleaseID: release.ReleaseID, Reused: reused, Next: guard.Next}
		if in.DeploymentOnly {
			result.TemplateID, result.LocalSpecName = release.TemplateID, release.LocalSpecName
			if !reused {
				result.StageID, err = t.stageCommunityRelease(tx, guard, release)
				if err != nil {
					return err
				}
			}
		}
		raw, err := json.Marshal(result)
		if err != nil {
			return err
		}
		if !reused && !in.DeploymentOnly {
			tid := release.TemplateID
			rec.afterCommit(func() { t.s.Bus.PublishChange(InferenceTemplateTopic, fmt.Sprint(tid), "") })
		}
		if err = t.mark(tx).Where("tenant_id = ?", t.id).
			Where("operation = ? AND expires_at <= ?", communityImportOperation, now).
			Delete(&CommunityOperation{}).Error; err != nil {
			return err
		}
		if !clock().Before(guard.ExpiresAt) {
			return marketstate.ErrPreview
		}
		if err := t.mark(tx).Create(&CommunityOperation{
			TenantID: t.id, OwnerAccountID: guard.Account, Operation: communityImportOperation,
			ObjectID: guard.HubID + "/" + guard.PlanID, IdempotencyKey: guard.Key,
			RequestSHA: guard.RequestSHA, TicketHash: &guard.TicketHash, Result: raw,
			ConsumedAt: now, ExpiresAt: now.Add(24 * time.Hour),
		}).Error; err != nil {
			return err
		}
		switch {
		case reused:
			rec.unchanged()
		case in.DeploymentOnly:
			return rec.ok(CommunityStageAuditObject(t.id, result.StageID, in.PlanID))
		default:
			return rec.ok(CommunityCopyAuditObject(&CommunityCopy{CopyID: release.CopyID, PlanID: in.PlanID}))
		}
		return nil
	})
	if err != nil {
		return marketstate.ImportResult{}, err
	}
	return result, nil
}

// CancelCommunityStageAudited cancels one caller-owned stage lease and records
// its audit event in the same transaction. If no matching lease exists, the
// request is marked unchanged.
func (t *TenantStore) CancelCommunityStageAudited(ctx context.Context, by Audit, account uint, id string) error {
	return t.s.auditedTx(ctx, by, txOn(t.s.db), func(tx *gorm.DB, rec *auditTx) error {
		scope := func(db *gorm.DB) *gorm.DB {
			return t.stages(db, account).Where("idempotency_key = ?", id)
		}
		var ids []string
		if err := scope(tx).Distinct("object_id").Pluck("object_id", &ids).Error; err != nil {
			return err
		}
		if len(ids) == 0 {
			rec.unchanged()
			return nil
		}
		var name string
		if len(ids) > 0 {
			var rel CommunityRelease
			if err := tx.Select("copy_id").Where("id = ?", ids[0]).Take(&rel).Error; err == nil {
				var copyRow CommunityCopy
				if err := tx.Select("plan_id").Where("copy_id = ?", rel.CopyID).Take(&copyRow).Error; err == nil {
					name = copyRow.PlanID
				}
			}
		}
		if err := scope(tx).Delete(&CommunityOperation{}).Error; err != nil {
			return err
		}
		changed, err := deleteCommunityReleasesTx(tx, func(q *gorm.DB) *gorm.DB {
			return q.Where("id IN ?", ids)
		})
		if err != nil {
			return err
		}
		rec.afterCommit(func() {
			for _, tid := range changed {
				t.s.Bus.PublishChange(InferenceTemplateTopic, fmt.Sprint(tid), "")
			}
		})
		return rec.ok(CommunityStageAuditObject(t.id, id, name))
	})
}
