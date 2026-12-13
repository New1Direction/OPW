package credits

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
	"weightlink/protocol"
)

// Notification exposes no capability, prompt, model, query ID or receipt.
type Notification struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
	Amount   uint64 `json:"micro_usd"`
}

func notice(e entry) (Notification, error) {
	r := e.Receipt
	if r == nil || e.Cost == 0 || e.Acknowledged || protocol.VerifyReceipt(r) != nil {
		return Notification{}, corrupt
	}
	n, err := charge(e.Reservation, r)
	if err != nil || n != e.Cost {
		return Notification{}, corrupt
	}
	return Notification{ID: digest(protocol.Version+"/credits/payout", r.Provider, r.Id, r.Signature), Provider: r.Provider, Amount: e.Cost}, nil
}

// ValidEndpoint accepts TLS receivers or literal loopback test receivers.
func ValidEndpoint(endpoint string) bool {
	u, err := url.Parse(endpoint)
	if err != nil || u.User != nil || u.Hostname() == "" || strings.ContainsAny(endpoint, "?#") {
		return false
	}
	return u.Scheme == "https" || u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback()
}

// Payout drains a bounded batch of pending notifications. Call periodically.
// A receiver must atomically deduplicate successful deliveries by ID across
// retries, including a crash between a remote commit and our local ACK.
func (s *Store) Payout(ctx context.Context, endpoint, secret string) error {
	tr := &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}, MaxResponseHeaderBytes: 8192, DisableCompression: true}
	defer tr.CloseIdleConnections()
	return s.payout(ctx, endpoint, secret, tr)
}

func (s *Store) payout(ctx context.Context, endpoint, secret string, rt http.RoundTripper) error {
	if !ValidEndpoint(endpoint) || len(secret) < 32 {
		return errors.New("expected HTTPS payout URL and at least 32 secret bytes")
	}
	if !s.drain.TryLock() {
		return errors.New("payout drain already in progress")
	}
	defer s.drain.Unlock()
	client := &http.Client{Timeout: 10 * time.Second, Transport: rt, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for range 128 {
		if err := ctx.Err(); err != nil {
			return err
		}
		var id string
		var n Notification
		err := s.db.View(func(tx *bolt.Tx) error {
			k, _ := tx.Bucket(outbox).Cursor().First()
			if k == nil {
				return nil
			}
			id = string(k)
			var e entry
			if err := get(tx.Bucket(history), id, &e); err != nil {
				return err
			}
			if e.Receipt.GetId() != id {
				return corrupt
			}
			var err error
			n, err = notice(e)
			return err
		})
		if err != nil || id == "" {
			return err
		}
		// No bbolt read or write transaction spans an HTTP request.
		body, err := json.Marshal(n)
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(body))
		if err != nil {
			return errors.New("invalid payout request")
		}
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte(n.ID + "\n"))
		mac.Write(body)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", n.ID)
		req.Header.Set("X-Weightlink-Signature", hex.EncodeToString(mac.Sum(nil)))
		resp, err := client.Do(req)
		if err != nil {
			return errors.New("payout delivery failed")
		}
		ack, err := io.ReadAll(io.LimitReader(resp.Body, 257))
		resp.Body.Close()
		if err != nil || len(ack) > 256 || resp.StatusCode != http.StatusOK || string(bytes.TrimSpace(ack)) != "{\"id\":\""+n.ID+"\"}" {
			return errors.New("missing or invalid payout acknowledgement")
		}
		err = s.db.Update(func(tx *bolt.Tx) error {
			var e entry
			if err := get(tx.Bucket(history), id, &e); err != nil {
				return err
			}
			if e.Receipt.GetId() != id || e.Acknowledged || tx.Bucket(outbox).Get([]byte(id)) == nil {
				return corrupt
			}
			e.Acknowledged = true
			if err := put(tx.Bucket(history), id, e); err != nil {
				return err
			}
			return tx.Bucket(outbox).Delete([]byte(id))
		})
		if err != nil {
			return err
		}
	}
	return nil
}
