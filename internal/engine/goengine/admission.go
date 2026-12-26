//go:build wazero_goengine && linux && amd64 && cgo

package goengine

import (
	"context"
	"fmt"
	"sync"

	"github.com/tetratelabs/wazero/internal/wasm"
)

const (
	maxCompilations     = 2
	maxQueued           = 32
	maxPluginBytes      = 8 << 20
	maxPlugins          = 256
	maxTotalPluginBytes = 512 << 20
)

var (
	// Reserve before launching a worker. Only the two running jobs can
	// allocate plans, marshal, invoke tools or open a plugin.
	compileJobs  = make(chan struct{}, maxCompilations+maxQueued)
	compileSlots = make(chan struct{}, maxCompilations)

	// A module ID includes the termination option. Distinct modules can
	// still lower to the same compiler input. Keep only the latter's
	// immutable entry points once a build completes.
	moduleBuilds   = buildGroup[[]compiledFunction]{admit: true}
	nativeBuilds   = buildGroup[[]nativeFunc]{cache: make(map[wasm.ModuleID][]nativeFunc)}
	processPlugins pluginBudget
)

func reserveJob() error {
	select {
	case compileJobs <- struct{}{}:
		return nil
	default:
		return fmt.Errorf("goengine: compilation queue full (limit %d waiting, %d running)", maxQueued, maxCompilations)
	}
}

// runAdmitted consumes a reservation even if canceled in the queue.
func runAdmitted[T any](ctx context.Context, build func(context.Context) (T, error)) (value T, err error) {
	defer func() { <-compileJobs }()
	select {
	case compileSlots <- struct{}{}:
		defer func() { <-compileSlots }()
		return build(ctx)
	case <-ctx.Done():
		return value, ctx.Err()
	}
}

type buildGroup[T any] struct {
	mu      sync.Mutex
	pending map[wasm.ModuleID]*sharedBuild[T]
	cache   map[wasm.ModuleID]T // nil for transient builds
	admit   bool                // nested builds already hold a slot
}

type sharedBuild[T any] struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	value   T
	err     error
}

// join gives each caller its own cancellation and engine lifetime. The
// worker belongs to all waiters, including those from different runtimes.
func (g *buildGroup[T]) join(ctx context.Context, closed <-chan struct{}, id wasm.ModuleID,
	build func(context.Context) (T, error),
) (value T, err error) {
	for {
		select {
		case <-ctx.Done():
			return value, ctx.Err()
		case <-closed:
			return value, errClosed
		default:
		}

		g.mu.Lock()
		if cached, ok := g.cache[id]; ok {
			g.mu.Unlock()
			return cached, nil
		}
		b := g.pending[id]
		draining := b != nil && b.waiters == 0
		if b == nil {
			if g.admit {
				if err = reserveJob(); err != nil {
					g.mu.Unlock()
					return value, err
				}
			}
			worker, cancel := context.WithCancel(context.WithoutCancel(ctx))
			b = &sharedBuild[T]{done: make(chan struct{}), cancel: cancel}
			if g.pending == nil {
				g.pending = make(map[wasm.ModuleID]*sharedBuild[T])
			}
			g.pending[id] = b
			go g.execute(worker, id, b, build)
		}
		if !draining {
			b.waiters++
		}
		g.mu.Unlock()

		select {
		case <-b.done:
			// A canceled worker may still be in plugin.Open. Wait for it
			// to publish any loaded code before considering a retry.
			if draining {
				continue
			}
			return b.value, b.err
		case <-ctx.Done():
			err = ctx.Err()
		case <-closed:
			err = errClosed
		}
		if !draining {
			g.mu.Lock()
			b.waiters--
			last := b.waiters == 0
			g.mu.Unlock()
			if last {
				b.cancel()
				// Return the final cancellation only after tool cleanup,
				// including release of the slot and plugin reservation.
				<-b.done
			}
		}
		return value, err
	}
}

func (g *buildGroup[T]) execute(ctx context.Context, id wasm.ModuleID, b *sharedBuild[T], build func(context.Context) (T, error)) {
	defer b.cancel()
	if g.admit {
		b.value, b.err = runAdmitted(ctx, build)
	} else {
		b.value, b.err = build(ctx)
	}

	g.mu.Lock()
	delete(g.pending, id)
	if g.cache != nil && b.err == nil {
		g.cache[id] = b.value
	}
	close(b.done)
	g.mu.Unlock()
}

// pluginBudget includes both outstanding reservations and every plugin
// for which Open has started. Go provides no supported way to unload one.
type pluginBudget struct {
	mu     sync.Mutex
	count  int
	bytes  int64
	serial uint64
}

type pluginReservation struct {
	budget *pluginBudget
	serial uint64
}

func (p *pluginBudget) reserve() (*pluginReservation, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.count >= maxPlugins {
		return nil, fmt.Errorf("goengine: process plugin count exceeds limit %d", maxPlugins)
	}
	if p.bytes > maxTotalPluginBytes-maxPluginBytes {
		return nil, fmt.Errorf("goengine: reserving %d plugin bytes exceeds process limit %d", maxPluginBytes, maxTotalPluginBytes)
	}
	p.count++
	p.bytes += maxPluginBytes
	p.serial++ // Give retries a fresh package path even after a failed Open.
	return &pluginReservation{budget: p, serial: p.serial}, nil
}

// settle replaces the reservation with the actual size immediately before
// Open. A deferred refund releases both resources on any earlier failure.
func (r *pluginReservation) settle(size int64) {
	p := r.budget
	p.mu.Lock()
	p.bytes -= maxPluginBytes - size
	p.mu.Unlock()
	r.budget = nil
}

func (r *pluginReservation) refund() {
	if p := r.budget; p != nil {
		p.mu.Lock()
		p.count--
		p.bytes -= maxPluginBytes
		p.mu.Unlock()
		r.budget = nil
	}
}
