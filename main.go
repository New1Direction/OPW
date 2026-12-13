// Weightlink v2. A separate protocol and binary from the v1 long-polling network.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"

	"strings"
	"syscall"
	"time"
	"weightlink/credits"
	pb "weightlink/gen/weightlink/v2"
	"weightlink/korg"
	"weightlink/nodeui"
	"weightlink/protocol"

	"weightlink/transport"
	"weightlink/wire"
)

const help = `Weightlink v2 · encrypted inference over HTTP/2

  weightlink-v2 node       Operator console, hardware discovery and sharing
  weightlink-v2 public-relay  Loopback WebSocket relay for public TLS proxies
  weightlink-v2 manifest   Measure every file in an installed model directory
  weightlink-v2 credits    Issue and reconcile private prepaid capabilities
  weightlink-v2 lab        Local simulated network and chat (default, no model)
  weightlink-v2 rehearse   Check multiple relays, providers and failures locally
  weightlink-v2 soak       Exercise up to 100,000 signed simulation calls
  weightlink-v2 relay      Serve the persistent provider directory and RPC relay
  weightlink-v2 provide    Connect an existing local engine to one or more relays
  weightlink-v2 list       List signed registrations and current free capacity
  weightlink-v2 client     Local browser app, with optional pinned API
  weightlink-v2 ask        Run a single pinned request from stdin
  weightlink-v2 report     Audit a private 24-hour receipt snapshot
  weightlink-v2 korg       Export or verify an agent usage journal
  weightlink-v2 binding    Answer an independent verifier challenge
  weightlink-v2 verify-binding  Verify a challenge reply and derive expected report data

Flags: weightlink-v2 COMMAND -h. Never downloads or starts a model.
Remote workers receive plaintext. Authentication alone does not prove a GPU.`

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, os.Args[1:]); err != nil && ctx.Err() == nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, "weightlink-v2:", err)
		os.Exit(1)
	}
}

const modelFixture = "sim/echo-v2"

func simWeights() string {
	b := sha256.Sum256([]byte("weightlink/2/sim-only"))
	return base64.RawURLEncoding.EncodeToString(b[:])
}
func run(parent context.Context, args []string) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	cmd := "lab"
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}
	switch cmd {
	case "lab", "rehearse", "soak":
		return laboratory(ctx, cmd, args)
	case "manifest":
		return manifestCommand(ctx, args)
	case "node":
		return node(ctx, args)
	case "credits":
		return creditsCommand(args)
	case "public-relay":
		return publicRelay(ctx, args)
	case "korg":
		return korg.Command(args)
	case "verify-binding":
		return verifyBindingCommand(args)
	case "binding":
		return bindingCommand(args)
	case "--help", "-h", "help":
		fmt.Println(help)
		return nil
	case "relay", "client", "list", "ask", "provide", "report":
	default:
		return errors.New("unknown command, see help")
	}
	var urls, pins []string
	var manifestPath, creditsPath, payoutURL, payoutSecret, creditFile string
	var addr, cert, certKey, model, name, weights, backend, seed, socket, ledgerPath, until, fault string
	var stream, sim, testEngine, api, open, allowUnattested bool
	var maxAttempts uint64
	var count, ctxSize, tokens int
	var capIn, capOut, inPrice, outPrice uint64
	f := flag.NewFlagSet("weightlink-v2 "+cmd, flag.ContinueOnError)
	policyPath := f.String("policy", "", "pin an independent verifier and workload by policy file")
	if cmd == "relay" {
		f.StringVar(&addr, "listen", "127.0.0.1:8989", "listen address")
		f.StringVar(&cert, "cert", "", "server TLS certificate chain (required off loopback)")
		f.StringVar(&certKey, "tls-key", "", "TLS private key")
	} else if cmd != "report" {
		f.Func("relay", "relay origin, repeat for more than one", func(v string) error { urls = append(urls, v); return nil })
		f.StringVar(&model, "model", "", "exact model ID")
		if cmd == "provide" {
			f.StringVar(&name, "name", "Volunteer", "public name")
			f.StringVar(&manifestPath, "manifest", "", "absolute path to measured local model bundle manifest")
			f.StringVar(&creditsPath, "credits", "", "durable prepaid DB in an owner-only directory")
			f.StringVar(&payoutURL, "payout-url", "", "opt-in idempotent payout connector URL (off by default)")
			f.StringVar(&payoutSecret, "payout-secret-file", "", "0600 HMAC secret file for payout connector")
			f.StringVar(&weights, "weights-sha256", "", "32-byte base64url digest of served weight manifest")
			f.Uint64Var(&maxAttempts, "max-attempts", 0, "process-wide backend attempt limit including failures (required for real engines)")
			f.StringVar(&backend, "engine", "http://127.0.0.1:8000/v1", "installed loopback OpenAI engine base")
			f.BoolVar(&stream, "stream", false, "use upstream SSE with final usage for plain text")
			f.StringVar(&seed, "key", "", "read or create signing seed instead of using fresh keys")
			f.StringVar(&socket, "binding-socket", "", "Unix socket for independent attester under --policy")
			f.IntVar(&count, "workers", 1, "shared capacity across all relays (1..128)")
			f.IntVar(&ctxSize, "context", 8192, "declared context token limit")
			f.Uint64Var(&inPrice, "input-price", 0, "declared micro-USD per million prompt tokens")
			f.Uint64Var(&outPrice, "output-price", 0, "declared micro-USD per million generated tokens")
			f.BoolVar(&testEngine, "test-engine", false, "force the simulation label for a fake local OpenAI server")
			f.BoolVar(&sim, "sim", false, "advertise a labeled simulator on selected relays, no model")
			f.StringVar(&fault, "fault", "", "sim only: rate-limit, stall, disconnect, replay, bad-signature, inflated, wrong-model")
		} else {
			if cmd == "client" || cmd == "ask" {
				f.BoolVar(&allowUnattested, "allow-unattested", false, "explicitly accept ordinary providers with independent identity pins only")
			}
			f.Func("provider", "trusted Ed25519 public key, repeat for a pool", func(v string) error {
				if !protocol.ValidSigningKey(v) {
					return errors.New("pass full public key")
				}
				pins = append(pins, v)
				return nil
			})
			f.Uint64Var(&capIn, "max-input-price", protocol.MaxPrice, "ceiling in micro-USD per million prompt tokens")
			f.Uint64Var(&capOut, "max-output-price", protocol.MaxPrice, "ceiling in micro-USD per million generated tokens")
			f.BoolVar(&sim, "include-sim", false, "admit declared simulations (simulation only unless --allow-unattested)")
			if cmd == "client" {
				f.StringVar(&addr, "listen", "127.0.0.1:8988", "local browser and API address")
				f.BoolVar(&open, "open", false, "open the browser on macOS")
				f.BoolVar(&api, "api", false, "enable local OpenAI API for explicitly trusted workers")
			}
			if cmd == "ask" {
				f.StringVar(&creditFile, "credit-file", "", "private prepaid credential (one pinned provider)")
				f.IntVar(&tokens, "max-tokens", 1024, "maximum generated tokens")
			}
		}
	}
	if cmd == "client" || cmd == "ask" || cmd == "report" {
		f.StringVar(&ledgerPath, "ledger", "", "private Go API or CLI receipt log, mode 0600")
	}
	if cmd == "report" {
		f.StringVar(&until, "end", "", "exclusive RFC3339 end of a 24 hour period")
	}
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected argument, send the prompt via stdin")
	}
	var bad string
	f.Visit(func(x *flag.Flag) {
		if strings.TrimSpace(x.Value.String()) == "" && x.Name != "provider" && x.Name != "relay" {
			bad = x.Name
		}
	})
	if bad != "" {
		return fmt.Errorf("--%s must not be blank", bad)
	}
	trust, err := loadPolicy(*policyPath)
	if err != nil {
		return err
	}
	if cmd == "report" {
		end := time.Now().Truncate(time.Second)
		if until != "" {
			end, err = time.Parse(time.RFC3339, until)
			if err != nil || end.After(time.Now()) || end.Nanosecond() != 0 {
				return errors.New("use an RFC3339 whole second through now")
			}
		}
		if ledgerPath == "" {
			return errors.New("provide --ledger")
		}
		file, err := os.Open(ledgerPath)
		if err != nil {
			return err
		}
		defer file.Close()
		summary, err := summarize(file, end, trust)
		if err != nil {
			return err
		}
		out := json.NewEncoder(os.Stdout)
		out.SetIndent("", "  ")
		return out.Encode(summary)
	}
	var allow func(*pb.Registration) bool
	if trust != nil {
		if sim || testEngine {
			return errors.New("synthetic workloads cannot use a verifier policy")
		}
		allow = func(r *pb.Registration) bool { return trust.allows(r, time.Now()) }
	}
	if cmd == "relay" {
		if (cert == "") != (certKey == "") {
			return errors.New("set --cert and --tls-key together")
		}
		l, e := listen(addr, cert != "")
		if e != nil {
			return e
		}
		fmt.Println("Weightlink v2 relay", l.Addr())
		return serve(ctx, l, transport.New(allow), cert, certKey)
	}
	if len(urls) == 0 {
		urls = []string{"http://127.0.0.1:8989"}
	}
	if len(urls) > 8 {
		return errors.New("at most 8 relay origins")
	}
	p := &peer{pins: pins, trust: trust, model: model, allowSim: sim, onlySim: sim && !allowUnattested && (cmd == "ask" || cmd == "client"), maxIn: capIn, maxOut: capOut}
	for _, s := range urls {
		d, e := target(s)
		if e != nil {
			return e
		}
		for _, t := range p.relays {
			if t.origin == d.origin {
				return errors.New("duplicate relay")
			}
		}
		p.relays = append(p.relays, d)
		defer d.client.CloseIdleConnections()
	}
	if allowUnattested && (trust != nil || len(pins) == 0) {
		return errors.New("--allow-unattested requires a pinned --provider and cannot be combined with --policy")
	}
	if (cmd == "ask" || cmd == "client") && trust == nil && !allowUnattested && !sim {
		return errors.New("inference requires --policy or an independently pinned --provider with explicit --allow-unattested")
	}
	if cmd == "provide" {
		if !sim && !testEngine && maxAttempts == 0 {
			return errors.New("set a positive --max-attempts before serving an inference engine")
		}
		hasCap := false
		f.Visit(func(v *flag.Flag) {
			if v.Name == "max-attempts" {
				hasCap = true
			}
		})
		if hasCap && (maxAttempts == 0 || sim) {
			return errors.New("use a positive --max-attempts with an HTTP engine only")
		}
		if model == "" && sim {
			model = modelFixture
		}
		if model == "" || count < 1 || count > protocol.MaxConcurrency || ctxSize < 1 || ctxSize > protocol.MaxContextTokens {
			return errors.New("set --model, valid --workers and --context")
		}
		if trust != nil && (seed != "" || (weights != "" && weights != trust.Weights)) {
			return errors.New("use fresh keys and the policy's weights digest")
		}
		if socket != "" && trust == nil {
			return errors.New("binding socket requires --policy")
		}
		if sim && testEngine {
			return errors.New("use one fixture only")
		}
		mode := "standard"
		if trust != nil {
			mode = "confidential"
		}
		if sim {
			mode = "simulation"
		}
		return startProvider(ctx, nodeui.Config{Mode: mode, Relays: urls, Name: name, Model: model, Engine: backend, Manifest: manifestPath, Policy: *policyPath, Socket: socket, Credits: creditsPath, Workers: count, Context: ctxSize, InputPrice: inPrice, OutputPrice: outPrice, MaxAttempts: maxAttempts, Stream: stream, Consent: true}, operatorOptions{seed: seed, weightPin: weights, fault: fault, fake: testEngine, payoutURL: payoutURL, payoutSecret: payoutSecret}, nil, false)
	}
	if cmd == "list" {
		routes, e := p.directory(ctx)
		if e != nil {
			return e
		}
		rows := make([]map[string]any, 0, len(routes))
		for _, r := range routes {
			rows = append(rows, map[string]any{"registration": r.Registration, "available": r.free, "relay": r.dest.origin})
		}
		return json.NewEncoder(os.Stdout).Encode(rows)
	}
	if (cmd == "ask" || api) && len(pins) == 0 && trust == nil {
		return errors.New("use --provider for each trusted identity or --policy for automatic routing")
	}
	if ledgerPath != "" {
		if cmd == "client" && !api {
			return errors.New("--ledger on client records --api calls only")
		}
		p.ledger, err = openLedger(ledgerPath)
		if err != nil {
			return err
		}
		defer p.ledger.f.Close()
	}
	if cmd == "client" {
		return showUI(ctx, p, addr, open, api, false)
	}
	if model == "" {
		return errors.New("supply an exact --model")
	}
	prompt, err := io.ReadAll(io.LimitReader(os.Stdin, wire.MaxChatBytes+1))
	if err != nil {
		return err
	}
	chat := wire.Chat{Messages: []wire.Message{{Role: "user", Content: string(prompt)}}, MaxTokens: tokens}
	if creditFile != "" {
		if len(pins) != 1 {
			return errors.New("credit use requires one pinned provider")
		}
		owner, e := privateText(creditFile)
		if e != nil {
			return e
		}
		chat.Spend, e = credits.SpendSecret(owner)
		if e != nil {
			return e
		}
	}
	if err = chat.Validate(); err != nil {
		return err
	}
	routes, err := p.directory(ctx)
	if err != nil {
		return err
	}
	r, err := choose(routes, model, tokens)
	if err != nil {
		return err
	}
	a, record, err := p.ask(ctx, r, chat, nil)
	if err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "Signed receipt", record.Receipt.Id, "provider", r.Provider, "simulation", r.Simulation)
	fmt.Println(strings.Map(func(r rune) rune {
		if r < 32 && r != '\n' && r != '\t' || r >= 127 && r <= 159 || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069 {
			return -1
		}
		return r
	}, a.Content))
	return nil
}
