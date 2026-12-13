// Package credits implements provider-local prepaid balances. Amounts are
// integer micro-USD accounting units. No external funds move here.
package credits

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"sync"
	"time"

	bolt "go.etcd.io/bbolt"
	pb "weightlink/gen/weightlink/v2"
	"weightlink/protocol"
	"weightlink/wire"
)

const holdSeconds = 240

var (
	enc     = base64.RawURLEncoding.Strict()
	caps    = []byte("caps")
	holds   = []byte("holds")
	history = []byte("history")
	outbox  = []byte("outbox")
	meta    = []byte("meta")
	header  = []byte("weightlink-credits-1")
	denied  = errors.New("invalid, expired or unavailable credit")
	corrupt = errors.New("inconsistent credit ledger")
)

type Store struct {
	db    *bolt.DB
	drain sync.Mutex
}

type account struct {
	Provider string
	Issued   uint64
}

type credit struct {
	Model                 string
	Amount, MaxIn, MaxOut uint64
	Expires               int64
	Hold                  string
	Spent                 bool
}

type reservation struct {
	Cap, Input   string
	Registration *pb.Registration
	Start        int64
}

type entry struct {
	Reservation  reservation
	Receipt      *pb.Receipt // nil for a refund
	Cost         uint64
	Acknowledged bool
}

func put(b *bolt.Bucket, k string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return b.Put([]byte(k), data)
}

func get(b *bolt.Bucket, k string, v any) error {
	data := b.Get([]byte(k))
	if data == nil {
		return denied
	}
	if json.Unmarshal(data, v) != nil {
		return corrupt
	}
	return nil
}

// Open acquires exclusive ownership. An interrupted reservation without a
// committed receipt can no longer complete, so its owner can reclaim it.
func Open(path string) (*Store, error) {
	db, err := bolt.Open(path, 0600, &bolt.Options{Timeout: 250 * time.Millisecond, OpenFile: privateFile})
	if err != nil {
		return nil, err
	}
	err = db.Update(func(tx *bolt.Tx) error {
		if tx.Bucket(meta) == nil {
			if k, _ := tx.Cursor().First(); k != nil {
				return corrupt
			}
			for _, b := range [][]byte{meta, caps, holds, history, outbox} {
				if _, err := tx.CreateBucket(b); err != nil {
					return err
				}
			}
			return put(tx.Bucket(meta), string(header), account{})
		}
		for _, b := range [][]byte{caps, holds, history, outbox} {
			if tx.Bucket(b) == nil {
				return corrupt
			}
		}
		var a account
		if err := get(tx.Bucket(meta), string(header), &a); err != nil {
			return err
		}
		// Delete only after iteration. bbolt cursors can skip a successor
		// when deleting their current element.
		var ids []string
		err := tx.Bucket(holds).ForEach(func(k, _ []byte) error {
			ids = append(ids, string(k))
			return nil
		})
		if err != nil {
			return err
		}
		for _, id := range ids {
			if err := refund(tx, id); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		var d *os.File
		d, err = os.Open(filepath.Dir(path))
		if err == nil {
			err = d.Sync()
			d.Close()
		}
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func digest(fields ...string) string {
	h := sha256.Sum256(wire.Frame(fields...))
	return enc.EncodeToString(h[:])
}

func valid(s string, n int) bool {
	if len(s) != enc.EncodedLen(n) {
		return false
	}
	b, err := enc.DecodeString(s)
	return err == nil && len(b) == n
}

// SpendSecret derives the proof sent inside the sealed request. Keep the
// original capability offline for reclaiming refunds and unused value.
func SpendSecret(token string) (string, error) {
	if !valid(token, 32) {
		return "", denied
	}
	return digest(protocol.Version+"/credits/spend", token), nil
}

func lookup(proof string) string { return digest(protocol.Version+"/credits/store", proof) }

func mint(tx *bolt.Tx, c credit) (string, error) {
	var b [32]byte
	rand.Read(b[:])
	token := enc.EncodeToString(b[:])
	proof, _ := SpendSecret(token)
	id := lookup(proof)
	if tx.Bucket(caps).Get([]byte(id)) != nil {
		return "", corrupt
	}
	return token, put(tx.Bucket(caps), id, c)
}

func (s *Store) Issue(provider, model string, amount uint64, expires time.Time) (string, error) {
	return s.IssueCapped(provider, model, amount, expires, protocol.MaxPrice, protocol.MaxPrice)
}

func (s *Store) IssueCapped(provider, model string, amount uint64, expires time.Time, maxIn, maxOut uint64) (string, error) {
	if !protocol.ValidSigningKey(provider) || !wire.ValidModel(model) || amount == 0 || expires.Unix() <= time.Now().Unix() || maxIn > protocol.MaxPrice || maxOut > protocol.MaxPrice {
		return "", denied
	}
	var token string
	err := s.db.Update(func(tx *bolt.Tx) error {
		var a account
		if err := get(tx.Bucket(meta), string(header), &a); err != nil {
			return err
		}
		if a.Provider != "" && a.Provider != provider || amount > math.MaxUint64-a.Issued {
			return denied
		}
		a.Provider = provider
		a.Issued += amount
		if err := put(tx.Bucket(meta), string(header), a); err != nil {
			return err
		}
		var err error
		token, err = mint(tx, credit{Model: model, Amount: amount, Expires: expires.Unix(), MaxIn: maxIn, MaxOut: maxOut})
		return err
	})
	if err != nil {
		return "", err
	}
	return token, nil
}

// RequiredBalance bounds the cost of any valid usage under verified terms.
// wire.Usage caps prompt tokens at 131072 and completion tokens at 4096.
func RequiredBalance(r *pb.Registration) uint64 {
	tokens := min(uint64(r.ContextTokens), 131072+4096)
	return (max(r.InputPrice, r.OutputPrice)*tokens + 999999) / 1000000
}

// Reserve must follow protocol.Open and precede any backend work.
func (s *Store) Reserve(proof string, r *pb.Registration, q *pb.Query, now time.Time) error {
	if !valid(proof, 32) || protocol.VerifyRegistration(r, now) != nil || r.Simulation || protocol.ValidateQuery(q) != nil ||
		q.Provider != r.Provider || q.Model != r.Model || q.EncryptionKey != r.EncryptionKey || q.RegistrationSignature != r.Signature {
		return denied
	}
	id := lookup(proof)
	// Same exact public transcript commitment as protocol.NewTranscript.
	input := digest(protocol.Version+"/input", q.Id, q.Provider, q.EncryptionKey, q.Model, q.RegistrationSignature,
		enc.EncodeToString(q.Encapsulated), enc.EncodeToString(q.Ciphertext))
	return s.db.Update(func(tx *bolt.Tx) error {
		var a account
		var c credit
		if err := get(tx.Bucket(meta), string(header), &a); err != nil {
			return err
		}
		if err := get(tx.Bucket(caps), id, &c); err != nil {
			return err
		}
		if a.Provider != r.Provider || c.Model != r.Model || c.Expires <= now.Unix() || c.Spent || c.Hold != "" || c.Amount < RequiredBalance(r) ||
			r.InputPrice > c.MaxIn || r.OutputPrice > c.MaxOut || tx.Bucket(history).Get([]byte(q.Id)) != nil ||
			tx.Bucket(holds).Get([]byte(q.Id)) != nil {
			return denied
		}
		c.Hold = q.Id
		if err := put(tx.Bucket(caps), id, c); err != nil {
			return err
		}
		return put(tx.Bucket(holds), q.Id, reservation{Cap: id, Input: input, Registration: r, Start: now.Unix()})
	})
}

// Rates are micro-USD per million tokens. Round up once on the combined
// amount. Signed context and price bounds keep the numerator below 2^64.
func charge(h reservation, r *pb.Receipt) (uint64, error) {
	reg := h.Registration
	if reg == nil || reg.Simulation || r.Simulation || reg.Provider != r.Provider || r.InputHash != h.Input ||
		reg.EncryptionKey != r.EncryptionKey || reg.Model != r.Model || r.Finished < h.Start || r.Finished > h.Start+holdSeconds ||
		uint64(r.PromptTokens)+uint64(r.CompletionTokens) > uint64(reg.ContextTokens) ||
		protocol.VerifyRegistration(reg, time.Unix(h.Start, 0)) != nil {
		return 0, denied
	}
	n := reg.InputPrice*uint64(r.PromptTokens) + reg.OutputPrice*uint64(r.CompletionTokens)
	return (n + 999999) / 1000000, nil
}

func finish(tx *bolt.Tx, id string, rc *pb.Receipt) error {
	var e entry
	if tx.Bucket(history).Get([]byte(id)) != nil {
		if err := get(tx.Bucket(history), id, &e); err != nil {
			return err
		}
		if rc == nil && e.Receipt == nil || rc != nil && e.Receipt != nil && rc.Signature == e.Receipt.Signature {
			return nil
		}
		return denied
	}
	var c credit
	h := &e.Reservation
	if err := get(tx.Bucket(holds), id, h); err != nil {
		return err
	}
	if err := get(tx.Bucket(caps), h.Cap, &c); err != nil {
		return err
	}
	if c.Hold != id || c.Spent {
		return corrupt
	}
	if rc != nil {
		now := time.Now().Unix()
		if rc.Finished > now || now > h.Start+holdSeconds {
			return denied
		}
		cost, err := charge(*h, rc)
		if err != nil || cost > c.Amount {
			return denied
		}
		e.Cost, e.Receipt = cost, rc
		c.Amount -= cost
		if cost > 0 {
			if err := tx.Bucket(outbox).Put([]byte(id), []byte{1}); err != nil {
				return err
			}
		}
	}
	c.Spent = true
	c.Hold = ""
	if err := put(tx.Bucket(caps), h.Cap, c); err != nil {
		return err
	}
	if err := put(tx.Bucket(history), id, e); err != nil {
		return err
	}
	return tx.Bucket(holds).Delete([]byte(id))
}

// Settle commits the signed charge and queues its notification together.
func (s *Store) Settle(r *pb.Receipt) error {
	if protocol.VerifyReceipt(r) != nil || r.Simulation {
		return denied
	}
	return s.db.Update(func(tx *bolt.Tx) error { return finish(tx, r.Id, r) })
}

func refund(tx *bolt.Tx, id string) error { return finish(tx, id, nil) }

func (s *Store) Refund(id string) error {
	if !valid(id, 16) {
		return denied
	}
	return s.db.Update(func(tx *bolt.Tx) error { return refund(tx, id) })
}

// Redeem rotates the owner's spent capability to a fresh capability for
// exactly its unspent value. It never extends the original expiry.
func (s *Store) Redeem(token string) (string, error) {
	proof, err := SpendSecret(token)
	if err != nil {
		return "", err
	}
	id := lookup(proof)
	var replacement string
	err = s.db.Update(func(tx *bolt.Tx) error {
		var c credit
		if err := get(tx.Bucket(caps), id, &c); err != nil {
			return err
		}
		now := time.Now().Unix()
		if c.Hold != "" {
			var h reservation
			if err := get(tx.Bucket(holds), c.Hold, &h); err != nil {
				return err
			}
			if now <= h.Start+holdSeconds {
				return denied
			}
			if err := refund(tx, c.Hold); err != nil {
				return err
			}
			if err := get(tx.Bucket(caps), id, &c); err != nil {
				return err
			}
		}
		if !c.Spent || c.Amount == 0 || c.Expires <= now {
			return denied
		}
		c.Spent = false
		if err := tx.Bucket(caps).Delete([]byte(id)); err != nil {
			return err
		}
		var issueErr error
		replacement, issueErr = mint(tx, c)
		return issueErr
	})
	if err != nil {
		return "", err
	}
	return replacement, nil
}
