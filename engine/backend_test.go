package engine

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"weightlink/wire"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func local(t *testing.T, stream bool, body io.ReadCloser, inspect func(map[string]any)) Backend {
	t.Helper()
	c, err := New("http://127.0.0.1:11434/v1")
	if err != nil {
		t.Fatal(err)
	}
	c.http.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		defer req.Body.Close()
		var payload map[string]any
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		accept := "application/json"
		if stream {
			accept = "text/event-stream"
		}
		if req.Method != "POST" || req.URL.Path != "/v1/chat/completions" || req.Header.Get("Accept") != accept ||
			req.Header.Get("Authorization") != "" || req.Header.Get("Content-Type") != "application/json" ||
			payload["stream"] != stream || payload["model"] != "qwen3:8b" || payload["reasoning_effort"] != "none" ||
			payload["max_tokens"] != float64(32) {
			t.Fatal("unexpected request")
		}
		if stream {
			opt, ok := payload["stream_options"].(map[string]any)
			if !ok || opt["include_usage"] != true {
				t.Fatal("missing include_usage")
			}
		} else if payload["stream_options"] != nil {
			t.Fatal("stream options in buffered request")
		}
		if inspect != nil {
			inspect(payload)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {accept + "; charset=UTF-8"}}, Body: body}, nil
	})
	return Backend{Client: c, Stream: stream}
}

func testChat() wire.Chat {
	return wire.Chat{Messages: []wire.Message{{Role: "developer", Content: "Be brief."}, {Role: "user", Content: "Hello!"}}, MaxTokens: 32}
}

const measured = `{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12,"prompt_tokens_details":{"cached_tokens":3}}`
const done = "data: [DONE]\n\n"

func event(doc string) string { return "data: " + doc + "\n\n" }
func textChunk(s string) string {
	encoded, _ := json.Marshal(s)
	return event(`{"model":"qwen3:8b","choices":[{"index":0,"delta":{"content":` + string(encoded) + `},"finish_reason":null}]}`)
}

var finish = event(`{"choices":[{"delta":{},"finish_reason":"stop"}]}`)
var counts = event(`{"choices":[],"usage":` + measured + `}`)

func ignore(string) error { return nil }

func TestSSEIncremental(t *testing.T) {
	c := testChat()
	temp, seed := 0.0, int64(9)
	c.Temperature = &temp
	c.Seed = &seed
	c.Stop = json.RawMessage(`["END"]`)
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	backend := local(t, true, reader, func(p map[string]any) {
		if p["messages"].([]any)[0].(map[string]any)["role"] != "system" || p["temperature"] != float64(0) ||
			p["seed"] != float64(9) || p["stop"].([]any)[0] != "END" {
			t.Fatal("lost model options")
		}
	})
	observed := make(chan struct{}, 1)
	feeding := make(chan error, 1)
	go func() {
		defer writer.Close()
		first := ": alive\r\n\r\nid: 1\r\nevent: message\r\ndata: {\"choices\":[\r\ndata: {\"delta\":{\"role\":\"assistant\",\"reasoning_content\":\"PRIVATE\"}}]}\r\n\r\n" + textChunk("Hello ")
		if _, err := io.WriteString(writer, first); err != nil {
			feeding <- err
			return
		}
		select {
		case <-observed:
		case <-time.After(3 * time.Second):
			feeding <- errors.New("no delta delivered before the end of inference")
			return
		}
		_, err := io.WriteString(writer, textChunk("世界")+finish+counts+done)
		feeding <- err
	}()
	var parts []string
	answer, err := backend.Complete(t.Context(), "qwen3:8b", c, func(delta string) error {
		parts = append(parts, delta)
		if len(parts) == 1 {
			observed <- struct{}{}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = <-feeding; err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(parts, []string{"Hello ", "世界"}) || answer.Content != "Hello 世界" || answer.FinishReason != "stop" ||
		answer.Usage == nil || *answer.Usage != (wire.Usage{Prompt: 10, Completion: 2, Cached: 3}) {
		t.Fatalf("unexpected answer: %+v", answer)
	}
	if c.Messages[0].Role != "developer" {
		t.Fatal("caller chat mutated")
	}
}

func TestInlineUsageAndSafeSplit(t *testing.T) {
	body := textChunk("x <") + textChunk(" y") + event(`{"choices":[{"delta":{"content":"!"},"finish_reason":"length"}],"usage":`+measured+`}`) + strings.TrimSpace(done)
	backend := local(t, true, io.NopCloser(strings.NewReader(body)), nil)
	var text strings.Builder
	a, err := backend.Complete(t.Context(), "qwen3:8b", testChat(), func(s string) error { text.WriteString(s); return nil })
	if err != nil || a.FinishReason != "length" || a.Content != "x < y!" || text.String() != a.Content || a.Usage == nil {
		t.Fatalf("incorrect answer or error: %v", err)
	}
}

func TestRejectMalformedStreams(t *testing.T) {
	first := textChunk("answer")
	for name, body := range map[string]string{
		"early EOF":                first + finish + counts,
		"missing usage":            first + finish + done,
		"missing finish":           first + counts + done,
		"missing text":             finish + counts + done,
		"partial":                  first + finish + "data: {",
		"wrong model":              strings.Replace(first, "qwen3:8b", "other", 1) + finish + counts + done,
		"bad role":                 event(`{"choices":[{"delta":{"role":"user","content":"PRIVATE"}}]}`) + finish + counts + done,
		"wrong index":              strings.Replace(first, `"index":0`, `"index":1`, 1) + finish + counts + done,
		"multiple choices":         event(`{"choices":[{},{}]}`) + finish + counts + done,
		"error":                    event(`{"error":{"message":"PRIVATE"}}`),
		"error event":              "event: error\n" + first + finish + counts + done,
		"dedicated reasoning only": event(`{"choices":[{"delta":{"reasoning":"PRIVATE"}}]}`) + finish + counts + done,
		"split reasoning":          textChunk("<th") + textChunk("in") + textChunk("k>PRIVATE") + finish + counts + done,
		"split channel":            textChunk("<|channel|>an") + textChunk("alysis PRIVATE") + finish + counts + done,
		"reasoning":                textChunk("<THINK>PRIVATE</THINK>ok") + finish + counts + done,
		"streamed tools":           event(`{"choices":[{"delta":{"tool_calls":[{}]}}]}`) + first + finish + counts + done,
		"duplicate usage":          first + finish + counts + counts + done,
		"incorrect total":          first + finish + strings.Replace(counts, "12", "13", 1) + done,
		"excess cache":             first + finish + strings.Replace(counts, "3", "11", 1) + done,
		"excess output":            first + finish + event(`{"usage":{"prompt_tokens":10,"completion_tokens":33}}`) + done,
		"after finish":             first + finish + first + counts + done,
		"unsupported finish":       first + strings.Replace(finish, "stop", "tool_calls", 1) + counts + done,
		"oversized delta":          textChunk(strings.Repeat("y", wire.MaxAnswerBytes+1)) + finish + counts + done,
		"oversized event":          event(strings.Repeat(" ", maxEventBytes)) + first + finish + counts + done,
		"invalid UTF8":             "data: \xff\n\n",
	} {
		t.Run(name, func(t *testing.T) {
			backend := local(t, true, io.NopCloser(strings.NewReader(body)), nil)
			var emitted strings.Builder
			a, err := backend.Complete(t.Context(), "qwen3:8b", testChat(), func(d string) error { emitted.WriteString(d); return nil })
			if err == nil || a != (wire.Answer{}) || strings.Contains(err.Error()+emitted.String(), "PRIVATE") {
				t.Fatalf("accepted invalid data or leaked reasoning: %v", err)
			}
		})
	}
}

func TestCancellationAndConsumerFailure(t *testing.T) {
	backend := local(t, true, io.NopCloser(strings.NewReader(textChunk("hello")+finish+counts+done)), nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := backend.Complete(ctx, "qwen3:8b", testChat(), ignore); !errors.Is(err, context.Canceled) {
		t.Fatal("ignored cancellation")
	}
	want := errors.New("consumer disconnected")
	if _, err := backend.Complete(t.Context(), "qwen3:8b", testChat(), func(string) error { return want }); !errors.Is(err, want) {
		t.Fatal("ignored consumer failure")
	}
}

func TestBufferedAndToolFallback(t *testing.T) {
	for _, tools := range []bool{false, true} {
		c := testChat()
		message := `{"content":"<think>PRIVATE</think>\nVisible"}`
		if tools {
			c.Tools = []wire.Tool{{Type: "function", Function: wire.FunctionSpec{Name: "lookup"}}}
			c.ToolChoice = json.RawMessage(`"required"`)
			message = `{"content":null,"tool_calls":[{"id":"a","type":"function","function":{"name":"lookup","arguments":"{}"}}]}`
		}
		body := `{"model":"qwen3:8b","choices":[{"message":` + message + `}],"usage":` + measured + `}`
		backend := local(t, false, io.NopCloser(strings.NewReader(body)), func(p map[string]any) {
			if tools && (p["tools"] == nil || p["tool_choice"] != "required") {
				t.Fatal("missing tools")
			}
		})
		backend.Stream = tools
		a, err := backend.Complete(t.Context(), "qwen3:8b", c, func(string) error { t.Fatal("buffered response emitted twice"); return nil })
		if err != nil || a.Usage == nil {
			t.Fatalf("missing usage or error: %v", err)
		}
		if tools {
			if a.ToolCalls == nil || a.FinishReason != "tool_calls" || (*a.ToolCalls)[0].Function.Name != "lookup" {
				t.Fatal("missing tool")
			}
		} else if a.Content != "Visible" || a.FinishReason != "stop" {
			t.Fatalf("incorrect text answer: %q", a.Content)
		}
	}
	for _, body := range []string{
		`{"choices":[{"message":{"content":"ok"}}]}`,
		`{"model":"different","choices":[{"message":{"content":"ok"}}],"usage":` + measured + `}`,
		`{"choices":[{"message":{"content":"<think>PRIVATE"}}],"usage":` + measured + `}`,
	} {
		backend := local(t, false, io.NopCloser(strings.NewReader(body)), nil)
		if _, err := backend.Complete(t.Context(), "qwen3:8b", testChat(), nil); err == nil {
			t.Fatal("accepted invalid buffered response")
		}
	}
}

func TestEngineTrustBoundary(t *testing.T) {
	for _, url := range []string{"http://example.com/v1", "https://localhost/v1?token=abc", "http://127.0.0.1/other", "http://0.0.0.0/v1"} {
		if _, err := New(url); err == nil {
			t.Error("accepted unsafe base")
		}
	}
	c, err := New("http://localhost:11434/v1")
	if err != nil {
		t.Fatal(err)
	}
	if c.http.Transport.(*http.Transport).Proxy != nil {
		t.Fatal("enabled environment proxies")
	}
	c.http.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/v1/models" {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"data":[{"id":"qwen3:8b"},{"id":"x:cloud"},{"id":"qwen3:8b"}]}`))}, nil
		}
		return &http.Response{StatusCode: 500, Body: io.NopCloser(strings.NewReader("PRIVATE"))}, nil
	})
	ids, err := c.Models(t.Context())
	if err != nil || !slices.Equal(ids, []string{"qwen3:8b"}) {
		t.Fatalf("unexpected models %v %v", ids, err)
	}
	for _, stream := range []bool{false, true} {
		b := Backend{Client: c, Stream: stream}
		if _, err = b.Complete(t.Context(), "qwen3:8b", testChat(), ignore); err == nil || strings.Contains(err.Error(), "PRIVATE") {
			t.Fatal("backend error exposed")
		}
	}
}
