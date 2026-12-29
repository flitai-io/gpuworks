package enginelog

import (
	"regexp"
	"strings"
)

const (
	// rootCauseScan bounds how far back RootCause looks. vLLM's workers print
	// their tracebacks before the engine core and the API server print theirs,
	// so the cause is well above the last line; a tensor-parallel engine repeats
	// it once per rank.
	rootCauseScan = 1000
	// exitCleanupFrameScan bounds how many indented frame lines of the same
	// process above an exception are inspected for Python exit-cleanup frames.
	// Python 3.11+ emits up to 3 lines per stack frame (File, code, carets).
	exitCleanupFrameScan = 192
	// exitCleanupRawScan bounds total raw lines scanned backwards (including
	// interleaved lines from other processes) when inspecting one traceback.
	exitCleanupRawScan = 512
	// exitCleanupChainDepth bounds recursion across chained Python tracebacks
	// raised inside an exit-cleanup handler.
	exitCleanupChainDepth = 4
)

var (
	// A process tag engines put before every line of a multiprocess run:
	// "(Worker_TP2 pid=1907) ", "(EngineCore pid=1650) ", "(APIServer pid=1) ".
	processTagRE      = regexp.MustCompile(`^\([A-Za-z][\w.-]*(?: pid=\d+)?\)\s*`)
	processTagTokenRE = regexp.MustCompile(`^\([A-Za-z][\w.-]*(?: pid=\d+)?\)`)
	// A logger header after the tag: "ERROR 11-05 13:39:46 [core.py:1183] ".
	logHeaderRE    = regexp.MustCompile(`^(?:DEBUG|INFO|WARNING|ERROR|CRITICAL)\s+\d{2}-\d{2}\s+\d{2}:\d{2}:\d{2}(?:\.\d+)?\s+\[[^\]]*\]\s*`)
	logHeaderSepRE = regexp.MustCompile(`^(?:DEBUG|INFO|WARNING|ERROR|CRITICAL)\s+\d{2}-\d{2}\s+\d{2}:\d{2}:\d{2}(?:\.\d+)?\s+\[[^\]]*\] ?`)
	// Accelerator engine builds also use a bracketed severity and PID fields.
	applicationLogHeaderRE    = regexp.MustCompile(`^\[(?:DEBUG|INFO|WARNING|ERROR|CRITICAL)\]\s+\d{4}-\d{2}-\d{2}[- ]\d{2}:\d{2}:\d{2}(?:\.\d+)?\s+(?:\(PID:[^)]*\)\s*)?`)
	applicationLogHeaderSepRE = regexp.MustCompile(`^\[(?:DEBUG|INFO|WARNING|ERROR|CRITICAL)\]\s+\d{4}-\d{2}-\d{2}[- ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:\s+\(PID:[^)]*\))? ?`)
	// Preserve both spellings emitted by engine builds; the code alone does
	// not imply a wrapper when its message describes a concrete failure.
	genericApplicationExceptionRE = regexp.MustCompile(`(?i)\bERR99999\s+UNKNOWN\s+appli(?:cation|caiton)\s+exception[.!]?\s*$`)
	// A bare pointer to the traceback, optionally wrapped in vLLM's EngineDeadError.
	tracePointerRE = regexp.MustCompile(`(?i)^(?:[\w.]*EngineDeadError:\s*)?(?:EngineCore encountered an issue\.\s*)?See stack trace (?:above|\(above\)) for the root cause[.!]?$`)
	// The line a Python traceback ends with: an exception class, optionally
	// dotted (torch.OutOfMemoryError), then its message.
	exceptionLineRE = regexp.MustCompile(`^(?:[A-Za-z_][\w]*\.)*[A-Za-z_]\w*(?:Error|Exception|Exit|Interrupt|Warning)(?::\s|$)`)
	// exitCleanupFrameRE matches Python traceback frames that only execute
	// during process or interpreter exit cleanup (multiprocessing._exit_function,
	// finalizers, threading._shutdown, atexit). An exception raised inside such
	// a frame is secondary teardown noise rather than the startup failure that
	// caused the process to exit.
	exitCleanupFrameRE = regexp.MustCompile(
		`\butil\._exit_function\(` +
			`|\bthreading\._shutdown\(` +
			`|\batexit\._run_exitfuncs\(` +
			`|[\\/]multiprocessing[\\/]util\.py",\s*line\s+\d+,\s*in\s+(?:_exit_function|_run_finalizers)\b` +
			`|[\\/]threading\.py",\s*line\s+\d+,\s*in\s+_shutdown\b` +
			`|[\\/]atexit\.py",\s*line\s+\d+,\s*in\s+`,
	)
	// exitCleanupHeaderRE matches headers Python prints right before a traceback
	// raised inside an atexit callback, unraisable hook, or destructor/finalizer
	// during teardown (excluding background thread crashes).
	exitCleanupHeaderRE = regexp.MustCompile(
		`^(?:Error in atexit\._run_exitfuncs:|Exception ignored in(?::| atexit callback\b| sys\.unraisablehook\b)|Exception ignored while (?:calling deallocator|finalizing)\b)`,
	)
)

const checkStackTraceAbove = "check the stack trace above for the root cause"

// wrapperCauses are exceptions engines raise to say a failure happened
// elsewhere: they point at the root cause instead of being it.
var wrapperCauses = []string{
	"see root cause above",
	checkStackTraceAbove,
	"see stack trace for root cause",
	"engine core initialization failed",
	"enginecore failed to start",
	"importerror: sys.meta_path is none, python is likely shutting down",
	"workerproc initialization failed",
	"an exception in a background process",
	// SGLang's server on the signal a failed scheduler or detokenizer sends
	// it: the first while it is still launching, the second once it serves.
	"received sigquit from a child process",
	"sigquit received",
}

// RootCause is the line an engine's failure should be reported by. It is
// LastError, unless that line is one of the wrappers engines raise to point
// elsewhere ("Engine core initialization failed. See root cause above.") or a
// secondary exception raised during Python exit cleanup (such as
// multiprocessing.util._exit_function): then it is the last exception above it
// that is neither a wrapper nor an exit-cleanup exception, which in a
// multiprocess vLLM run is a worker's or the engine core's own exception.
// Process tags and logger headers are removed and the line is bounded. With
// no such exception, the generic application exception gives way to a known
// failure (Match) the engine logged as an error; otherwise the last error is
// what there is.
func RootCause(logText string) string {
	lines := strings.Split(ansiRE.ReplaceAllString(logText, ""), "\n")
	lastIdx, last := lastErrorLine(lines)
	if last == "" || (!isWrapperCause(last) && !isExitCleanupException(lines, lastIdx)) {
		return last
	}
	start := max(0, lastIdx-rootCauseScan)
	for i := lastIdx - 1; i >= start; i-- {
		line := stripLinePrefix(lines[i])
		if exceptionLineRE.MatchString(line) && !isWrapperCause(line) && !isExitCleanupException(lines, i) {
			return bound(line)
		}
	}
	// No exception stands above the wrapper. Under the generic application
	// exception, a known failure the engine logged as an error still says
	// more than the wrapper does: the most specific one's newest such line
	// is the error. Lines of a lower severity (a warning the engine got
	// past, an echo of its own arguments) are not a failure's own line, and
	// the wrappers that name where their cause is are left as they are.
	if genericApplicationExceptionRE.MatchString(last) {
		for _, cause := range Match(lines[start:lastIdx]) {
			for i := len(cause.Evidence) - 1; i >= 0; i-- {
				raw := cause.Evidence[i].Line
				if line := stripLinePrefix(raw); line != "" && loggedAsError(raw) {
					return bound(line)
				}
			}
		}
	}
	return last
}

// splitProcessTag extracts a leading process tag and returns the remainder of
// the line with at most one separator space removed, preserving indentation.
func splitProcessTag(raw string) (tag, rest string) {
	line := strings.TrimRight(raw, "\r")
	if loc := processTagTokenRE.FindStringIndex(line); loc != nil {
		return line[:loc[1]], strings.TrimPrefix(line[loc[1]:], " ")
	}
	return "", line
}

// stripLogHeaderPreservingIndent removes a leading logger header with at most
// one separator space, preserving traceback indentation.
func stripLogHeaderPreservingIndent(line string) string {
	if loc := logHeaderSepRE.FindStringIndex(line); loc != nil {
		return line[loc[1]:]
	}
	if loc := applicationLogHeaderSepRE.FindStringIndex(line); loc != nil {
		return line[loc[1]:]
	}
	return line
}

func isExceptionChainBanner(trimmed string) bool {
	return trimmed == "During handling of the above exception, another exception occurred:" ||
		trimmed == "The above exception was the direct cause of the following exception:"
}

// isExitCleanupException reports whether the exception at lines[idx] was
// raised inside a Python exit-cleanup traceback (such as
// multiprocessing.util._exit_function or an atexit/finalizer callback).
func isExitCleanupException(lines []string, idx int) bool {
	return isExitCleanupExceptionDepth(lines, idx, 0)
}

func isExitCleanupExceptionDepth(lines []string, idx, depth int) bool {
	if idx < 0 || idx >= len(lines) {
		return false
	}
	if !exceptionLineRE.MatchString(stripLinePrefix(lines[idx])) {
		return false
	}
	targetTag, _ := splitProcessTag(lines[idx])
	limit := max(0, idx-exitCleanupRawScan)
	sameProcFrames := 0
	sawTracebackHeader := false
	sawBlankAboveTraceback := false
	for j := idx - 1; j >= limit; j-- {
		tag, rest := splitProcessTag(lines[j])
		if tag != targetTag {
			continue
		}
		body := stripLogHeaderPreservingIndent(rest)
		trimmed := strings.TrimSpace(body)
		if sawTracebackHeader {
			if trimmed == "" {
				sawBlankAboveTraceback = true
				continue
			}
			if !sawBlankAboveTraceback && exitCleanupHeaderRE.MatchString(trimmed) {
				return true
			}
			if isExceptionChainBanner(trimmed) && depth < exitCleanupChainDepth {
				for k := j - 1; k >= limit; k-- {
					prevTag, prevRest := splitProcessTag(lines[k])
					if prevTag != targetTag {
						continue
					}
					if strings.TrimSpace(stripLogHeaderPreservingIndent(prevRest)) == "" {
						continue
					}
					return isExitCleanupExceptionDepth(lines, k, depth+1)
				}
			}
			return false
		}
		if trimmed == "" {
			break
		}
		if exitCleanupHeaderRE.MatchString(trimmed) {
			return true
		}
		if strings.HasPrefix(trimmed, "Traceback (most recent call last):") {
			sawTracebackHeader = true
			continue
		}
		if !strings.HasPrefix(body, " ") && !strings.HasPrefix(body, "\t") {
			break
		}
		sameProcFrames++
		if sameProcFrames > exitCleanupFrameScan {
			break
		}
		if exitCleanupFrameRE.MatchString(trimmed) {
			return true
		}
	}
	return false
}

// errorSeverityRE is the severity a logger header states, after the process
// tag: "ERROR 11-05 13:39:46 [...]" or "[ERROR] 2026-09-18-20:39:28".
var errorSeverityRE = regexp.MustCompile(`^(?:\[(?:ERROR|CRITICAL)\]|(?:ERROR|CRITICAL)\b)`)

// loggedAsError reports whether the engine printed line at error severity.
func loggedAsError(line string) bool {
	line = processTagRE.ReplaceAllString(strings.TrimSpace(line), "")
	return errorSeverityRE.MatchString(line)
}

func stripLinePrefix(line string) string {
	line = strings.TrimSpace(line)
	line = processTagRE.ReplaceAllString(line, "")
	line = logHeaderRE.ReplaceAllString(line, "")
	return strings.TrimSpace(applicationLogHeaderRE.ReplaceAllString(line, ""))
}

func isWrapperCause(line string) bool {
	if genericApplicationExceptionRE.MatchString(line) || tracePointerRE.MatchString(stripLinePrefix(line)) {
		return true
	}
	text := strings.ToLower(line)
	for _, wrapper := range wrapperCauses {
		if strings.Contains(text, wrapper) {
			return true
		}
	}
	return false
}
