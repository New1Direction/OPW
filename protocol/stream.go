package protocol

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hpke"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	pb "weightlink/gen/weightlink/v2"
	"weightlink/wire"
)

// Reader and Writer are single-query state machines. Do not copy them.
type Reader struct{ *stream }
type Writer struct {
	*stream
	sign ed25519.PrivateKey
}
type stream struct {
	t             *Transcript
	aead          cipher.AEAD
	text          strings.Builder
	chat          wire.Chat
	contextTokens uint32
}

func info(q *pb.Query) []byte {
	return wire.Frame(Version+"/query", q.Id, q.Provider, q.EncryptionKey, q.Model, q.RegistrationSignature)
}

type exporter interface {
	Export(string, int) ([]byte, error)
}

func newStream(q *pb.Query, reg *pb.Registration, ctx exporter, plaintext []byte) (*stream, error) {
	t, err := NewTranscript(q, reg.Simulation)
	if err != nil {
		return nil, err
	}
	key, err := ctx.Export(Version+"/response", 16)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	// Hold a snapshot of the permitted tools and budget, independent of
	// any later modifications to the application's chat or backend inputs.
	var saved wire.Chat
	if err = json.Unmarshal(plaintext, &saved); err != nil {
		return nil, err
	}
	if saved.MaxTokens >= int(reg.ContextTokens) {
		return nil, errors.New("requested generation leaves no room for input")
	}
	return &stream{t: t, aead: aead, chat: saved, contextTokens: reg.ContextTokens}, nil
}

// Seal uses RFC 9180 Base mode with DHKEM(X25519, HKDF-SHA256), HKDF-SHA256
// and AES-128-GCM. Callers select and pin their desired provider before Seal.
func Seal(r *pb.Registration, chat wire.Chat) (*pb.Query, *Reader, error) {
	if err := VerifyRegistration(r, time.Now()); err != nil {
		return nil, nil, err
	}
	if err := chat.Validate(); err != nil {
		return nil, nil, err
	}
	data, err := json.Marshal(chat)
	if err != nil {
		return nil, nil, err
	}
	defer clear(data)
	pub, err := ecdh.X25519().NewPublicKey(raw(r.EncryptionKey, 32))
	if err != nil {
		return nil, nil, err
	}
	pk, err := hpke.NewDHKEMPublicKey(pub)
	if err != nil {
		return nil, nil, err
	}
	var id [16]byte
	rand.Read(id[:])
	q := &pb.Query{Id: b64.EncodeToString(id[:]), Provider: r.Provider, EncryptionKey: r.EncryptionKey,
		Model: r.Model, RegistrationSignature: r.Signature}
	enc, sender, err := hpke.NewSender(pk, hpke.HKDFSHA256(), hpke.AES128GCM(), info(q))
	if err != nil {
		return nil, nil, err
	}
	q.Encapsulated = enc
	q.Ciphertext, err = sender.Seal(nil, data)
	if err != nil {
		return nil, nil, err
	}
	s, err := newStream(q, r, sender, data)
	if err != nil {
		return nil, nil, err
	}
	return q, &Reader{s}, nil
}

func decodeJSON(data []byte, dst any) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if !utf8.Valid(data) || d.Decode(dst) != nil || d.Decode(new(any)) != io.EOF {
		return errors.New("malformed encrypted JSON")
	}
	return nil
}

// Open authenticates a query for this provider and registration. Before
// running inference the provider must also atomically reserve each accepted
// query ID until its registration expires. HPKE itself is replayable.
func Open(r *pb.Registration, q *pb.Query, sk *ecdh.PrivateKey, sign ed25519.PrivateKey) (wire.Chat, *Writer, error) {
	if err := VerifyRegistration(r, time.Now()); err != nil {
		return wire.Chat{}, nil, err
	}
	if err := ValidateQuery(q); err != nil {
		return wire.Chat{}, nil, err
	}
	if q.Provider != r.Provider || q.Model != r.Model || q.EncryptionKey != r.EncryptionKey ||
		q.RegistrationSignature != r.Signature || !validKey(sign) || public(sign) != r.Provider ||
		sk == nil || sk.Curve() != ecdh.X25519() || b64.EncodeToString(sk.PublicKey().Bytes()) != r.EncryptionKey {
		return wire.Chat{}, nil, errors.New("query or keys do not match registration")
	}
	k, err := hpke.NewDHKEMPrivateKey(sk)
	if err != nil {
		return wire.Chat{}, nil, err
	}
	recipient, err := hpke.NewRecipient(q.Encapsulated, k, hpke.HKDFSHA256(), hpke.AES128GCM(), info(q))
	if err != nil {
		return wire.Chat{}, nil, err
	}
	data, err := recipient.Open(nil, q.Ciphertext)
	if err != nil {
		return wire.Chat{}, nil, errors.New("query authentication failed")
	}
	defer clear(data)
	var chat wire.Chat
	if err = decodeJSON(data, &chat); err != nil {
		return wire.Chat{}, nil, err
	}
	if err = chat.Validate(); err != nil {
		return wire.Chat{}, nil, err
	}
	s, err := newStream(q, r, recipient, data)
	if err != nil {
		return wire.Chat{}, nil, err
	}
	return chat, &Writer{s, bytes.Clone(sign)}, nil
}

func (s *stream) checkAnswer(a wire.Answer) error {
	if a.Error != "" || a.Usage == nil || a.FinishReason == "" {
		return errors.New("expected a completed answer with usage and finish reason")
	}
	if err := a.ValidateFor(s.chat); err != nil {
		return err
	}
	if a.Usage.Prompt+a.Usage.Completion > int64(s.contextTokens) {
		return errors.New("reported usage exceeds the signed context limit")
	}
	if s.t.next > 0 && s.text.String() != a.Content {
		return errors.New("final answer disagrees with streamed text")
	}
	return nil
}

func (s *stream) close() {
	s.aead = nil
	s.text.Reset()
	s.chat = wire.Chat{}
}

func (w *Writer) seal(plaintext []byte, usage *wire.Usage) *pb.Chunk {
	t := w.t
	c := &pb.Chunk{Id: t.id, Index: t.next, Final: usage != nil}
	c.Ciphertext = w.aead.Seal(nil, nil, plaintext, t.aad(c.Final))
	h := t.output(c)
	if usage != nil {
		r := &pb.Receipt{Id: t.id, Provider: t.provider, EncryptionKey: t.encryptionKey, Model: t.model,
			InputHash: t.input, OutputHash: h, Finished: time.Now().Unix(), Simulation: t.simulation,
			PromptTokens: uint32(usage.Prompt), CompletionTokens: uint32(usage.Completion), CachedTokens: uint32(usage.Cached)}
		r.Signature = signature(w.sign, receiptBytes(r))
		c.Receipt = r
		clear(w.sign)
		w.close()
	}
	t.commit(c, h)
	return c
}

// Push emits one nonempty UTF-8 delta. The final answer must contain every
// delta in order. An unstreamed answer can go directly to Finish.
func (w *Writer) Push(delta string) (*pb.Chunk, error) {
	w.t.mu.Lock()
	defer w.t.mu.Unlock()
	if w.t.done || w.t.next >= MaxDeltas || len(delta) == 0 || len(delta) > wire.MaxAnswerBytes-w.t.size || !utf8.ValidString(delta) {
		return nil, errors.New("invalid delta, stream limit or closed writer")
	}
	w.text.WriteString(delta)
	return w.seal([]byte(delta), nil), nil
}

// Finish authenticates the full answer and counters and closes the writer.
func (w *Writer) Finish(answer wire.Answer) (*pb.Chunk, error) {
	w.t.mu.Lock()
	defer w.t.mu.Unlock()
	if w.t.done {
		return nil, errors.New("closed writer")
	}
	if err := w.checkAnswer(answer); err != nil {
		return nil, err
	}
	data, err := json.Marshal(answer)
	if err != nil {
		return nil, err
	}
	defer clear(data)
	return w.seal(data, answer.Usage), nil
}

// Read returns a delta or a terminal, fully validated answer. The final
// answer includes all preceding text. Do not append it to the deltas.
func (r *Reader) Read(c *pb.Chunk) (string, *wire.Answer, error) {
	t := r.t
	t.mu.Lock()
	defer t.mu.Unlock()
	h, err := t.inspect(c, time.Now())
	if err != nil {
		return "", nil, err
	}
	data, err := r.aead.Open(nil, nil, c.Ciphertext, t.aad(c.Final))
	if err != nil {
		return "", nil, errors.New("chunk authentication failed")
	}
	defer clear(data)
	if !c.Final {
		if !utf8.Valid(data) {
			return "", nil, errors.New("invalid UTF-8 delta")
		}
		r.text.Write(data)
		t.commit(c, h)
		return string(data), nil, nil
	}
	var a wire.Answer
	if err = decodeJSON(data, &a); err != nil {
		return "", nil, err
	}
	if err = r.checkAnswer(a); err != nil {
		return "", nil, err
	}
	if counters(c.Receipt) != *a.Usage {
		return "", nil, errors.New("receipt counters disagree with encrypted usage")
	}
	t.commit(c, h)
	r.close()
	return "", &a, nil
}
