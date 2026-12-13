package main

import (
	"context"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
	pb "weightlink/gen/weightlink/v2"
	"weightlink/sdk"
	"weightlink/wire"
)

func TestPublicSocketRoundTrip(t *testing.T) {
	ctx, stop := context.WithTimeout(t.Context(), 6*time.Second)
	srv := httptest.NewUnstartedServer(nil)
	srv.Config.Handler = socketHandler(ctx, srv.Listener.Addr(), nil)
	srv.StartTLS()
	defer srv.Close()
	defer stop()
	u, _ := url.Parse(srv.URL)
	u.Scheme = "wss"
	a := socketTarget(u, srv.Client())
	b := socketTarget(u, srv.Client())
	defer a.client.CloseIdleConnections()
	defer b.client.CloseIdleConnections()
	r := &pb.Registration{Name: "Public test", Model: modelFixture, ContextTokens: 8192, Concurrency: 1, WeightsSha256: simWeights()}
	worker, e := sdk.New(sdk.Config{Registration: r, Backend: sdk.Sim{}})
	if e != nil {
		t.Fatal(e)
	}
	go worker.Serve(ctx, a.rpcOrigin(), a.client)
	client := &peer{relays: []*relayTarget{b}, allowSim: true, onlySim: true, pins: []string{worker.Registration().Provider}}
	for {
		l, err := client.directory(ctx)
		if len(l) == 1 {
			a, proof, e := client.ask(ctx, l[0], wire.Chat{Messages: []wire.Message{{Role: "user", Content: "public test"}}, MaxTokens: 16}, nil)
			if e != nil || a.Content == "" || !proof.Receipt.Simulation {
				t.Fatal(e)
			}
			break
		}
		if err != nil || ctx.Err() != nil {
			t.Fatal(err)
		}
		time.Sleep(30 * time.Millisecond)
	}
}
