// Command streamcheck launches only its own loopback services, with disposable
// keys and a synthetic SSE endpoint. No target URLs or model downloads.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"

	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const model = "sim/stream-audit"
const normal = 64
const interval = 100 * time.Millisecond

type result = map[string]any

var httpc = &http.Client{Transport: &http.Transport{MaxIdleConns: 64, MaxIdleConnsPerHost: 4, DisableCompression: true}, Timeout: 32 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

type metrics struct {
	live, peak, engine, enginePeak, engineCalls, abandoned, probes atomic.Int64
	mu                                                             sync.Mutex
	ids                                                            map[int]int
}

func enter(n, peak *atomic.Int64) func() {
	v := n.Add(1)
	for {
		p := peak.Load()
		if p >= v || peak.CompareAndSwap(p, v) {
			break
		}
	}
	return func() { n.Add(-1) }
}
func duration(id int) time.Duration { return time.Duration(5+id%16) * time.Second }
func token(id, i int) string        { return fmt.Sprintf(" sample-%04d-%03d", id, i) }
func (m *metrics) endpoint(isBackup bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" && r.Method == "GET" {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, "{\"data\":[{\"id\":%q}]}", model)
			return
		}
		var q struct {
			Model    string
			Stream   bool
			Messages []struct{ Content string }
			Options  struct {
				Usage bool `json:"include_usage"`
			} `json:"stream_options"`
		}
		if r.Method != "POST" || r.URL.Path != "/v1/chat/completions" || json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&q) != nil || !q.Stream || !q.Options.Usage || q.Model != model || len(q.Messages) != 1 {
			w.WriteHeader(400)
			return
		}
		id, err := strconv.Atoi(strings.SplitN(q.Messages[0].Content, " ", 2)[0])
		if err != nil || id < 0 || id > 2000 {
			w.WriteHeader(400)
			return
		}
		m.engineCalls.Add(1)
		m.mu.Lock()
		m.ids[id]++
		m.mu.Unlock()
		if isBackup {
			m.probes.Add(1)
		}
		defer enter(&m.engine, &m.enginePeak)()
		success := false
		defer func() {
			if !success {
				m.abandoned.Add(1)
			}
		}()
		w.Header().Set("Content-Type", "text/event-stream")
		flush := http.NewResponseController(w)
		t0 := time.Now()
		total := int(duration(id) / interval)
		for i := 0; i < total; i++ {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(time.Until(t0.Add(time.Duration(i+1) * interval))):
			}
			if _, err := fmt.Fprintf(w, "data: {\"id\":\"chatcmpl-%d\",\"object\":\"chat.completion.chunk\",\"model\":%q,\"choices\":[{\"index\":0,\"delta\":{\"content\":%q},\"finish_reason\":null}]}\n\n", id, model, token(id, i)); err != nil || flush.Flush() != nil {
				return
			}
		}
		_, err = fmt.Fprintf(w, "data: {\"model\":%q,\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: {\"model\":%q,\"choices\":[],\"usage\":{\"prompt_tokens\":1024,\"completion_tokens\":%d,\"total_tokens\":%d}}\n\ndata: [DONE]\n\n", model, model, total, 1024+total)
		success = err == nil && flush.Flush() == nil
	})
}

type child struct {
	role    string
	cmd     *exec.Cmd
	done    chan struct{}
	stopped atomic.Bool
}
type cluster struct {
	ctx     context.Context
	binary  string
	all     []*child
	servers []*http.Server
}

func (c *cluster) close() {
	for _, s := range c.all {
		if !s.stopped.Load() {
			s.cmd.Process.Signal(os.Interrupt)
		}
	}
	for _, s := range c.servers {
		s.Close()
	}
	for _, s := range c.all {
		select {
		case <-s.done:
		case <-time.After(2 * time.Second):
			s.cmd.Process.Kill()
			<-s.done
		}
	}
	httpc.CloseIdleConnections()
}
func (c *cluster) fake(h http.Handler) (string, error) {
	l, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		return "", e
	}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 3 * time.Second}
	c.servers = append(c.servers, srv)
	go srv.Serve(l)
	return "http://" + l.Addr().String() + "/v1", nil
}
func (c *cluster) launch(role, marker string, args ...string) (*child, string, error) {
	cmd := exec.CommandContext(c.ctx, c.binary, append([]string{role}, args...)...)
	cmd.Env = append(os.Environ(), "GOMAXPROCS=2")
	cmd.Stderr = os.Stderr
	rd, err := cmd.StdoutPipe()
	if err != nil {
		return nil, "", err
	}
	if err = cmd.Start(); err != nil {
		return nil, "", err
	}
	p := &child{role: role, cmd: cmd, done: make(chan struct{})}
	c.all = append(c.all, p)
	ready := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(rd)
		for sc.Scan() {
			if rest, ok := strings.CutPrefix(sc.Text(), marker); ok {
				select {
				case ready <- strings.TrimSuffix(strings.TrimSpace(rest), "/"):
				default:
				}
			}
		}
		cmd.Wait()
		p.stopped.Store(true)
		close(p.done)
	}()
	select {
	case msg := <-ready:
		return p, msg, nil
	case <-p.done:
		return nil, "", fmt.Errorf("%s stopped before ready", role)
	case <-time.After(8 * time.Second):
		return nil, "", fmt.Errorf("%s failed startup", role)
	}
}

type shard struct {
	primary    *child
	urls       [2]string
	key, spare string
}

func (c *cluster) setup(fixture, backup string, standby bool) (shard, error) {
	var s shard
	_, addr, e := c.launch("relay", "Weightlink v2 relay ", "--listen", "127.0.0.1:0")
	if e != nil {
		return s, e
	}
	relay := "http://" + addr
	worker := func(origin, rate string) (*child, string, error) {
		return c.launch("provide", "Provider ", "--relay", relay, "--model", model, "--engine", origin, "--stream", "--test-engine", "--workers", "80", "--input-price", rate)
	}
	s.primary, s.key, e = worker(fixture, "0")
	if e != nil {
		return s, e
	}
	pins := []string{"--provider", s.key}
	if standby {
		_, s.spare, e = worker(backup, "1")
		if e != nil {
			return s, e
		}
		pins = append(pins, "--provider", s.spare)
	}
	for j := range s.urls {
		_, a, e := c.launch("client", "http://", append([]string{"--listen", "127.0.0.1:0", "--relay", relay, "--include-sim", "--api"}, pins...)...)
		if e != nil {
			return s, e
		}
		s.urls[j] = "http://" + a
	}
	return s, nil
}
func ready(url, key string) bool {
	ctx, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	req, _ := http.NewRequestWithContext(ctx, "GET", url+"/v1/models", nil)
	resp, e := httpc.Do(req)
	if e != nil {
		return false
	}
	defer resp.Body.Close()
	var v struct {
		Data []struct {
			ID         string
			Key        string `json:"owned_by"`
			Simulation bool
		}
	}
	return resp.StatusCode == 200 && json.NewDecoder(resp.Body).Decode(&v) == nil && len(v.Data) == 1 && v.Data[0].ID == model && v.Data[0].Key == key && v.Data[0].Simulation
}

type outcome struct {
	mode, code     string
	ended          time.Time
	first, elapsed time.Duration
	pieces         int
}

func (m *metrics) call(ctx context.Context, url string, id int, mode string, expected string, arrived chan<- struct{}) (o outcome) {
	o = outcome{mode: mode, code: "request_error"}
	start := time.Now()
	defer func() { o.ended = time.Now(); o.elapsed = o.ended.Sub(start) }()
	body, _ := json.Marshal(result{"model": model, "messages": []result{{"role": "user", "content": strconv.Itoa(id) + " " + strings.Repeat("Synthetic workload. ", 200)}}, "max_tokens": 256, "stream": true, "stream_options": result{"include_usage": true}})
	req, _ := http.NewRequestWithContext(ctx, "POST", url+"/v1/chat/completions", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpc.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		o.code = "http_" + strconv.Itoa(resp.StatusCode)
		return
	}
	if resp.Header.Get("X-Weightlink-Provider") != expected || resp.Header.Get("X-Weightlink-Simulation") != "true" {
		o.code = "wrong_provider"
		return
	}
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") || resp.Header.Get("X-Weightlink-Stream") != "provisional" {
		o.code = "buffered_or_missing_sse"
		return
	}
	scan := bufio.NewScanner(resp.Body)
	finished, usage, done, failed := false, false, false, false
	num := int(duration(id) / interval)
	for scan.Scan() {
		line := scan.Text()
		if line == "" {
			continue
		}
		data, ok := strings.CutPrefix(line, "data: ")
		if !ok || done || failed {
			o.code = "bad_frame"
			return
		}
		if data == "[DONE]" {
			done = true
			continue
		}
		var ev struct {
			Model   string
			Error   *struct{ Code string }
			Choices []struct {
				Delta  struct{ Content string }
				Finish string `json:"finish_reason"`
			}
			Usage *struct {
				Total  int `json:"total_tokens"`
				Output int `json:"completion_tokens"`
			}
		}
		if json.Unmarshal([]byte(data), &ev) != nil {
			o.code = "bad_json"
			return
		}
		if ev.Error != nil {
			if ev.Error.Code != "verification_failed" || finished || usage {
				o.code = "other_error"
				return
			}
			failed = true
			continue
		}
		if ev.Model != model {
			o.code = "bad_model"
			return
		}
		for _, ch := range ev.Choices {
			if delta := ch.Delta.Content; delta != "" {
				if finished || delta != token(id, o.pieces) {
					o.code = "altered_or_reordered"
					return
				}
				if o.pieces == 0 {
					o.first = time.Since(start)
					defer enter(&m.live, &m.peak)()
					if arrived != nil {
						arrived <- struct{}{}
					}
				}
				o.pieces++
			}
			if ch.Finish != "" {
				if finished || ch.Finish != "stop" || o.pieces != num {
					o.code = "premature_finish"
					return
				}
				finished = true
			}
		}
		if ev.Usage != nil {
			if usage || !finished || ev.Usage.Total != 1024+num || ev.Usage.Output != num {
				o.code = "invalid_usage"
				return
			}
			usage = true
		}
	}
	switch {
	case mode == "abort" && errors.Is(ctx.Err(), context.Canceled) && o.pieces > 0 && !finished && !done && !usage:
		o.code = "client_abort"
	case failed && o.pieces > 0 && !finished && !done && !usage:
		o.code = "provider_interrupted"
	case done && finished && usage && !failed && scan.Err() == nil && o.pieces == num && time.Since(start) >= duration(id):
		o.code = "verified"
	default:
		o.code = "incomplete"
	}
	return
}

func (c *cluster) rss() (map[string]int, error) {
	roles := map[int]string{os.Getpid(): "driver_and_fixture"}
	ids := []string{strconv.Itoa(os.Getpid())}
	for _, p := range c.all {
		if p.stopped.Load() {
			continue
		}
		pid := p.cmd.Process.Pid
		roles[pid] = p.role
		ids = append(ids, strconv.Itoa(pid))
	}
	out, err := exec.Command("ps", "-o", "pid=,rss=", "-p", strings.Join(ids, ",")).Output()
	if err != nil {
		return nil, err
	}
	values := map[string]int{}
	for _, s := range strings.Split(string(out), "\n") {
		f := strings.Fields(s)
		if len(f) != 2 {
			continue
		}
		pid, _ := strconv.Atoi(f[0])
		kb, _ := strconv.Atoi(f[1])
		if r := roles[pid]; r != "" && kb > 0 {
			values[r] += kb
			values["total"] += kb
			if r != "driver_and_fixture" {
				values["services"] += kb
			}
			delete(roles, pid)
		}
	}
	if len(roles) > 0 {
		return nil, errors.New("missing process RSS")
	}
	return values, nil
}
func millis(l []time.Duration) result {
	if len(l) == 0 {
		return result{}
	}
	slices.Sort(l)
	return result{"min": l[0].Milliseconds(), "p50": l[(50*len(l)-1)/100].Milliseconds(), "p95": l[(95*len(l)-1)/100].Milliseconds(), "p99": l[(99*len(l)-1)/100].Milliseconds(), "max": l[len(l)-1].Milliseconds()}
}
func run(ctx context.Context, binary string, count int, inject bool, idle time.Duration) error {
	if idle < 0 || idle > 180*time.Second {
		return errors.New("use --idle between 0s and 180s")
	}
	if count < 1 || count > 16 {
		return errors.New("shards must be in 1..16")
	}
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second+idle)
	defer cancel()
	c := cluster{ctx: ctx, binary: binary}
	defer c.close()
	m := &metrics{ids: map[int]int{}}
	origin, e := c.fake(m.endpoint(false))
	if e != nil {
		return e
	}
	spare, e := c.fake(m.endpoint(true))
	if e != nil {
		return e
	}
	killed := 0
	if inject {
		killed = min(2, (count+7)/8)
	}
	groups := make([]shard, count)
	for j := range groups {
		groups[j], e = c.setup(origin, spare, j < killed)
		if e != nil {
			return e
		}
	}
	for _, s := range groups {
		for _, url := range s.urls {
			end := time.Now().Add(5 * time.Second)
			for !ready(url, s.key) {
				if time.Now().After(end) {
					return errors.New("expected primary missing from pinned API")
				}
				time.Sleep(80 * time.Millisecond)
			}
		}
	}
	base, e := c.rss()
	if e != nil {
		return e
	}
	peaks := map[string]int{}
	samples, missed := 0, 0
	stop, monitored := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(monitored)
		tick := time.NewTicker(250 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ctx.Done():
				return
			case <-tick.C:
				snap, err := c.rss()
				if err != nil {
					missed++
					continue
				}
				samples++
				for k, n := range snap {
					peaks[k] = max(peaks[k], n)
				}
			}
		}
	}()
	total := normal * count
	outcomes := make(chan outcome, total+killed)
	arrived := make(chan struct{}, total)
	var aborts []context.CancelFunc
	began := time.Now()
	for i := range normal {
		// A gradual two-second ramp avoids conflating accept bursts with live work.
		time.Sleep(time.Until(began.Add(time.Duration(i) * 30 * time.Millisecond)))
		for j, s := range groups {
			id := j*normal + i
			mode := "normal"
			target := ctx
			if j < killed {
				mode = "kill"
			} else if inject && i%16 == 7 {
				mode = "abort"
				var abort context.CancelFunc
				target, abort = context.WithCancel(ctx)
				aborts = append(aborts, abort)
			}
			go func() { outcomes <- m.call(target, s.urls[i%2], id, mode, s.key, arrived) }()
		}
	}
	n := 0
	deadline := time.NewTimer(max(time.Until(began.Add(3850*time.Millisecond)), 0))
wait:
	for n < total {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-arrived:
			n++
		case <-deadline.C:
			break wait
		}
	}
	deadline.Stop()
	time.Sleep(time.Until(began.Add(3300 * time.Millisecond)))
	atFault := m.live.Load()
	fixtureAtFault := m.engine.Load()
	faultAt := time.Since(began)
	for _, abort := range aborts {
		abort()
	}
	for _, s := range groups[:killed] {
		if e := s.primary.cmd.Process.Kill(); e != nil {
			return e
		}
	}
	var failovers []time.Duration
	for j, s := range groups[:killed] {
		for !ready(s.urls[0], s.spare) && time.Since(began)-faultAt < 3*time.Second {
			time.Sleep(25 * time.Millisecond)
		}
		failovers = append(failovers, time.Since(began)-faultAt)
		go func() { outcomes <- m.call(ctx, s.urls[0], total+16*j, "recovery", s.spare, nil) }()
	}
	var fast, latency, failDelay, recovery []time.Duration
	byMode := map[string]map[string]int{}
	unexpected, deltas, verified, interrupts, aborted, recovered := 0, 0, 0, 0, 0, 0
	for range total + killed {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case o := <-outcomes:
			if byMode[o.mode] == nil {
				byMode[o.mode] = map[string]int{}
			}
			byMode[o.mode][o.code]++
			deltas += o.pieces
			switch {
			case o.mode == "normal" && o.code == "verified":
				verified++
				latency = append(latency, o.elapsed)
			case o.mode == "kill" && o.code == "provider_interrupted":
				interrupts++
				failDelay = append(failDelay, o.ended.Sub(began.Add(faultAt)))
			case o.mode == "abort" && o.code == "client_abort":
				aborted++
			case o.mode == "recovery" && o.code == "verified":
				recovered++
				recovery = append(recovery, o.elapsed)
			default:
				unexpected++
			}
			if o.first > 0 && o.mode != "recovery" {
				fast = append(fast, o.first)
			}
		}
	}
	elapsed := time.Since(began)
	close(stop)
	<-monitored
	time.Sleep(2 * time.Second)
	after, e := c.rss()
	if e != nil {
		return e
	}
	var late map[string]int
	if idle > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(idle):
		}
		late, e = c.rss()
		if e != nil {
			return e
		}
	}
	m.mu.Lock()
	duplicates := 0
	for _, calls := range m.ids {
		duplicates += calls - 1
	}
	m.mu.Unlock()
	passed := unexpected == 0 && n == total && atFault == int64(total) && fixtureAtFault == int64(total) && samples > 0 && duplicates == 0 && m.engine.Load() == 0 && m.engineCalls.Load() == int64(total+killed) && m.probes.Load() == int64(killed) && m.abandoned.Load() == int64(interrupts+aborted)
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(result{
		"passed": passed, "time_utc": time.Now().UTC().Format(time.RFC3339), "platform": runtime.GOOS + "/" + runtime.GOARCH, "go": runtime.Version(),
		"workload": "loopback only, synthetic OpenAI SSE, 4kB input, one content event every 100ms, 5..20s", "production_tokens": 0,
		"relay_processes": count, "primary_provider_processes": count, "standby_provider_processes": killed, "api_processes": 2 * count,
		"requested_streams": total, "peak_concurrent_after_first_content": m.peak.Load(), "open_streams_at_injection_or_checkpoint": atFault,
		"fixture_peak_concurrent": m.enginePeak.Load(), "fixture_open_at_checkpoint": fixtureAtFault, "checkpoint_ms": faultAt.Milliseconds(),
		"provider_sigkills": killed, "aborts_requested": len(aborts), "verified_completions": verified, "client_aborts": aborted, "dropped_on_kill": interrupts,
		"fresh_calls_on_standby": recovered, "unexpected_outcomes": unexpected, "outcomes": byMode,
		"first_content_ms": millis(fast), "completed_duration_ms": millis(latency), "interruption_signal_after_kill_ms": millis(failDelay), "standby_ready_after_kill_ms": millis(failovers), "standby_completion_ms": millis(recovery),
		"content_chunks_including_probes": deltas, "fixture_calls": m.engineCalls.Load(), "fixture_terminated_early": m.abandoned.Load(), "fixture_active_after_drain": m.engine.Load(), "repeated_prompt_ids": duplicates,
		"elapsed_ms": elapsed.Milliseconds(),
		"rss_kib":    result{"baseline": base, "additional_observation_seconds": idle.Seconds(), "after_additional_idle": late, "sampled_peaks": peaks, "two_seconds_after_drain": after, "sample_period_ms": 250, "samples": samples, "incomplete_samples_discarded": missed},
	}); err != nil {
		return err
	}
	if !passed {
		return errors.New("stress limits or expected outcomes not met")
	}
	return nil
}
func main() {
	binary := flag.String("binary", "./bin/weightlink-v2", "installed local executable")
	shards := flag.Int("shards", 16, "1..16 loopback relay groups, each with 64 streams")
	faults := flag.Bool("faults", true, "kill selected disposable workers and cancel selected HTTP clients")
	idle := flag.Duration("idle", 0, "additional idle memory observation after the two second sample (up to 180s)")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	path, e := filepath.Abs(*binary)
	if e == nil {
		e = run(ctx, path, *shards, *faults, *idle)
	}
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}
