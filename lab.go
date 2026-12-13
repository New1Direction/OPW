package main

import (
	"connectrpc.com/connect"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"sync"
	"time"
	pb "weightlink/gen/weightlink/v2"
	"weightlink/sdk"
	"weightlink/transport"
	"weightlink/wire"
)

func laboratory(parent context.Context, cmd string, args []string) error {
	f := flag.NewFlagSet(cmd, flag.ContinueOnError)
	nn := 3
	if cmd != "lab" {
		nn = 100
	}
	n := f.Int("nodes", nn, "number of simulated providers (1..100)")
	defaultRelays := 2
	var calls int
	if cmd == "soak" {
		defaultRelays = 4
		f.IntVar(&calls, "calls", 100000, "total fresh simulated calls")
	}
	num := f.Int("relays", defaultRelays, "independent loopback relays (1..4)")
	var addr string
	var open bool
	if cmd == "lab" {
		f.StringVar(&addr, "listen", "127.0.0.1:0", "local lab chat and agent API")
		f.BoolVar(&open, "open", false, "open lab on macOS")
	}
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || *n < 1 || *n > 100 || *num < 1 || *num > 4 {
		return errors.New("use 1..100 simulated providers and 1..4 loopback relays")
	}
	if cmd == "soak" && (calls < 1 || calls > 100000 || calls > 32000**num || calls > 4000**n) {
		return errors.New("use 1..100000 simulated calls, up to 32,000 per relay and 4,000 per node")
	}
	ctx, stop := context.WithCancel(parent)
	defer stop()
	p := &peer{allowSim: true, maxIn: 1000000, maxOut: 2000000}
	var wg sync.WaitGroup
	defer func() {
		stop()
		wg.Wait()
		for _, d := range p.relays {
			d.client.CloseIdleConnections()
		}
	}()
	primary, cut := context.WithCancel(ctx)
	defer cut()
	closed := make(chan struct{})
	for i := 0; i < *num; i++ {
		listener, e := listen("127.0.0.1:0", false)
		if e != nil {
			return e
		}
		d, e := target("http://" + listener.Addr().String())
		if e != nil {
			listener.Close()
			return e
		}
		p.relays = append(p.relays, d)
		wg.Go(func() {
			runCtx := ctx
			if i == 0 {
				runCtx = primary
				defer close(closed)
			}
			if e := serve(runCtx, listener, transport.New(nil), "", ""); e != nil {
				stop()
			}
		})
	}
	faults := []string{"wrong-model", "bad-signature", "replay", "inflated", "stall", "disconnect", "rate-limit"}
	groups := map[string]string{}
	for i := 0; i < *n; i++ {
		var fault string
		var delay time.Duration
		if cmd == "lab" {
			delay = time.Duration(250+i*100) * time.Millisecond
		} else if cmd == "rehearse" && i >= (*n*3+3)/4 {
			fault = faults[(i-(*n*3+3)/4)%len(faults)]
		} else if cmd == "rehearse" && i >= (*n*6+9)/10 {
			delay = 120 * time.Millisecond
		}
		group := fault
		if group == "" {
			group = "healthy"
			if cmd != "lab" && delay > 0 {
				group = "slow"
			}
		}
		label := fmt.Sprintf("Test node %02d", i+1)
		if i < 3 {
			label = []string{"Maple", "Cedar", "Aspen"}[i]
		}
		reg := &pb.Registration{Name: label, Model: modelFixture, ContextTokens: 8192, Concurrency: uint32(1 + i%4), WeightsSha256: simWeights(), InputPrice: uint64(i * 5000), OutputPrice: uint64(i * 12500)}
		provider, err := sdk.New(sdk.Config{Registration: reg, Backend: sdk.Sim{Delay: delay}, Fault: fault})
		if err != nil {
			return err
		}
		key := provider.Registration().Provider
		groups[key] = group
		p.pins = append(p.pins, key)
		for _, d := range p.relays {
			wg.Go(func() {
				if e := provider.Serve(ctx, d.origin, d.client); e != nil && ctx.Err() == nil {
					stop()
				}
			})
		}
	}
	startup, done := context.WithTimeout(ctx, 20*time.Second)
	defer done()
	ticker := time.NewTicker(130 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-startup.Done():
			return errors.New("timed out registering test providers")
		case <-ticker.C:
			all := true
			for _, d := range p.relays {
				list, e := d.rpc.List(startup, connect.NewRequest(&pb.ListRequest{}))
				if e != nil || len(list.Msg.Listings) != *n {
					all = false
					break
				}
			}
			if all {
				goto ready
			}
		}
	}
ready:
	done()
	routes, err := p.directory(ctx)
	if err != nil {
		return err
	}
	if len(routes) != *n {
		return fmt.Errorf("expected %d unique providers, got %d", *n, len(routes))
	}
	if cmd == "lab" {
		fmt.Printf("Simulator only · %d local providers across %d relays · no inference or billing\n", len(routes), len(p.relays))
		return showUI(ctx, p, addr, open, true, true)
	}
	if cmd == "soak" {
		return soak(ctx, p, routes, calls)
	}
	return exercise(ctx, p, routes, groups, func() { cut(); <-closed })
}

func exercise(ctx context.Context, p *peer, routes []*route, groups map[string]string, cut func()) error {
	counts := map[string]int{}
	type outcome struct {
		group         string
		pass, success bool
	}
	results := make(chan outcome, len(routes))
	start := time.Now()
	for _, r := range routes {
		go func() {
			group := groups[r.Provider]
			normal := group == "healthy" || group == "slow"
			wait := 12 * time.Second
			if group == "stall" {
				wait = 1500 * time.Millisecond
			}
			bounded, stop := context.WithTimeout(ctx, wait)
			defer stop()
			c := wire.Chat{Messages: []wire.Message{{Role: "user", Content: "Synthetic transport probe."}}, MaxTokens: 64}
			pieces := 0
			answer, e, err := p.ask(bounded, r, c, func(string) error { pieces++; return nil })
			success := err == nil && e != nil && e.Receipt.Simulation && e.Receipt.Provider == r.Provider && answer.Content != "" && pieces > 0
			rejected := err != nil && e == nil && answer.Content == ""
			if group == "stall" {
				rejected = rejected && bounded.Err() != nil && pieces == 1
			}
			results <- outcome{group, normal && success || !normal && rejected, success}
		}()
	}
	good, refused, bad := 0, 0, 0
	for range routes {
		o := <-results
		counts[o.group]++
		if !o.pass {
			bad++
		} else if o.success {
			good++
		} else {
			refused++
		}
	}
	// Exercise rediscovery when an entire configured origin is unavailable.
	rediscovered := false
	if len(p.relays) > 1 {
		cut()
		listed, e := p.directory(ctx)
		if e == nil {
			for _, r := range listed {
				if groups[r.Provider] != "healthy" || r.free == 0 || r.dest == p.relays[0] {
					continue
				}
				_, entry, e := p.ask(ctx, r, wire.Chat{Messages: []wire.Message{{Role: "user", Content: "Different probe on second relay."}}, MaxTokens: 64}, nil)
				rediscovered = e == nil && entry != nil && entry.Receipt.Simulation
				break
			}
		}
		if !rediscovered {
			bad++
		}
	}
	out := json.NewEncoder(os.Stdout)
	out.SetIndent("", "  ")
	err := out.Encode(map[string]any{"test": "loopback HTTP/2 only", "providers": len(routes), "relays": len(p.relays), "initial_registrations": len(routes) * len(p.relays), "profiles": counts, "completed_simulations": good, "rejected_faults": refused, "unexpected_results": bad, "fresh_call_after_primary_shutdown": rediscovered, "production_tokens": 0, "elapsed_ms": time.Since(start).Milliseconds()})
	if err != nil {
		return err
	}
	if bad > 0 {
		return errors.New("unexpected simulation outcomes")
	}
	return nil
}
