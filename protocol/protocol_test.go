package protocol

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	pb "weightlink/gen/weightlink/v2"
	"weightlink/wire"
)

func chat() wire.Chat {
	return wire.Chat{Messages: []wire.Message{{Role: "user", Content: "private question"}}, MaxTokens: 64}
}
func answer(s string) wire.Answer {
	return wire.Answer{Content: s, FinishReason: "stop", Usage: &wire.Usage{Prompt: 27, Completion: 5, Cached: 7}}
}
func sessions(t *testing.T) (*pb.Query, *Reader, *Writer) {
	t.Helper()
	r, sk, k := node(t)
	q, reader, err := Seal(r, chat())
	must(t, err)
	got, writer, err := Open(r, q, sk, k)
	must(t, err)
	if !reflect.DeepEqual(chat(), got) {
		t.Fatal("incorrect query")
	}
	return q, reader, writer
}

func TestSigningKeyFilter(t *testing.T) {
	r, _, _ := node(t)
	if !ValidSigningKey(r.Provider) || ValidSigningKey(r.Provider+"=") {
		t.Fatal("unexpected public key encoding check")
	}
	for _, s := range []string{
		"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", "AQAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
		"7P_______________________________________38", "7f_______________________________________38",
		"JuiVj8KyJ7BFw_SJ8u-Y8NXfrAXTxjM5sTgCiG1T_AU", "xxdqcD1N2E-6PAt2DRBnDyogU_osOczGTsf9d5KsA3o",
	} {
		key := raw(s, 32)
		for _, sign := range []byte{0, 128} {
			key[31] |= sign
			if ValidSigningKey(b64.EncodeToString(key)) {
				t.Fatal("accepted weak or noncanonical identity")
			}
		}
	}
	// The identity point cannot authenticate the owner of a registration.
	r.Provider = "AQAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	r.Signature = b64.EncodeToString(append([]byte{1}, make([]byte, 63)...))
	if VerifyRegistration(r, time.Now()) == nil {
		t.Fatal("accepted an identity-point registration")
	}
}

func TestRegistrationAndJoin(t *testing.T) {
	r, _, k := node(t)
	now := time.Unix(r.Expires-300, 0)
	must(t, VerifyRegistration(r, now))
	must(t, VerifyRegistration(r, now.Add(-30*time.Second)))
	if VerifyRegistration(r, now.Add(-31*time.Second)) == nil || VerifyRegistration(r, now.Add(300*time.Second)) == nil {
		t.Fatal("accepted an expired or future registration")
	}
	if SignRegistration(nil, k) == nil || SignRegistration(r, nil) == nil || VerifyRegistration(nil, now) == nil {
		t.Fatal("accepted a missing registration or key")
	}
	for name, mutate := range map[string]func(*pb.Registration){
		"signature":   func(x *pb.Registration) { x.Signature = r.Signature + "=" },
		"id":          func(x *pb.Registration) { x.Provider = r.EncryptionKey },
		"model":       func(x *pb.Registration) { x.Model += "x" },
		"name":        func(x *pb.Registration) { x.Name += "x" },
		"key":         func(x *pb.Registration) { x.EncryptionKey = r.WeightsSha256 },
		"weights":     func(x *pb.Registration) { x.WeightsSha256 = r.EncryptionKey },
		"concurrency": func(x *pb.Registration) { x.Concurrency++ },
		"context":     func(x *pb.Registration) { x.ContextTokens++ },
		"input":       func(x *pb.Registration) { x.InputPrice++ },
		"output":      func(x *pb.Registration) { x.OutputPrice++ },
		"sequence":    func(x *pb.Registration) { x.Sequence++ },
		"expiry":      func(x *pb.Registration) { x.Expires-- },
		"simulation":  func(x *pb.Registration) { x.Simulation = !x.Simulation },
	} {
		x := proto.CloneOf(r)
		mutate(x)
		if VerifyRegistration(x, now) == nil {
			t.Errorf("accepted changed %s", name)
		}
	}
	for name, mutate := range map[string]func(*pb.Registration){
		"name":              func(x *pb.Registration) { x.Name = "untrusted\nlabel" },
		"malformed digest":  func(x *pb.Registration) { x.WeightsSha256 = strings.Repeat("a", 42) + "B" },
		"bad key":           func(x *pb.Registration) { x.EncryptionKey += "=" },
		"concurrency":       func(x *pb.Registration) { x.Concurrency = MaxConcurrency + 1 },
		"zero context":      func(x *pb.Registration) { x.ContextTokens = 0 },
		"large context":     func(x *pb.Registration) { x.ContextTokens = MaxContextTokens + 1 },
		"input":             func(x *pb.Registration) { x.InputPrice = MaxPrice + 1 },
		"output":            func(x *pb.Registration) { x.OutputPrice = MaxPrice + 1 },
		"sequence":          func(x *pb.Registration) { x.Sequence = 0 },
		"sequence overflow": func(x *pb.Registration) { x.Sequence = MaxSequence + 1 },
	} {
		x := proto.CloneOf(r)
		mutate(x)
		if SignRegistration(x, k) == nil {
			t.Errorf("signed invalid %s", name)
		}
	}
	nonce := b64.EncodeToString(bytes.Repeat([]byte{2}, 16))
	join := &pb.Join{Registration: r, Proof: SignJoin(r, nonce, k)}
	must(t, VerifyJoin(join, nonce, now))
	if VerifyJoin(join, b64.EncodeToString(make([]byte, 16)), now) == nil || VerifyJoin(join, "", now) == nil ||
		VerifyJoin(nil, nonce, now) == nil || SignJoin(r, "invalid", k) != "" {
		t.Fatal("accepted wrong challenge")
	}
	r.InputPrice = MaxPrice
	r.Sequence = MaxSequence
	must(t, SignRegistration(r, k))
	must(t, VerifyRegistration(r, now))
	if VerifyJoin(join, nonce, now) == nil {
		t.Fatal("replayed proof for a different registration")
	}
}

func TestQueryTampering(t *testing.T) {
	r, sk, k := node(t)
	q, _, err := Seal(r, chat())
	must(t, err)
	second, _, err := Seal(r, chat())
	must(t, err)
	if q.Id == second.Id || bytes.Equal(q.Encapsulated, second.Encapsulated) ||
		bytes.Equal(q.Ciphertext, second.Ciphertext) || bytes.Contains(q.Ciphertext, []byte("private question")) {
		t.Fatal("reused encryption material or leaked content")
	}
	_, wrongSK, wrongSign := node(t)
	if _, _, err = Open(r, q, wrongSK, k); err == nil {
		t.Fatal("accepted another decryption key")
	}
	if _, _, err = Open(r, q, sk, wrongSign); err == nil {
		t.Fatal("accepted another signing key")
	}
	if err := ValidateQuery(nil); err == nil {
		t.Fatal("accepted nil query")
	}
	for name, edit := range map[string]func(*pb.Query){
		"ID":            func(v *pb.Query) { v.Id = second.Id },
		"short ID":      func(v *pb.Query) { v.Id = "abc" },
		"provider":      func(v *pb.Query) { v.Provider = v.EncryptionKey },
		"key":           func(v *pb.Query) { v.EncryptionKey = v.Provider },
		"model":         func(v *pb.Query) { v.Model += "x" },
		"signature":     func(v *pb.Query) { v.RegistrationSignature = b64.EncodeToString(make([]byte, 64)) },
		"encapsulation": func(v *pb.Query) { v.Encapsulated = second.Encapsulated },
		"short key":     func(v *pb.Query) { v.Encapsulated = nil },
		"low order":     func(v *pb.Query) { clear(v.Encapsulated) },
		"ciphertext":    func(v *pb.Query) { v.Ciphertext[0] ^= 1 },
		"oversized":     func(v *pb.Query) { v.Ciphertext = make([]byte, MaxQueryBytes+17) },
		"too short":     func(v *pb.Query) { v.Ciphertext = make([]byte, 16) },
	} {
		bad := proto.CloneOf(q)
		edit(bad)
		if _, _, err := Open(r, bad, sk, k); err == nil {
			t.Errorf("accepted changed query %s", name)
		}
	}
	r.Sequence++
	must(t, SignRegistration(r, k))
	if _, _, err := Open(r, q, sk, k); err == nil {
		t.Fatal("accepted query bound to different sequence")
	}
	if _, _, err := Seal(r, wire.Chat{}); err == nil {
		t.Fatal("sealed invalid chat")
	}
}

func TestOrderedEncryptedStream(t *testing.T) {
	q, reader, writer := sessions(t)
	audit, err := NewTranscript(q, true)
	must(t, err)
	first, err := writer.Push("Hello ")
	must(t, err)
	second, err := writer.Push("世界")
	must(t, err)
	want := answer("Hello 世界")
	last, err := writer.Finish(want)
	must(t, err)
	if _, err := writer.Finish(want); err == nil {
		t.Fatal("writer finalized twice")
	}
	if _, err := writer.Push("extra"); err == nil {
		t.Fatal("writer appended after final")
	}
	bad := proto.CloneOf(first)
	bad.Ciphertext[0] ^= 1
	early := proto.CloneOf(first)
	early.Receipt = last.Receipt
	for _, unwanted := range []*pb.Chunk{nil, bad, early, second, last} {
		if _, _, err := reader.Read(unwanted); err == nil {
			t.Fatal("accepted a corrupted or unordered delta")
		}
	}
	for i, c := range []*pb.Chunk{first, second, last} {
		must(t, audit.Check(c, time.Now()))
		delta, final, err := reader.Read(c)
		must(t, err)
		if c.Final {
			if delta != "" || !reflect.DeepEqual(final, &want) {
				t.Fatal("incorrect final")
			}
		} else if delta != []string{"Hello ", "世界"}[i] || final != nil {
			t.Fatal("incorrect delta")
		}
		if _, _, err := reader.Read(c); err == nil {
			t.Fatal("client accepted replay")
		}
		if audit.Check(c, time.Now()) == nil {
			t.Fatal("relay accepted replay")
		}
	}
	// A relay cannot detect a changed, well-sized ciphertext until the signer
	// commits to all the deltas in the terminal receipt.
	audit, err = NewTranscript(q, true)
	must(t, err)
	must(t, audit.Check(bad, time.Now()))
	must(t, audit.Check(second, time.Now()))
	if audit.Check(last, time.Now()) == nil {
		t.Fatal("altered transcript verified")
	}
}

func TestReceiptBindings(t *testing.T) {
	r, sk, k := node(t)
	q, reader, err := Seal(r, chat())
	must(t, err)
	_, writer, err := Open(r, q, sk, k)
	must(t, err)
	last, err := writer.Finish(answer("private answer"))
	must(t, err)
	must(t, VerifyReceipt(last.Receipt))
	if VerifyReceipt(nil) == nil {
		t.Fatal("nil receipt verified")
	}
	bad := proto.CloneOf(last)
	bad.Receipt.Signature = r.Signature
	if VerifyReceipt(bad.Receipt) == nil {
		t.Fatal("wrong signature verified")
	}
	for label, edit := range map[string]func(*pb.Receipt){
		"id":             func(x *pb.Receipt) { x.Id = b64.EncodeToString(make([]byte, 16)) },
		"model":          func(x *pb.Receipt) { x.Model = "other" },
		"key":            func(x *pb.Receipt) { x.EncryptionKey = r.Provider },
		"input":          func(x *pb.Receipt) { x.InputHash = x.OutputHash },
		"output":         func(x *pb.Receipt) { x.OutputHash = x.InputHash },
		"expired":        func(x *pb.Receipt) { x.Finished -= 90 },
		"future":         func(x *pb.Receipt) { x.Finished += 90 },
		"usage mismatch": func(x *pb.Receipt) { x.CompletionTokens++ },
		"invalid count":  func(x *pb.Receipt) { x.CachedTokens = x.PromptTokens + 1 },
		"simulation":     func(x *pb.Receipt) { x.Simulation = false },
	} {
		altered := proto.CloneOf(last)
		edit(altered.Receipt)
		altered.Receipt.Signature = signature(k, receiptBytes(altered.Receipt))
		if _, _, err := reader.Read(altered); err == nil {
			t.Errorf("accepted signed %s substitution", label)
		}
	}
	missing := proto.CloneOf(last)
	missing.Receipt = nil
	if _, _, err = reader.Read(missing); err == nil {
		t.Fatal("accepted unsigned final")
	}
	_, a, err := reader.Read(last)
	must(t, err)
	if a == nil || a.Content != "private answer" {
		t.Fatal("missing unstreamed text")
	}
}

func TestStreamBoundsAndMaliciousFinal(t *testing.T) {
	_, reader, w := sessions(t)
	for _, delta := range []string{"", "\xff", strings.Repeat("x", wire.MaxAnswerBytes+1)} {
		if _, err := w.Push(delta); err == nil {
			t.Fatal("wrote invalid delta")
		}
	}
	part, err := w.Push("one")
	must(t, err)
	_, _, err = reader.Read(part)
	must(t, err)
	for _, invalid := range []wire.Answer{
		answer("two"), {Error: "error"}, {Content: "one", FinishReason: "stop"},
		{Content: "one", Usage: answer("a").Usage},
		{Content: "one", FinishReason: "stop", Usage: &wire.Usage{Prompt: 4, Completion: 65}},
	} {
		if _, err := w.Finish(invalid); err == nil {
			t.Fatal("sent invalid answer")
		}
	}
	// Bypass the local writer's checks to model a dishonest provider.
	inconsistent := answer("two")
	payload, err := json.Marshal(inconsistent)
	must(t, err)
	c := w.seal(payload, inconsistent.Usage)
	if _, _, err = reader.Read(c); err == nil {
		t.Fatal("accepted a validly signed, inconsistent final text")
	}

	_, reader, w = sessions(t)
	large := strings.Repeat("x", wire.MaxAnswerBytes)
	chunk, err := w.Push(large)
	must(t, err)
	_, _, err = reader.Read(chunk)
	must(t, err)
	if _, err = w.Push("x"); err == nil {
		t.Fatal("exceeded stream byte cap")
	}
	end, err := w.Finish(answer(large))
	must(t, err)
	_, _, err = reader.Read(end)
	must(t, err)
}

func TestToolResponse(t *testing.T) {
	r, sk, k := node(t)
	c := chat()
	c.Tools = []wire.Tool{{Type: "function", Function: wire.FunctionSpec{Name: "lookup"}}}
	c.ToolChoice = json.RawMessage(`"required"`)
	q, reader, err := Seal(r, c)
	must(t, err)
	got, w, err := Open(r, q, sk, k)
	must(t, err)
	got.Tools[0].Function.Name = "unauthorized"
	c.Tools[0].Function.Name = "unauthorized"
	a := answer("")
	a.FinishReason = "tool_calls"
	a.ToolCalls = &wire.Calls{{ID: "unique", Type: "function", Function: wire.FunctionCall{Name: "unauthorized", Arguments: `{"n":1}`}}}
	if _, err := w.Finish(a); err == nil {
		t.Fatal("allowed backend to mutate declared tools")
	}
	(*a.ToolCalls)[0].Function.Name = "lookup"
	last, err := w.Finish(a)
	must(t, err)
	_, out, err := reader.Read(last)
	must(t, err)
	if !reflect.DeepEqual(out, &a) {
		t.Fatal("tool request altered")
	}
}

func TestConcurrentFinal(t *testing.T) {
	_, reader, w := sessions(t)
	last, err := w.Finish(answer("done"))
	must(t, err)
	var wg sync.WaitGroup
	results := make(chan bool, 12)
	for range cap(results) {
		wg.Go(func() {
			_, _, err := reader.Read(last)
			results <- err == nil
		})
	}
	wg.Wait()
	close(results)
	n := 0
	for ok := range results {
		if ok {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d simultaneous reads succeeded", n)
	}
}
