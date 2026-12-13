package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"sync"
	"time"

	pb "weightlink/gen/weightlink/v2"
	"weightlink/protocol"
)

type entry struct {
	Receipt *pb.Receipt  `json:"receipt"`
	Grant   *endorsement `json:"endorsement,omitempty"`
}
type ledger struct {
	mu     sync.Mutex
	f      *os.File
	failed bool
}

func openLedger(path string) (*ledger, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0600)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0077 != 0 {
		f.Close()
		return nil, errors.New("use a private receipt ledger (0600)")
	}
	if fi.Size() > 0 {
		var b [1]byte
		if _, err = f.ReadAt(b[:], fi.Size()-1); err != nil || b[0] != '\n' {
			f.Close()
			return nil, errors.New("ledger has incomplete last line")
		}
	}
	return &ledger{f: f}, nil
}
func (l *ledger) write(e *entry) error {
	if e == nil || e.Receipt == nil || protocol.VerifyReceipt(e.Receipt) != nil {
		return errors.New("invalid receipt")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failed {
		return errors.New("ledger stopped")
	}
	err := json.NewEncoder(l.f).Encode(e)
	if err == nil {
		err = l.f.Sync()
	}
	l.failed = err != nil
	return err
}

type totals struct {
	Calls      int64 `json:"calls"`
	Prompt     int64 `json:"prompt_tokens"`
	Completion int64 `json:"completion_tokens"`
	Cached     int64 `json:"cached_tokens_in_prompt"`
	Total      int64 `json:"total_tokens"`
}

func (t *totals) add(r *pb.Receipt) {
	t.Calls++
	t.Prompt += int64(r.PromptTokens)
	t.Completion += int64(r.CompletionTokens)
	t.Cached += int64(r.CachedTokens)
	t.Total = t.Prompt + t.Completion
}

type report struct {
	Start                    time.Time `json:"start_inclusive"`
	End                      time.Time `json:"end_exclusive"`
	Signed                   totals    `json:"provider_signed_excluding_simulation"`
	Approved                 totals    `json:"subset_with_external_verifier_approval"`
	Sim                      totals    `json:"declared_simulation"`
	Duplicates               int       `json:"duplicates"`
	Invalid                  int       `json:"invalid"`
	HardwareEvidenceVerified bool      `json:"raw_hardware_evidence_verified_by_report"`
	VerifierPolicy           bool      `json:"verifier_policy_supplied"`
	AboveReference           int64     `json:"additional_approved_tokens_to_exceed_1090000000"`
	ToTarget                 int64     `json:"additional_approved_tokens_to_reach_1200000000"`
}

func summarize(reader io.Reader, t time.Time, p *policy) (report, error) {
	v := report{Start: t.Add(-24 * time.Hour).UTC(), End: t.UTC()}
	seen := map[string]bool{}
	s := bufio.NewScanner(reader)
	for s.Scan() {
		var e entry
		if decodeStrict(s.Bytes(), &e) != nil || e.Receipt == nil || protocol.VerifyReceipt(e.Receipt) != nil {
			v.Invalid++
			continue
		}
		r := e.Receipt
		if r.Finished < v.Start.Unix() || r.Finished >= v.End.Unix() {
			continue
		}
		if seen[r.Id] {
			v.Duplicates++
			continue
		}
		seen[r.Id] = true
		if r.Simulation {
			v.Sim.add(r)
			continue
		}
		v.Signed.add(r)
		if e.Grant != nil && p.accepts(*e.Grant, r.Provider, r.EncryptionKey, r.Model, r.Finished) {
			v.Approved.add(r)
		}
	}
	v.VerifierPolicy = p != nil
	v.AboveReference = max(0, 1_090_000_001-v.Approved.Total)
	v.ToTarget = max(0, 1_200_000_000-v.Approved.Total)
	return v, s.Err()
}
