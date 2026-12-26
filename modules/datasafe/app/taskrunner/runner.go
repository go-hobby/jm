// Package taskrunner lets the embedded DataSafe controller invoke the
// in-process jm batch executor without creating an import cycle.
package taskrunner

import (
	"context"
	"sync"
)

type Spec struct {
	ID             int64
	TaskID         string
	Type           int8
	DataSourceID   int64
	DataSourceName string
	StrategyIDs    string
}

type Progress struct {
	Phase     string
	Completed int
	Total     int
}

type Executor func(context.Context, Spec, func(Progress)) (int64, error)

var registration struct {
	sync.RWMutex
	executor Executor
}

func Register(executor Executor) {
	registration.Lock()
	registration.executor = executor
	registration.Unlock()
}

func Available() bool {
	registration.RLock()
	defer registration.RUnlock()
	return registration.executor != nil
}

func Execute(ctx context.Context, spec Spec, progress func(Progress)) (int64, error) {
	registration.RLock()
	executor := registration.executor
	registration.RUnlock()
	if executor == nil {
		return 0, nil
	}
	return executor(ctx, spec, progress)
}
