package korg

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const usage = "weightlink-v2 korg <export|verify> --ledger receipts.jsonl --journal checks.jsonl --checkpoint tip.jsonl"

// Command exports a new journal or compares an existing export and its
// separately retained checkpoint byte for byte with a signed ledger.
func Command(args []string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprintln(os.Stderr, usage)
		if len(args) == 0 {
			return errors.New("choose export or verify")
		}
		return flag.ErrHelp
	}
	if args[0] != "export" && args[0] != "verify" {
		return errors.New(usage)
	}
	fs := flag.NewFlagSet("weightlink-v2 korg "+args[0], flag.ContinueOnError)
	ledger := fs.String("ledger", "", "Weightlink v2 receipt ledger snapshot (JSONL)")
	journal := fs.String("journal", "", "flat Korg journal (JSONL)")
	anchor := fs.String("checkpoint", "", "terminal anchor to retain separately (JSONL)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 || *ledger == "" || *journal == "" || *anchor == "" {
		return errors.New(usage)
	}
	src, err := regular(*ledger)
	if err != nil {
		return err
	}
	defer src.Close()
	var tip checkpoint
	if args[0] == "export" {
		tip, err = export(src, *journal, *anchor)
	} else {
		tip, err = verify(src, *journal, *anchor)
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(tip)
}

func regular(path string) (*os.File, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, errors.New("expected a regular file")
	}
	return os.Open(path)
}

func export(src io.Reader, journal, anchor string) (checkpoint, error) {
	j, err := filepath.Abs(journal)
	if err != nil {
		return checkpoint{}, err
	}
	a, err := filepath.Abs(anchor)
	if err != nil {
		return checkpoint{}, err
	}
	if a == j {
		return checkpoint{}, errors.New("journal and checkpoint must be separate files")
	}
	for _, p := range []string{journal, anchor} {
		if _, err := os.Lstat(p); err == nil {
			return checkpoint{}, fmt.Errorf("refusing to overwrite %s", p)
		} else if !os.IsNotExist(err) {
			return checkpoint{}, err
		}
	}
	// Both files are staged privately. Never publish a partial chain, and
	// never replace an existing path even if another writer won a race.
	tmp, err := os.CreateTemp(filepath.Dir(journal), ".wl-checks-*")
	if err != nil {
		return checkpoint{}, err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	buf := bufio.NewWriter(tmp)
	tip, err := replay(src, func(line []byte) error { _, err := buf.Write(line); return err })
	if err != nil {
		return checkpoint{}, err
	}
	if err = buf.Flush(); err != nil {
		return checkpoint{}, err
	}
	if err = tmp.Sync(); err != nil {
		return checkpoint{}, err
	}
	cp, err := os.CreateTemp(filepath.Dir(anchor), ".wl-tip-*")
	if err != nil {
		return checkpoint{}, err
	}
	defer os.Remove(cp.Name())
	defer cp.Close()
	if err = json.NewEncoder(cp).Encode(tip); err != nil {
		return checkpoint{}, err
	}
	if err = cp.Sync(); err != nil {
		return checkpoint{}, err
	}
	if err = os.Link(tmp.Name(), journal); err != nil {
		return checkpoint{}, err
	}
	if err = os.Link(cp.Name(), anchor); err != nil {
		return checkpoint{}, fmt.Errorf("journal created but checkpoint publication failed: %w", err)
	}
	return tip, nil
}

func verify(src io.Reader, journal, anchor string) (checkpoint, error) {
	f, err := regular(journal)
	if err != nil {
		return checkpoint{}, err
	}
	defer f.Close()
	buf := bufio.NewReader(f)
	tip, err := replay(src, func(want []byte) error {
		got, err := buf.ReadSlice('\n')
		if err != nil || !bytes.Equal(got, want) {
			return errors.New("missing or different event")
		}
		return nil
	})
	if err != nil {
		return checkpoint{}, err
	}
	if _, err := buf.ReadByte(); err != io.EOF {
		return checkpoint{}, errors.New("unexpected journal tail")
	}
	cp, err := regular(anchor)
	if err != nil {
		return checkpoint{}, err
	}
	defer cp.Close()
	want, err := json.Marshal(tip)
	if err != nil {
		return checkpoint{}, err
	}
	got, err := io.ReadAll(io.LimitReader(cp, int64(len(want)+2)))
	if err != nil || !bytes.Equal(got, append(want, '\n')) {
		return checkpoint{}, errors.New("checkpoint does not match the final journal entry")
	}
	return tip, nil
}
