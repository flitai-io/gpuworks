package childargs

import (
	"fmt"
	"slices"
	"strings"
)

// A scoped option consumes one launcher argument. The first '=' separates the
// child's option name and value, so paths with spaces or '=' remain one value.
type childOption struct {
	name     string
	value    string
	hasValue bool
}

func parseChildOption(s string) (childOption, error) {
	name, value, hasValue := strings.Cut(s, "=")
	if name == "" || name[0] < 'a' || name[0] > 'z' || strings.Trim(name, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" {
		return childOption{}, fmt.Errorf("expected name or name=value, got %q", s)
	}
	return childOption{name, value, hasValue}, nil
}

func (o childOption) appendArgs(args []string) []string {
	args = append(args, "--"+o.name)
	if o.hasValue {
		args = append(args, o.value)
	}
	return args
}

func setFrontOption(options []childOption, opt childOption) ([]childOption, error) {
	// dsfront serve (spark-max c870ce4, frontend/src/main.rs) scans argv for
	// flag names and reads the next token for scalar options. Validate their
	// shape before appending them. Custom front binaries can add other keys.
	switch opt.name {
	case "listen", "engine-socket", "tokenizer", "model-name", "encoding", "prediction", "table-file", "admin-socket":
		return nil, fmt.Errorf("--%s is managed by picolaunch", opt.name)
	case "thinking", "no-thinking", "no-loop-guard":
		if opt.hasValue {
			return nil, fmt.Errorf("--%s takes no value", opt.name)
		}
	case "api-key-file", "max-tokens", "prediction-max", "effort", "temperature", "top-p",
		"tokenize-threads", "dump-dir", "hold-s", "vision-addr", "table-days",
		"max-body-mb", "max-image-rows", "max-image-rows-in-flight":
		if opt.value == "" {
			return nil, fmt.Errorf("--%s requires a value (use %s=VALUE)", opt.name, opt.name)
		}
	}
	// A repeated key takes its last position on argv. The two thinking
	// switches have different names and retain their relative order.
	for i, prior := range options {
		if prior.name == opt.name {
			options = append(options[:i], options[i+1:]...)
			break
		}
	}
	return append(options, opt), nil
}

// Options holds the child arguments from picolaunch's --dsfront-option and
// --engine-option flags. Its zero value preserves the stock launch.
type Options struct {
	front  []childOption
	engine []string
}

// Set receives one scoped launcher flag and its single argument.
func (o *Options) Set(flag, value string) error {
	option, err := parseChildOption(value)
	if err != nil {
		return err
	}
	switch flag {
	case "dsfront-option":
		front, err := setFrontOption(o.front, option)
		if err != nil {
			return err
		}
		o.front = front
	case "engine-option":
		o.engine = option.appendArgs(o.engine)
	default:
		return fmt.Errorf("unknown child option flag: %s", flag)
	}
	return nil
}

// Front appends to the generated arguments only when rank 0 starts its frontend.
func (o Options) Front(base []string) []string {
	base = slices.Clone(base)
	for _, opt := range o.front {
		base = opt.appendArgs(base)
	}
	return base
}

// Engine preserves every token after picolaunch's legacy -- delimiter.
func (o Options) Engine(tail []string) []string {
	if len(o.engine) == 0 {
		return tail
	}
	return append(append([]string(nil), o.engine...), tail...)
}
