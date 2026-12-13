// Package engine connects a provider to a local OpenAI-compatible inference
// server. A loopback destination does not guarantee that server runs offline.
// Operators must also disable any forwarding or cloud features in the server.
package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"weightlink/wire"
)

// Client is safe for concurrent use.
type Client struct {
	base string
	http *http.Client
}

// New accepts a loopback HTTP(S) API root, e.g. http://127.0.0.1:11434/v1.
func New(baseURL string) (*Client, error) {
	u, err := url.Parse(baseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") ||
		u.User != nil || strings.ContainsAny(baseURL, "?#%") ||
		strings.TrimSuffix(u.Path, "/") != "/v1" || strings.HasSuffix(u.Host, ":") ||
		(!strings.EqualFold(u.Hostname(), "localhost") && !net.ParseIP(u.Hostname()).IsLoopback()) {
		return nil, errors.New("engine requires a loopback URL such as http://127.0.0.1:11434/v1")
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.ParseUint(p, 10, 16); err != nil || n == 0 {
			return nil, errors.New("engine port must be 1–65535")
		}
	}

	// Keep localhost for TLS verification but avoid DNS and environment proxies.
	dialer := &net.Dialer{Timeout: 3 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			if strings.EqualFold(host, "localhost") {
				host = "127.0.0.1"
			}
			if !net.ParseIP(host).IsLoopback() {
				return nil, errors.New("engine must be on loopback")
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(host, port))
		},
		TLSHandshakeTimeout:    5 * time.Second,
		IdleConnTimeout:        30 * time.Second,
		MaxResponseHeaderBytes: 32 << 10,
	}
	return &Client{
		base: strings.TrimSuffix(u.String(), "/"),
		http: &http.Client{
			Transport:     transport,
			Timeout:       210 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

// Never forward backend-controlled error text, which can include prompts,
// file paths, or other data local to the node.
func (c *Client) send(ctx context.Context, method, path string, body []byte, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("invalid engine request")
	}
	req.Header.Set("Accept", accept)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, errors.New("engine timed out")
		}
		return nil, errors.New("cannot reach the local model server")
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("model server returned HTTP %d", res.StatusCode)
	}
	return res, nil
}

func (c *Client) request(ctx context.Context, method, path string, body []byte, dst any) error {
	res, err := c.send(ctx, method, path, body, "application/json")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || len(data) > limit || !utf8.Valid(data) || json.Unmarshal(data, dst) != nil {
		return errors.New("invalid or oversized model server response")
	}
	return nil
}

// Exclude explicit Ollama cloud tags. Arbitrary aliases cannot be inspected
// via the OpenAI-compatible API.
func localModel(id string) bool {
	if !wire.ValidModel(id) {
		return false
	}
	id = strings.ToLower(id)
	return !strings.HasSuffix(id, ":cloud") && !strings.HasSuffix(id, "-cloud") &&
		!strings.Contains(id, "-cloud:")
}

// Models returns the backend's available model IDs in their original order.
func (c *Client) Models(ctx context.Context) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := c.request(ctx, http.MethodGet, "/models", nil, &out); err != nil {
		return nil, err
	}
	if out.Data == nil {
		return nil, errors.New("model server did not return a model list")
	}
	ids := make([]string, 0, len(out.Data))
	seen := make(map[string]bool)
	for _, item := range out.Data {
		if localModel(item.ID) && !seen[item.ID] {
			ids = append(ids, item.ID)
			seen[item.ID] = true
		}
	}
	return ids, nil
}

func completionBody(model string, chat wire.Chat, stream bool) ([]byte, error) {
	chat.Spend = ""
	if err := chat.Validate(); err != nil {
		return nil, errors.New("invalid chat request")
	}
	if !localModel(model) {
		return nil, errors.New("invalid or cloud-hosted model")
	}
	payload := struct {
		wire.Chat
		Model         string          `json:"model"`
		Stream        bool            `json:"stream"`
		StreamOptions map[string]bool `json:"stream_options,omitempty"`
		Effort        string          `json:"reasoning_effort,omitempty"`
	}{Chat: chat, Model: model, Stream: stream}
	if stream {
		payload.StreamOptions = map[string]bool{"include_usage": true}
	}
	// Ollama's OpenAI endpoint maps "none" to think=false on Qwen3.
	if model == "qwen3" || strings.HasPrefix(model, "qwen3:") {
		payload.Effort = "none"
		// The Qwen3 template handles its initial instruction as "system".
		if chat.Messages[0].Role == "developer" {
			payload.Messages = slices.Clone(chat.Messages)
			payload.Messages[0].Role = "system"
		}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, errors.New("invalid chat payload")
	}
	return body, nil
}

// Complete submits text, function descriptions and prior results to the
// selected model. Only the caller can choose to execute a returned call.
func (c *Client) Complete(ctx context.Context, model string, chat wire.Chat) (wire.Answer, error) {
	body, err := completionBody(model, chat, false)
	if err != nil {
		return wire.Answer{}, err
	}
	var out struct {
		Model   string           `json:"model"`
		Error   *json.RawMessage `json:"error"`
		Usage   json.RawMessage  `json:"usage"`
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Role       string           `json:"role"`
				Content    string           `json:"content"`
				ToolCalls  wire.Calls       `json:"tool_calls"`
				LegacyCall *json.RawMessage `json:"function_call"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := c.request(ctx, http.MethodPost, "/chat/completions", body, &out); err != nil {
		return wire.Answer{}, err
	}
	if out.Error != nil || len(out.Choices) != 1 {
		return wire.Answer{}, errors.New("expected one successful model completion")
	}
	if out.Model != "" && out.Model != model {
		return wire.Answer{}, errors.New("model server returned a different model")
	}
	choice := out.Choices[0]
	m := choice.Message
	if (m.Role != "" && m.Role != "assistant") || m.LegacyCall != nil {
		return wire.Answer{}, errors.New("unsupported model message")
	}
	// Some servers inline a reasoning section, others use a dedicated
	// field. Only the text following the final closing tag is user-facing.
	text := m.Content
	if i := strings.LastIndex(text, "</think>"); i >= 0 {
		text = strings.TrimLeft(text[i+len("</think>"):], " \n\r\t")
	}
	if reasoningMarkup(text) || (strings.TrimSpace(text) == "" && len(m.ToolCalls) == 0) {
		return wire.Answer{}, errors.New("no final answer, try increasing the token limit")
	}
	if len(text) > wire.MaxAnswerBytes {
		return wire.Answer{}, errors.New("answer exceeds 96 KiB")
	}
	a := wire.Answer{Content: text, Usage: reportedUsage(out.Usage, chat.MaxTokens), FinishReason: choice.FinishReason}
	if len(m.ToolCalls) != 0 {
		a.ToolCalls = &m.ToolCalls
		if a.FinishReason == "" {
			a.FinishReason = "tool_calls"
		}
	} else if a.FinishReason == "" {
		a.FinishReason = "stop"
	}
	// Some model servers accept tool_choice without enforcing it. Check
	// calls against the original request even on a successful HTTP result.
	if err := a.ValidateFor(chat); err != nil {
		return wire.Answer{}, errors.New("invalid model completion or tool calls")
	}
	return a, nil
}

// Count only explicit engine measurements. A malformed or incomplete usage
// record leaves the answer usable and unmetered. The prompt count already
// includes cached tokens.
func reportedUsage(raw json.RawMessage, maxTokens int) *wire.Usage {
	var data struct {
		Prompt     *int64 `json:"prompt_tokens"`
		Completion *int64 `json:"completion_tokens"`
		Total      *int64 `json:"total_tokens"`
		Details    struct {
			Cached int64 `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &data) != nil || data.Prompt == nil || data.Completion == nil {
		return nil
	}
	u := wire.Usage{Prompt: *data.Prompt, Completion: *data.Completion, Cached: data.Details.Cached}
	if u.Validate() != nil || u.Completion > int64(maxTokens) {
		return nil
	}
	if data.Total != nil && *data.Total != u.Prompt+u.Completion {
		return nil
	}
	return &u
}
