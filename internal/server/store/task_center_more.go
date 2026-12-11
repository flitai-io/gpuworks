package store

import (
	"encoding/json"
	"time"

	"gpuworks.ai/gpuworks/internal/server/tasks/taskrow"
)

// AgentUpgradeItemPhaseCounts counts the items of runIDs by phase, one
// grouped read of idx_agent_upgrade_member: the task center words an
// upgrade's state and progress from these without reading its items.
func (s *Store) AgentUpgradeItemPhaseCounts(runIDs []uint) (map[uint]map[string]int, error) {
	out := map[uint]map[string]int{}
	if len(runIDs) == 0 {
		return out, nil
	}
	var rows []struct {
		RunID uint
		Phase string
		N     int
	}
	err := s.reader().Model(&AgentUpgradeItem{}).Where("run_id IN ?", runIDs).
		Select("run_id, phase, COUNT(*) AS n").Group("run_id, phase").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if out[r.RunID] == nil {
			out[r.RunID] = map[string]int{}
		}
		out[r.RunID][r.Phase] = r.N
	}
	return out, nil
}

// JobRunResidency is one rank of a job run on a node over a range: the
// cards it held there from when it was created (it holds them from then)
// to when it ended (nil while it has not).
type JobRunResidency struct {
	RunID        string
	App, Job     string
	InstanceName string
	NodeID       uint
	GPUs         []int
	From         time.Time
	To           *time.Time
}

// jobRunResidencyCap bounds the runs one node's lanes list.
const jobRunResidencyCap = 200

// JobRunResidencyBetween is the job runs that held cards of nodes at any
// time in [from, until]: the nodes' ranks by idx_app_job_run_ranks_node,
// those runs by primary key (at most jobRunResidencyCap per read, newest
// first), their cards by run, their instances' names by primary key.
func (s *Store) JobRunResidencyBetween(nodeIDs []uint, from, until time.Time) ([]JobRunResidency, error) {
	if len(nodeIDs) == 0 {
		return nil, nil
	}
	var ranks []AppJobRunRank
	if err := s.reader().Select("run_id", "node_rank", "node_id").Where("node_id IN ?", nodeIDs).Find(&ranks).Error; err != nil {
		return nil, err
	}
	if len(ranks) == 0 {
		return nil, nil
	}
	ids := make([]string, 0, len(ranks))
	for _, k := range ranks {
		ids = append(ids, k.RunID)
	}
	var runs []AppJobRun
	if err := s.reader().Select("id", "instance_id", "app", "job", "created_at", "finished_at").
		Where("id IN ? AND created_at <= ? AND (finished_at IS NULL OR finished_at >= ?)", ids, until.UTC(), from.UTC()).
		Order("created_at DESC").Limit(jobRunResidencyCap).Find(&runs).Error; err != nil {
		return nil, err
	}
	if len(runs) == 0 {
		return nil, nil
	}
	runIDs := make([]string, 0, len(runs))
	instIDs := make([]string, 0, len(runs))
	for _, r := range runs {
		runIDs = append(runIDs, r.ID)
		instIDs = append(instIDs, r.InstanceID)
	}
	var cards []AppJobRunCard
	if err := s.reader().Select("run_id", "node_rank", "gpu_index", "node_id").Where("run_id IN ?", runIDs).
		Order("run_id, node_rank, gpu_index").Find(&cards).Error; err != nil {
		return nil, err
	}
	var insts []AppInstance
	if err := s.reader().Select("id", "name").Where("id IN ?", instIDs).Find(&insts).Error; err != nil {
		return nil, err
	}
	instName := map[string]string{}
	for _, in := range insts {
		instName[in.ID] = in.Name
	}
	type key struct {
		run  string
		node uint
	}
	gpus := map[key][]int{}
	for _, c := range cards {
		gpus[key{c.RunID, c.NodeID}] = append(gpus[key{c.RunID, c.NodeID}], c.GPUIndex)
	}
	wanted := map[uint]bool{}
	for _, id := range nodeIDs {
		wanted[id] = true
	}
	var out []JobRunResidency
	for _, r := range runs {
		for _, k := range ranks {
			if k.RunID != r.ID || !wanted[k.NodeID] {
				continue
			}
			g := gpus[key{r.ID, k.NodeID}]
			if len(g) == 0 {
				continue
			}
			out = append(out, JobRunResidency{
				RunID: r.ID, App: r.App, Job: r.Job, InstanceName: instName[r.InstanceID], NodeID: k.NodeID,
				GPUs: g, From: r.CreatedAt.UTC(), To: utcTime(r.FinishedAt),
			})
		}
	}
	return out, nil
}

// NodeInferenceOccupantsAcrossTenants is the inference instances placed on a node with
// their deployments' names and their cards: one read of the instances'
// node index, one of the deployments by primary key.
func (s *Store) NodeInferenceOccupantsAcrossTenants(nodeID uint) ([]taskrow.Inference, error) {
	var rows []Instance
	if err := acrossTenants(s.reader()).db.Select("id", "uuid", "deployment_id", "state", "GPUIndexes", "api_port", "created_at").
		Where("node_id = ?", nodeID).Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	var depIDs []uint
	for _, r := range rows {
		depIDs = append(depIDs, r.DeploymentID)
	}
	names := map[uint]string{}
	if len(depIDs) > 0 {
		var deps []Deployment
		if err := acrossTenants(s.reader()).db.Select("id", "name").Where("id IN ?", depIDs).Find(&deps).Error; err != nil {
			return nil, err
		}
		for _, d := range deps {
			names[d.ID] = d.Name
		}
	}
	out := make([]taskrow.Inference, 0, len(rows))
	for _, r := range rows {
		var cards []int
		_ = json.Unmarshal([]byte(r.GPUIndexes), &cards)
		created := r.CreatedAt.UTC()
		out = append(out, taskrow.Inference{
			UUID: r.UUID, DeploymentID: r.DeploymentID, Deployment: names[r.DeploymentID], State: r.State,
			GPUIndexes: cards, Port: r.APIPort, StartedAt: &created,
		})
	}
	return out, nil
}
