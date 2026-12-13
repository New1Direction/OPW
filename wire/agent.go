package wire

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Chat tools are inert declarations. Only an application on the client may
// choose to validate and execute a proposed call.
type Tool struct {
	Type     string       `json:"type"`
	Function FunctionSpec `json:"function"`
}
type FunctionSpec struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
	Strict      *bool           `json:"strict,omitempty"`
}
type Calls []ToolCall
type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function FunctionCall `json:"function"`
}
type FunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

var fnName = regexp.MustCompile("^[a-zA-Z0-9_-]{1,64}$")
var callID = regexp.MustCompile("^[a-zA-Z0-9_.:-]{1,128}$")

func object(b []byte) bool {
	b = bytes.TrimSpace(b)
	return len(b) > 1 && b[0] == '{' && utf8.Valid(b) && json.Valid(b)
}

func checkCalls(calls *Calls) error {
	if calls == nil {
		return nil
	}
	if len(*calls) < 1 || len(*calls) > 32 {
		return errors.New("expected 1 to 32 tool calls")
	}
	seen := map[string]bool{}
	for _, call := range *calls {
		if !callID.MatchString(call.ID) || seen[call.ID] || call.Type != "function" || !fnName.MatchString(call.Function.Name) || !object([]byte(call.Function.Arguments)) {
			return errors.New("invalid tool call or duplicate ID")
		}
		seen[call.ID] = true
	}
	return nil
}

func (c Chat) selection() (string, string, error) {
	if len(c.ToolChoice) == 0 || string(c.ToolChoice) == "null" {
		return "auto", "", nil
	}
	var mode string
	if json.Unmarshal(c.ToolChoice, &mode) == nil && (mode == "none" || mode == "auto" || mode == "required") {
		return mode, "", nil
	}
	var limit struct {
		Type     string `json:"type"`
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	dec := json.NewDecoder(bytes.NewReader(c.ToolChoice))
	dec.DisallowUnknownFields()
	if object(c.ToolChoice) && dec.Decode(&limit) == nil && limit.Type == "function" && fnName.MatchString(limit.Function.Name) {
		return "required", limit.Function.Name, nil
	}
	return "", "", errors.New("invalid tool_choice")
}

func (c Chat) options() error {
	if len(c.Tools) > 128 {
		return errors.New("too many tools")
	}
	seen := map[string]bool{}
	for _, t := range c.Tools {
		f := t.Function
		if t.Type != "function" || !fnName.MatchString(f.Name) || seen[f.Name] || !utf8.ValidString(f.Description) || (len(f.Parameters) > 0 && !object(f.Parameters)) {
			return errors.New("invalid or repeated function definition")
		}
		seen[f.Name] = true
	}
	mode, forced, err := c.selection()
	if err != nil {
		return err
	}
	if (forced != "" && !seen[forced]) || (mode == "required" && len(seen) == 0) {
		return errors.New("requested function is unavailable")
	}
	if x := c.Temperature; x != nil && (*x < 0 || *x > 2 || math.IsNaN(*x)) {
		return errors.New("invalid temperature")
	}
	if x := c.TopP; x != nil && (*x < 0 || *x > 1 || math.IsNaN(*x)) {
		return errors.New("invalid top_p")
	}
	if len(c.Stop) > 0 && string(c.Stop) != "null" {
		var single string
		var values []string
		if json.Unmarshal(c.Stop, &single) == nil {
			values = []string{single}
		} else if json.Unmarshal(c.Stop, &values) != nil {
			return errors.New("invalid stop sequence")
		}
		if len(values) == 0 || len(values) > 4 {
			return errors.New("expected 1 to 4 stop strings")
		}
		for _, s := range values {
			if len(s) == 0 || len(s) > 512 {
				return errors.New("invalid stop string")
			}
		}
	}
	return nil
}

func (c Chat) Validate() error {
	if c.Spend != "" && len(c.Spend) != 43 {
		return errors.New("invalid prepaid proof")
	}
	if c.MaxTokens < 1 || c.MaxTokens > 4096 {
		return errors.New("max_tokens must be 1 to 4096")
	}
	if len(c.Messages) < 1 || len(c.Messages) > 64 {
		return errors.New("expected 1 to 64 messages")
	}
	if err := c.options(); err != nil {
		return err
	}
	used, pending := map[string]bool{}, map[string]string{}
	size := 0
	for i, m := range c.Messages {
		size += len(m.Content)
		if size > MaxChatBytes || !utf8.ValidString(m.Content) || (strings.TrimSpace(m.Content) == "" && m.ToolCalls == nil) {
			return errors.New("expected nonblank text up to 48 KiB")
		}
		if m.Name != "" && !fnName.MatchString(m.Name) {
			return errors.New("invalid message name")
		}
		if m.ToolCalls != nil && m.Role != "assistant" || m.ToolCallID != "" && m.Role != "tool" {
			return errors.New("misplaced tool information")
		}
		if len(pending) > 0 && m.Role != "tool" {
			return errors.New("missing tool results")
		}
		switch m.Role {
		case "user":
		case "system", "developer":
			if i != 0 {
				return errors.New("only one initial system or developer message is supported")
			}
		case "assistant":
			if m.ToolCalls != nil {
				if err := checkCalls(m.ToolCalls); err != nil {
					return err
				}
				for _, call := range *m.ToolCalls {
					if used[call.ID] {
						return errors.New("repeated call ID in history")
					}
					used[call.ID] = true
					pending[call.ID] = call.Function.Name
				}
			}
		case "tool":
			if name, ok := pending[m.ToolCallID]; !ok || (m.Name != "" && name != m.Name) {
				return errors.New("tool result does not match an outstanding call")
			}
			delete(pending, m.ToolCallID)
		default:
			return errors.New("unknown role")
		}
	}
	end := c.Messages[len(c.Messages)-1].Role
	if len(pending) != 0 || (end != "user" && end != "tool") {
		return errors.New("end with a user message or complete tool results")
	}
	if b, err := json.Marshal(c); err != nil || len(b) > requestLimit {
		return errors.New("encoded chat exceeds 320 KiB")
	}
	return nil
}

func (a Answer) Validate() error {
	if a.Usage != nil && (a.Error != "" || a.Usage.Validate() != nil) {
		return errors.New("invalid answer usage")
	}
	if len(a.Content) > MaxAnswerBytes || len(a.Error) > 1024 || !utf8.ValidString(a.Content) || !utf8.ValidString(a.Error) {
		return errors.New("invalid answer size or encoding")
	}
	if a.Error != "" {
		if a.Content != "" || a.ToolCalls != nil || a.FinishReason != "" {
			return errors.New("error mixed with result")
		}
		return nil
	}
	if a.ToolCalls == nil {
		if a.Content == "" || (a.FinishReason != "" && a.FinishReason != "stop" && a.FinishReason != "length") {
			return errors.New("invalid text answer")
		}
	} else {
		if a.FinishReason != "tool_calls" {
			return errors.New("incomplete tool request")
		}
		if err := checkCalls(a.ToolCalls); err != nil {
			return err
		}
	}
	if b, err := json.Marshal(a); err != nil || len(b) > replyLimit {
		return errors.New("oversized reply")
	}
	return nil
}

// ValidateFor rejects unsolicited and mismatched calls on both sides of
// the relay. Argument schema enforcement and authorization stay client-side.
func (a Answer) ValidateFor(c Chat) error {
	if err := a.Validate(); err != nil {
		return err
	}
	if a.Error != "" {
		return nil
	}
	if a.Usage != nil && a.Usage.Completion > int64(c.MaxTokens) {
		return errors.New("answer over token budget")
	}
	mode, forced, err := c.selection()
	if err != nil {
		return err
	}
	if a.ToolCalls == nil {
		if mode == "required" {
			return errors.New("required call missing")
		}
		return nil
	}
	if mode == "none" || (c.ParallelToolCalls != nil && !*c.ParallelToolCalls && len(*a.ToolCalls) > 1) {
		return errors.New("tool selection violation")
	}
	allowed := map[string]bool{}
	for _, t := range c.Tools {
		allowed[t.Function.Name] = true
	}
	ids := map[string]bool{}
	for _, m := range c.Messages {
		if m.ToolCalls != nil {
			for _, call := range *m.ToolCalls {
				ids[call.ID] = true
			}
		}
	}
	for _, call := range *a.ToolCalls {
		if !allowed[call.Function.Name] || ids[call.ID] || (forced != "" && call.Function.Name != forced) {
			return errors.New("unexpected tool call")
		}
	}
	return nil
}
