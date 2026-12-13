//go:build js && wasm

// Browserlab runs both endpoints and the relay transcript in a single tab.
// Every key belongs to a one-use simulated provider. No network, model,
// attestation, replay database or billing backend participates.
package main

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"syscall/js"
	"time"

	pb "weightlink/gen/weightlink/v2"
	"weightlink/protocol"
	"weightlink/wire"
)

const maxPromptBytes = 4096

type result struct {
	OK                 bool   `json:"ok"`
	Rejected           bool   `json:"rejected,omitempty"`
	Error              string `json:"error,omitempty"`
	ID                 string `json:"id,omitempty"`
	Provider           string `json:"provider,omitempty"`
	Model              string `json:"model,omitempty"`
	Answer             string `json:"answer,omitempty"`
	Ciphertext         string `json:"ciphertext,omitempty"`
	ResponseCiphertext string `json:"responseCiphertext,omitempty"`
	Signature          string `json:"signature,omitempty"`
}

func probe(prompt string, tamper bool) (result, error) {
	if len(prompt) > maxPromptBytes || strings.TrimSpace(prompt) == "" {
		return result{}, errors.New("enter a message of 1 to 4096 UTF-8 bytes")
	}

	_, signing, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return result{}, err
	}
	defer clear(signing)
	session, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return result{}, err
	}
	encode := base64.RawURLEncoding.EncodeToString
	// A fixture identifier only. There are no measured model weights.
	fixture := sha256.Sum256([]byte("weightlink/browser:sim"))
	reg := &pb.Registration{
		Name: "Browser demo", Model: "weightlink/browser:sim", Simulation: true,
		WeightsSha256: encode(fixture[:]), EncryptionKey: encode(session.PublicKey().Bytes()),
		ContextTokens: 8192, Concurrency: 1, Sequence: 1, Expires: time.Now().Add(time.Minute).Unix(),
	}
	if err := protocol.SignRegistration(reg, signing); err != nil {
		return result{}, err
	}

	// Seal verifies the signed registration before encrypting the chat.
	chat := wire.Chat{Messages: []wire.Message{{Role: "user", Content: prompt}}, MaxTokens: 32}
	q, client, err := protocol.Seal(reg, chat)
	if err != nil {
		return result{}, err
	}
	if tamper {
		q.Ciphertext[0] ^= 1
	}
	out := result{ID: q.Id, Provider: q.Provider, Model: q.Model, Ciphertext: encode(q.Ciphertext)}
	relay, err := protocol.NewTranscript(q, reg.Simulation)
	if err != nil {
		return result{}, err
	}
	opened, provider, err := protocol.Open(reg, q, session, signing)
	if err != nil {
		// Fail closed if a different error invalidates this negative test.
		if tamper && err.Error() == "query authentication failed" {
			out.Rejected, out.Error = true, err.Error()
			return out, nil
		}
		return result{}, err
	}
	if tamper || len(opened.Messages) != 1 || opened.Messages[0].Content != prompt {
		return result{}, errors.New("request integrity check failed")
	}

	// Use the same fixed text and synthetic usage as sdk.Sim. The protocol
	// permits a single terminal chunk containing the entire answer.
	final, err := provider.Finish(wire.Answer{
		Content: "Simulated response. No model was run.", FinishReason: "stop",
		Usage: &wire.Usage{Prompt: 48, Completion: 12},
	})
	if err != nil {
		return result{}, err
	}
	if err := relay.Check(final, time.Now()); err != nil {
		return result{}, err
	}
	_, answer, err := client.Read(final)
	if err != nil {
		return result{}, err
	}
	if answer == nil || final.Receipt == nil || !final.Receipt.Simulation {
		return result{}, errors.New("missing simulated answer or signed receipt")
	}
	out.OK = true
	out.Answer = answer.Content
	out.ResponseCiphertext = encode(final.Ciphertext)
	out.Signature = final.Receipt.Signature
	return out, nil
}

func invoke(_ js.Value, args []js.Value) any {
	if len(args) < 1 || len(args) > 2 || args[0].Type() != js.TypeString ||
		(len(args) == 2 && args[1].Type() != js.TypeBoolean) {
		return `{"ok":false,"error":"expected a message and optional tamper flag"}`
	}
	// Check UTF-16 units before copying an untrusted string into WASM.
	if js.Global().Get("Object").Invoke(args[0]).Length() > maxPromptBytes {
		return `{"ok":false,"error":"message exceeds 4096 UTF-8 bytes"}`
	}
	out, err := probe(args[0].String(), len(args) == 2 && args[1].Bool())
	if err != nil {
		out = result{Error: err.Error()}
	}
	data, err := json.Marshal(out)
	if err != nil {
		return `{"ok":false,"error":"could not encode result"}`
	}
	return string(data)
}

func main() {
	js.Global().Set("opwProbe", js.FuncOf(invoke))
	select {}
}
