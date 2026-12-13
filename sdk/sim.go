package sdk

import (
	"context"
	"time"

	pb "weightlink/gen/weightlink/v2"
	"weightlink/wire"
)

// Sim is a deterministic transport fixture. All of its registrations and
// receipts are marked as simulations. Its token counters are synthetic.
type Sim struct {
	Delay time.Duration // wait before the first delta
}

func (s Sim) Complete(ctx context.Context, _ string, chat wire.Chat, emit func(string) error) (wire.Answer, error) {
	if s.Delay > 0 {
		select {
		case <-ctx.Done():
			return wire.Answer{}, ctx.Err()
		case <-time.After(s.Delay):
		}
	}
	a := wire.Answer{FinishReason: "stop", Usage: &wire.Usage{Prompt: 48, Completion: int64(min(chat.MaxTokens, 12))}}
	for _, text := range []string{"Simulated response. ", "No model ", "was run."} {
		if ctx.Err() != nil {
			return wire.Answer{}, ctx.Err()
		}
		if err := emit(text); err != nil {
			return wire.Answer{}, err
		}
		a.Content += text
	}
	return a, nil
}

// Exercise client validation without producing valid signatures over
// fabricated production measurements.
func (p *Provider) corrupt(r *pb.Receipt) {
	switch p.fault {
	case "wrong-model":
		r.Model += "-different"
	case "bad-signature":
		s := "A"
		if r.Signature[0] == 'A' {
			s = "B"
		}
		r.Signature = s + r.Signature[1:]
	case "inflated":
		r.CompletionTokens = 4097
	}
}
