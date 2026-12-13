package main

import (
	"connectrpc.com/connect"
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	pb "weightlink/gen/weightlink/v2"
	"weightlink/gen/weightlink/v2/pbconnect"
	"weightlink/protocol"
	"weightlink/wire"
)

func localHost(host string) bool {
	return host == "localhost" || net.ParseIP(host).IsLoopback()
}

func loadKey(path string) (ed25519.PrivateKey, error) {
	if path == "" {
		_, key, err := ed25519.GenerateKey(nil)
		return key, err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err == nil {
		_, key, err := ed25519.GenerateKey(nil)
		if err == nil {
			_, err = file.Write(key.Seed())
		}
		if err == nil {
			err = file.Sync()
		}
		if cerr := file.Close(); err == nil {
			err = cerr
		}
		if err == nil {
			err = syncParent(path)
		}
		return key, err
	}
	if !os.IsExist(err) {
		return nil, err
	}
	seed, err := privateRead(path)
	defer clear(seed)
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("could not read provider key")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

type relayTarget struct {
	origin string
	client *http.Client
	rpc    pbconnect.NetworkServiceClient
}

func target(address string) (*relayTarget, error) {
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" || (u.Path != "" && u.Path != "/") || strings.HasSuffix(u.Host, ":") ||
		(u.Scheme != "https" && u.Scheme != "wss" && !(u.Scheme == "http" && localHost(u.Hostname()))) {
		return nil, errors.New("use HTTPS or WSS origins, or HTTP on loopback")
	}
	if port := u.Port(); port != "" {
		if n, e := strconv.Atoi(port); e != nil || n < 1 || n > 65535 {
			return nil, errors.New("invalid relay port")
		}
	}
	if u.Hostname() == "localhost" && u.Scheme == "http" {
		u.Host = strings.Replace(u.Host, "localhost", "127.0.0.1", 1)
	}
	u.Path = ""
	protocols := new(http.Protocols)
	protocols.SetHTTP2(true)
	protocols.SetUnencryptedHTTP2(u.Scheme == "http")
	tr := &http.Transport{Protocols: protocols, TLSHandshakeTimeout: 8 * time.Second, ResponseHeaderTimeout: 0,
		IdleConnTimeout: 45 * time.Second, MaxResponseHeaderBytes: 16384, DisableCompression: true,
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}, DialContext: (&net.Dialer{Timeout: 7 * time.Second, KeepAlive: 15 * time.Second}).DialContext}
	client := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if u.Scheme == "wss" {
		return socketTarget(u, &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}, DisableCompression: true}, CheckRedirect: client.CheckRedirect}), nil
	}
	return &relayTarget{u.String(), client, pbconnect.NewNetworkServiceClient(client, u.String(), connect.WithReadMaxBytes(2<<20), connect.WithSendMaxBytes(1<<20))}, nil
}

type route struct {
	*pb.Registration
	dest *relayTarget
	free uint32
}
type peer struct {
	previous map[string]*route
	pbconnect.UnimplementedNetworkServiceHandler
	relays        []*relayTarget
	pins          []string
	trust         *policy
	allowSim      bool
	onlySim       bool
	maxIn, maxOut uint64
	model         string
	mu            sync.Mutex
	known         map[string]*route
	ledger        *ledger
}

func (p *peer) eligible(r *pb.Registration) bool {
	return r != nil && (!p.onlySim || r.Simulation) && (p.allowSim || !r.Simulation) && (p.model == "" || p.model == r.Model) && (len(p.pins) == 0 || slices.Contains(p.pins, r.Provider)) &&
		r.InputPrice <= p.maxIn && r.OutputPrice <= p.maxOut && p.trust.allows(r, time.Now())
}

// Query all configured relays concurrently. A provider present on two relays
// is counted once. Never fail over after sending an encrypted question.
func (p *peer) directory(ctx context.Context) ([]*route, error) {
	ctx, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	type result struct {
		rows []*route
		ok   bool
	}
	ch := make(chan result, len(p.relays))
	for _, dest := range p.relays {
		go func() {
			list, err := dest.rpc.List(ctx, connect.NewRequest(&pb.ListRequest{}))
			if err != nil || len(list.Msg.Listings) > 512 {
				ch <- result{}
				return
			}
			good := result{ok: true}
			for _, l := range list.Msg.Listings {
				r := l.Registration
				if r == nil || l.Available > r.Concurrency || protocol.VerifyRegistration(r, time.Now()) != nil || !p.eligible(r) {
					continue
				}
				good.rows = append(good.rows, &route{r, dest, l.Available})
			}
			ch <- good
		}()
	}
	set := map[string]*route{}
	online := false
	for range p.relays {
		res := <-ch
		online = online || res.ok
		for _, r := range res.rows {
			old := set[r.Provider]
			if old == nil || r.Sequence > old.Sequence || r.Sequence == old.Sequence && (r.free > old.free || r.free == old.free && r.dest.origin < old.dest.origin) {
				set[r.Provider] = r
			}
		}
	}
	if !online {
		return nil, errors.New("all relays unavailable")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.known == nil {
		p.known = map[string]*route{}
		p.previous = map[string]*route{}
	}
	for sig, r := range p.previous {
		if r.Expires <= time.Now().Unix() {
			delete(p.previous, sig)
		}
	}
	for k, r := range p.known {
		if r.Expires <= time.Now().Unix() {
			delete(p.known, k)
		}
	}
	out := make([]*route, 0, len(set))
	for key, r := range set {
		if prev := p.known[key]; prev != nil && (prev.Sequence > r.Sequence || prev.Sequence == r.Sequence && prev.Signature != r.Signature) {
			continue
		}
		if len(p.known) >= 4096 && p.known[key] == nil {
			continue
		}
		if prev := p.known[key]; prev != nil && prev.Signature != r.Signature && len(p.previous) < 4096 {
			p.previous[prev.Signature] = prev
		}
		p.known[key] = r
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Provider < out[j].Provider })
	return out, nil
}
func choose(routes []*route, model string, maxTokens int) (*route, error) {
	var best *route
	for _, r := range routes {
		if r.free == 0 || r.Model != model || int(r.ContextTokens) <= maxTokens {
			continue
		}
		if best == nil || r.InputPrice+r.OutputPrice < best.InputPrice+best.OutputPrice ||
			r.InputPrice+r.OutputPrice == best.InputPrice+best.OutputPrice && r.free > best.free {
			best = r
		}
	}
	if best == nil {
		return nil, errors.New("no eligible idle provider with room for that output limit")
	}
	return best, nil
}
func (p *peer) List(ctx context.Context, req *connect.Request[pb.ListRequest]) (*connect.Response[pb.ListResponse], error) {
	routes, err := p.directory(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeUnavailable, err)
	}
	out := &pb.ListResponse{}
	for _, r := range routes {
		out.Listings = append(out.Listings, &pb.Listing{Registration: r.Registration, Available: r.free})
	}
	return connect.NewResponse(out), nil
}
func (p *peer) registered(q *pb.Query) *route {
	p.mu.Lock()
	defer p.mu.Unlock()
	r := p.known[q.Provider]
	if r != nil && q.RegistrationSignature != r.Signature {
		prior := p.previous[q.RegistrationSignature]
		if prior == nil || r.Provider != prior.Provider || prior.EncryptionKey != r.EncryptionKey || prior.Model != r.Model {
			return nil
		}
		r = prior
	}
	if r == nil || q.RegistrationSignature != r.Signature || q.Model != r.Model || q.EncryptionKey != r.EncryptionKey {
		return nil
	}
	return r
}
func (p *peer) stream(ctx context.Context, r *route, q *pb.Query, consume func(*pb.Chunk) error) error {
	if r == nil || protocol.VerifyRegistration(r.Registration, time.Now()) != nil || !p.eligible(r.Registration) {
		return errors.New("registration changed or no approval")
	}
	ctx, cancel := context.WithTimeout(ctx, 245*time.Second)
	defer cancel()
	stream, err := r.dest.rpc.Generate(ctx, connect.NewRequest(q))
	if err != nil {
		return errors.New("provider rejected request")
	}
	defer stream.Close()
	chain, err := protocol.NewTranscript(q, r.Simulation)
	if err != nil {
		return err
	}
	var final *pb.Chunk
	for stream.Receive() {
		c := stream.Msg()
		if chain.Check(c, time.Now()) != nil || !p.trust.allows(r.Registration, time.Now()) {
			return errors.New("invalid stream or authorization expired")
		}
		if c.Final {
			final = c
			continue
		}
		if err := consume(c); err != nil {
			return err
		}
	}
	if stream.Err() != nil || final == nil || final.Receipt == nil || protocol.VerifyReceipt(final.Receipt) != nil {
		return errors.New("incomplete response or invalid signature")
	}
	rr := final.Receipt
	if rr.Id != q.Id || rr.Provider != r.Provider || rr.EncryptionKey != r.EncryptionKey || rr.Model != r.Model || rr.Simulation != r.Simulation || rr.PromptTokens+rr.CompletionTokens > r.ContextTokens ||
		(p.trust != nil && p.trust.covering(r.Registration, time.Now(), rr.Finished) == nil) {
		return errors.New("receipt binding or approval rejected")
	}
	return consume(final)
}

// Installed browser gateway. Transport wrappers never receive the plaintext or HPKE secret.
func (p *peer) Generate(ctx context.Context, req *connect.Request[pb.Query], dst *connect.ServerStream[pb.Chunk]) error {
	q := req.Msg
	if protocol.ValidateQuery(q) != nil {
		return connect.NewError(connect.CodeInvalidArgument, errors.New("invalid query"))
	}
	if err := p.stream(ctx, p.registered(q), q, dst.Send); err != nil {
		return connect.NewError(connect.CodeUnavailable, errors.New("response could not be delivered"))
	}
	return nil
}
func (p *peer) ask(ctx context.Context, r *route, chat wire.Chat, emit func(string) error) (wire.Answer, *entry, error) {
	var answer wire.Answer
	q, reader, err := protocol.Seal(r.Registration, chat)
	if err != nil {
		return answer, nil, err
	}
	var record *entry
	err = p.stream(ctx, r, q, func(c *pb.Chunk) error {
		delta, done, e := reader.Read(c)
		if e != nil {
			return e
		}
		if done != nil {
			if e = done.ValidateFor(chat); e != nil {
				return e
			}
			g := p.trust.covering(r.Registration, time.Now(), c.Receipt.Finished)
			if p.trust != nil && g == nil {
				return errors.New("approval revoked")
			}
			answer = *done
			record = &entry{Receipt: c.Receipt, Grant: g}
		}
		if delta != "" && emit != nil {
			return emit(delta)
		}
		return nil
	})
	if err != nil {
		return wire.Answer{}, nil, err
	}
	if record == nil {
		return wire.Answer{}, nil, errors.New("missing completion")
	}
	if p.ledger != nil {
		if err = p.ledger.write(record); err != nil {
			return wire.Answer{}, nil, fmt.Errorf("record receipt: %w", err)
		}
	}
	return answer, record, nil
}
