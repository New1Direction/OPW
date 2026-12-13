package nodeui

import (
	"bytes"
	"encoding/base64"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestInstalledDigestOffline(t *testing.T) {
	const base = "http://127.0.0.1:11434/v1"
	const model = "example:latest"
	digest := strings.Repeat("a1", 32)
	want := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0xa1}, 32))
	calls := 0
	status := 200
	var body string
	tr := mock(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != "GET" || r.URL.String() != "http://127.0.0.1:11434/api/tags" || r.Body != nil || len(r.Header) != 0 {
			t.Fatal("unexpected inventory request")
		}
		return &http.Response{StatusCode: status, Header: http.Header{"Location": []string{"http://remote.example"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	check := func(input, expected string) {
		t.Helper()
		body = input
		before := calls
		got, err := lookupDigest(t.Context(), base, model, tr)
		if calls != before+1 || got != expected || (err == nil) != (expected != "") {
			t.Fatalf("digest %q, error %v, lookup count %d", got, err, calls-before)
		}
	}
	row := `{"name":"example:latest","model":"example:latest","digest":"` + digest + `","details":{"format":"gguf"}}`
	wrap := func(s string) string { return `{"models":[` + s + `]}` }
	check(wrap(row), want)
	check(wrap(`{"name":"example:latest","digest":"sha256:`+strings.ToUpper(digest)+`"}`), want)
	check(wrap(`{"model":"example:latest","digest":"`+digest+`"}`), want)
	for _, bad := range []string{
		wrap(row + "," + row), wrap(strings.ReplaceAll(row, "example:latest", "example")), wrap(strings.ReplaceAll(row, "example", "Example")),
		wrap(strings.Replace(row, "example:latest", "other", 1)), wrap(strings.Replace(row, digest, digest[:63], 1)), wrap(strings.Replace(row, digest, "sha1:"+digest, 1)),
		wrap(strings.Replace(row, digest, strings.Repeat("n", 64), 1)), wrap(strings.Replace(row, `"digest":`, `"digest":"ignored","digest":`, 1)),
		wrap(strings.Replace(row, `"digest":`, `"Digest":"ignored","digest":`, 1)), wrap(row) + "{}", wrap(row) + strings.Repeat(" ", 1<<20),
		`{"models":[],"models":[` + row + `]}`, `{"models":null}`, `{}`,
	} {
		check(bad, "")
	}
	status = 302
	check(wrap(row), "")
	status = 500
	check(wrap(row), "")
	before := calls
	for _, b := range []string{"http://not-local.example:11434/v1", "http://127.0.0.1:11434/v1?query", "http://127.0.0.1:11434/api/pull"} {
		if _, err := lookupDigest(t.Context(), b, model, tr); err == nil {
			t.Fatal("accepted invalid engine")
		}
	}
	for _, m := range []string{"example:cloud", "example-cloud", "example-cloud:latest", ""} {
		if _, err := lookupDigest(t.Context(), base, m, tr); err == nil {
			t.Fatal("accepted cloud model")
		}
	}
	if calls != before {
		t.Fatal("contacted forbidden endpoint")
	}
}
func TestManifestMode(t *testing.T) {
	c := Config{Mode: "standard", Name: "fixture", Model: "example:latest", Engine: "http://127.0.0.1:11434/v1", Workers: 1, Context: 1024, MaxAttempts: 10, Relays: []string{"https://relay.example"}, Consent: true}
	if c.validate() != nil {
		t.Fatal("missing automatic digest option")
	}
	c.Credits = "/private/a.db"
	c.InputPrice = 10
	if c.validate() != nil {
		t.Fatal("missing automatic digest option for priced node")
	}
	c.Mode = "confidential"
	c.Policy = "/private/policy.json"
	c.Socket = "/private/socket"
	if c.validate() == nil {
		t.Fatal("automatic digest accepted under policy")
	}
	c.Manifest = "/private/weights.json"
	if c.validate() == nil {
		t.Fatal("protected pricing without recoverable identity")
	}
	c.Credits = ""
	c.InputPrice = 0
	if err := c.validate(); err != nil {
		t.Fatal(err)
	}
}
