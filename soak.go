package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"sync"
	"time"
	"weightlink/wire"
)

// Operates exclusively on the disposable, loopback-only lab. Each node has
// one active request. Rediscover signed leases between batches on longer runs.
func soak(ctx context.Context, p *peer, routes []*route, calls int) error {
	type result struct {
		id    string
		us    int64
		relay int
	}
	lat := make([]int64, 0, calls)
	seen := make(map[string]bool, calls)
	perRelay := make([]int, len(p.relays))
	targets := make([][]*route, len(p.relays))
	refresh := func() error {
		for j, d := range p.relays {
			single := &peer{relays: []*relayTarget{d}, pins: p.pins, allowSim: true, maxIn: p.maxIn, maxOut: p.maxOut}
			l, err := single.directory(ctx)
			if err != nil || len(l) != len(routes) {
				return errors.New("incomplete relay discovery")
			}
			for i, r := range l {
				if !r.Simulation || r.Provider != routes[i].Provider {
					return errors.New("unexpected lab identity")
				}
			}
			targets[j] = l
		}
		return nil
	}
	if err := refresh(); err != nil {
		return err
	}
	first := time.Now()
	for base := 0; base < calls; {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Now().Unix()+30 >= targets[0][0].Expires {
			if err := refresh(); err != nil {
				return err
			}
		}
		batch := min(len(routes)*20, calls-base)
		out := make(chan result, batch)
		var wg sync.WaitGroup
		for i := range min(len(routes), batch) {
			wg.Go(func() {
				for n := i; n < batch; n += len(routes) {
					if ctx.Err() != nil {
						return
					}
					j := (base + n) % len(targets)
					r := targets[j][i]
					begin := time.Now()
					bounded, stop := context.WithTimeout(ctx, 15*time.Second)
					chat := wire.Chat{Messages: []wire.Message{{Role: "user", Content: "Test the encrypted relay."}}, MaxTokens: 64}
					a, proof, err := p.ask(bounded, r, chat, nil)
					stop()
					if err == nil && proof != nil && proof.Receipt.Simulation && proof.Receipt.Provider == r.Provider && a.Content == "Simulated response. No model was run." {
						out <- result{proof.Receipt.Id, time.Since(begin).Microseconds(), j}
					}
				}
			})
		}
		wg.Wait()
		close(out)
		for row := range out {
			if seen[row.id] {
				return errors.New("duplicate simulation receipt")
			}
			seen[row.id] = true
			lat = append(lat, row.us)
			perRelay[row.relay]++
		}
		base += batch
	}
	elapsed := time.Since(first)
	slices.Sort(lat)
	ms := func(pct int) float64 {
		if len(lat) == 0 {
			return 0
		}
		return float64(lat[(len(lat)*pct-1)/100]) / 1000
	}
	out := json.NewEncoder(os.Stdout)
	out.SetIndent("", "  ")
	err := out.Encode(map[string]any{"test": "HTTP/2 loopback, three synthetic text deltas per call, no model or GPU", "providers": len(routes), "relays": len(p.relays), "attempted": calls, "unique_simulation_receipts": len(lat), "completed_per_relay": perRelay, "unsuccessful": calls - len(lat), "elapsed_ms": elapsed.Milliseconds(), "successful_calls_per_second": float64(len(lat)) / elapsed.Seconds(), "p50_ms": ms(50), "p95_ms": ms(95), "p99_ms": ms(99), "production_tokens": 0})
	if err != nil {
		return err
	}
	if len(lat) != calls {
		return errors.New("simulation calls failed")
	}
	return nil
}
