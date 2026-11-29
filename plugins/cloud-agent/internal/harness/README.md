# Durable run scheduling

The HTTP layer commits `SubmitRun` before returning 202 and calls `Notify` as a
latency hint. `New` takes the process context; request cancellation never owns a
runner's context. The first scan and periodic polling recover committed queued
intent even when a notification or process is lost.

Each worker obtains the injected shared task ownership, rereads durable queued
state, and calls `Prepare`. Preparation may acquire workspace lifecycle activity
and wake its runtime, but cannot submit a native run. `ErrDeferred` leaves the
task queued for capacity or drain admission. Other preparation failures close
the queued task as failed. A successful `ClaimRun` CAS is required before
`Execute`; an uncertain claim never permits dispatch. Lifecycle handles and task
ownership are released after the bounded final durable write.

Only verified completed/failed results become terminal. Errors, interruptions,
and unverified results become unknown. The scheduler never replays running or
unknown tasks; protocol-specific reconciliation owns those outcomes. Only a
verified completed result can create an assistant projection. Store byte limits
also apply to adapter errors and large projections; oversized text cannot erase
terminal proof or silently leave a completed run marked running.

Workers default to one and are capped at 32. Each poll scans at most four times
the worker count. The dispatcher advances through immutable acceptance order
using `QueuedRunsAfter` and wraps at the end, so a long deferred prefix does not
hide runnable work beyond the first page. The cursor is only a scan hint: durable
state is reread under shared ownership before any preparation or native claim.

`Stop` cancels only the runner's child context and waits for workers, lifecycle
release hooks, and bounded final writes. Stop the previous runner before closing
its store or runtime transport, and coordinate admission before permitting a
replacement to execute. If the caller's stop deadline expires, retain these
resources and wait again; a failed `Stop` is not evidence that workers exited.

Fixtures cover real HTTP disconnects, SQLite close/reopen, concurrent workers,
deferred capacity, pagination, uncertain claims, and shutdown release ordering.
They invoke no sandbox or model service.
