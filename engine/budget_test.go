package engine

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"weightlink/wire"
)

type budgetBackend func(context.Context, string, wire.Chat, func(string) error) (wire.Answer, error)

func (f budgetBackend) Complete(ctx context.Context, model string, chat wire.Chat, emit func(string) error) (wire.Answer, error) {
	return f(ctx, model, chat, emit)
}

func TestBudgetSharedAcrossConcurrentCalls(t *testing.T) {
	const limit, callers = 13, 128
	var handedOff, denied atomic.Int32
	start := make(chan struct{})
	b := NewBudget(budgetBackend(func(_ context.Context, model string, chat wire.Chat, emit func(string) error) (wire.Answer, error) {
		handedOff.Add(1)
		if model != "fixture" || chat.MaxTokens != 32 {
			t.Error("dispatch changed the request")
		}
		return wire.Answer{Content: "ok"}, emit("ok")
	}), limit)
	var wg sync.WaitGroup
	for range callers {
		wg.Go(func() {
			<-start
			var text string
			a, err := b.Complete(t.Context(), "fixture", testChat(), func(s string) error { text += s; return nil })
			if errors.Is(err, ErrBudgetExhausted) {
				denied.Add(1)
				if text != "" || a != (wire.Answer{}) {
					t.Error("denied request produced output")
				}
			} else if err != nil || a.Content != "ok" || text != "ok" {
				t.Error("lost backend output")
			}
		})
	}
	close(start)
	wg.Wait()
	if handedOff.Load() != limit || denied.Load() != callers-limit {
		t.Fatalf("handed off %d, denied %d", handedOff.Load(), denied.Load())
	}
}

func TestBudgetReservationIsFinal(t *testing.T) {
	for _, mode := range []string{"backend failure", "consumer abort", "cancelled during dispatch"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			failure := errors.New("fixture error")
			calls := 0
			b := NewBudget(budgetBackend(func(ctx context.Context, _ string, _ wire.Chat, emit func(string) error) (wire.Answer, error) {
				calls++
				switch mode {
				case "consumer abort":
					return wire.Answer{}, emit("partial")
				case "cancelled during dispatch":
					cancel()
					return wire.Answer{}, ctx.Err()
				default:
					return wire.Answer{}, failure
				}
			}), 1)
			stopped, stop := context.WithCancel(t.Context())
			stop()
			if _, err := b.Complete(stopped, "fixture", testChat(), ignore); !errors.Is(err, context.Canceled) || calls != 0 {
				t.Fatal("pre-cancelled call dispatched")
			}
			want := failure
			if mode == "cancelled during dispatch" {
				want = context.Canceled
			}
			if _, err := b.Complete(ctx, "fixture", testChat(), func(string) error { return failure }); !errors.Is(err, want) {
				t.Fatalf("expected backend failure, got %v", err)
			}
			if _, err := b.Complete(t.Context(), "fixture", testChat(), ignore); !errors.Is(err, ErrBudgetExhausted) || calls != 1 {
				t.Fatal("failed attempt was refunded")
			}
		})
	}
}

func TestBudgetZeroFailsClosed(t *testing.T) {
	b := NewBudget(budgetBackend(func(context.Context, string, wire.Chat, func(string) error) (wire.Answer, error) {
		t.Fatal("zero budget dispatched an attempt")
		return wire.Answer{}, nil
	}), 0)
	for range 2 {
		if _, err := b.Complete(t.Context(), "fixture", testChat(), ignore); !errors.Is(err, ErrBudgetExhausted) {
			t.Fatal("zero budget not enforced")
		}
	}
	if _, err := NewBudget(nil, 1).Complete(t.Context(), "fixture", testChat(), ignore); err == nil {
		t.Fatal("missing backend accepted")
	}
}
