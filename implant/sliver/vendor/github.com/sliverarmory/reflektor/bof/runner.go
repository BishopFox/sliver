package bof

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"
)

// RunnerOptions bounds admission and retained output. Zero fields use defaults;
// negative values are invalid. Output limits apply to unacknowledged records per
// job, including empty records. One extra terminal event is always reserved.
type RunnerOptions struct {
	MaxConcurrent    int   // default 4 loading/executing/finishing workers
	MaxQueued        int   // default 64 waiting jobs
	MaxJobs          int   // default 256 registered jobs, including finished jobs
	MaxInputBytes    int64 // default 128 MiB across queued and active input copies
	MaxOutputBytes   int   // default 4 MiB per job
	MaxOutputRecords int   // default 4096 per job
}

// Runner runs jobs in this process. Each job gets a fresh image; no caller-owned
// Object is borrowed. Finished jobs stay registered until Forget succeeds, so
// reaching MaxJobs requires explicit retention management rather than eviction.
// Native crashes can still terminate the process, and running native code cannot
// be forcibly canceled. A runner needs Shutdown; it has no finalizer.
// Construct runners with NewRunner; the zero value is not ready for use.
type Runner struct {
	mu         sync.Mutex
	options    RunnerOptions
	prefix     string
	next       uint64
	jobs       map[JobID]*Job
	queue      []*Job
	active     int
	inputBytes int64
	closed     bool
	change     chan struct{}
	load       func([]byte, LoadOptions) (*Object, error)
}

func NewRunner(options RunnerOptions) (*Runner, error) {
	if options.MaxConcurrent < 0 || options.MaxQueued < 0 || options.MaxJobs < 0 || options.MaxInputBytes < 0 || options.MaxOutputBytes < 0 || options.MaxOutputRecords < 0 {
		return nil, errors.New("reflektor: BOF runner limits must not be negative")
	}
	if options.MaxConcurrent == 0 {
		options.MaxConcurrent = 4
	}
	if options.MaxQueued == 0 {
		options.MaxQueued = 64
	}
	if options.MaxJobs == 0 {
		options.MaxJobs = 256
	}
	if options.MaxInputBytes == 0 {
		options.MaxInputBytes = 128 << 20
	}
	if options.MaxOutputBytes == 0 {
		options.MaxOutputBytes = 4 << 20
	}
	if options.MaxOutputRecords == 0 {
		options.MaxOutputRecords = 4096
	}
	var prefix [16]byte
	if _, err := rand.Read(prefix[:]); err != nil {
		return nil, fmt.Errorf("reflektor: generate BOF runner ID: %w", err)
	}
	return &Runner{options: options, prefix: hex.EncodeToString(prefix[:]), jobs: make(map[JobID]*Job), change: make(chan struct{}), load: LoadWithOptions}, nil
}

// Start admits a job and copies both buffers before returning. It does not wait
// for parsing, loading, or execution. Such errors are reported by the job. Start
// errors concern admission or input size; a successful return always gives a
// registered handle, even if that job has already finished by the time it returns.
func (runner *Runner) Start(image, args []byte, options JobOptions) (*Job, error) {
	if len(image) == 0 || len(image) > maxObjectSize {
		return nil, fmt.Errorf("reflektor: BOF job image size must be between 1 and %d", maxObjectSize)
	}
	if len(args) > maxArgumentBufferSize {
		return nil, fmt.Errorf("reflektor: BOF argument buffer exceeds %d bytes", maxArgumentBufferSize)
	}
	inputBytes := int64(len(image)) + int64(len(args))
	runner.mu.Lock()
	defer runner.mu.Unlock()
	if runner.closed {
		return nil, ErrRunnerClosed
	}
	if len(runner.jobs) >= runner.options.MaxJobs || inputBytes > runner.options.MaxInputBytes-runner.inputBytes || (runner.active >= runner.options.MaxConcurrent && len(runner.queue) >= runner.options.MaxQueued) {
		return nil, ErrCapacity
	}
	// Reserve budgets under the admission lock before allocating the copies.
	runner.inputBytes += inputBytes
	runner.next++
	id := JobID(fmt.Sprintf("%s-%016x", runner.prefix, runner.next))
	job := &Job{
		runner: runner, id: id,
		info: JobInfo{ID: id, State: JobQueued, CreatedAt: time.Now()},
		done: make(chan struct{}), change: make(chan struct{}), stop: make(chan struct{}),
		image: append([]byte(nil), image...), args: append([]byte(nil), args...),
		options: options, inputBytes: inputBytes,
	}
	runner.jobs[id] = job
	runner.queue = append(runner.queue, job)
	runner.dispatchLocked()
	return job, nil
}

func (runner *Runner) Get(id JobID) (*Job, bool) {
	runner.mu.Lock()
	defer runner.mu.Unlock()
	job, ok := runner.jobs[id]
	return job, ok
}

// List returns snapshots sorted by ID. Each snapshot is individually consistent.
func (runner *Runner) List() []JobInfo {
	runner.mu.Lock()
	defer runner.mu.Unlock()
	result := make([]JobInfo, 0, len(runner.jobs))
	for _, job := range runner.jobs {
		result = append(result, job.Snapshot())
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result
}

// Forget removes a finished job from the registry after retrying any failed
// cleanup. It never removes an active job. Existing handles remain readable;
// their retained output can be released with Ack or by dropping those handles.
func (runner *Runner) Forget(id JobID) error {
	runner.mu.Lock()
	job, ok := runner.jobs[id]
	runner.mu.Unlock()
	if !ok {
		return ErrJobNotFound
	}
	if job.Snapshot().State != JobFinished {
		return ErrJobActive
	}
	if err := job.retryCleanup(context.Background()); err != nil {
		return err
	}
	runner.mu.Lock()
	delete(runner.jobs, id)
	runner.mu.Unlock()
	return nil
}

func (runner *Runner) signalLocked() {
	close(runner.change)
	runner.change = make(chan struct{})
}

// Shutdown permanently closes admission, cancels queued work, requests running
// work to stop, and waits for workers and cleanup. Context expiration only stops
// waiting: running jobs and mappings remain owned and visible. Calling Shutdown
// again waits again and retries failed cleanup. Completed output remains readable.
func (runner *Runner) Shutdown(ctx context.Context) error {
	runner.mu.Lock()
	runner.closed = true
	for _, job := range runner.jobs {
		job.mu.Lock()
		job.requestStopLocked()
		job.mu.Unlock()
	}
	for _, job := range runner.queue {
		runner.finishLocked(job, nil, nil, nil, nil, true)
	}
	clear(runner.queue)
	runner.queue = nil
	runner.signalLocked()
	for runner.active != 0 {
		changed := runner.change
		runner.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		}
		runner.mu.Lock()
	}
	jobs := make([]*Job, 0, len(runner.jobs))
	for _, job := range runner.jobs {
		jobs = append(jobs, job)
	}
	runner.mu.Unlock()
	var cleanupErrors []error
	for _, job := range jobs {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(cleanupErrors, err)...)
		}
		if err := job.retryCleanup(ctx); err != nil {
			cleanupErrors = append(cleanupErrors, err)
		}
	}
	return errors.Join(cleanupErrors...)
}

// Lock order is runner.mu before job.mu. Native loading, execution, and cleanup
// always occur without the runner lock. No worker waits for an output reader.
func (runner *Runner) dispatchLocked() {
	for !runner.closed && runner.active < runner.options.MaxConcurrent && len(runner.queue) != 0 {
		job := runner.queue[0]
		runner.queue[0] = nil
		runner.queue = runner.queue[1:]
		job.mu.Lock()
		job.info.State = JobLoading
		job.signalLocked()
		job.mu.Unlock()
		runner.active++
		go job.run()
	}
}

func (runner *Runner) cancelQueued(job *Job) {
	runner.mu.Lock()
	defer runner.mu.Unlock()
	for i, queued := range runner.queue {
		if queued == job {
			copy(runner.queue[i:], runner.queue[i+1:])
			runner.queue[len(runner.queue)-1] = nil
			runner.queue = runner.queue[:len(runner.queue)-1]
			runner.finishLocked(job, nil, nil, nil, nil, true)
			runner.signalLocked()
			return
		}
	}
}

func (job *Job) run() {
	var object *Object
	var loadErr, executionErr error
	job.mu.Lock()
	canceled := job.info.StopRequested
	job.mu.Unlock()
	if !canceled {
		loadErr = jobCall(func() error {
			var err error
			object, err = job.runner.load(job.image, job.options.LoadOptions)
			return err
		})
	}
	job.mu.Lock()
	// This transition is the cancellation/entry admission linearization point.
	canceled = job.info.StopRequested
	if !canceled && loadErr == nil {
		job.info.State = JobRunning
		job.info.StartedAt = time.Now()
	}
	job.signalLocked()
	job.mu.Unlock()
	if !canceled && loadErr == nil {
		executionErr = jobCall(func() error { return object.executeJob(job.args, job.emit, job.stop, job.observeStop) })
	}
	job.mu.Lock()
	job.info.State = JobFinishing
	job.signalLocked()
	job.mu.Unlock()
	var cleanupErr error
	if object != nil {
		cleanupErr = jobCall(object.Close)
	}
	runner := job.runner
	runner.mu.Lock()
	runner.active--
	runner.finishLocked(job, object, loadErr, executionErr, cleanupErr, canceled)
	runner.dispatchLocked()
	runner.signalLocked()
	runner.mu.Unlock()
}

func (runner *Runner) finishLocked(job *Job, object *Object, loadErr, executionErr, cleanupErr error, canceled bool) {
	job.mu.Lock()
	defer job.mu.Unlock()
	job.result.LoadError = loadErr
	job.result.ExecutionError = executionErr
	job.result.CleanupError = cleanupErr
	job.result.Canceled = canceled
	job.result.StopRequested = job.info.StopRequested
	job.result.StopObserved = job.info.StopObserved
	job.result.DroppedRecords = job.info.DroppedRecords
	job.result.DroppedBytes = job.info.DroppedBytes
	var cancelErr error
	if canceled {
		cancelErr = ErrJobCanceled
	}
	job.result.Err = errors.Join(loadErr, executionErr, job.result.OutputError, cleanupErr, cancelErr)
	if cleanupErr != nil {
		job.object = object
		job.info.CleanupPending = true
	}
	job.image, job.args = nil, nil
	// Keep custom resolver closures alive while retryable native resources exist.
	if cleanupErr == nil {
		job.options = JobOptions{}
	}
	runner.inputBytes -= job.inputBytes
	job.inputBytes = 0
	job.info.State = JobFinished
	job.info.FinishedAt = time.Now()
	job.info.LastSequence++
	result := job.result
	job.events = append(job.events, Event{JobID: job.id, Sequence: job.info.LastSequence, Result: &result})
	job.signalLocked()
	close(job.done)
}

func (job *Job) retryCleanup(ctx context.Context) error {
	job.mu.Lock()
	object := job.object
	if object == nil {
		job.mu.Unlock()
		return nil
	}
	attempt := job.cleanup
	if attempt == nil {
		attempt = &cleanupAttempt{done: make(chan struct{})}
		job.cleanup = attempt
		go func() {
			err := jobCall(object.Close)
			job.mu.Lock()
			if err == nil {
				job.object = nil
				job.options = JobOptions{}
				job.info.CleanupPending = false
			}
			attempt.err = err
			job.cleanup = nil
			close(attempt.done)
			job.signalLocked()
			job.mu.Unlock()
		}()
	}
	job.mu.Unlock()
	select {
	case <-attempt.done:
		return attempt.err
	default:
		select {
		case <-attempt.done:
			return attempt.err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
