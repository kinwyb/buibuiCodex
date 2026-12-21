package ext

import (
	"context"
	"testing"

	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

func TestEventSupplementAutoAnswersUserInputForNonInteractiveChannel(t *testing.T) {
	ctx := context.Background()
	ext := NewEventSupplementExtension()
	agent := &fakeAgent{id: "codex"}

	state := newTestState("req-1", "s-1", "")
	state.Input.Sender.Channel = "wxcom"
	event := state.BuildEvent()
	event.Type = messages.EventUserInput
	event.Message = &messages.Message{UserInput: &messages.UserInputRequest{ID: 123}}
	ext.SupplementEvent(ctx, state, agent, event)

	answers := agent.answerCalls()
	if len(answers) != 1 || answers[0].id != 123 || answers[0].answers != nil {
		t.Fatalf("非交互渠道应自动以空答案落掉: %+v", answers)
	}

	// 交互渠道（ws）不自动作答
	ext.MarkInteractive("ws")
	wsState := newTestState("req-2", "s-2", "")
	wsEvent := wsState.BuildEvent()
	wsEvent.Type = messages.EventUserInput
	wsEvent.Message = &messages.Message{UserInput: &messages.UserInputRequest{ID: 456}}
	ext.SupplementEvent(ctx, wsState, agent, wsEvent)
	if got := agent.answerCalls(); len(got) != 1 {
		t.Fatalf("交互渠道不应自动作答: %+v", got)
	}
}
