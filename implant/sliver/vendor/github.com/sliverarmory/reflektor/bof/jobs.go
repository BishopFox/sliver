package bof

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/sliverarmory/reflektor/internal/bofloader"
)

var (
	ErrRunnerClosed  = errors.New("reflektor: BOF runner is shut down")
	ErrCapacity      = errors.New("reflektor: BOF runner capacity exceeded")
	ErrOutputLimit   = errors.New("reflektor: BOF job output limit exceeded")
	ErrCursorExpired = errors.New("reflektor: BOF job output cursor was acknowledged")
	ErrInvalidCursor = errors.New("reflektor: invalid BOF job output cursor")
	ErrJobActive     = errors.New("reflektor: BOF job is still active")
	ErrJobNotFound   = errors.New("reflektor: BOF job not found")
	ErrJobCanceled   = errors.New("reflektor: BOF job canceled before execution")
)

// JobID identifies a job for the lifetime of its runner. IDs are not credentials.
type JobID string

type JobState string

const (
	JobQueued    JobState = "queued"
	JobLoading   JobState = "loading"
	JobRunning   JobState = "running"
	JobFinishing JobState = "finishing"
	JobFinished  JobState = "finished"
)

// JobOptions configures a private image loaded for one job. Import callbacks run
// on a worker and must be safe for concurrent use across jobs. Resolver-provided
// native addresses must remain valid until Done closes (and until cleanup is
// successful if Snapshot reports CleanupPending).
type JobOptions struct {
	LoadOptions LoadOptions
}

// JobInfo is a point-in-time snapshot. Running starts at execution admission,
// immediately before calling the native entry point. StopObserved means the BOF
// polled ReflektorShouldStop and received 1; neither stop flag proves it exited.
type JobInfo struct {
	ID             JobID
	State          JobState
	CreatedAt      time.Time
	StartedAt      time.Time
	FinishedAt     time.Time
	StopRequested  bool
	StopObserved   bool
	CleanupPending bool
	LastSequence   uint64
	DroppedRecords uint64
	DroppedBytes   uint64
}

// Result describes native completion and the first cleanup attempt. Err joins
// the individual errors and ErrJobCanceled when Canceled is true. A running BOF
// that ignores a stop request is not canceled. Native crashes are not isolated.
// A cleanup retry does not rewrite this historical result or its terminal event;
// Snapshot reports whether cleanup is still pending.
type Result struct {
	Err            error
	LoadError      error
	ExecutionError error
	OutputError    error
	CleanupError   error
	Canceled       bool
	StopRequested  bool
	StopObserved   bool
	DroppedRecords uint64
	DroppedBytes   uint64
}

// Event contains exactly one of Output or Result. Output preserves the original
// signed channel and raw bytes. Sequence starts at 1 and increases per job.
// There is exactly one terminal Result event, after every retained output record.
type Event struct {
	JobID    JobID
	Sequence uint64
	Output   *Output
	Result   *Result
}

// EventBatch is an owned snapshot of at most 128 retained events. Next is the
// cursor for the next read. Done says native execution and the first cleanup
// attempt have finished; it does not imply this batch exhausted retained output.
type EventBatch struct {
	Events []Event
	Next   uint64
	Done   bool
}

// Job owns one execution and its output. Only its runner owns the loaded image.
// All exported methods may be called concurrently. No output reader is required
// for execution, stop requests, or completion to make progress.
type Job struct {
	runner *Runner
	id     JobID
	mu     sync.Mutex
	info   JobInfo
	done   chan struct{}
	change chan struct{}
	stop   chan struct{}

	image      []byte
	args       []byte
	options    JobOptions
	inputBytes int64

	events        []Event
	acked         uint64
	outputBytes   int
	outputRecords int
	result        Result
	object        *Object // retained only when cleanup needs a retry
	cleanup       *cleanupAttempt
}

// Only one retry may own a failed image at a time. A deadline may stop waiting
// for this attempt, but cannot abandon its image or start a competing Close.
type cleanupAttempt struct {
	done chan struct{}
	err  error
}

func (job *Job) ID() JobID { return job.id }

func (job *Job) Snapshot() JobInfo {
	job.mu.Lock()
	defer job.mu.Unlock()
	return job.info
}

func (job *Job) Done() <-chan struct{} { return job.done }

// Wait waits for completion without consuming output. Its context cancels only
// this wait, not the job. After completion it returns Result and Result.Err.
func (job *Job) Wait(ctx context.Context) (Result, error) {
	select {
	case <-job.done:
	default:
		select {
		case <-job.done:
		case <-ctx.Done():
			return Result{}, ctx.Err()
		}
	}
	job.mu.Lock()
	defer job.mu.Unlock()
	return job.result, job.result.Err
}

// RequestStop is idempotent. Queued jobs are canceled without loading; loading
// jobs finish loading/cleanup without entering native code. After execution
// admission, stop is cooperative and requires ReflektorShouldStop polling.
func (job *Job) RequestStop() {
	job.mu.Lock()
	job.requestStopLocked()
	job.mu.Unlock()
	job.runner.cancelQueued(job)
}

func (job *Job) requestStopLocked() {
	if job.info.State == JobFinished || job.info.StopRequested {
		return
	}
	job.info.StopRequested = true
	close(job.stop)
	job.signalLocked()
}

func (job *Job) signalLocked() {
	close(job.change)
	job.change = make(chan struct{})
}

// ReadEvents waits for events after the supplied cursor. Use 0 for the initial
// read. Reads do not consume events; Ack permits eviction. Replaying an expired
// cursor returns ErrCursorExpired; a future cursor returns ErrInvalidCursor.
// Once finished and no later events remain, it returns io.EOF. The terminal
// Result is also available through Wait, even after its event is acknowledged.
func (job *Job) ReadEvents(ctx context.Context, after uint64) (EventBatch, error) {
	for {
		job.mu.Lock()
		batch := EventBatch{Next: after, Done: job.info.State == JobFinished}
		if after < job.acked {
			job.mu.Unlock()
			return batch, ErrCursorExpired
		}
		if after > job.info.LastSequence {
			job.mu.Unlock()
			return batch, ErrInvalidCursor
		}
		for _, event := range job.events {
			if event.Sequence <= after {
				continue
			}
			batch.Events = append(batch.Events, cloneEvent(event))
			batch.Next = event.Sequence
			if len(batch.Events) == 128 {
				break
			}
		}
		changed := job.change
		job.mu.Unlock()
		if len(batch.Events) != 0 {
			return batch, nil
		}
		if batch.Done {
			return batch, io.EOF
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return batch, ctx.Err()
		}
	}
}

// Ack releases the retained prefix through a sequence, including its bytes.
// Acknowledgments are global to the job, not per reader: a host should designate
// one retention owner and acknowledge only after recording/delivering events.
// Old acknowledgments are harmless; acknowledging a future sequence is invalid.
func (job *Job) Ack(through uint64) error {
	job.mu.Lock()
	defer job.mu.Unlock()
	if through > job.info.LastSequence {
		return ErrInvalidCursor
	}
	if through <= job.acked {
		return nil
	}
	n := 0
	for n < len(job.events) && job.events[n].Sequence <= through {
		if output := job.events[n].Output; output != nil {
			job.outputBytes -= len(output.Data)
			job.outputRecords--
		}
		n++
	}
	copy(job.events, job.events[n:])
	clear(job.events[len(job.events)-n:])
	job.events = job.events[:len(job.events)-n]
	job.acked = through
	job.signalLocked()
	return nil
}

func cloneEvent(event Event) Event {
	if event.Output != nil {
		output := *event.Output
		output.Data = append([]byte(nil), output.Data...)
		event.Output = &output
	}
	if event.Result != nil {
		result := *event.Result
		event.Result = &result
	}
	return event
}

func (job *Job) emit(output Output) {
	job.mu.Lock()
	defer job.mu.Unlock()
	limits := job.runner.options
	if job.result.OutputError != nil || job.outputRecords >= limits.MaxOutputRecords || len(output.Data) > limits.MaxOutputBytes-job.outputBytes {
		job.result.OutputError = ErrOutputLimit
		job.info.DroppedRecords++
		job.info.DroppedBytes += uint64(len(output.Data))
		job.requestStopLocked()
		return
	}
	owned := Output{Type: output.Type, Data: append([]byte(nil), output.Data...)}
	job.info.LastSequence++
	job.events = append(job.events, Event{JobID: job.id, Sequence: job.info.LastSequence, Output: &owned})
	job.outputRecords++
	job.outputBytes += len(owned.Data)
	job.signalLocked()
}

func (job *Job) observeStop() {
	job.mu.Lock()
	job.info.StopObserved = true
	job.signalLocked()
	job.mu.Unlock()
}

// executeJob uses the existing object lock once, keeping native execution and
// its stop observation in the same invocation. Runner-owned objects are private.
func (object *Object) executeJob(args []byte, emit func(Output), stop <-chan struct{}, observed func()) error {
	object.mu.RLock()
	defer object.mu.RUnlock()
	if object.closed || object.loader == nil {
		return ErrClosed
	}
	forward := func(output bofloader.Output) { emit(Output{Type: output.Type, Data: output.Data}) }
	if loader, ok := object.loader.(interface {
		ExecuteWithObservation([]byte, func(bofloader.Output), <-chan struct{}, func()) error
	}); ok {
		return loader.ExecuteWithObservation(args, forward, stop, observed)
	}
	return object.loader.ExecuteWithOptions(args, forward, stop)
}

func jobCall(call func() error) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("reflektor: BOF job Go callback panic: %v", recovered)
		}
	}()
	return call()
}
