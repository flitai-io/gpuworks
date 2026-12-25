//go:build linux && dqlite

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"os"
	"testing"
	"time"
)

// What the limit of a cluster transaction cut is answered by where it was:
// a wait or a statement committed nothing, a COMMIT may have. The deadline
// stays in the answer, so a grant or a proof still reads it as no verdict.
func TestTheLimitOfAClusterTransactionIsClassified(t *testing.T) {
	past := func(parent context.Context) context.Context {
		ctx, cancel := context.WithDeadline(parent, time.Now().Add(-time.Second))
		t.Cleanup(cancel)
		return ctx
	}
	live := t.Context()
	capped := past(live)
	readTimeout := &net.OpError{Op: "read", Net: "unix", Err: os.ErrDeadlineExceeded}
	verdict := ErrClusterInvitationRejected
	for _, tc := range []struct {
		name           string
		caller, capped context.Context
		phase          statementPhase
		err            error
		want           answerOf // zero: returned as it is
	}{
		{"waiting for the writer", live, capped, phaseBegin, context.DeadlineExceeded, databaseBusyAnswer},
		{"a statement", live, capped, phaseStatement, fmt.Errorf("insert: %w", readTimeout), databaseBusyAnswer},
		{"a statement after the rollback", live, capped, phaseStatement, sql.ErrTxDone, databaseBusyAnswer},
		{"a read", live, capped, phaseRead, context.DeadlineExceeded, databaseBusyAnswer},
		{"COMMIT", live, capped, phaseCommit, context.DeadlineExceeded, outcomeUnknownAnswer},
		{"COMMIT, on the wire", live, capped, phaseCommit, readTimeout, outcomeUnknownAnswer},
		{"COMMIT that was not sent", live, capped, phaseCommit, sql.ErrTxDone, databaseBusyAnswer},
		{"COMMIT past the caller's own deadline", capped, capped, phaseCommit, context.DeadlineExceeded, outcomeUnknownAnswer},
		{"the caller's own deadline", capped, capped, phaseBegin, context.DeadlineExceeded, answerOf{}},
		{"a deadline of something else", live, live, phaseStatement, context.DeadlineExceeded, answerOf{}},
		{"a verdict", live, capped, phaseStatement, verdict, answerOf{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := clusterCapAnswer(tc.caller, tc.capped, tc.phase, 5*time.Second, tc.err)
			if tc.want == (answerOf{}) {
				if got != tc.err {
					t.Fatalf("%v, want it as it was", got)
				}
				return
			}
			if answer := readAnswer(got); answer != tc.want {
				t.Fatalf("%+v, want %+v", answer, tc.want)
			}
			if !errors.Is(got, tc.err) {
				t.Fatalf("%v lost its cause", got)
			}
			for name, policy := range map[string]AnswerPolicy{"GrantInterrupted": GrantInterrupted, "GrantUndecided": GrantUndecided} {
				if policy.Unanswered(tc.err) != policy.Unanswered(got) {
					t.Errorf("%s reads %v as %v and its answer as %v", name, tc.err, policy.Unanswered(tc.err), policy.Unanswered(got))
				}
			}
		})
	}
}
