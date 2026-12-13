package nodeui

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

// InstalledDigest reads an Ollama manifest digest for one exact installed
// model name. This is engine-declared metadata, never an attestation. Call
// again at startup rather than trusting an earlier browser discovery result.
func InstalledDigest(ctx context.Context, engine, model string) (string, error) {
	return lookupDigest(ctx, engine, model, localTransport())
}
func lookupDigest(ctx context.Context, engine, model string, tr http.RoundTripper) (string, error) {
	if !validEngine(engine) || !localModel(model) {
		return "", errors.New("select an exact local model on a loopback engine")
	}
	tags := installedTags(ctx, engine, tr)
	if digest := tags[model]; digest != "" {
		return digest, nil
	}
	return "", errors.New("No unique installed Ollama digest for this exact model. Check the model ID and engine, or enter the absolute manifest path.")
}

func localTransport() http.RoundTripper {
	return &http.Transport{DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 16384}
}
func localModel(model string) bool {
	id := strings.ToLower(model)
	return text(model, 256) && !strings.HasSuffix(id, ":cloud") && !strings.HasSuffix(id, "-cloud") && !strings.Contains(id, "-cloud:")
}

// The only network operations in discovery. Both are fixed read-only paths.
// No redirects, environment proxies, credentials, model names or request bodies.
func inventory(ctx context.Context, base, path string, tr http.RoundTripper) []byte {
	if !validEngine(base) || tr == nil || (path != "/api/tags" && path != "/v1/models") {
		return nil
	}
	c := http.Client{Transport: tr, Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimSuffix(base, "/v1")+path, nil)
	if err != nil {
		return nil
	}
	res, err := c.Do(req)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, (1<<20)+1))
	if err != nil || len(data) > 1<<20 || !utf8.Valid(data) {
		return nil
	}
	return data
}

// Ollama versions include different optional metadata. Ignore unrelated
// properties but do not merge duplicate names or case aliases.
func object(data []byte) map[string]json.RawMessage {
	d := json.NewDecoder(bytes.NewReader(data))
	if v, e := d.Token(); e != nil || v != json.Delim('{') {
		return nil
	}
	fields := map[string]json.RawMessage{}
	for d.More() {
		tok, e := d.Token()
		k, ok := tok.(string)
		var v json.RawMessage
		if e != nil || !ok || fields[k] != nil || d.Decode(&v) != nil {
			return nil
		}
		if lower := strings.ToLower(k); lower != k && (lower == "name" || lower == "model" || lower == "digest" || lower == "models") {
			return nil
		}
		fields[k] = v
	}
	if end, e := d.Token(); e != nil || end != json.Delim('}') || d.Decode(new(any)) != io.EOF {
		return nil
	}
	return fields
}
func installedTags(ctx context.Context, base string, tr http.RoundTripper) map[string]string {
	data := inventory(ctx, base, "/api/tags", tr)
	var rows []json.RawMessage
	if json.Unmarshal(object(data)["models"], &rows) != nil || len(rows) > 4096 {
		return nil
	}
	out := map[string]string{}
	for _, row := range rows {
		x := object(row)
		if x == nil {
			return nil
		}
		var name, model, digest string
		if x["name"] != nil && (json.Unmarshal(x["name"], &name) != nil || name == "") {
			return nil
		}
		if x["model"] != nil && (json.Unmarshal(x["model"], &model) != nil || model == "") {
			return nil
		}
		if name == "" {
			name = model
		}
		if name == "" || model != "" && model != name {
			return nil
		}
		if !localModel(name) {
			continue
		}
		if _, duplicate := out[name]; duplicate {
			out[name] = ""
			continue
		}
		out[name] = ""
		if json.Unmarshal(x["digest"], &digest) != nil {
			continue
		}
		digest = strings.TrimPrefix(digest, "sha256:")
		if len(digest) != 64 {
			continue
		}
		if b, err := hex.DecodeString(digest); err == nil {
			out[name] = base64.RawURLEncoding.EncodeToString(b)
		}
	}
	return out
}
