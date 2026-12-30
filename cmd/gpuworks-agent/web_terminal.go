package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/terminal"
	"gpuworks.ai/gpuworks/internal/agentconf"
)

// webTerminal implements `gpuworks-agent web-terminal`, letting a local node
// operator inspect or hot-toggle host/container web-terminal sovereignty
// without editing config files or restarting the agent.
//
// Examples:
//
//	gpuworks-agent web-terminal status
//	gpuworks-agent web-terminal --enable-host 30m --enable-container 30m
//	gpuworks-agent web-terminal --disable-host --enable-container forever
func webTerminal(args []string, out io.Writer) error {
	// Support optional leading "status" subcommand (`web-terminal status [--state DIR]`).
	wantStatus := false
	if len(args) > 0 && args[0] == "status" {
		wantStatus = true
		args = args[1:]
	}

	fs := flag.NewFlagSet("web-terminal", flag.ContinueOnError)
	state := fs.String("state", "", "agent state directory (default: "+defaultStateDir()+")")
	enableHost := fs.String("enable-host", "", "enable host web terminal for a duration (e.g. 30m, 2h) or forever")
	disableHost := fs.Bool("disable-host", false, "disable host web terminal immediately and persist to gpuworks-agent.conf")
	enableContainer := fs.String("enable-container", "", "enable container web terminal for a duration (e.g. 30m, 2h) or forever")
	disableContainer := fs.Bool("disable-container", false, "disable container web terminal immediately and persist to gpuworks-agent.conf")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() == 1 && fs.Arg(0) == "status" {
		wantStatus = true
	} else if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}

	stateDir := strings.TrimSpace(*state)
	if stateDir == "" {
		stateDir = defaultStateDir()
	}

	if *enableHost != "" && *disableHost {
		return errors.New("cannot specify both --enable-host and --disable-host")
	}
	if *enableContainer != "" && *disableContainer {
		return errors.New("cannot specify both --enable-container and --disable-container")
	}

	hasAction := *enableHost != "" || *disableHost || *enableContainer != "" || *disableContainer
	if wantStatus && hasAction {
		return errors.New("status cannot be combined with enable/disable flags")
	}
	if !hasAction {
		return printWebTerminalStatus(stateDir, out)
	}

	req := terminal.ControlRequest{Op: "update"}
	var err error
	if *disableHost {
		req.Host = &terminal.TargetAction{Action: "disable"}
	} else if *enableHost != "" {
		req.Host, err = parseEnableAction("host", *enableHost)
		if err != nil {
			return err
		}
	}
	if *disableContainer {
		req.Container = &terminal.TargetAction{Action: "disable"}
	} else if *enableContainer != "" {
		req.Container, err = parseEnableAction("container", *enableContainer)
		if err != nil {
			return err
		}
	}

	resp, err := terminal.SendControlRequest(stateDir, req)
	if err == nil {
		writeWebTerminalStatus(out, resp.Status, true)
		return nil
	}
	if !isAgentNotRunningErr(err) {
		return err
	}

	// Agent is not running: allow permanent changes directly on gpuworks-agent.conf,
	// while clearly explaining that temporary windows require a running agent.
	if (req.Host != nil && req.Host.Action == "enable" && !req.Host.Forever) ||
		(req.Container != nil && req.Container.Action == "enable" && !req.Container.Forever) {
		return fmt.Errorf("agent is not running (control socket %s unavailable); temporary durations require a running agent (start gpuworks-agent first or pass 'forever')", terminal.ControlSocketPath(stateDir))
	}

	var hostVal, contVal *bool
	if req.Host != nil {
		v := req.Host.Action == "enable"
		hostVal = &v
	}
	if req.Container != nil {
		v := req.Container.Action == "enable"
		contVal = &v
	}
	if err := agentconf.UpdateWebTerminal(stateDir, hostVal, contVal); err != nil {
		return fmt.Errorf("agent is not running and could not update %s: %w", agentconf.Path(stateDir), err)
	}
	fmt.Fprintf(out, "agent is not running; updated %s (changes will apply on next start)\n", agentconf.Path(stateDir))
	return printOfflineWebTerminalStatus(stateDir, out)
}

func parseEnableAction(target, raw string) (*terminal.TargetAction, error) {
	v := strings.TrimSpace(raw)
	if strings.EqualFold(v, "forever") {
		return &terminal.TargetAction{Action: "enable", Forever: true}, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < time.Second {
		return nil, fmt.Errorf("--enable-%s expects a duration >= 1s (e.g. 30m, 2h) or 'forever', got %q", target, raw)
	}
	return &terminal.TargetAction{Action: "enable", DurationSec: int64(d.Seconds())}, nil
}

func printWebTerminalStatus(stateDir string, out io.Writer) error {
	resp, err := terminal.SendControlRequest(stateDir, terminal.ControlRequest{Op: "status"})
	if err == nil {
		writeWebTerminalStatus(out, resp.Status, true)
		return nil
	}
	if !isAgentNotRunningErr(err) {
		return err
	}
	fmt.Fprintf(out, "agent: not running (%s)\n", terminal.ControlSocketPath(stateDir))
	return printOfflineWebTerminalStatus(stateDir, out)
}

func printOfflineWebTerminalStatus(stateDir string, out io.Writer) error {
	c, err := agentconf.Load(stateDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			fmt.Fprintln(out, "host:      enabled (default; no gpuworks-agent.conf)")
			fmt.Fprintln(out, "container: enabled (default; no gpuworks-agent.conf)")
			return nil
		}
		return err
	}
	fmt.Fprintf(out, "host:      %s (configured)\n", enabledWord(c.WebTerminalHostEnabled()))
	fmt.Fprintf(out, "container: %s (configured)\n", enabledWord(c.WebTerminalContainerEnabled()))
	return nil
}

func writeWebTerminalStatus(out io.Writer, st terminal.PolicyStatus, live bool) {
	if live {
		fmt.Fprintln(out, "agent:     running (applied live)")
	}
	fmt.Fprintf(out, "host:      %s%s (active sessions: %d)\n",
		enabledWord(st.HostEnabled), describePolicyDetail(st.HostBase, st.HostTempRemainingSec), st.ActiveHostSessions)
	fmt.Fprintf(out, "container: %s%s (active sessions: %d)\n",
		enabledWord(st.ContainerEnabled), describePolicyDetail(st.ContainerBase, st.ContainerTempRemainSec), st.ActiveContainerSessions)
	if st.Persisted {
		fmt.Fprintln(out, "config:    persisted to gpuworks-agent.conf")
	}
}

func enabledWord(on bool) string {
	if on {
		return "enabled"
	}
	return "disabled"
}

func describePolicyDetail(base bool, tempRemSec int64) string {
	if tempRemSec > 0 && !base {
		return fmt.Sprintf(" (temporary, %s remaining; baseline: disabled)", (time.Duration(tempRemSec) * time.Second).String())
	}
	if base {
		return " (forever)"
	}
	return ""
}

func isAgentNotRunningErr(err error) bool {
	return errors.Is(err, os.ErrNotExist) ||
		errors.Is(err, syscall.ENOENT) ||
		errors.Is(err, syscall.ECONNREFUSED)
}
