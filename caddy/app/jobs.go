package app

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/docup1/caddy-reactive-sql/caddy/handlers"
	"github.com/docup1/caddy-reactive-sql/caddy/runtime"
	"github.com/docup1/caddy-reactive-sql/internal/jobs"
	"github.com/docup1/caddy-reactive-sql/internal/registry"
	"go.uber.org/zap"
)

type jobWorkers struct {
	cancel context.CancelFunc
	wg     sync.WaitGroup
	states map[string]*jobState
}

// Caddy can start a new configuration before stopping the previous one.
// Coordinate jobs by name across the overlapping generations.
type jobState struct {
	refs      int
	running   bool
	suspended bool
}

var jobCoordinator = struct {
	sync.Mutex
	states map[string]*jobState
}{states: make(map[string]*jobState)}

func registerJob(name string) *jobState {
	jobCoordinator.Lock()
	defer jobCoordinator.Unlock()
	state := jobCoordinator.states[name]
	if state == nil {
		state = &jobState{}
		jobCoordinator.states[name] = state
	}
	// A reload resumes a job whose uncertain commit has already been reported.
	if !state.running {
		state.suspended = false
	}
	state.refs++
	return state
}

func unregisterJob(name string, state *jobState) {
	jobCoordinator.Lock()
	defer jobCoordinator.Unlock()
	state.refs--
	if state.refs == 0 {
		delete(jobCoordinator.states, name)
	}
}

func beginJob(state *jobState) (started, suspended bool) {
	jobCoordinator.Lock()
	defer jobCoordinator.Unlock()
	if state.suspended {
		return false, true
	}
	if state.running {
		return false, false
	}
	state.running = true
	return true, false
}

func finishJob(state *jobState, uncertain bool) {
	jobCoordinator.Lock()
	state.running = false
	state.suspended = state.suspended || uncertain
	jobCoordinator.Unlock()
}

func (a *App) startJobs() {
	ctx, cancel := context.WithCancel(a.ctx)
	a.jobs = &jobWorkers{cancel: cancel, states: make(map[string]*jobState)}
	for name, job := range a.Jobs {
		state := registerJob(name)
		a.jobs.states[name] = state
		a.jobs.wg.Add(1)
		go func() {
			defer a.jobs.wg.Done()
			a.runJobLoop(ctx, name, job, state)
		}()
	}
}

func (a *App) stopJobs() {
	if a.jobs != nil {
		a.jobs.cancel()
		a.jobs.wg.Wait()
		for name, state := range a.jobs.states {
			unregisterJob(name, state)
		}
		a.jobs = nil
	}
}

func (a *App) runJobLoop(ctx context.Context, name string, job runtime.JobDefinition, state *jobState) {
	// Delay from completion prevents a backlog when execution exceeds the interval.
	timer := time.NewTimer(time.Duration(job.Interval))
	defer timer.Stop()
	schema := a.jobResultModel(name, job)
	logger := a.ctx.Logger(a)
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if ctx.Err() != nil {
			return
		}
		started, suspended := beginJob(state)
		if suspended {
			return
		}
		if !started {
			timer.Reset(time.Duration(job.Interval))
			continue
		}
		a.metrics.RecordJobStart(name)
		start := time.Now()
		timeout := time.Duration(job.Timeout)
		if timeout <= 0 {
			timeout = 5 * time.Second
		}
		runCtx, cancel := context.WithTimeout(ctx, timeout)
		rows, err := jobs.Run(runCtx, a.databases[job.Database], a.Databases[job.Database].Driver, job.Query, schema)
		cancel()
		count := 0
		reason := ""
		switch {
		case errors.Is(err, jobs.ErrCommitUnknown):
			// The commit may have succeeded. Refresh every key for each affected resource.
			for _, spec := range job.Invalidate {
				a.invalidateJobResource(job.Database, spec.Resource, "", true)
				count++
			}
			reason = "commit_outcome_unknown"
		case err != nil:
			reason = "execution_failed"
			if errors.Is(err, context.DeadlineExceeded) {
				reason = "timeout"
			}
			if errors.Is(err, context.Canceled) {
				reason = "cancelled"
			}
		default:
			count = a.invalidateJobRows(job, rows)
		}
		a.metrics.RecordJobFinish(name, time.Since(start), count, reason == "")
		fields := []zap.Field{zap.String("job", name), zap.Duration("duration", time.Since(start)), zap.Int("invalidated_resources", count)}
		if reason != "" {
			fields = append(fields, zap.String("reason", reason))
			logger.Warn("background SQL job failed", fields...)
		} else {
			logger.Debug("background SQL job completed", fields...)
		}
		finishJob(state, errors.Is(err, jobs.ErrCommitUnknown))
		if errors.Is(err, jobs.ErrCommitUnknown) {
			logger.Error("background SQL job suspended until reload", zap.String("job", name))
			return
		}
		timer.Reset(time.Duration(job.Interval))
	}
}

func (a *App) invalidateJobRows(job runtime.JobDefinition, rows []map[string]any) int {
	seen := make(map[string]bool)
	count := 0
	for _, row := range rows {
		for _, spec := range job.Invalidate {
			keys := make(map[string]any, len(spec.Keys))
			for key, column := range spec.Keys {
				keys[key] = row[column]
			}
			fingerprint, err := a.ResourceFingerprint(spec.Resource, keys)
			if err != nil {
				continue
			} // Rows were validated before commit.
			identity := spec.Resource + "\x00" + fingerprint
			if seen[identity] {
				continue
			}
			seen[identity] = true
			a.invalidateJobResource(job.Database, spec.Resource, fingerprint, false)
			count++
		}
	}
	return count
}

func (a *App) invalidateJobResource(database, resource, fingerprint string, all bool) {
	handlers.InvalidateResourceCachesAllSites(resource, database, fingerprint, all)
	if a.metrics != nil {
		a.metrics.RecordCacheInvalidation()
	}
	key := registry.ResourceTopicKey{Resource: resource, Database: database, Key: fingerprint}
	for _, dest := range processResourceTopics.Destinations(key, all) {
		processGenerations.Trigger(dest.Site, dest.Path)
	}
}
