package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"weightlink/engine"
	"weightlink/wire"
)

const (
	apiInFlight          = 32
	includeReceiptHeader = "X-Weightlink-Include-Receipt"
	receiptHeader        = "X-Weightlink-Receipt"
)

func apiError(w http.ResponseWriter, status int, message string) {
	kind := "invalid_request_error"
	if status == http.StatusTooManyRequests {
		kind = "rate_limit_error"
		w.Header().Set("Retry-After", "1")
	} else if status >= 500 {
		kind = "server_error"
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	writeJSON(w, map[string]any{"error": map[string]string{"type": kind, "message": message}})
}

type apiInput struct {
	model                string
	chat                 wire.Chat
	stream, includeUsage bool
}

// Some chat clients always emit this inert OpenRouter preference. Only this
// exact flag is accepted. Provider selection stays pinned locally.
func apiProvider(raw json.RawMessage) bool {
	var compact bytes.Buffer
	return len(raw) == 0 || (json.Compact(&compact, raw) == nil && compact.String() == `{"require_parameters":true}`)
}

// The API accepts text either as a string or as a sequence of text parts.
// Content may be absent for assistant calls. Chat.Validate enforces the roles.
func apiText(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", true
	}
	if raw[0] == '"' {
		var text string
		err := json.Unmarshal(raw, &text)
		return text, err == nil
	}
	var parts []struct {
		Type string  `json:"type"`
		Text *string `json:"text"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&parts) != nil || len(parts) == 0 {
		return "", false
	}
	var text strings.Builder
	for _, part := range parts {
		if part.Type != "text" || part.Text == nil {
			return "", false
		}
		text.WriteString(*part.Text)
	}
	return text.String(), true
}

// The outer fields replace Chat's token and message fields on input, then
// normalize both forms to the same wire representation. Reject unknown API
// parameters before looking up a provider.
func apiChat(w http.ResponseWriter, r *http.Request) (apiInput, bool) {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		apiError(w, 415, "Expected application/json.")
		return apiInput{}, false
	}
	var in struct {
		wire.Chat
		Provider json.RawMessage `json:"provider"`
		Model    string          `json:"model"`
		Messages []struct {
			wire.Message
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
		MaxTokens           *int `json:"max_tokens"`
		MaxCompletionTokens *int `json:"max_completion_tokens"`
		Stream              bool `json:"stream"`
		StreamOptions       *struct {
			IncludeUsage bool `json:"include_usage"`
		} `json:"stream_options"`
		N *int `json:"n"`
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 320<<10))
	if err != nil {
		apiError(w, 413, "Cannot read request within 320 KiB.")
		return apiInput{}, false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if !utf8.Valid(raw) || dec.Decode(&in) != nil || dec.Decode(new(json.RawMessage)) != io.EOF ||
		!wire.ValidModel(in.Model) || !apiProvider(in.Provider) || (in.N != nil && *in.N != 1) ||
		(in.StreamOptions != nil && !in.Stream) || (in.Tools != nil && len(in.Tools) == 0) ||
		(in.MaxTokens != nil && in.MaxCompletionTokens != nil) {
		apiError(w, 400, "Invalid chat request. Use supported chat fields, one token limit, n=1, and stream_options only with stream=true.")
		return apiInput{}, false
	}
	chat := in.Chat
	chat.Messages = make([]wire.Message, len(in.Messages))
	for i, m := range in.Messages {
		content, ok := apiText(m.Content)
		if !ok {
			apiError(w, 400, "Only text messages and function tools are supported.")
			return apiInput{}, false
		}
		m.Message.Content = content
		chat.Messages[i] = m.Message
	}
	chat.MaxTokens = 1024
	if in.MaxTokens != nil {
		chat.MaxTokens = *in.MaxTokens
	} else if in.MaxCompletionTokens != nil {
		chat.MaxTokens = *in.MaxCompletionTokens
	}
	if string(chat.ToolChoice) == "null" {
		chat.ToolChoice = nil
	}
	if string(chat.Stop) == "null" {
		chat.Stop = nil
	}
	if err := chat.Validate(); err != nil {
		apiError(w, 400, err.Error())
		return apiInput{}, false
	}
	return apiInput{model: in.Model, chat: chat, stream: in.Stream, includeUsage: in.StreamOptions != nil && in.StreamOptions.IncludeUsage}, true
}

// compatible is an opt-in plaintext API for local programs. The outer site
// checks Host and Origin. The relay receives only sealed chat packets.
func compatible(p *peer) http.Handler {
	slots := make(chan struct{}, apiInFlight)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil || !net.ParseIP(host).IsLoopback() || len(p.pins) == 0 && p.trust == nil && !p.allowSim {
			apiError(w, 403, "This API requires a local connection and a pinned provider.")
			return
		}
		provisional := r.Header.Values("X-Weightlink-Provisional")
		if len(provisional) > 1 || len(provisional) == 1 && provisional[0] != "true" {
			apiError(w, 400, "Invalid provisional stream flag.")
			return
		}
		method := http.MethodPost
		switch r.URL.Path {
		case "/v1/models":
			method = http.MethodGet
		case "/v1/chat/completions":
		default:
			apiError(w, 404, "Unknown endpoint.")
			return
		}
		if r.Method != method {
			w.Header().Set("Allow", method)
			apiError(w, 405, "Unsupported method.")
			return
		}
		if r.URL.RawQuery != "" {
			apiError(w, 400, "Query parameters are unsupported.")
			return
		}
		flags := r.Header.Values(includeReceiptHeader)
		if len(flags) > 0 && (method != http.MethodPost || len(flags) != 1 || (flags[0] != "true" && flags[0] != "false")) {
			apiError(w, 400, "Send a single X-Weightlink-Include-Receipt header with true or false on chat requests only.")
			return
		}
		includeReceipt := len(flags) == 1 && flags[0] == "true"
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			apiError(w, 429, "Local API at capacity.")
			return
		}
		var input apiInput
		if method == http.MethodPost {
			var valid bool
			input, valid = apiChat(w, r)
			if !valid {
				return
			}
		}
		ctx, cancel := context.WithTimeout(r.Context(), 265*time.Second)
		defer cancel()
		offers, err := p.directory(ctx)
		if err != nil {
			if method == http.MethodPost {
				apiError(w, 429, "Provider directory unavailable. Request was not dispatched.")
			} else {
				apiError(w, 502, "Provider directory unavailable.")
			}
			return
		}
		if input.chat.Spend != "" {
			apiError(w, 400, "Use the local credit proof header only.")
			return
		}
		spend := r.Header.Values("X-Weightlink-Spend")
		if len(spend) > 0 {
			if method != "POST" || len(spend) != 1 || raw(spend[0], 32) == nil || len(p.pins) != 1 {
				apiError(w, 400, "One prepaid proof requires one pinned provider.")
				return
			}
			input.chat.Spend = spend[0]
		}
		o, err := choose(offers, input.model, input.chat.MaxTokens)
		if method == http.MethodGet {
			data := []map[string]any{}
			seen := map[string]bool{}
			for _, r := range offers {
				if !seen[r.Model] && r.free > 0 {
					seen[r.Model] = true
					// Match the cheapest current eligible route, not a random key sort order.
					candidate, err := choose(offers, r.Model, 0)
					if err != nil {
						continue
					}
					data = append(data, map[string]any{"id": r.Model, "object": "model", "created": 0, "owned_by": candidate.Provider, "simulation": candidate.Simulation})
				}
			}
			writeJSON(w, map[string]any{"object": "list", "data": data})
			return
		}
		if err != nil {
			apiError(w, 429, "No eligible provider is idle. Request was not dispatched.")
			return
		}
		if o.Model != input.model {
			apiError(w, 404, "Model unavailable from the pinned provider.")
			return
		}
		// After dispatch, a transport failure is an uncertain outcome. Do
		// not retry or signal a safe-to-retry admission refusal.
		w.Header().Set("X-Weightlink-Provider", o.Provider)
		w.Header().Set("X-Weightlink-Simulation", fmt.Sprint(o.Simulation))
		trial := len(provisional) == 1
		if trial && (!input.stream || !includeReceipt || !engine.PlainText(input.chat) || p.trust == nil || len(r.Header.Values("TE")) != 1 || !strings.EqualFold(strings.TrimSpace(r.Header.Get("TE")), "trailers")) {
			apiError(w, 400, "Verified benchmark streams require policy, text, receipt and trailer support.")
			return
		}
		if trial {
			w.Header().Set("Trailer", receiptHeader)
		}
		var stream *apiStream
		var emit func(string) error
		if input.stream {
			stream = newAPIStream(w, ctx, input)
			// Reader.Read authenticates each delta. Only the terminal receipt
			// commits to the whole answer. Policy live output requires an explicit opt-in.
			if trial || !includeReceipt && p.trust == nil && engine.PlainText(input.chat) {
				emit = func(text string) error {
					err := stream.provisional(text)
					if err != nil {
						cancel()
					}
					return err
				}
			}
		}
		answer, record, err := p.ask(ctx, o, input.chat, emit)
		if err != nil || answer.Error != "" || record == nil {
			if ctx.Err() != nil {
				return
			}
			if stream != nil && stream.started {
				stream.fail()
				return
			}
			apiError(w, 502, "Could not obtain a valid answer from the pinned provider.")
			return
		}
		if includeReceipt {
			blob, err := json.Marshal(record)
			if err != nil {
				apiError(w, 502, "Could not encode the signed receipt.")
				return
			}
			if trial && !stream.started {
				w.Header().Del("Trailer")
			}
			w.Header().Set(receiptHeader, base64.RawURLEncoding.EncodeToString(blob))
		}
		writeCompletion(w, stream, input, answer)
	})
}

func writeCompletion(w http.ResponseWriter, stream *apiStream, input apiInput, answer wire.Answer) {
	var usage map[string]any
	if u := answer.Usage; u != nil && u.Validate() == nil && u.Completion <= int64(input.chat.MaxTokens) {
		usage = map[string]any{
			"prompt_tokens": u.Prompt, "completion_tokens": u.Completion,
			"total_tokens":          u.Prompt + u.Completion,
			"prompt_tokens_details": map[string]int64{"cached_tokens": u.Cached},
		}
	}
	finish := answer.FinishReason
	if finish == "" {
		finish = "stop"
		if answer.ToolCalls != nil {
			finish = "tool_calls"
		}
	}
	if stream != nil {
		stream.complete(answer, finish, usage)
		return
	}
	envelope := completionEnvelope(input.model, "chat.completion")
	message := map[string]any{"role": "assistant", "content": answer.Content}
	if answer.ToolCalls != nil {
		message["tool_calls"] = answer.ToolCalls
		if answer.Content == "" {
			message["content"] = nil
		}
	}
	envelope["usage"] = usage
	envelope["choices"] = []map[string]any{{"index": 0, "message": message, "finish_reason": finish}}
	writeJSON(w, envelope)
}

func completionEnvelope(model, object string) map[string]any {
	return map[string]any{"id": "chatcmpl-" + rand.Text(), "object": object, "created": time.Now().Unix(), "model": model}
}

// One SSE response keeps the same completion ID from the first token to
// verified termination. Delay headers until the first authenticated delta
// so a pre-stream failure still has an ordinary HTTP error status.
type apiStream struct {
	w            http.ResponseWriter
	ctx          context.Context
	envelope     map[string]any
	started      bool
	includeUsage bool
}

func newAPIStream(w http.ResponseWriter, ctx context.Context, in apiInput) *apiStream {
	envelope := completionEnvelope(in.model, "chat.completion.chunk")
	if in.includeUsage {
		envelope["usage"] = nil
	}
	return &apiStream{w: w, ctx: ctx, envelope: envelope, includeUsage: in.includeUsage}
}

func (s *apiStream) send(data string) error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if _, err := io.WriteString(s.w, "data: "+data+"\n\n"); err != nil {
		return err
	}
	return http.NewResponseController(s.w).Flush()
}

func (s *apiStream) choices(choices []map[string]any) error {
	s.envelope["choices"] = choices
	data, err := json.Marshal(s.envelope)
	if err != nil {
		return err
	}
	return s.send(string(data))
}

func (s *apiStream) delta(part map[string]any, reason any) error {
	return s.choices([]map[string]any{{"index": 0, "delta": part, "finish_reason": reason}})
}

func (s *apiStream) start(mode string) error {
	s.started = true
	s.w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	s.w.Header().Set("X-Accel-Buffering", "no")
	s.w.Header().Set("X-Weightlink-Stream", mode)
	return s.delta(map[string]any{"role": "assistant"}, nil)
}

func (s *apiStream) provisional(text string) error {
	if !s.started {
		if err := s.start("provisional"); err != nil {
			return err
		}
	}
	return s.delta(map[string]any{"content": text}, nil)
}

func (s *apiStream) fail() {
	// Never append a normal finish, usage or [DONE] after an aborted stream.
	_ = s.send(`{"error":{"message":"Stream failed before verification. Discard provisional content.","type":"weightlink_error","code":"verification_failed"}}`)
}

func (s *apiStream) complete(answer wire.Answer, finish string, usage map[string]any) {
	// A terminal-only provider can also serve an incremental request. Replay
	// text only when no content has already been delivered.
	if !s.started {
		if s.start("verified") != nil {
			return
		}
		for text := answer.Content; len(text) > 0; {
			end := min(512, len(text))
			for end < len(text) && !utf8.RuneStart(text[end]) {
				end--
			}
			if s.delta(map[string]any{"content": text[:end]}, nil) != nil {
				return
			}
			text = text[end:]
		}
	}
	if answer.ToolCalls != nil {
		for i, call := range *answer.ToolCalls {
			start := map[string]any{"index": i, "id": call.ID, "type": "function", "function": map[string]string{"name": call.Function.Name, "arguments": ""}}
			args := map[string]any{"index": i, "function": map[string]string{"arguments": call.Function.Arguments}}
			for _, fragment := range []map[string]any{start, args} {
				if s.delta(map[string]any{"tool_calls": []map[string]any{fragment}}, nil) != nil {
					return
				}
			}
		}
	}
	if s.delta(map[string]any{}, finish) != nil {
		return
	}
	if s.includeUsage && usage != nil {
		s.envelope["usage"] = usage
		if s.choices([]map[string]any{}) != nil {
			return
		}
	}
	_ = s.send("[DONE]")
}
