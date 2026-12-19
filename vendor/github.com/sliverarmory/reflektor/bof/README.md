# Asynchronous BOF jobs

`bof.NewRunner` provides in-process background jobs with independent images,
typed output, cooperative stop, and explicit cleanup. Existing `Object.Execute`,
`ExecuteWithOutput`, and `ExecuteWithOptions` calls keep their current behavior.
The runner schedules workers; callers do not need to wrap execution in a goroutine.

```go
runner, err := bof.NewRunner(bof.RunnerOptions{MaxConcurrent: 4})
if err != nil {
    return err
}

job, err := runner.Start(objectBytes, arguments.Bytes(), bof.JobOptions{})
if err != nil {
    return err
}

// Start has copied both buffers. The host may now perform other work.
id := job.ID()
info := job.Snapshot()
```

The caller owns the runner and must eventually call `Shutdown`. Start success
means a job was accepted, not that the image loaded successfully. Parsing,
import resolution, and execution happen on a worker; their errors are retained
in `Result`. A fresh image is loaded for every job, including repeated starts
using the same object bytes. Custom import callbacks may run concurrently across
jobs. Their native addresses must remain valid through job completion and any
pending cleanup retry.

## Lifecycle and stopping

Jobs progress through `queued`, `loading`, `running`, `finishing`, and `finished`.
`running` is the admission point immediately before native entry. A stop accepted
before this point prevents execution. Stop during loading waits for the loader
and its import callbacks to return before cleanup can finish.

`job.RequestStop()` is idempotent. Once execution has been admitted, it only
requests cooperative stop through the existing `ReflektorShouldStop` callback.
`StopRequested` records that request; `StopObserved` records that the BOF polled
and received 1. Neither flag proves that the BOF has exited or that stop caused
its eventual return. An ordinary BOF can run without implementing the stop callback.

`job.Wait(ctx)` returns the retained result and its combined error after native
execution and the first cleanup attempt finish. Canceling its context cancels
only the wait. `job.Done()` closes at completion without needing an output reader.
The result distinguishes loading, execution, output-limit, and cleanup errors.
`ErrJobCanceled` means execution was prevented, not that a running thread was killed.

`runner.Shutdown(ctx)` permanently closes admission, cancels queued jobs,
requests stop for other jobs, and waits for workers and cleanup. A timeout leaves
active jobs and mappings owned and observable; call Shutdown again to wait again.
An uncooperative BOF can keep running indefinitely. Native faults can terminate
the host process, and Beacon callbacks from additional threads created by the BOF
remain unsupported. The job API does not provide process isolation.

If `Close` fails, the job retains its image and reports `CleanupPending` in its
snapshot. `Forget` and subsequent `Shutdown` calls retry cleanup. The original
result and terminal event remain historical records of the first attempt; the
snapshot reflects whether resources are still pending.

## Output and retention

Use `job.ReadEvents(ctx, afterSequence)` with an initial cursor of zero. Each
event includes the job ID and a strictly increasing sequence. It contains either
an owned `Output` record or the single terminal `Result`. Output retains its
signed channel, binary bytes, and record boundaries, including empty records.
There is no network I/O or user output callback on the native execution stack.

ReadEvents returns at most 128 events and a `Next` cursor. Repeating a cursor
replays the same retained events. It returns `io.EOF` once the job has finished
and no later events remain. `EventBatch.Done` reports completion, not exhaustion:
a finished job may still have more than one page of output. The terminal event
always follows the last retained output record. `Wait` remains available even
after all events are acknowledged.

After consuming or durably recording a batch, call `job.Ack(batch.Next)` to free
its retained prefix. Acknowledgment is shared by all readers; designate one
retention owner when multiple consumers exist. A reader falling behind that
owner receives `ErrCursorExpired`. Future read/ack cursors return
`ErrInvalidCursor`. Repeated old acknowledgments are harmless. Event copies
already returned to a caller remain valid after acknowledgment and image cleanup.

Output is bounded by both bytes and record count, so an empty-record flood is
also limited. Exceeding either limit latches `ErrOutputLimit`, requests
cooperative stop, and discards subsequent records with explicit `DroppedRecords`
and `DroppedBytes` counts in snapshots/results. Acknowledging output afterward
does not clear the error or resume capture. Existing records are preserved and
one terminal event is reserved outside the output limits. An uncooperative BOF
remains active until it returns; overflow never authorizes early unmapping.

## Resource limits

Zero option fields use these defaults; negative limits are rejected:

| Option | Default | Scope |
| --- | --- | --- |
| `MaxConcurrent` | 4 | Workers loading, executing, or finishing |
| `MaxQueued` | 64 | Accepted jobs waiting for a worker |
| `MaxJobs` | 256 | Registered active and finished jobs |
| `MaxInputBytes` | 128 MiB | Copied images and arguments for queued/active jobs |
| `MaxOutputBytes` | 4 MiB | Unacknowledged output per job |
| `MaxOutputRecords` | 4096 | Unacknowledged records per job |

Admission reserves capacity before copying buffers and returns `ErrCapacity`
when a budget is exhausted. `Get` and `List` expose retained jobs. Finished jobs
are not automatically evicted: `Forget` removes them once cleanup succeeds.
It rejects active jobs. Existing handles still work after Forget; callers must
acknowledge output or release those handles to release their retained memory.
Job IDs are identifiers, not authorization credentials.

## Validation

`TestBOFJobs` runs native fixture scenarios inside a child process with a watchdog.
It checks concurrent execution, output replay/ownership, queued input copying and
cancellation, asynchronous load failures, stop during loading, cooperative and
ignored stop requests, shutdown deadlines, and output overflow without early
image release. The existing CI matrix requires this
test on all 13 supported targets and rejects skipped execution. Separate Go race
tests cover registry, event, cancellation, and cleanup synchronization.

This API and its tests do not add a Sliver protocol or job-management integration.
