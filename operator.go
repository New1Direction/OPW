package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"weightlink/credits"
	"weightlink/engine"
	pb "weightlink/gen/weightlink/v2"
	"weightlink/nodeui"
	"weightlink/sdk"
	"weightlink/transport"
	"weightlink/wire"
)

type operatorOptions struct {
	seed, weightPin, fault, payoutURL, payoutSecret string
	fake                                            bool
}

func node(ctx context.Context, args []string) error {
	f := flag.NewFlagSet("node", flag.ContinueOnError)
	address := f.String("listen", "127.0.0.1:0", "local provider console")
	launch := f.Bool("open", false, "launch browser on macOS")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected argument")
	}
	site := nodeui.New(func(parent context.Context, c nodeui.Config, send func(nodeui.Event)) error {
		sctx, stop := context.WithCancel(parent)
		cleanup := context.AfterFunc(ctx, stop)
		defer cleanup()
		defer stop()
		local := c.Mode == "simulation"
		if local {
			l, err := listen("127.0.0.1:0", false)
			if err != nil {
				return err
			}
			c = nodeui.Config{Mode: "simulation", Model: modelFixture, Name: "Local test provider", Relays: []string{"http://" + l.Addr().String()}, Workers: 2, Context: 8192}
			go func() {
				if serve(sctx, l, transport.New(nil), "", "") != nil {
					stop()
				}
			}()
		}
		return startProvider(sctx, c, operatorOptions{}, send, local)
	})
	defer site.Close()
	l, err := listen(*address, false)
	if err != nil {
		return err
	}
	url := "http://" + l.Addr().String() + "/#" + site.Token()
	fmt.Println("Weightlink Node · local operator console. Keep this link private.")
	fmt.Println(url)
	if *launch && runtime.GOOS == "darwin" {
		go exec.Command("/usr/bin/open", url).Run()
	}
	return serve(ctx, l, site, "", "")
}
func startProvider(parent context.Context, c nodeui.Config, options operatorOptions, send func(nodeui.Event), probe bool) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	emit := func(e nodeui.Event) {
		if send != nil {
			send(e)
		}
	}
	message := func(status, text string) { emit(nodeui.Event{Status: status, Message: text}) }
	fail := func(text string) error { message("Failed", text); return errors.New(text) }
	simulated := c.Mode == "simulation"
	isTest := simulated || options.fake
	protected := c.Mode == "confidential"
	if (!simulated && !c.Consent) || (protected && (options.seed != "" || isTest || c.Socket == "" || c.Manifest == "")) {
		return fail("Check model consent, protected guest and binding configuration.")
	}
	if c.Mode != "standard" && !simulated && !protected {
		return fail("Unsupported provider mode.")
	}
	var dests []*relayTarget
	for _, origin := range c.Relays {
		d, e := target(origin)
		if e != nil {
			return fail("Invalid relay origin.")
		}
		if options.fake && !strings.HasPrefix(d.origin, "http://") {
			return fail("External engine fixtures require loopback relays.")
		}
		for _, old := range dests {
			if d.origin == old.origin {
				return fail("Duplicate relay origin.")
			}
		}
		dests = append(dests, d)
		defer d.client.CloseIdleConnections()
	}
	if len(dests) == 0 || len(dests) > 8 {
		return fail("Supply one to eight relay origins.")
	}
	pol, e := loadPolicy(c.Policy)
	if e != nil || protected != (pol != nil) {
		return fail("Invalid verifier policy.")
	}
	var allow func(*pb.Registration) bool
	var guard func() bool
	if protected {
		if e = protectProcess(); e != nil {
			return fail(e.Error())
		}
		allow = func(r *pb.Registration) bool { return pol.allows(r, time.Now()) }
	}
	var weights string
	switch {
	case isTest:
		weights = simWeights()
	case c.Manifest != "":
		message("Measuring", "Checking the manifest and hashing all model files locally.")
		measured, err := measure(ctx, c.Manifest, c.Model, protected)
		if err != nil {
			return fail("Model measurement failed. Check the selected file, bundle contents and mount permissions.")
		}
		weights = measured.digest
		guard = measured.unchanged
	default:
		weights, e = nodeui.InstalledDigest(ctx, c.Engine, c.Model)
		if e != nil {
			return fail("An installed Ollama model digest or an explicit model manifest is required.")
		}
	}
	if (options.weightPin != "" && options.weightPin != weights) || (protected && weights != pol.Weights) {
		return fail("The selected bundle digest does not match its pin.")
	}
	var adapter sdk.Backend
	if simulated {
		adapter = sdk.Sim{Delay: 180 * time.Millisecond}
	} else {
		if !options.fake && c.MaxAttempts == 0 {
			return fail("Set a positive --max-attempts for real service.")
		}
		cl, err := engine.New(c.Engine)
		if err != nil {
			return fail("Use an installed loopback OpenAI engine.")
		}
		ids, err := cl.Models(ctx)
		if err != nil || !slices.Contains(ids, c.Model) {
			return fail("The local engine did not list that exact model.")
		}
		adapter = engine.Backend{Client: cl, Stream: c.Stream}
		if c.MaxAttempts > 0 {
			adapter = engine.NewBudget(adapter, c.MaxAttempts)
		}
	}
	var db *credits.Store
	var accounting sdk.Ledger
	var secret string
	priced := c.InputPrice != 0 || c.OutputPrice != 0
	if protected && (priced || c.Credits != "") {
		return fail("Confidential sessions require free access until sealed ledger identities are supported.")
	}
	if c.Credits != "" {
		if isTest || !priced {
			return fail("Only a priced real provider can use the credit ledger.")
		}
		c.Credits, e = filepath.Abs(c.Credits)
		if e != nil || privateSocketPath(adminAt(c.Credits)) != nil {
			return fail("Place the ledger in an owner-only directory (mode 0700).")
		}
		if !protected && options.seed == "" {
			options.seed = c.Credits + ".seed"
		}
		db, e = credits.Open(c.Credits)
		if e != nil {
			return fail("Cannot open this private ledger. Check permissions and other active processes.")
		}
		defer db.Close()
		accounting = db
	} else if priced && !isTest {
		return fail("Nonzero pricing requires a durable credit ledger.")
	}
	if options.payoutURL != "" || options.payoutSecret != "" {
		if db == nil || !credits.ValidEndpoint(options.payoutURL) || options.payoutSecret == "" || sameCredential(options.payoutSecret, options.seed) {
			return fail("Payout delivery requires a ledger, endpoint and a private signing secret.")
		}
		secret, e = privateText(options.payoutSecret)
		if e != nil || len(secret) < 32 {
			return fail("Check the payout signing secret file.")
		}
	}
	key, e := loadKey(options.seed)
	if e != nil {
		return fail("Could not safely open the provider identity.")
	}
	defer clear(key)
	var mu sync.Mutex
	stats := nodeui.Event{SetMetrics: true}
	links := make(chan struct{}, 1)
	onLink := func(up bool) {
		mu.Lock()
		defer mu.Unlock()
		if up {
			stats.Connected++
		} else {
			stats.Connected--
		}
		emit(stats)
		if stats.Connected == 0 {
			message("Reconnecting", "The relay connection closed. Retrying with backoff.")
		} else if isTest {
			message("Simulating", "Simulation online. No models or billing.")
		} else if protected {
			message("Online", "The verifier grant is active for this session.")
		} else {
			message("Online", "Serving through encrypted relays. This worker is unattested.")
		}
		if up {
			select {
			case links <- struct{}{}:
			default:
			}
		}
	}
	onStart := func() { mu.Lock(); defer mu.Unlock(); stats.Attempts++; stats.Active++; emit(stats) }
	onEnd := func(receipt *pb.Receipt) {
		mu.Lock()
		defer mu.Unlock()
		stats.Active--
		if receipt == nil {
			stats.Errors++
		} else {
			stats.Served++
			stats.PromptTokens += uint64(receipt.PromptTokens)
			stats.CompletionTokens += uint64(receipt.CompletionTokens)
		}
		emit(stats)
	}
	r := &pb.Registration{Simulation: isTest, Name: c.Name, Model: c.Model, WeightsSha256: weights, ContextTokens: uint32(c.Context), Concurrency: uint32(c.Workers), InputPrice: c.InputPrice, OutputPrice: c.OutputPrice}
	worker, err := sdk.New(sdk.Config{Registration: r, Backend: adapter, Key: key, Allow: allow, Fault: options.fault, Ledger: accounting, OnStart: onStart, OnEnd: onEnd, OnLink: onLink, Guard: guard})
	if err != nil {
		return fail("Invalid registration, key, engine or pricing policy.")
	}
	r = worker.Registration()
	if protected {
		l, err := listenBinding(c.Socket, pol, r, key)
		if err != nil {
			return fail("Cannot listen on the private binding socket.")
		}
		defer l.Close()
	}
	balances := func() bool {
		if db == nil {
			return true
		}
		b, err := db.Balances()
		if err != nil || !b.Conserved || b.Provider != "" && b.Provider != r.Provider {
			return false
		}
		mu.Lock()
		defer mu.Unlock()
		stats.Earned = b.Earned
		stats.Paid = b.Paid
		stats.Outstanding = b.Outstanding
		emit(stats)
		return true
	}
	if !balances() {
		return fail("Ledger ownership changed or reconciliation failed. Keep the old ledger for redemption.")
	}
	if db != nil {
		closeAdmin, err := startAdmin(c.Credits, db, r)
		if err != nil {
			return fail("Private ledger control socket unavailable. Use a short, private directory path.")
		}
		defer closeAdmin()
	}
	if send == nil {
		fmt.Printf("Provider  %s\nSession   %s\nModel     %s\nRelays    %d\nSimulation %v\n", r.Provider, r.EncryptionKey, r.Model, len(dests), r.Simulation)
		if protected {
			fmt.Println("Waiting for an independent joint CPU/GPU grant.")
		}
	} else {
		emit(nodeui.Event{Provider: r.Provider, Session: r.EncryptionKey, Model: r.Model})
	}
	if protected {
		message("Waiting", "Waiting for independent CPU and GPU approval.")
	} else {
		message("Connecting", "Registering the signed session with the relay.")
	}
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait(); worker.Wait() }()
	if secret != "" {
		wg.Go(func() { payoutLoop(ctx, db, options.payoutURL, secret) })
	}
	errs := make(chan error, len(dests))
	for _, d := range dests {
		wg.Go(func() { errs <- worker.Serve(ctx, d.rpcOrigin(), d.client) })
	}
	if probe {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(6 * time.Second):
			return fail("Simulation took too long to register.")
		case <-links:
		}
		p := &peer{relays: dests, pins: []string{r.Provider}, allowSim: true, onlySim: true}
		routes, err := p.directory(ctx)
		if err != nil || len(routes) != 1 {
			return fail("The local directory did not confirm this provider.")
		}
		_, proof, err := p.ask(ctx, routes[0], wire.Chat{Messages: []wire.Message{{Role: "user", Content: "Weightlink local connectivity test."}}, MaxTokens: 64}, nil)
		if err != nil || proof == nil || !proof.Receipt.Simulation {
			return fail("The simulated receipt failed validation.")
		}
		message("Online", "Encrypted test passed. One simulated reply verified. No model or money involved.")
	}
	ticker := time.NewTicker(4 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-errs:
			return err
		case <-ticker.C:
			if !isTest && c.Manifest == "" {
				digest, err := nodeui.InstalledDigest(ctx, c.Engine, c.Model)
				if err != nil || digest != weights {
					return fail("Installed model digest changed or disappeared. Service stopped.")
				}
			}
			if guard != nil && !guard() {
				return fail("Model files changed. Service has stopped.")
			}
			if !balances() {
				return fail("Credit reconciliation failed. Service has stopped.")
			}
			if c.MaxAttempts > 0 {
				mu.Lock()
				spent := stats.Attempts >= c.MaxAttempts && stats.Active == 0
				mu.Unlock()
				if spent {
					message("Stopped", "Attempt budget reached. Start a new session to serve again.")
					return nil
				}
			}
		}
	}
}
