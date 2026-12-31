package proto

// Uninstall checklist reasons for incomplete process inventories (ADR 0067).
// Scripts and clients read Code and Params instead of parsing Summary.
const (
	// ErrorUninstallAgentProcDirUnreadable: /proc itself could not be listed.
	ErrorUninstallAgentProcDirUnreadable = "UNINSTALL_AGENT_PROC_DIR_UNREADABLE"
	// ErrorUninstallAgentProcessCmdlineUnreadable: a live process's
	// /proc/<pid>/cmdline could not be read and the process could not be
	// ruled out as this installation's agent (params.pid).
	ErrorUninstallAgentProcessCmdlineUnreadable = "UNINSTALL_AGENT_PROCESS_CMDLINE_UNREADABLE"
	// ErrorUninstallAgentProcessExeUnreadable: a candidate agent process's
	// /proc/<pid>/exe could not be read and its ownership could not be
	// confirmed through the state directory's agent.lock (params.pid).
	ErrorUninstallAgentProcessExeUnreadable = "UNINSTALL_AGENT_PROCESS_EXE_UNREADABLE"
	// ErrorUninstallAgentExecutableUnavailable: the running uninstall binary's
	// own executable path could not be resolved.
	ErrorUninstallAgentExecutableUnavailable = "UNINSTALL_AGENT_EXECUTABLE_UNAVAILABLE"
	// ErrorUninstallGPUProcessListPartial: the vendor could not establish
	// a complete list, even if it returned some compute processes.
	ErrorUninstallGPUProcessListPartial = "UNINSTALL_GPU_PROCESS_LIST_PARTIAL"
)

// UninstallAgentProcessCodes lists the agent process inventory reason codes
// with the param names each item carries, for the check that clients carry
// en/zh text matching those params.
func UninstallAgentProcessCodes() map[string][]string {
	return map[string][]string{
		ErrorUninstallAgentProcDirUnreadable:        nil,
		ErrorUninstallAgentProcessCmdlineUnreadable: {"pid"},
		ErrorUninstallAgentProcessExeUnreadable:     {"pid"},
		ErrorUninstallAgentExecutableUnavailable:    nil,
		ErrorUninstallGPUProcessListPartial:         nil,
	}
}
