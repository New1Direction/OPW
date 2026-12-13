package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBundleIntegrity(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "weights.json")
	f := filepath.Join(dir, "fixture.txt")
	install := func(name, s string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	install(f, "synthetic measurement test only")
	if e := manifestCommand(t.Context(), []string{"--model", "local/fixture", "--out", path}); e != nil {
		t.Fatal(e)
	}
	m, e := measure(t.Context(), path, "local/fixture", false)
	if e != nil || !m.unchanged() {
		t.Fatal("unchanged bundle rejected", e)
	}
	if _, err := measure(t.Context(), path, "other", false); err == nil {
		t.Fatal("wrong model")
	}
	if _, err := measure(t.Context(), path, "local/fixture", true); err == nil {
		t.Fatal("writable volume accepted")
	}
	install(filepath.Join(dir, "added.txt"), "new file")
	if m.unchanged() {
		t.Fatal("missed new file")
	}
	if _, err := measure(t.Context(), path, "local/fixture", false); err == nil {
		t.Fatal("additional file")
	}
	if err := os.Remove(filepath.Join(dir, "added.txt")); err != nil {
		t.Fatal(err)
	}
	install(f, "changed")
	if _, err := measure(t.Context(), path, "local/fixture", false); err == nil {
		t.Fatal("changed file")
	}
	if e := os.Symlink(f, filepath.Join(dir, "link")); e != nil {
		t.Fatal(e)
	}
	if _, _, e := scanBundle(t.Context(), path, "local/fixture", false); e == nil {
		t.Fatal("symlink")
	}
}
func TestProtectCredential(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "private.token")
	if err := writePrivate(path, []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	if v, err := privateText(path); err != nil || v != "fixture" {
		t.Fatal("private read", err)
	}
	link := path + ".symlink"
	if e := os.Symlink(path, link); e != nil {
		t.Fatal(e)
	}
	if _, e := privateRead(link); e == nil {
		t.Fatal("followed symlink")
	}
	if e := os.Link(path, path+".hardlink"); e != nil {
		t.Fatal(e)
	}
	if _, e := privateRead(path); e == nil {
		t.Fatal("multiple links")
	}
}
