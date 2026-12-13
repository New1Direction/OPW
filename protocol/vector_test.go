package protocol

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hpke"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	pb "weightlink/gen/weightlink/v2"
	"weightlink/wire"
)

// Ephemeral test-only keys and simulated counters for the browser implementation.
// The proto messages use protobuf JSON, while response_key and provider_private
// use the protocol's raw base64url encoding.
type vector struct {
	Now          int64             `json:"now"`
	Private      string            `json:"provider_private"`
	Key          string            `json:"response_key"`
	Registration json.RawMessage   `json:"registration"`
	Query        json.RawMessage   `json:"query"`
	Chunks       []json.RawMessage `json:"chunks"`
	Chat         wire.Chat         `json:"chat"`
	Answer       wire.Answer       `json:"answer"`
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func node(t *testing.T) (*pb.Registration, *ecdh.PrivateKey, ed25519.PrivateKey) {
	t.Helper()
	_, k, err := ed25519.GenerateKey(rand.Reader)
	must(t, err)
	sk, err := ecdh.X25519().GenerateKey(rand.Reader)
	must(t, err)
	weights := sha256.Sum256([]byte("simulated-public-test-vector"))
	r := &pb.Registration{Name: "Café β", EncryptionKey: b64.EncodeToString(sk.PublicKey().Bytes()),
		Model: "weightlink/example:sim", WeightsSha256: b64.EncodeToString(weights[:]),
		ContextTokens: 32768, Concurrency: 4, InputPrice: 19, OutputPrice: 47, Sequence: 123456789123456789,
		Expires: time.Now().Unix() + 300, Simulation: true}
	must(t, SignRegistration(r, k))
	return r, sk, k
}

func recipient(t *testing.T, sk *ecdh.PrivateKey, q *pb.Query) *hpke.Recipient {
	t.Helper()
	key, err := hpke.NewDHKEMPrivateKey(sk)
	must(t, err)
	ctx, err := hpke.NewRecipient(q.Encapsulated, key, hpke.HKDFSHA256(), hpke.AES128GCM(), info(q))
	must(t, err)
	return ctx
}

func makeBrowserVector(t *testing.T) []byte {
	t.Helper()
	encode := func(msg proto.Message) json.RawMessage {
		data, err := protojson.Marshal(msg)
		must(t, err)
		return data
	}
	r, sk, k := node(t)
	v := vector{Registration: encode(r), Private: b64.EncodeToString(sk.Bytes()),
		Chat:   wire.Chat{Messages: []wire.Message{{Role: "user", Content: "What is 2 + 2?"}}, MaxTokens: 16},
		Answer: wire.Answer{Content: "Four ✓", FinishReason: "stop", Usage: &wire.Usage{Prompt: 12, Completion: 3, Cached: 2}}}
	q, _, err := Seal(r, v.Chat)
	must(t, err)
	v.Query = encode(q)
	key, err := recipient(t, sk, q).Export(Version+"/response", 16)
	must(t, err)
	v.Key = b64.EncodeToString(key)
	_, writer, err := Open(r, q, sk, k)
	must(t, err)
	for _, delta := range []string{"Four", " ✓"} {
		c, err := writer.Push(delta)
		must(t, err)
		v.Chunks = append(v.Chunks, encode(c))
	}
	last, err := writer.Finish(v.Answer)
	must(t, err)
	v.Now = last.Receipt.Finished
	v.Chunks = append(v.Chunks, encode(last))
	data, err := json.MarshalIndent(v, "", "  ")
	must(t, err)
	return data
}

func TestBrowserVector(t *testing.T) {
	data := makeBrowserVector(t)
	// The Node test creates and removes its own temporary directory. Never
	// overwrite an existing file or keep an example private key in source.
	if dir := os.Getenv("WEIGHTLINK_TEST_VECTOR_DIR"); dir != "" {
		f, err := os.OpenFile(filepath.Join(dir, "vector.json"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		must(t, err)
		_, err = f.Write(data)
		closeErr := f.Close()
		must(t, err)
		must(t, closeErr)
	}
	var v vector
	must(t, json.Unmarshal(data, &v))
	now := time.Unix(v.Now, 0)
	var r pb.Registration
	var q pb.Query
	must(t, protojson.Unmarshal(v.Registration, &r))
	must(t, protojson.Unmarshal(v.Query, &q))
	must(t, VerifyRegistration(&r, now))
	if r.Signature != q.RegistrationSignature {
		t.Fatal("different registrations")
	}
	sk, err := ecdh.X25519().NewPrivateKey(raw(v.Private, 32))
	must(t, err)
	ctx := recipient(t, sk, &q)
	plain, err := ctx.Open(nil, q.Ciphertext)
	must(t, err)
	var chat wire.Chat
	must(t, decodeJSON(plain, &chat))
	if !reflect.DeepEqual(chat, v.Chat) {
		t.Fatal("query mismatch")
	}
	key, err := ctx.Export(Version+"/response", 16)
	must(t, err)
	if v.Key != b64.EncodeToString(key) {
		t.Fatal("response key mismatch")
	}
	s, err := newStream(&q, &r, ctx, plain)
	must(t, err)
	var content string
	for _, encoded := range v.Chunks {
		var c pb.Chunk
		must(t, protojson.Unmarshal(encoded, &c))
		aad := s.t.aad(c.Final)
		must(t, s.t.Check(&c, now))
		b, err := s.aead.Open(nil, nil, c.Ciphertext, aad)
		must(t, err)
		if c.Final {
			var a wire.Answer
			must(t, decodeJSON(b, &a))
			must(t, a.ValidateFor(chat))
			if !reflect.DeepEqual(a, v.Answer) || content != a.Content || counters(c.Receipt) != *a.Usage {
				t.Fatal("final answer mismatch")
			}
		} else {
			content += string(b)
		}
	}
	if !s.t.done {
		t.Fatal("missing receipt")
	}
}
