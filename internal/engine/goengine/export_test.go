//go:build wazero_goengine && linux && amd64 && cgo

package goengine

import (
	"context"
	"time"
)

// WithStageObserver is available only to this package's external tests.
func WithStageObserver(ctx context.Context, f func(string, time.Duration)) context.Context {
	return context.WithValue(ctx, stageObserverKey{}, f)
}
