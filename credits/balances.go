package credits

import (
	"encoding/json"
	"math"
	"time"

	bolt "go.etcd.io/bbolt"
	"weightlink/protocol"
)

// Totals reports micro-USD in internal credits. Outstanding is the unacknowledged
// portion of Earned. Acknowledging a notification does not prove bank payment.
type Totals struct {
	Provider    string `json:"provider"`
	Issued      uint64 `json:"issued"`
	Available   uint64 `json:"available"`
	Reserved    uint64 `json:"reserved"`
	Refundable  uint64 `json:"refundable"`
	Expired     uint64 `json:"expired"`
	Earned      uint64 `json:"earned"`
	Paid        uint64 `json:"paid"`
	Outstanding uint64 `json:"outstanding"`
	Conserved   bool   `json:"conserved"`
}

func add(v *uint64, n uint64) error {
	if math.MaxUint64-*v < n {
		return corrupt
	}
	*v += n
	return nil
}

func (s *Store) Snapshot() (any, error) { return s.Balances() }

func (s *Store) Balances() (Totals, error) { return s.balances(false) }

// Reconcile additionally verifies the original signed terms and receipt
// for every historical charge, including those already acknowledged.
func (s *Store) Reconcile() (Totals, error) { return s.balances(true) }

// An interrupted worker might exit before refunding, even if its process
// survives. Release expired holds before reporting administrative totals.
func (s *Store) reap() error {
	var stale []string
	now := time.Now().Unix()
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(holds).ForEach(func(k, v []byte) error {
			var h reservation
			if json.Unmarshal(v, &h) != nil {
				return corrupt
			}
			if now > h.Start+holdSeconds {
				stale = append(stale, string(k))
			}
			return nil
		})
	})
	if err != nil || len(stale) == 0 {
		return err
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		for _, id := range stale {
			// Other workers can refund between the read and write.
			if tx.Bucket(holds).Get([]byte(id)) != nil {
				if err := refund(tx, id); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func (s *Store) balances(verify bool) (Totals, error) {
	var t Totals
	if err := s.reap(); err != nil {
		return t, err
	}
	err := s.db.View(func(tx *bolt.Tx) error {
		var a account
		if err := get(tx.Bucket(meta), string(header), &a); err != nil {
			return err
		}
		t.Issued, t.Provider = a.Issued, a.Provider
		now := time.Now().Unix()
		var held, queued int
		err := tx.Bucket(caps).ForEach(func(k, v []byte) error {
			var c credit
			if json.Unmarshal(v, &c) != nil {
				return corrupt
			}
			switch {
			case c.Hold != "":
				var h reservation
				if get(tx.Bucket(holds), c.Hold, &h) != nil || h.Cap != string(k) || c.Spent || h.Registration.GetProvider() != t.Provider {
					return corrupt
				}
				held++
				return add(&t.Reserved, c.Amount)
			case c.Expires <= now:
				return add(&t.Expired, c.Amount)
			case c.Spent:
				return add(&t.Refundable, c.Amount)
			default:
				return add(&t.Available, c.Amount)
			}
		})
		if err != nil {
			return err
		}
		err = tx.Bucket(history).ForEach(func(k, v []byte) error {
			var e entry
			if json.Unmarshal(v, &e) != nil || e.Reservation.Registration.GetProvider() != t.Provider {
				return corrupt
			}
			if e.Receipt == nil {
				if e.Cost != 0 || e.Acknowledged {
					return corrupt
				}
				return nil
			}
			if e.Receipt.Id != string(k) || e.Receipt.Simulation || e.Receipt.Provider != t.Provider {
				return corrupt
			}
			if verify {
				n, err := charge(e.Reservation, e.Receipt)
				if err != nil || e.Cost != n || protocol.VerifyReceipt(e.Receipt) != nil {
					return corrupt
				}
			}
			if err := add(&t.Earned, e.Cost); err != nil {
				return err
			}
			if e.Acknowledged {
				return add(&t.Paid, e.Cost)
			}
			if e.Cost > 0 {
				if tx.Bucket(outbox).Get(k) == nil {
					return corrupt
				}
				queued++
			}
			return add(&t.Outstanding, e.Cost)
		})
		if err != nil {
			return err
		}
		if tx.Bucket(outbox).Stats().KeyN != queued || tx.Bucket(holds).Stats().KeyN != held {
			return corrupt
		}
		total := t.Earned
		for _, n := range []uint64{t.Available, t.Reserved, t.Refundable, t.Expired} {
			if err := add(&total, n); err != nil {
				return err
			}
		}
		if total != t.Issued || t.Paid > t.Earned || t.Outstanding != t.Earned-t.Paid {
			return corrupt
		}
		t.Conserved = true
		return nil
	})
	return t, err
}
