package apps

import (
	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// What an administrator may do with an instance now
// (dto.AppInstance.Actions): the server decides, the console offers these
// and nothing else.
const (
	ActionOpen    = "open"
	ActionStart   = "start"
	ActionStop    = "stop"
	ActionRestart = "restart"
	ActionDelete  = "delete"
	ActionRunJobs = "run_jobs"
)

// instanceActions are the actions of an instance as out describes it, its
// app's spec being spec (nil when the app's file does not parse: then it
// can only be deleted). An instance of an app with only jobs runs no
// container: nothing to open, start, stop or restart.
func instanceActions(out dto.AppInstance, spec *appspec.Spec) []string {
	actions := []string{}
	if spec != nil && spec.Resident() != nil {
		if out.EntryPath != "" || out.EntryPort > 0 {
			actions = append(actions, ActionOpen)
		}
		if out.Desired == approw.DesiredStopped {
			actions = append(actions, ActionStart)
		} else {
			actions = append(actions, ActionStop)
		}
		actions = append(actions, ActionRestart)
	}
	actions = append(actions, ActionDelete)
	if spec != nil && len(spec.Jobs()) > 0 {
		actions = append(actions, ActionRunJobs)
	}
	return actions
}
