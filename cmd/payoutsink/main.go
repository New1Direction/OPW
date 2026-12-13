//go:build unix

// Command payoutsink journals local notification events. It never moves funds.
package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	bolt "go.etcd.io/bbolt"
)

const route = "/v1/notifications"

var (
	bucket    = []byte("weightlink-local-notifications-v1")
	conflict  = errors.New("changed notification")
	duplicate = errors.New("already recorded")
)

type notification struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
	Amount   uint64 `json:"micro_usd"`
}

func validID(s string) bool {
	if len(s) != 43 {
		return false
	}
	b, err := base64.RawURLEncoding.Strict().DecodeString(s)
	return err == nil && len(b) == 32
}

// Accept exactly the compact representation emitted by credits.Payout.
// Round-trip equality rejects duplicate and unknown fields and extra values.
func decode(data []byte, id string) (notification, bool) {
	var n notification
	if json.Unmarshal(data, &n) != nil || !validID(id) || n.ID != id || !validID(n.Provider) || n.Amount == 0 {
		return n, false
	}
	canonical, err := json.Marshal(n)
	return n, err == nil && bytes.Equal(canonical, data)
}

type sink struct {
	db     *bolt.DB
	secret []byte
}

func loopback(s string) bool {
	ap, err := netip.ParseAddrPort(s)
	return err == nil && ap.Addr().Zone() == "" && ap.Addr().IsLoopback()
}

func (s *sink) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !loopback(r.RemoteAddr) || !loopback(r.Host) || len(r.Header.Values("Origin")) != 0 {
		http.Error(w, "loopback only", 403)
		return
	}
	if r.Method != http.MethodPost || r.URL.RequestURI() != route {
		http.NotFound(w, r)
		return
	}
	ids := r.Header.Values("Idempotency-Key")
	macs := r.Header.Values("X-Weightlink-Signature")
	if len(ids) != 1 || !validID(ids[0]) || len(macs) != 1 || len(macs[0]) != 64 || len(s.secret) < 32 {
		http.Error(w, "invalid authentication", 401)
		return
	}
	if r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Content-Encoding") != "" {
		http.Error(w, "expected uncompressed JSON", 415)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 512))
	if err != nil {
		http.Error(w, "invalid notification body", 400)
		return
	}
	id := ids[0]
	m := hmac.New(sha256.New, s.secret)
	m.Write([]byte(id + "\n"))
	m.Write(body)
	if !hmac.Equal([]byte(macs[0]), []byte(hex.EncodeToString(m.Sum(nil)))) {
		http.Error(w, "invalid authentication", 401)
		return
	}
	if _, ok := decode(body, id); !ok {
		http.Error(w, "invalid notification", 400)
		return
	}
	err = s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucket)
		if old := b.Get([]byte(id)); old != nil {
			if bytes.Equal(old, body) {
				return duplicate
			}
			return conflict
		}
		return b.Put([]byte(id), body)
	})
	switch err {
	case nil, duplicate:
		// Commit completed (or an identical record was already durable).
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"id":"%s"}`, id)
	case conflict:
		http.Error(w, "notification ID conflict", 409)
	default:
		http.Error(w, "journal unavailable", 503)
	}
}

func privateFile(path string, flags int, mode os.FileMode) (*os.File, error) {
	f, err := os.OpenFile(path, flags|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, mode)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err == nil {
		raw, ok := st.Sys().(*syscall.Stat_t)
		if !ok || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || raw.Uid != uint32(os.Geteuid()) || raw.Nlink != 1 {
			err = errors.New("use a private owner-only regular file")
		}
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func openJournal(path string, readOnly bool) (*bolt.DB, error) {
	dir := filepath.Dir(path)
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 {
		return nil, errors.New("use an existing private 0700 directory")
	}
	raw, ok := st.Sys().(*syscall.Stat_t)
	if !ok || raw.Uid != uint32(os.Geteuid()) {
		return nil, errors.New("use your own directory")
	}
	db, err := bolt.Open(path, 0600, &bolt.Options{OpenFile: privateFile, Timeout: 250 * time.Millisecond, ReadOnly: readOnly})
	if err != nil {
		return nil, err
	}
	if readOnly {
		return db, nil
	}
	err = db.Update(func(tx *bolt.Tx) error {
		if tx.Bucket(bucket) != nil {
			return nil
		}
		if k, _ := tx.Cursor().First(); k != nil {
			return errors.New("refusing unrelated database")
		}
		_, err := tx.CreateBucket(bucket)
		return err
	})
	if err == nil {
		var d *os.File
		d, err = os.Open(dir)
		if err == nil {
			err = d.Sync()
			d.Close()
		}
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

type totals struct {
	Count            uint64 `json:"notifications"`
	Amount           uint64 `json:"notified_micro_usd"`
	ExternalPayments bool   `json:"external_payments"`
}

func summary(db *bolt.DB) (totals, error) {
	var t totals
	err := db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucket)
		if b == nil {
			return errors.New("unrecognized journal")
		}
		return b.ForEach(func(k, v []byte) error {
			n, ok := decode(v, string(k))
			if !ok || n.Amount > math.MaxUint64-t.Amount {
				return errors.New("invalid record or aggregate overflow")
			}
			t.Count++
			t.Amount += n.Amount
			return nil
		})
	})
	return t, err
}

func loadSecret(path string) ([]byte, error) {
	f, err := privateFile(path, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || len(data) > 4096 {
		return nil, errors.New("invalid secret file")
	}
	key := []byte(strings.TrimSpace(string(data)))
	if len(key) < 32 {
		return nil, errors.New("use a secret of at least 32 bytes")
	}
	return key, nil
}

func run() error {
	listen := flag.String("listen", "127.0.0.1:9011", "literal loopback IP and port")
	path := flag.String("db", "", "dedicated local notification journal")
	key := flag.String("secret-file", "", "private HMAC secret file")
	report := flag.Bool("summary", false, "report local totals and exit")
	flag.Parse()
	if flag.NArg() != 0 || *path == "" || !loopback(*listen) {
		return errors.New("supply --db and a literal loopback listen address")
	}
	var secret []byte
	if !*report {
		var err error
		secret, err = loadSecret(*key)
		if err != nil {
			return err
		}
	}
	db, err := openJournal(*path, *report)
	if err != nil {
		return err
	}
	defer db.Close()
	if *report {
		t, err := summary(db)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(t)
	}
	l, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	defer l.Close()
	fmt.Printf("Local journal only. No external payments.\nhttp://%s%s\n", l.Addr(), route)
	server := http.Server{Handler: &sink{db, secret}, ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 15 * time.Second, MaxHeaderBytes: 8192}
	return server.Serve(l)
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
