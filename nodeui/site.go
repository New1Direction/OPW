// Package nodeui provides a local operator console. Only the host's Start
// callback may activate a provider. A GET request never starts a session.
package nodeui

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"sync"
)

type Config struct {
	Mode        string   `json:"mode"`
	Name        string   `json:"name"`
	Model       string   `json:"model"`
	Engine      string   `json:"engine"`
	Manifest    string   `json:"manifest"`
	Policy      string   `json:"policy"`
	Socket      string   `json:"socket"`
	Credits     string   `json:"credits"`
	Relays      []string `json:"relays"`
	Workers     int      `json:"workers"`
	Context     int      `json:"context"`
	InputPrice  uint64   `json:"input_price"`
	OutputPrice uint64   `json:"output_price"`
	MaxAttempts uint64   `json:"max_attempts"`
	Stream      bool     `json:"stream"`
	Consent     bool     `json:"consent"`
}

// Event fields are for public status only. Never include prompts, replies,
// raw engine errors, file contents, private keys or authentication tokens.
type Event struct {
	Status, Message, Provider, Session, Model                string
	Served, Errors, Attempts, PromptTokens, CompletionTokens uint64
	Earned, Paid, Outstanding                                uint64
	Active, Connected                                        int
	SetMetrics                                               bool
}

type Site struct {
	mu         sync.Mutex
	sessions   sync.WaitGroup
	token      string
	start      func(context.Context, Config, func(Event)) error
	cancel     context.CancelFunc
	event      Event
	mode       string
	closed     bool
	generation uint64
	probe      chan struct{}
}

func New(start func(context.Context, Config, func(Event)) error) *Site {
	var id [32]byte
	rand.Read(id[:])
	return &Site{start: start, token: base64.RawURLEncoding.EncodeToString(id[:]), event: Event{Status: "Idle"}, probe: make(chan struct{}, 1)}
}

func (s *Site) Token() string { return s.token }

// Close prevents new sessions, cancels the active callback, and waits for
// its resources (including any local credit database) to be released.
func (s *Site) Close() {
	s.mu.Lock()
	s.closed = true
	if s.cancel != nil {
		s.cancel()
	}
	s.mu.Unlock()
	s.sessions.Wait()
}
