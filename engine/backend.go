package engine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"unicode/utf8"

	"weightlink/wire"
)

// Backend adapts a local inference server to sdk.Backend. Streaming requires
// OpenAI-compatible SSE and an explicit usage report. A failed stream is
// never replayed as a second request. Tool calls use complete JSON messages.
type Backend struct {
	Client *Client
	Stream bool
}

// PlainText reports whether a chat is eligible for incremental text deltas.
// A tool response in history needs the same buffering as a new tool request.
func PlainText(chat wire.Chat) bool {
	if len(chat.Tools) != 0 {
		return false
	}
	for _, m := range chat.Messages {
		if m.ToolCalls != nil || m.Role == "tool" {
			return false
		}
	}
	return true
}

func (b Backend) Complete(ctx context.Context, model string, chat wire.Chat, emit func(string) error) (wire.Answer, error) {
	if b.Client == nil || b.Client.http == nil {
		return wire.Answer{}, errors.New("missing model client")
	}
	if err := ctx.Err(); err != nil {
		return wire.Answer{}, err
	}
	if !b.Stream || !PlainText(chat) {
		a, err := b.Client.Complete(ctx, model, chat)
		if err != nil {
			return wire.Answer{}, err
		}
		if a.Usage == nil {
			return wire.Answer{}, errors.New("model server omitted valid usage")
		}
		return a, nil
	}
	if emit == nil {
		return wire.Answer{}, errors.New("streaming requires a consumer")
	}
	body, err := completionBody(model, chat, true)
	if err != nil {
		return wire.Answer{}, err
	}
	res, err := b.Client.send(ctx, http.MethodPost, "/chat/completions", body, "text/event-stream")
	if err != nil {
		return wire.Answer{}, err
	}
	defer res.Body.Close()
	if typ, _, err := mime.ParseMediaType(res.Header.Get("Content-Type")); err != nil || typ != "text/event-stream" {
		return wire.Answer{}, errors.New("model server did not return event-stream data")
	}
	s := completionStream{model: model, chat: chat, emit: emit}
	return s.read(ctx, res.Body)
}

const (
	maxEventBytes  = 1 << 20
	maxStreamBytes = 8 << 20
	maxEvents      = 16384
)

var badStream = errors.New("malformed or incomplete model stream")

type completionStream struct {
	model   string
	chat    wire.Chat
	emit    func(string) error
	events  int
	content strings.Builder
	pending string
	finish  string
	usage   *wire.Usage
}

// read dispatches a complete SSE event as soon as its blank line arrives.
// Reject an EOF without the explicit terminator, even after valid counters.
func (s *completionStream) read(ctx context.Context, r io.Reader) (wire.Answer, error) {
	bounded := &io.LimitedReader{R: r, N: maxStreamBytes + 1}
	scanner := bufio.NewScanner(bounded)
	scanner.Buffer(make([]byte, 4096), maxEventBytes)
	var event []byte
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return wire.Answer{}, err
		}
		line := scanner.Bytes()
		if !utf8.Valid(line) || bounded.N == 0 {
			return wire.Answer{}, badStream
		}
		if len(line) == 0 {
			if len(event) == 0 {
				continue
			}
			if bytes.Equal(bytes.TrimSpace(event), []byte("[DONE]")) {
				return s.complete()
			}
			if err := s.consume(event); err != nil {
				return wire.Answer{}, err
			}
			event = event[:0]
			continue
		}
		field, data, _ := bytes.Cut(line, []byte(":"))
		data = bytes.TrimPrefix(data, []byte(" "))
		switch string(field) {
		case "data":
			if len(event)+len(data)+1 > maxEventBytes {
				return wire.Answer{}, badStream
			}
			event = append(event, data...)
			event = append(event, '\n')
		case "event":
			if string(data) != "message" {
				return wire.Answer{}, badStream
			}
		case "", "id", "retry":
			// Heartbeats and transport metadata carry no completion data.
		default:
			return wire.Answer{}, badStream
		}
	}
	if err := ctx.Err(); err != nil {
		return wire.Answer{}, err
	}
	if scanner.Err() == nil && bounded.N > 0 && bytes.Equal(bytes.TrimSpace(event), []byte("[DONE]")) {
		return s.complete()
	}
	return wire.Answer{}, badStream
}

func (s *completionStream) consume(event []byte) error {
	// Explicitly select delta.content. Separate reasoning fields never enter
	// the public stream, the assembled answer or an error diagnostic.
	var msg struct {
		Model   string           `json:"model"`
		Error   *json.RawMessage `json:"error"`
		Usage   *json.RawMessage `json:"usage"`
		Choices []struct {
			Index  int    `json:"index"`
			Finish string `json:"finish_reason"`
			Delta  *struct {
				Role    string            `json:"role"`
				Content string            `json:"content"`
				Tools   []json.RawMessage `json:"tool_calls"`
				Legacy  *json.RawMessage  `json:"function_call"`
				Refusal *json.RawMessage  `json:"refusal"`
			} `json:"delta"`
		} `json:"choices"`
	}
	s.events++
	if s.events > maxEvents || json.Unmarshal(event, &msg) != nil || msg.Error != nil ||
		(msg.Model != "" && msg.Model != s.model) || len(msg.Choices) > 1 || s.usage != nil {
		return badStream
	}
	var delta string
	if len(msg.Choices) == 1 {
		c := msg.Choices[0]
		if s.finish != "" || c.Index != 0 || (c.Finish != "" && c.Finish != "stop" && c.Finish != "length") {
			return badStream
		}
		if d := c.Delta; d != nil {
			if (d.Role != "" && d.Role != "assistant") || len(d.Tools) != 0 || d.Legacy != nil || d.Refusal != nil {
				return badStream
			}
			delta = d.Content
		} else if c.Finish == "" {
			return badStream
		}
		s.finish = c.Finish
	} else if msg.Usage == nil {
		return badStream
	}
	if msg.Usage != nil {
		if s.finish == "" {
			return badStream
		}
		s.usage = reportedUsage(*msg.Usage, s.chat.MaxTokens)
		if s.usage == nil {
			return badStream
		}
	}
	if delta == "" {
		return nil
	}
	if len(delta) > wire.MaxAnswerBytes-s.content.Len() {
		return badStream
	}
	s.content.WriteString(delta)
	return s.forward(delta)
}

// For inline reasoning, use the buffered adapter. Hold any split marker
// prefix at a chunk boundary so its contents cannot escape before detection.
var markers = []string{"<think", "</think", "<analysis", "</analysis", "<reasoning", "</reasoning", "<|channel|>analysis"}

func reasoningMarkup(text string) bool {
	lower := strings.ToLower(text)
	for _, marker := range markers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func (s *completionStream) forward(delta string) error {
	text := s.pending + delta
	if reasoningMarkup(text) {
		return errors.New("inline reasoning is unsupported in streaming mode")
	}
	s.pending = ""
	if i := strings.LastIndexByte(text, '<'); i >= 0 {
		suffix := strings.ToLower(text[i:])
		for _, marker := range markers {
			if strings.HasPrefix(marker, suffix) {
				s.pending = text[i:]
				text = text[:i]
				break
			}
		}
	}
	if text != "" {
		return s.emit(text)
	}
	return nil
}

func (s *completionStream) complete() (wire.Answer, error) {
	a := wire.Answer{Content: s.content.String(), FinishReason: s.finish, Usage: s.usage}
	if a.FinishReason == "" || a.Usage == nil || strings.TrimSpace(a.Content) == "" || a.ValidateFor(s.chat) != nil {
		return wire.Answer{}, badStream
	}
	if s.pending != "" {
		if err := s.emit(s.pending); err != nil {
			return wire.Answer{}, err
		}
	}
	return a, nil
}
