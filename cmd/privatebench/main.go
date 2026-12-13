// Command privatebench measures externally approved requests via a local client.
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	pb "weightlink/gen/weightlink/v2"
	"weightlink/protocol"
	"weightlink/wire"
)

const receiptHeader = "X-Weightlink-Receipt"

var invalid = errors.New("invalid or incomplete client response")

type pins struct {
	Authority string `json:"authority"`
	Image     string `json:"image_sha256"`
	Weights   string `json:"weights_sha256"`
}
type policy struct {
	pins
	Grants string `json:"grants_file"`
}
type endorsement struct {
	Provider   string `json:"provider"`
	Encryption string `json:"encryption_key"`
	Model      string `json:"model"`
	Image      string `json:"image_sha256"`
	Weights    string `json:"weights_sha256"`
	Evidence   string `json:"evidence_sha256"`
	From       int64  `json:"from"`
	Until      int64  `json:"until"`
	Signature  string `json:"signature"`
}

func raw(s string, n int) []byte {
	b, e := base64.RawURLEncoding.Strict().DecodeString(s)
	if e != nil || len(b) != n || base64.RawURLEncoding.EncodeToString(b) != s {
		return nil
	}
	return b
}

func strict(b []byte, dst any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	if !utf8.Valid(b) || checkValue(d, 0) != nil {
		return invalid
	}
	d = json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if d.Decode(dst) != nil || d.Decode(new(any)) != io.EOF {
		return invalid
	}
	return nil
}

func file(path string, dst any) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return invalid
	}
	b, err := io.ReadAll(io.LimitReader(f, 1<<20+1))
	if err != nil || len(b) > 1<<20 {
		return invalid
	}
	return strict(b, dst)
}

func (p policy) approved(g endorsement, now int64) bool {
	if !protocol.ValidSigningKey(p.Authority) || !protocol.ValidSigningKey(g.Provider) || g.Provider == p.Authority || g.Image != p.Image || g.Weights != p.Weights || raw(g.Encryption, 32) == nil || raw(g.Evidence, 32) == nil ||
		g.From <= 0 || g.From > now || g.Until <= now || g.Until-g.From > 600 {
		return false
	}
	m := wire.Frame("weightlink/2/cpu-gpu-approval", g.Provider, g.Encryption, g.Model, g.Image, g.Weights, g.Evidence, strconv.FormatInt(g.From, 10), strconv.FormatInt(g.Until, 10))
	return ed25519.Verify(raw(p.Authority, 32), m, raw(g.Signature, 64))
}
func (p policy) current(model string, want *endorsement, now int64) bool {
	var grants []endorsement
	if file(p.Grants, &grants) != nil || len(grants) > 512 {
		return false
	}
	for _, g := range grants {
		if g.Model == model && (want == nil || g == *want) && p.approved(g, now) {
			return true
		}
	}
	return false
}

type options struct {
	origin, model, path    string
	duration               time.Duration
	workers, calls, tokens int
	run                    bool
}

func parse(args []string) (options, error) {
	var o options
	f := flag.NewFlagSet("privatebench", flag.ContinueOnError)
	f.BoolVar(&o.run, "run", false, "authorize real requests to a policy-enforcing local client")
	f.StringVar(&o.origin, "url", "", "http://127.0.0.1:PORT or http://[::1]:PORT")
	f.StringVar(&o.path, "policy", "", "local verifier policy with grants_file")
	f.StringVar(&o.model, "model", "", "exact model ID")
	f.DurationVar(&o.duration, "duration", 0, "dispatch window, 1s..24h")
	f.IntVar(&o.workers, "concurrency", 0, "parallel workers, 1..32")
	f.IntVar(&o.calls, "calls", 0, "maximum attempts, 1..1000000")
	f.IntVar(&o.tokens, "max-tokens", 256, "response tokens per attempt, 1..4096")
	if err := f.Parse(args); err != nil {
		return o, err
	}
	u, err := url.Parse(o.origin)
	if err != nil || u == nil || u.Host == "" || o.origin != "http://"+u.Host || !net.ParseIP(u.Hostname()).IsLoopback() {
		return o, errors.New("require literal loopback HTTP origin with explicit port")
	}
	port, e := strconv.Atoi(u.Port())
	if e != nil || port < 1 || port > 65535 || f.NArg() != 0 || !o.run || o.path == "" || !wire.ValidModel(o.model) || o.duration < time.Second || o.duration > 24*time.Hour || o.workers < 1 || o.workers > 32 || o.calls < 1 || o.calls > 1000000 || o.tokens < 1 || o.tokens > 4096 {
		return o, errors.New("require --run and bounded --url --policy --model --duration --concurrency --calls")
	}
	return o, nil
}

type bench struct {
	options
	p      policy
	client *http.Client
}

func (b bench) preflight(ctx context.Context) error {
	if !protocol.ValidSigningKey(b.p.Authority) || raw(b.p.Image, 32) == nil || raw(b.p.Weights, 32) == nil || !b.p.current(b.model, nil, time.Now().Unix()) {
		return errors.New("no current signed grant for this policy and model")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.origin+"/config.json", nil)
	if err != nil {
		return invalid
	}
	resp, e := b.client.Do(req)
	if e != nil {
		return invalid
	}
	defer resp.Body.Close()
	data, e := io.ReadAll(io.LimitReader(resp.Body, 16385))
	var cfg struct {
		Mode          string
		Version       int
		API, Lab      bool
		Policy        pins
		Relays        int
		Instance, Pin string
	}
	if e != nil || len(data) > 16384 || resp.StatusCode != 200 || strict(data, &cfg) != nil || cfg.Mode != "client" || cfg.Version != 2 || cfg.Lab || !cfg.API || cfg.Policy != b.p.pins {
		return errors.New("installed client lacks matching policy and enabled API")
	}
	return nil
}

type usage struct {
	Prompt     uint32 `json:"prompt_tokens"`
	Completion uint32 `json:"completion_tokens"`
	Total      uint32 `json:"total_tokens"`
	Details    struct {
		Cached uint32 `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
}
type result struct {
	id           string
	u            usage
	first, total time.Duration
	live         bool
}

func readSSE(body io.Reader, model string, start time.Time) (result, error) {
	var r result
	lr := &io.LimitedReader{R: body, N: 8 << 20}
	sc := bufio.NewScanner(lr)
	sc.Buffer(make([]byte, 4096), 1<<20)
	var id string
	var role, finish, used, done bool
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			continue
		}
		payload, ok := strings.CutPrefix(line, "data: ")
		if !ok || done {
			return r, invalid
		}
		if payload == "[DONE]" {
			done = true
			continue
		}
		var item struct {
			ID, Model, Object string
			Created           int64
			Choices           []struct {
				Index  int
				Delta  struct{ Role, Content string }
				Reason string `json:"finish_reason"`
			}
			Usage *usage
		}
		if strict([]byte(payload), &item) != nil || item.ID == "" || item.Model != model || item.Object != "chat.completion.chunk" || id != "" && item.ID != id || used {
			return r, invalid
		}
		id = item.ID
		if item.Usage != nil {
			if !finish || len(item.Choices) != 0 {
				return r, invalid
			}
			r.u = *item.Usage
			used = true
			continue
		}
		if len(item.Choices) != 1 || finish {
			return r, invalid
		}
		c := item.Choices[0]
		if c.Index != 0 {
			return r, invalid
		}
		switch {
		case !role && c.Delta.Role == "assistant" && c.Delta.Content == "" && c.Reason == "":
			role = true
		case role && c.Delta.Role == "" && c.Delta.Content != "" && c.Reason == "":
			if r.first == 0 {
				r.first = time.Since(start)
			}
		case role && r.first > 0 && c.Delta.Role == "" && c.Delta.Content == "" && (c.Reason == "stop" || c.Reason == "length"):
			finish = true
		default:
			return r, invalid
		}
	}
	if !done || !used || sc.Err() != nil || lr.N == 0 {
		return r, invalid
	}
	return r, nil
}

func (b bench) call(ctx context.Context) (result, string) {
	var r result
	body, _ := json.Marshal(map[string]any{"model": b.model, "stream": true, "stream_options": map[string]bool{"include_usage": true}, "max_tokens": b.tokens,
		"messages": []wire.Message{{Role: "user", Content: "Benchmark " + rand.Text() + ". Describe three practical ways to organize a community garden. Explain the tradeoffs in detail."}}})
	req, e := http.NewRequestWithContext(ctx, http.MethodPost, b.origin+"/v1/chat/completions", bytes.NewReader(body))
	if e != nil {
		return r, "request"
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("TE", "trailers")
	req.Header.Set("X-Weightlink-Include-Receipt", "true")
	req.Header.Set("X-Weightlink-Provisional", "true")
	start := time.Now()
	resp, e := b.client.Do(req)
	if e != nil {
		return r, "transport"
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return r, fmt.Sprintf("http_%d", resp.StatusCode)
	}
	kind, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	mode := resp.Header.Get("X-Weightlink-Stream")
	if kind != "text/event-stream" || resp.Header.Get("X-Weightlink-Simulation") != "false" || mode != "provisional" && mode != "verified" {
		return r, "stream_headers"
	}
	r, e = readSSE(resp.Body, b.model, start)
	if e != nil {
		return r, "stream"
	}
	r.live = mode == "provisional"
	values := append(resp.Trailer.Values(receiptHeader), resp.Header.Values(receiptHeader)...)
	if len(values) != 1 || len(values[0]) > 16384 || r.live && len(resp.Trailer.Values(receiptHeader)) != 1 {
		return r, "receipt_missing"
	}
	var entry struct {
		Receipt *pb.Receipt `json:"receipt"`
		Grant   endorsement `json:"endorsement"`
	}
	data, err := base64.RawURLEncoding.Strict().DecodeString(values[0])
	if err != nil || strict(data, &entry) != nil || protocol.VerifyReceipt(entry.Receipt) != nil {
		return r, "signature"
	}
	g, q := entry.Grant, entry.Receipt
	now := time.Now().Unix()
	if q.Simulation || q.Provider != resp.Header.Get("X-Weightlink-Provider") || q.Model != b.model || q.Provider != g.Provider || q.EncryptionKey != g.Encryption || q.Model != g.Model ||
		q.Finished < start.Unix() || q.Finished > now+30 || q.Finished < g.From || q.Finished >= g.Until || !b.p.current(b.model, &g, now) {
		return r, "approval"
	}
	if q.PromptTokens != r.u.Prompt || q.CompletionTokens != r.u.Completion || q.CachedTokens != r.u.Details.Cached || r.u.Total != q.PromptTokens+q.CompletionTokens || q.CompletionTokens > uint32(b.tokens) {
		return r, "usage"
	}
	r.id = q.Id
	r.total = time.Since(start)
	return r, ""
}

func ms(values []time.Duration) any {
	if len(values) == 0 {
		return nil
	}
	slices.Sort(values)
	p := func(n int) float64 { return float64(values[(len(values)*n+99)/100-1]) / float64(time.Millisecond) }
	return map[string]float64{"p50": p(50), "p95": p(95), "p99": p(99)}
}

func (b bench) runBench(ctx context.Context, w io.Writer) error {
	if err := b.preflight(ctx); err != nil {
		return err
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	seen := make(map[string]bool)
	failed := map[string]int{}
	var live, buffered, total []time.Duration
	var prompt, cached, output int64
	attempts := 0
	start := time.Now()
	for range b.workers {
		wg.Go(func() {
			for {
				mu.Lock()
				if attempts >= b.calls || time.Since(start) >= b.duration || len(failed) > 0 || ctx.Err() != nil {
					mu.Unlock()
					return
				}
				attempts++
				mu.Unlock()
				r, reason := b.call(ctx)
				mu.Lock()
				if reason == "" && seen[r.id] {
					reason = "duplicate_id"
				}
				if reason != "" {
					failed[reason]++
				} else {
					seen[r.id] = true
					prompt += int64(r.u.Prompt)
					output += int64(r.u.Completion)
					cached += int64(r.u.Details.Cached)
					if r.live {
						live = append(live, r.first)
					} else {
						buffered = append(buffered, r.first)
					}
					total = append(total, r.total)
				}
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	seconds := time.Since(start).Seconds()
	ok := len(failed) == 0 && len(seen) > 0 && ctx.Err() == nil
	err := json.NewEncoder(w).Encode(map[string]any{
		"ok": ok, "model": b.model, "started": start.UTC(), "elapsed_seconds": seconds, "dispatch_seconds_limit": b.duration.Seconds(), "concurrency_limit": b.workers, "attempt_limit": b.calls, "attempts": attempts,
		"verified_calls": len(seen), "errors": failed, "provisional_streams": len(live), "buffered_streams": len(buffered),
		"live_first_content_ms": ms(live), "buffered_first_content_ms": ms(buffered), "total_latency_ms": ms(total),
		"prompt_tokens": prompt, "cached_tokens_in_prompt": cached, "uncached_prompt_tokens": prompt - cached, "completion_tokens": output, "total_tokens": prompt + output,
		"completion_tokens_per_second": float64(output) / seconds, "total_tokens_per_second": float64(prompt+output) / seconds, "raw_hardware_evidence_verified_by_benchmark": false,
	})
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("benchmark incomplete, see errors")
	}
	return nil
}

func run() error {
	o, e := parse(os.Args[1:])
	if e != nil {
		return e
	}
	tr := &http.Transport{DisableCompression: true, MaxResponseHeaderBytes: 32768, MaxIdleConnsPerHost: o.workers}
	defer tr.CloseIdleConnections()
	b := bench{options: o, client: &http.Client{Transport: tr, Timeout: 270 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	if file(o.path, &b.p) != nil {
		return errors.New("invalid policy file")
	}
	return b.runBench(context.Background(), os.Stdout)
}
func main() {
	if e := run(); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}

var errJSON = errors.New("invalid, ambiguous or unsupported JSON")

// Reject duplicate keys at every depth before unmarshaling signed data.
func checkValue(d *json.Decoder, depth int) error {
	if depth > 16 {
		return errJSON
	}
	tok, err := d.Token()
	if err != nil {
		return errJSON
	}
	switch tok {
	case json.Delim('{'):
		seen := map[string]bool{}
		for d.More() {
			key, err := d.Token()
			k, ok := key.(string)
			k = strings.ToLower(k)
			if err != nil || !ok || seen[k] || checkValue(d, depth+1) != nil {
				return errJSON
			}
			seen[k] = true
		}
	case json.Delim('['):
		for d.More() {
			if checkValue(d, depth+1) != nil {
				return errJSON
			}
		}
	default:
		return nil
	}
	_, err = d.Token()
	return err
}
