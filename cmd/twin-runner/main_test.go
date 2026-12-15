package main

import (
	"context"
	"testing"
)

func TestServeShutdownClosesAllPagesAndBrowser(t *testing.T) {
	cfg := testRunnerConfig()
	cfg.Listen = "127.0.0.1:0"
	fake := newFakeBrowser()
	manager := newSessionManager(cfg, fake, discardLogger())
	for _, user := range []struct {
		id    string
		token string
	}{{"A001", "tok-A"}, {"B002", "tok-B"}} {
		if err := manager.Open(context.Background(), OpenRequest{UserID: user.id, Token: user.token}); err != nil {
			t.Fatal(err)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := serveWithSessions(ctx, cfg, manager, discardLogger()); err != nil {
		t.Fatalf("serveWithSessions: %v", err)
	}
	if !fake.page(1).isClosed() || !fake.page(2).isClosed() {
		t.Fatal("shutdown should close all pages")
	}
	if len(manager.Sessions()) != 0 {
		t.Fatalf("sessions after shutdown = %+v", manager.Sessions())
	}
	if fake.Connected(context.Background()) {
		t.Fatal("shutdown should close browser")
	}
}
