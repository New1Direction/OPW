// Package korg records offline Weightlink receipt checks as flat, unkeyed
// korg-ledger@v1 events. Each event commits to one complete source row.
package korg

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	pb "weightlink/gen/weightlink/v2"
	"weightlink/protocol"
)

// Only this closed shape can enter a source commitment. Reject duplicate
// keys, case aliases, nulls and extra fields. The v2 ledger's encoding/json
// encoder omits default protobuf values for cached_tokens and simulation.
type shape map[string]shape

var ledgerShape = shape{
	"receipt": {
		"id": nil, "provider": nil, "encryption_key": nil, "model": nil,
		"input_hash": nil, "output_hash": nil, "finished": nil, "signature": nil,
		"prompt_tokens": nil, "completion_tokens": nil, "cached_tokens": nil, "simulation": nil,
	},
	"endorsement": {
		"provider": nil, "encryption_key": nil, "model": nil, "signature": nil,
		"from": nil, "until": nil, "image_sha256": nil, "weights_sha256": nil, "evidence_sha256": nil,
	},
}

func (s shape) matches(d *json.Decoder) bool {
	t, err := d.Token()
	if err != nil || t == nil {
		return false
	}
	if s == nil {
		_, container := t.(json.Delim)
		return !container
	}
	if t != json.Delim('{') {
		return false
	}
	seen := make(map[string]bool, len(s))
	for d.More() {
		k, err := d.Token()
		field, ok := k.(string)
		child, allowed := s[field]
		if err != nil || !ok || !allowed || seen[field] || !child.matches(d) {
			return false
		}
		seen[field] = true
	}
	t, err = d.Token()
	if err != nil || t != json.Delim('}') {
		return false
	}
	for field := range s {
		if !seen[field] && field != "endorsement" && field != "cached_tokens" && field != "simulation" {
			return false
		}
	}
	return true
}

type grant struct {
	Provider  string `json:"provider"`
	Key       string `json:"encryption_key"`
	Model     string `json:"model"`
	Image     string `json:"image_sha256"`
	Weights   string `json:"weights_sha256"`
	Evidence  string `json:"evidence_sha256"`
	From      int64  `json:"from"`
	Until     int64  `json:"until"`
	Signature string `json:"signature"`
}

// This verifies shape and association only. The offline exporter has no
// independent verifier pins and makes no decision about the endorsement.
func (g grant) matches(r *pb.Receipt) bool {
	raw := func(s string, n int) bool {
		b, err := base64.RawURLEncoding.Strict().DecodeString(s)
		return err == nil && len(b) == n && base64.RawURLEncoding.EncodeToString(b) == s
	}
	return g.Provider == r.Provider && g.Key == r.EncryptionKey && g.Model == r.Model &&
		g.From > 0 && g.From <= r.Finished && r.Finished < g.Until && g.Until-g.From <= 600 &&
		raw(g.Image, 32) && raw(g.Weights, 32) && raw(g.Evidence, 32) && raw(g.Signature, 64)
}

func checked(row []byte) (*pb.Receipt, error) {
	var record struct {
		Receipt *pb.Receipt `json:"receipt"`
		Grant   *grant      `json:"endorsement"`
	}
	if !utf8.Valid(row) || !ledgerShape.matches(json.NewDecoder(bytes.NewReader(row))) || json.Unmarshal(row, &record) != nil {
		return nil, errors.New("invalid ledger record")
	}
	r := record.Receipt
	if err := protocol.VerifyReceipt(r); err != nil {
		return nil, err
	}
	if record.Grant != nil && (r.Simulation || !record.Grant.matches(r)) {
		return nil, errors.New("malformed or unrelated endorsement")
	}
	return r, nil
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

type checkpoint struct {
	Hash  string `json:"entry_hash"`
	Count int64  `json:"seq_id"`
}

// Korg hashes sorted, compact ASCII JSON without entry_hash or event_sig.
// Use maps at every level. The only strings here are fixed ASCII identifiers
// and lowercase hex, so no Unicode, HTML or floating-point escaping is needed.
func chain(event map[string]any) (string, error) {
	preimage, err := json.Marshal(event)
	if err != nil {
		return "", err
	}
	return digest(preimage), nil
}

func replay(src io.Reader, emit func([]byte) error) (checkpoint, error) {
	tip := checkpoint{Hash: strings.Repeat("0", 64)}
	rows := bufio.NewReaderSize(src, 64<<10)
	seen := make(map[string]struct{})
	for {
		line, err := rows.ReadSlice('\n')
		if err == io.EOF && len(line) == 0 {
			break
		}
		if err != nil {
			return checkpoint{}, fmt.Errorf("ledger row %d must be readable, LF-terminated and at most 64 KiB", tip.Count+1)
		}
		row := line[:len(line)-1]
		r, err := checked(row)
		if err != nil {
			return checkpoint{}, fmt.Errorf("ledger row %d: %w", tip.Count+1, err)
		}
		if _, duplicate := seen[r.Id]; duplicate {
			return checkpoint{}, fmt.Errorf("duplicate request ID at row %d", tip.Count+1)
		}
		seen[r.Id] = struct{}{}
		tip.Count++
		if tip.Count > 1<<53-1 {
			return checkpoint{}, errors.New("too many events for korg-ledger@v1")
		}
		event := map[string]any{
			"prev_hash": tip.Hash, "seq_id": tip.Count, "tool_name": "weightlink.receipt.check",
			"args": map[string]any{"protocol": protocol.Version, "source_row_sha256": digest(row)},
			"result": map[string]any{"provider_signature_valid": true, "simulation": r.Simulation,
				"prompt_tokens": r.PromptTokens, "completion_tokens": r.CompletionTokens, "cached_tokens": r.CachedTokens},
		}
		tip.Hash, err = chain(event)
		if err != nil {
			return checkpoint{}, err
		}
		event["entry_hash"] = tip.Hash
		encoded, err := json.Marshal(event)
		if err != nil {
			return checkpoint{}, err
		}
		if err := emit(append(encoded, '\n')); err != nil {
			return checkpoint{}, fmt.Errorf("journal row %d: %w", tip.Count, err)
		}
	}
	if tip.Count == 0 {
		return checkpoint{}, errors.New("empty receipt ledger")
	}
	return tip, nil
}
