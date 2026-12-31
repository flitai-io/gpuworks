package ccnet

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// jump sends what match says of the packets of parent, a chain that is not the
// agent's, to chain, which is.
type jump struct {
	parent, chain string
	match         []string // nil for every packet
}

// bridged is the jump of what the containers of the network send.
func bridged(parent, chain string) jump {
	return jump{parent: parent, chain: chain, match: []string{"-i", Bridge}}
}

// forms are two spellings of the jump. A new one goes in under the spelling the
// old one does not have, so that the old one can be taken out by what it says: by
// its number, a rule somebody else moved there would go.
func (j jump) forms() [2][]string {
	return [2][]string{
		slices.Concat(j.match, []string{"-j", j.chain}),
		slices.Concat(j.match, []string{"-m", "comment", "--comment", "gpuworks", "-j", j.chain}),
	}
}

// ensure makes the jump the first rule of parent, and the only one: a rule
// before it could accept what it refuses. It looks again after a change, since
// other programs change the same chain.
func (j jump) ensure(ctx context.Context, run Runner, tool string) error {
	var failed error
	for range loadAttempts {
		first, count, err := j.look(ctx, run, tool)
		if err != nil {
			return err
		}
		if first && count[0]+count[1] == 1 {
			return nil
		}
		if failed, err = j.replace(ctx, run, tool, count); err != nil {
			return err
		}
	}
	if failed != nil {
		return failed
	}
	return fmt.Errorf("the jump to %s does not stay the first rule of %s", j.chain, j.parent)
}

// remove takes the jump out and its chain away, if they are there.
func (j jump) remove(ctx context.Context, run Runner, tool string) error {
	_, count, err := j.look(ctx, run, tool)
	if err != nil || count[0]+count[1] == 0 {
		return err
	}
	for form := range count {
		if err := j.take(ctx, run, tool, form, count[form]); err != nil {
			return err
		}
	}
	for _, step := range []string{"-F", "-X"} {
		if out, err := run(ctx, "", tool, "-w", "5", step, j.chain); err != nil {
			return fmt.Errorf("remove %s: %w: %s", j.chain, err, strings.TrimSpace(out))
		}
	}
	return nil
}

// look counts the jump in parent by spelling and says whether the first rule is
// one.
func (j jump) look(ctx context.Context, run Runner, tool string) (first bool, count [2]int, err error) {
	listing, err := run(ctx, "", tool, "-w", "5", "-S", j.parent)
	if err != nil {
		return false, count, fmt.Errorf("list %s: %w: %s", j.parent, err, strings.TrimSpace(listing))
	}
	forms, rules := j.forms(), 0
	for _, line := range strings.Split(listing, "\n") {
		if line = strings.TrimSpace(line); !strings.HasPrefix(line, "-A ") {
			continue
		}
		for i, form := range forms {
			if line == "-A "+j.parent+" "+strings.Join(form, " ") {
				count[i]++
				first = first || rules == 0
			}
		}
		rules++
	}
	return first, count, nil
}

// replace puts a new jump first and takes the others out. While there is a jump
// there is never a moment without one. failed is a removal that did not work;
// the next look tells whether it matters.
func (j jump) replace(ctx context.Context, run Runner, tool string, count [2]int) (failed, err error) {
	old, next := 0, 1
	if count[0] == 0 {
		old, next = 1, 0
	}
	failed = j.take(ctx, run, tool, next, count[next])
	if out, err := run(ctx, "", tool, slices.Concat([]string{"-w", "5", "-I", j.parent, "1"}, j.forms()[next])...); err != nil {
		return failed, fmt.Errorf("add the jump from %s: %w: %s", j.parent, err, strings.TrimSpace(out))
	}
	if err := j.take(ctx, run, tool, old, count[old]); err != nil {
		failed = err
	}
	return failed, nil
}

// take removes the jump, which is in parent times times under one spelling.
func (j jump) take(ctx context.Context, run Runner, tool string, form, times int) error {
	var failed error
	for range times {
		if out, err := run(ctx, "", tool, slices.Concat([]string{"-w", "5", "-D", j.parent}, j.forms()[form])...); err != nil {
			failed = fmt.Errorf("remove a jump from %s: %w: %s", j.parent, err, strings.TrimSpace(out))
		}
	}
	return failed
}
