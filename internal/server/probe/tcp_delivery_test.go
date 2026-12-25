package probe

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"qqtang/internal/protocol/capture"
	"qqtang/internal/protocol/game"
)

// startTCPDeliveryServer runs the production accept loop with real sockets.
func startTCPDeliveryServer(t *testing.T) *Server {
	t.Helper()
	captureWriter, err := capture.Open(t.TempDir() + "/capture.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	server := &Server{
		config: Config{MaxPacketSize: 1 << 20, IdleTimeoutMS: 60_000, Listeners: []ListenerConfig{
			{Name: "game", Network: "tcp", Address: "127.0.0.1:0", Response: ResponseConfig{QQTLoginSuccess: true}},
		}},
		serverLifecycle: newServerLifecycle(), capture: captureWriter, logWriter: io.Discard,
	}
	ctx, cancel := context.WithCancel(context.Background())
	if err := server.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); _ = server.Close() })
	return server
}

func dialTCPDeliveryClient(t *testing.T, server *Server, uin uint32) (*net.TCPConn, *connectionSession) {
	t.Helper()
	connection, err := net.Dial("tcp4", server.Addresses()[0].Address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		server.liveMu.RLock()
		for _, session := range server.liveSessions {
			if session.remoteAddress == connection.LocalAddr().String() {
				server.liveMu.RUnlock()
				session.Profile = game.DefaultPlayerProfile()
				session.setUIN(uin)
				session.setRoomID(7)
				session.notePacket([]byte{1})
				return connection.(*net.TCPConn), session
			}
		}
		server.liveMu.RUnlock()
	}
	t.Fatal("connection was not accepted")
	return nil, nil
}

// A hung client keeps its TCP connection open but stops reading. Room events
// for everybody else must not wait for that client's full socket buffer.
func TestStalledRoomMemberDoesNotDelayOtherMembers(t *testing.T) {
	server := startTCPDeliveryServer(t)
	stalled, _ := dialTCPDeliveryClient(t, server, 1)
	_ = stalled.SetReadBuffer(4096)
	healthy, _ := dialTCPDeliveryClient(t, server, 2)
	// Enough data to fill every kernel buffer on the stalled path, delivered
	// one event at a time so the healthy member always keeps up.
	event := make([]byte, 32<<10)
	received := make([]byte, len(event))
	for index := range 400 {
		go server.broadcastRoomNotification(7, 3, "stall-test", func([]byte) ([]byte, error) { return event, nil })
		_ = healthy.SetReadDeadline(time.Now().Add(2 * time.Second))
		if _, err := io.ReadFull(healthy, received); err != nil {
			t.Fatalf("event %d reached the healthy member late or never because another member was stalled: %v", index, err)
		}
	}
}
