package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"weightlink/credits"
	pb "weightlink/gen/weightlink/v2"
)

func writePrivate(path string, data []byte) error {
	f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	defer f.Close()
	if _, e = f.Write(data); e != nil {
		return e
	}
	if e = f.Sync(); e != nil {
		return e
	}
	return syncParent(path)
}
func privateText(path string) (string, error) {
	b, e := privateRead(path)
	defer clear(b)
	if e != nil {
		return "", e
	}
	return strings.TrimSpace(string(b)), nil
}

type creditCommand struct {
	Action  string `json:"action"`
	Amount  uint64 `json:"amount"`
	Seconds int64  `json:"seconds"`
	Token   string `json:"token"`
}
type creditResponse struct {
	Secret   string         `json:"secret,omitempty"`
	Error    string         `json:"error,omitempty"`
	Totals   credits.Totals `json:"totals"`
	Required uint64         `json:"required"`
}

func doCredit(db *credits.Store, r *pb.Registration, q creditCommand) (out creditResponse) {
	var e error
	switch q.Action {
	case "balances":
		out.Totals, e = db.Reconcile()
		if r != nil {
			out.Required = credits.RequiredBalance(r)
		}
	case "issue":
		if r == nil || q.Amount < credits.RequiredBalance(r) || q.Seconds < 1 || q.Seconds > 31*86400 {
			out.Error = "run the priced provider first, fund at least its reported minimum and use a TTL up to 31 days"
			return
		}
		out.Secret, e = db.IssueCapped(r.Provider, r.Model, q.Amount, time.Now().Add(time.Duration(q.Seconds)*time.Second), r.InputPrice, r.OutputPrice)
	case "redeem":
		out.Secret, e = db.Redeem(q.Token)
	default:
		out.Error = "unknown action"
	}
	if e != nil {
		out.Error = "credit operation refused or ledger inconsistent"
	}
	return
}
func adminAt(path string) string { return path + ".sock" }

// The Unix endpoint is private to the operator's OS account. Neither the
// bearer issuance path nor balance details are reachable from a relay.
func startAdmin(path string, db *credits.Store, r *pb.Registration) (func(), error) {
	socket := adminAt(path)
	if e := privateSocketPath(socket); e != nil {
		return nil, e
	}
	if fi, err := os.Lstat(socket); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return nil, errors.New("admin path occupied")
		}
		// We already hold the database's exclusive writer lock.
		test, err := net.DialTimeout("unix", socket, 300*time.Millisecond)
		if err == nil {
			test.Close()
			return nil, errors.New("admin socket already in use")
		}
		if err = os.Remove(socket); err != nil {
			return nil, err
		}
	}
	l, err := net.Listen("unix", socket)
	if err != nil {
		return nil, err
	}
	if err = os.Chmod(socket, 0600); err != nil {
		l.Close()
		return nil, err
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			conn, e := l.Accept()
			if e != nil {
				return
			}
			conn.SetDeadline(time.Now().Add(5 * time.Second))
			var q creditCommand
			if json.NewDecoder(io.LimitReader(conn, 1024)).Decode(&q) == nil {
				json.NewEncoder(conn).Encode(doCredit(db, r, q))
			}
			conn.Close()
		}
	})
	return func() { l.Close(); wg.Wait() }, nil
}

func creditsCommand(args []string) error {
	if len(args) == 0 {
		return errors.New("credits balances|issue|redeem|proof --db /absolute/path.db")
	}
	f := flag.NewFlagSet("credits", flag.ContinueOnError)
	path := f.String("db", "", "private provider ledger")
	in := f.String("in", "", "owner credential file, kept private")
	out := f.String("out", "", "new private output file")
	ttl := f.Duration("ttl", time.Hour, "lifetime of sponsor credits, maximum 31 days")
	amount := f.Uint64("amount", 0, "pre-funded internal units (one million per USD equivalent)")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	q := creditCommand{Action: args[0], Amount: *amount, Seconds: int64(*ttl / time.Second)}
	if f.NArg() != 0 {
		return errors.New("unexpected arguments")
	}
	switch q.Action {
	case "redeem", "proof":
		secret, err := privateText(*in)
		if err != nil {
			return err
		}
		q.Token = secret
	case "balances", "issue":
	default:
		return errors.New("choose balances, issue, redeem or proof")
	}
	if q.Action == "proof" {
		proof, e := credits.SpendSecret(q.Token)
		if e != nil {
			return e
		}
		return writePrivate(*out, []byte(proof+"\n"))
	}
	if *path == "" {
		return errors.New("specify --db")
	}
	p, e := filepath.Abs(*path)
	if e != nil {
		return e
	}
	if e = privateSocketPath(adminAt(p)); e != nil {
		return e
	}
	var file *os.File
	if q.Action != "balances" {
		if *out == "" {
			return errors.New("supply --out for a new private credential file")
		}
		file, e = os.OpenFile(*out, os.O_WRONLY|os.O_EXCL|os.O_CREATE, 0600)
		if e != nil {
			return e
		}
		defer file.Close()
		defer func() {
			if st, err := file.Stat(); err == nil && st.Size() == 0 {
				if current, err := os.Lstat(*out); err == nil && os.SameFile(current, st) {
					_ = os.Remove(*out)
				}
			}
		}()
	}
	conn, e := net.DialTimeout("unix", adminAt(p), time.Second)
	var res creditResponse
	if e == nil {
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(7 * time.Second))
		if e = json.NewEncoder(conn).Encode(q); e != nil {
			return e
		}
		if e = json.NewDecoder(io.LimitReader(conn, 4096)).Decode(&res); e != nil {
			return e
		}
	} else {
		if q.Action == "issue" {
			return errors.New("start the priced provider with --credits first")
		}
		if _, e = os.Stat(p); e != nil {
			return e
		}
		db, err := credits.Open(p)
		if err != nil {
			return err
		}
		defer db.Close()
		res = doCredit(db, nil, q)
	}
	if res.Error != "" {
		return errors.New(res.Error)
	}
	if q.Action == "balances" {
		return json.NewEncoder(os.Stdout).Encode(res)
	}
	if raw(res.Secret, 32) == nil {
		return errors.New("invalid credit response")
	}
	if _, e = file.WriteString(res.Secret + "\n"); e != nil {
		return e
	}
	if e = file.Sync(); e != nil {
		return e
	}
	if e = syncParent(*out); e != nil {
		return e
	}
	fmt.Println("Saved a single-use credential. No external payment occurred.")
	return nil
}

func payoutLoop(ctx context.Context, db *credits.Store, endpoint, secret string) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		if err := db.Payout(ctx, endpoint, secret); err != nil && ctx.Err() == nil {
			fmt.Fprintln(os.Stderr, "Payout delivery pending. Will retry the same idempotency key.")
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
