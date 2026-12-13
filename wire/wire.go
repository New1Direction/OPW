package wire

import (
	"encoding/binary"
	"encoding/json"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	Version        = "weightlink/2"
	OfferTTL       = 5 * time.Minute
	clockSkew      = 30 * time.Second
	MaxChatBytes   = 48 << 10
	MaxAnswerBytes = 96 << 10
	requestLimit   = 320 << 10 // Includes room for JSON escaping.
	replyLimit     = 608 << 10
	overhead       = 12 + 16 // GCM nonce and tag
)

type Message struct {
	ToolCalls  *Calls `json:"tool_calls,omitempty"`
	ToolCallID string `json:"tool_call_id,omitempty"`
	Name       string `json:"name,omitempty"`
	Role       string `json:"role"`
	Content    string `json:"content"`
}

type Chat struct {
	// Provider-local credit proof, sealed with the request. Erase before engine dispatch.
	Spend             string          `json:"spend,omitempty"`
	Tools             []Tool          `json:"tools,omitempty"`
	ToolChoice        json.RawMessage `json:"tool_choice,omitempty"`
	ParallelToolCalls *bool           `json:"parallel_tool_calls,omitempty"`
	Temperature       *float64        `json:"temperature,omitempty"`
	TopP              *float64        `json:"top_p,omitempty"`
	Stop              json.RawMessage `json:"stop,omitempty"`
	Seed              *int64          `json:"seed,omitempty"`
	Messages          []Message       `json:"messages"`
	MaxTokens         int             `json:"max_tokens"`
}

type Answer struct {
	ToolCalls    *Calls `json:"tool_calls,omitempty"`
	FinishReason string `json:"finish_reason,omitempty"`
	Usage        *Usage `json:"usage,omitempty"`
	Content      string `json:"content"`
	Error        string `json:"error,omitempty"`
}

// Frame prepends each bounded field with its four-byte big-endian byte
// length. Pass a unique protocol/domain string as the first field.
func Frame(fields ...string) []byte {
	var out []byte
	for _, field := range fields {
		out = binary.BigEndian.AppendUint32(out, uint32(len(field)))
		out = append(out, field...)
	}
	return out
}

func validLabel(s string, limit int) bool {
	if len(s) == 0 || len(s) > limit || !utf8.ValidString(s) || strings.TrimSpace(s) != s {
		return false
	}
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

// ValidModel reports whether a model name can be placed in an offer.
func ValidModel(model string) bool { return validLabel(model, 256) }
