package codex

import (
	"context"
	"testing"

	"github.com/kinwyb/buibuiCodex/internal/agents/codex/rpcitem"
)

func TestSkillSetExtraRoots(t *testing.T) {
	conn := newStubRPC()
	c := newTestClient(t, conn)

	if err := NewSkill(c).SetExtraRoots(context.Background(), []string{"/app/skills"}); err != nil {
		t.Fatalf("SetExtraRoots error = %v", err)
	}
	calls := conn.callsOf(rpcitem.SkillsExtraRootsSet)
	if len(calls) != 1 {
		t.Fatalf("skills/extraRoots/set 调用次数 = %d", len(calls))
	}
	params, ok := calls[0].params.(map[string]any)
	if !ok {
		t.Fatalf("params = %#v", calls[0].params)
	}
	roots, ok := params["extraRoots"].([]string)
	if !ok || len(roots) != 1 || roots[0] != "/app/skills" {
		t.Fatalf("extraRoots = %#v", params["extraRoots"])
	}

	// 空列表不应调用 app-server
	if err := NewSkill(c).SetExtraRoots(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if len(conn.callsOf(rpcitem.SkillsExtraRootsSet)) != 1 {
		t.Fatal("空根目录列表不应调用 skills/extraRoots/set")
	}
}
