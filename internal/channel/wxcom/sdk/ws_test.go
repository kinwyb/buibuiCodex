package sdk

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestSendAndWaitAckAcceptsImmediateReplyAck(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()

		var frame WsFrame
		if err := conn.ReadJSON(&frame); err != nil {
			t.Error(err)
			return
		}
		if err := conn.WriteJSON(&WsFrame{
			Headers: map[string]string{"req_id": frame.Headers["req_id"]},
		}); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()

	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	manager := NewWsManager(&WxComConfig{}, slog.Default(), nil, nil)
	manager.conn = conn
	manager.isConnected = true

	reqID := "test-immediate-ack"
	readErrCh := make(chan error, 1)
	go func() {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			readErrCh <- err
			return
		}
		var frame WsFrame
		if err := json.Unmarshal(raw, &frame); err != nil {
			readErrCh <- err
			return
		}
		manager.handleFrame(&frame)
		readErrCh <- nil
	}()

	resultCh := make(chan error, 1)
	go func() {
		_, err := manager.sendAndWaitAck(&WsFrame{
			Cmd:     WsCmdSendMsg,
			Headers: map[string]string{"req_id": reqID},
			Body:    map[string]any{"chatid": "test"},
		}, reqID)
		resultCh <- err
	}()

	select {
	case err := <-resultCh:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("即时回执未被接收")
	}
	if err := <-readErrCh; err != nil {
		t.Fatal(err)
	}
}
