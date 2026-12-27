package main

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	projectmemory "github.com/nunseik/memoryctl/internal/memory"
)

// backgroundSync keeps the embeddings of the MCP server's project up to date.
// It runs on the first tool call and after record. Tool calls only signal it:
// they never wait for it or fail because of it.
type backgroundSync struct {
	store      *projectmemory.Store
	projectKey string
	embedder   projectmemory.Embedder
	logf       func(format string, args ...any)

	wake  chan struct{}
	first sync.Once

	// settle lets signals close together become one run.
	settle time.Duration
	// Another process is syncing the project.
	busyDelay, maxBusyDelay time.Duration
	// The embedder or the database failed.
	failDelay, maxFailDelay time.Duration
	// No tool call waits for a step, so it can take longer than one.
	stepTimeout time.Duration

	lastProblem string
}

func newBackgroundSync(store *projectmemory.Store, projectKey string, embedder projectmemory.Embedder) *backgroundSync {
	return &backgroundSync{
		store:        store,
		projectKey:   projectKey,
		embedder:     embedder,
		logf:         log.Printf, // stderr: stdout carries the protocol
		wake:         make(chan struct{}, 1),
		settle:       300 * time.Millisecond,
		busyDelay:    time.Second,
		maxBusyDelay: 30 * time.Second,
		failDelay:    5 * time.Second,
		maxFailDelay: 5 * time.Minute,
		stepTimeout:  2 * time.Minute,
	}
}

// signal asks for a run and returns at once. A signal during a run causes
// another one, since that run may already have passed the new item.
func (b *backgroundSync) signal() {
	select {
	case b.wake <- struct{}{}:
	default:
	}
}

// middleware signals after record and after the first tool call. It does not
// signal when the server starts: clients may keep spare servers that they never
// use.
func (b *backgroundSync) middleware(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		result, err := next(ctx, method, req)
		if call, ok := req.GetParams().(*mcp.CallToolParamsRaw); ok && method == "tools/call" {
			b.first.Do(b.signal)
			if call.Name == "record" {
				b.signal()
			}
		}
		return result, err
	}
}

// run syncs whenever it is signaled, until ctx is cancelled.
func (b *backgroundSync) run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-b.wake:
		}
		if !sleep(ctx, b.settle) || !b.syncWithRetries(ctx) {
			return
		}
	}
}

// syncWithRetries returns false if ctx was cancelled.
func (b *backgroundSync) syncWithRetries(ctx context.Context) bool {
	busyDelay, failDelay := b.busyDelay, b.failDelay
	for {
		// This run covers every signal so far.
		select {
		case <-b.wake:
		default:
		}

		busy, err := b.syncOnce(ctx)
		if ctx.Err() != nil {
			return false
		}
		switch {
		case busy:
			if !sleep(ctx, busyDelay) {
				return false
			}
			busyDelay = min(2*busyDelay, b.maxBusyDelay)
		case errors.Is(err, projectmemory.ErrOtherModelEmbeddings):
			// Waiting does not help, but the next signal checks again.
			b.logProblem(err)
			return true
		case err != nil:
			b.logProblem(err)
			if !b.sleepOrSignal(ctx, failDelay) {
				return false
			}
			failDelay = min(2*failDelay, b.maxFailDelay)
		default:
			b.lastProblem = ""
			return true
		}
	}
}

// sleepOrSignal waits for delay, or until a signal once failDelay has passed:
// the embedder may be back, and a new item should not wait minutes for it. It
// returns false if ctx was cancelled first.
func (b *backgroundSync) sleepOrSignal(ctx context.Context, delay time.Duration) bool {
	if !sleep(ctx, b.failDelay) {
		return false
	}
	timer := time.NewTimer(delay - b.failDelay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-b.wake:
		return true
	case <-timer.C:
		return true
	}
}

// syncOnce reports busy if another process is syncing the project.
func (b *backgroundSync) syncOnce(ctx context.Context) (busy bool, err error) {
	lockCtx, cancel := context.WithTimeout(ctx, b.stepTimeout)
	defer cancel()
	release, locked, err := b.store.TryLockSync(lockCtx, b.projectKey)
	if err != nil {
		return false, err
	}
	if !locked {
		return true, nil
	}
	defer release()

	result, err := b.store.SyncEmbeddings(ctx, b.projectKey, b.embedder, projectmemory.SyncOptions{
		BatchSize:       projectmemory.DefaultEmbedBatchSize,
		StepTimeout:     b.stepTimeout,
		KeepOtherModels: true,
	})
	if result.ChunksEmbedded > 0 {
		b.logf("background embedding sync: embedded %d chunks", result.ChunksEmbedded)
	}
	return false, err
}

// logProblem logs a problem once, not on every attempt.
func (b *backgroundSync) logProblem(err error) {
	problem := projectmemory.ExplainMissingSchema(err).Error()
	if problem != b.lastProblem {
		b.logf("background embedding sync: %s", problem)
		b.lastProblem = problem
	}
}

// sleep returns false if ctx was cancelled first.
func sleep(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
