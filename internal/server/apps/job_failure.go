package apps

import (
	"strconv"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// A run's (or rank's) failure is stored as a code and an English message
// (approw.JobRun Code, Message), never with the parameters of the error it
// came from: the only parameters it shows are the ones failureDTO derives
// from what the run keeps. The console's text for a stored failure uses
// those alone (job_failure_test.go holds the two to each other).

// runFailureDTO is how a failed run failed on the wire: on a run over
// several nodes the failing rank's failure with its rank. The node is read
// only for a lost node, whose failure names it.
func runFailureDTO(run approw.JobRun, n *names) *dto.AppJobRunFailure {
	nodeID, rank := run.NodeID, (*int)(nil)
	if run.MultiNode() && run.FailedRank != nil && *run.FailedRank < len(run.Ranks) {
		nodeID, rank = run.Ranks[*run.FailedRank].NodeID, run.FailedRank
	}
	node := ""
	if run.Code == proto.ErrorAppJobNodeLost {
		node = n.node(nodeID).Name
	}
	return failureDTO(run, run.Code, run.Message, run.ExitCode, node, rank)
}

// failureDTO is how a run, or one of its ranks, failed on the wire: the
// exit code when the container exited, the node of a lost node, the start
// timeout of one that did not start, how long a run waited for its cards,
// and the failing rank of a run over several nodes.
func failureDTO(run approw.JobRun, code, message string, exitCode *int, node string, rank *int) *dto.AppJobRunFailure {
	out := &dto.AppJobRunFailure{Code: code, Params: map[string]string{}, Message: message}
	if exitCode != nil {
		out.Params["exit_code"] = strconv.Itoa(*exitCode)
	}
	switch code {
	case proto.ErrorAppJobNodeLost:
		out.Params["node"] = node
	case proto.ErrorAppJobStartTimeout:
		out.Params["minutes"] = strconv.Itoa(int(jobStartTimeout / time.Minute))
	case proto.ErrorAppJobWaitTimeout:
		if run.WaitDeadline != nil {
			// How long it waited: from its creation to its deadline, both kept.
			out.Params["seconds"] = strconv.Itoa(int(run.WaitDeadline.Sub(run.CreatedAt).Round(time.Second).Seconds()))
		}
	}
	if rank != nil {
		out.Params["rank"] = strconv.Itoa(*rank)
	}
	return out
}
