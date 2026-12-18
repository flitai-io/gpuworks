package app

import (
	"context"
	"time"

	"gpuworks.ai/gpuworks/internal/server/statsdb"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// importLocalStats imports this member's historical service quality, GPU
// utilization and pre-cutoff scheduling activity hours from its local
// stats.db into the replicated main database once (ADR 0120 "存量与混跑"):
//
//   - quality and GPU hours are added (each member recorded only what it
//     served while leader, so summing across members is complete and order-
//     independent);
//   - scheduling hours strictly before the event retention cutoff are merged
//     by MAX across members (retained hours are recomputed by the leader from
//     instance_events instead);
//   - analytics card time (gpu_time) is never imported because every member
//     samples it locally from the replicated database.
//
// Each kind is marked imported in this member's stats.db only after the
// replicated write commits, so restarts never import twice and a transient
// failure retries on the next start.
func (o *opsStats) importLocalStats(ctx context.Context) {
	if o.stats == nil || o.store == nil {
		return
	}
	loc := o.location()
	nowMS := o.now().UnixMilli()

	o.importQualityFromLocal(ctx, loc, nowMS)
	o.importGPUFromLocal(ctx, loc, nowMS)
	o.importSchedulingFromLocal(ctx, loc, nowMS)
}

func (o *opsStats) importQualityFromLocal(ctx context.Context, loc *time.Location, nowMS int64) {
	done, err := o.stats.Imported(ctx, statsdb.KindQuality)
	if err != nil {
		o.log.Warn("check local quality import state failed", "err", err)
		return
	}
	if done {
		return
	}
	delta, err := o.stats.ExportQualityHours(ctx)
	if err != nil {
		o.log.Warn("export local quality hours failed", "err", err)
		return
	}
	if len(delta) > 0 {
		if err := o.store.ImportStatsQuality(ctx, delta, loc); err != nil {
			o.log.Warn("import local quality hours into replicated store failed", "rows", len(delta), "err", err)
			return
		}
		o.log.Info("imported local service quality hours into replicated store", "rows", len(delta))
	}
	if q, ok, err := o.stats.BackfillState(ctx, statsdb.KindQuality); err == nil && ok && q.Done {
		if state, err := o.store.StatsRollupState(ctx); err == nil && !state.QualityBackfillDone {
			_ = o.store.AddQualityBackfill(ctx, nil, q.ThroughMS, true)
		}
	}
	if err := o.stats.MarkImported(ctx, statsdb.KindQuality, nowMS); err != nil {
		o.log.Warn("mark local quality imported failed", "err", err)
	}
}

func (o *opsStats) importGPUFromLocal(ctx context.Context, loc *time.Location, nowMS int64) {
	done, err := o.stats.Imported(ctx, statsdb.KindGPU)
	if err != nil {
		o.log.Warn("check local GPU import state failed", "err", err)
		return
	}
	if done {
		return
	}
	delta, models, err := o.stats.ExportGPUHours(ctx)
	if err != nil {
		o.log.Warn("export local GPU hours failed", "err", err)
		return
	}
	if len(delta) > 0 {
		if err := o.store.ImportStatsGPUs(ctx, delta, models, loc); err != nil {
			o.log.Warn("import local GPU hours into replicated store failed", "rows", len(delta), "err", err)
			return
		}
		o.log.Info("imported local GPU utilization hours into replicated store", "rows", len(delta))
	}
	if err := o.stats.MarkImported(ctx, statsdb.KindGPU, nowMS); err != nil {
		o.log.Warn("mark local GPU imported failed", "err", err)
	}
}

func (o *opsStats) importSchedulingFromLocal(ctx context.Context, loc *time.Location, nowMS int64) {
	done, err := o.stats.Imported(ctx, statsdb.KindScheduling)
	if err != nil {
		o.log.Warn("check local scheduling import state failed", "err", err)
		return
	}
	if done {
		return
	}
	cutoff, err := o.store.EventRetentionCutoffHour(ctx, o.now())
	if err != nil {
		o.log.Warn("determine event retention cutoff for scheduling import failed", "err", err)
		return
	}
	if !cutoff.IsZero() {
		localHours, err := o.stats.ExportSchedulingHoursBefore(ctx, cutoff.UnixMilli())
		if err != nil {
			o.log.Warn("export pre-cutoff local scheduling hours failed", "err", err)
			return
		}
		if len(localHours) > 0 {
			converted := make([]store.SchedulingHour, len(localHours))
			for i, h := range localHours {
				cards := make([]store.SchedulingCard, len(h.Cards))
				for j, c := range h.Cards {
					cards[j] = store.SchedulingCard{NodeUUID: c.NodeUUID, GPU: c.GPU, Switches: c.Switches}
				}
				deps := make([]store.SchedulingDeployment, len(h.Deployments))
				for j, d := range h.Deployments {
					deps[j] = store.SchedulingDeployment{
						DeploymentID: d.DeploymentID, AwakeSeconds: d.AwakeSeconds, PresentSeconds: d.PresentSeconds,
						Yielded: d.Yielded, YieldedTo: d.YieldedTo, Wakes: d.Wakes,
					}
				}
				converted[i] = store.SchedulingHour{HourMS: h.HourMS, Reasons: h.Reasons, Cards: cards, Deployments: deps}
			}
			if err := o.store.ImportSchedulingHoursMax(ctx, converted, cutoff.UnixMilli(), loc); err != nil {
				o.log.Warn("import pre-cutoff scheduling hours into replicated store failed", "hours", len(converted), "err", err)
				return
			}
			o.log.Info("imported pre-cutoff local scheduling activity hours into replicated store", "hours", len(converted), "cutoff", cutoff.UTC())
		}
	}
	if err := o.stats.MarkImported(ctx, statsdb.KindScheduling, nowMS); err != nil {
		o.log.Warn("mark local scheduling imported failed", "err", err)
	}
}
