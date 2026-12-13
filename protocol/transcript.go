package protocol

import (
	"errors"
	"sync"
	"time"

	pb "weightlink/gen/weightlink/v2"
	"weightlink/wire"
)

func receiptBytes(r *pb.Receipt) []byte {
	return wire.Frame(Version+"/receipt", r.Id, r.Provider, r.EncryptionKey, r.Model, r.InputHash, r.OutputHash,
		decimal(r.Finished), decimal(r.PromptTokens), decimal(r.CompletionTokens), decimal(r.CachedTokens), bit(r.Simulation))
}

func counters(r *pb.Receipt) wire.Usage {
	return wire.Usage{Prompt: int64(r.PromptTokens), Completion: int64(r.CompletionTokens), Cached: int64(r.CachedTokens)}
}

// VerifyReceipt checks an archived provider statement, with no freshness
// check. Check the complete transcript to verify the two commitments.
func VerifyReceipt(r *pb.Receipt) error {
	if r == nil || len(r.ProtoReflect().GetUnknown()) != 0 || raw(r.Id, 16) == nil || raw(r.Provider, 32) == nil ||
		raw(r.EncryptionKey, 32) == nil || !wire.ValidModel(r.Model) ||
		raw(r.InputHash, 32) == nil || raw(r.OutputHash, 32) == nil || r.Finished <= 0 || counters(r).Validate() != nil {
		return errors.New("invalid receipt fields")
	}
	if !authentic(r.Provider, r.Signature, receiptBytes(r)) {
		return errors.New("invalid receipt signature")
	}
	return nil
}

// Transcript tracks the public commitments for a single query. It never
// retains ciphertext, session keys or message contents.
type Transcript struct {
	mu                                 sync.Mutex
	id, provider, encryptionKey, model string
	simulation                         bool
	input, previous                    string
	next                               uint32
	size                               int
	done                               bool
}

func NewTranscript(q *pb.Query, simulation bool) (*Transcript, error) {
	if err := ValidateQuery(q); err != nil {
		return nil, err
	}
	h := digest(Version+"/input", q.Id, q.Provider, q.EncryptionKey, q.Model, q.RegistrationSignature,
		b64.EncodeToString(q.Encapsulated), b64.EncodeToString(q.Ciphertext))
	return &Transcript{id: q.Id, provider: q.Provider, encryptionKey: q.EncryptionKey, model: q.Model,
		simulation: simulation, input: h, previous: h}, nil
}

const chunkOverhead = 12 + 16

func (t *Transcript) aad(final bool) []byte {
	return wire.Frame(Version+"/chunk", t.id, decimal(t.next), bit(final), t.previous)
}

func (t *Transcript) output(c *pb.Chunk) string {
	return digest(Version+"/output", t.previous, decimal(t.next), bit(c.Final), b64.EncodeToString(c.Ciphertext))
}

// Validate before decrypting or advancing. A receiver authenticates its
// plaintext and checks the counters before committing this transition.
func (t *Transcript) inspect(c *pb.Chunk, now time.Time) (string, error) {
	if t.id == "" || t.done || c == nil || len(c.ProtoReflect().GetUnknown()) != 0 ||
		c.Id != t.id || c.Index != t.next || c.Final != (c.Receipt != nil) {
		return "", errors.New("unexpected chunk, index or receipt")
	}
	n := len(c.Ciphertext) - chunkOverhead
	if n < 1 || n > MaxFinalBytes || (!c.Final && (t.next >= MaxDeltas || n > wire.MaxAnswerBytes-t.size)) {
		return "", errors.New("invalid chunk size or stream limit exceeded")
	}
	h := t.output(c)
	if c.Final {
		r := c.Receipt
		if r.Id != t.id || r.Provider != t.provider || r.EncryptionKey != t.encryptionKey || r.Model != t.model ||
			r.Simulation != t.simulation || r.InputHash != t.input || r.OutputHash != h ||
			r.Finished < now.Unix()-60 || r.Finished > now.Unix()+30 {
			return "", errors.New("stale or unrelated receipt")
		}
		if err := VerifyReceipt(r); err != nil {
			return "", err
		}
	}
	return h, nil
}

func (t *Transcript) commit(c *pb.Chunk, h string) {
	t.next++
	t.previous = h
	t.done = c.Final
	if !c.Final {
		t.size += len(c.Ciphertext) - chunkOverhead
	}
}

// Check advances the ordered transcript. Intermediaries can authenticate the
// encrypted stream only upon acceptance of a final chunk containing a receipt.
// EOF before a successful final chunk is an incomplete response.
func (t *Transcript) Check(c *pb.Chunk, now time.Time) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	h, err := t.inspect(c, now)
	if err != nil {
		return err
	}
	t.commit(c, h)
	return nil
}
