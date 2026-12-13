package engine

import (
	"context"
	"errors"
	"sync/atomic"

	"weightlink/sdk"
	"weightlink/wire"
)

// ErrBudgetExhausted means that no backend call was dispatched for this attempt.
var ErrBudgetExhausted = errors.New("provider attempt budget exhausted")

type budget struct {
	inner     sdk.Backend
	remaining atomic.Uint64
}

// NewBudget limits backend attempts across all workers and relays that share
// this instance. Construct it once per provider process. Zero permits no calls.
// The count resets on restart. A reservation is never refunded after handoff,
// even if the backend fails, the consumer disconnects or the context expires.
func NewBudget(inner sdk.Backend, attempts uint64) sdk.Backend {
	b := &budget{inner: inner}
	b.remaining.Store(attempts)
	return b
}

func (b *budget) Complete(ctx context.Context, model string, chat wire.Chat, emit func(string) error) (wire.Answer, error) {
	if b.inner == nil {
		return wire.Answer{}, errors.New("missing backend")
	}
	for {
		if err := ctx.Err(); err != nil {
			return wire.Answer{}, err
		}
		left := b.remaining.Load()
		if left == 0 {
			return wire.Answer{}, ErrBudgetExhausted
		}
		if b.remaining.CompareAndSwap(left, left-1) {
			return b.inner.Complete(ctx, model, chat, emit)
		}
	}
}
