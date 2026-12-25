//go:build !windows

package probe

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"qqtang/internal/protocol/capture"
)

// A connected UDP socket whose peer port is closed reports ECONNREFUSED from
// its next read, which stands in for any transient socket error.
func TestUDPListenerSurvivesReadErrors(t *testing.T) {
	peer := listenRoomPeerUDPTest(t)
	address := peer.LocalAddr().(*net.UDPAddr)
	_ = peer.Close()
	connection, err := net.DialUDP("udp4", nil, address)
	if err != nil {
		t.Fatal(err)
	}
	captureWriter, err := capture.Open(t.TempDir() + "/capture.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer captureWriter.Close()
	events := make(chan string, 64)
	server := &Server{config: Config{MaxPacketSize: 1024}, serverLifecycle: newServerLifecycle(), capture: captureWriter, logWriter: lineChannel(events)}
	ctx, cancel := context.WithCancel(context.Background())
	server.wg.Add(1)
	go server.serveUDP(ctx, connection, ListenerConfig{Name: "game-udp"})
	defer func() { cancel(); _ = connection.Close(); server.wg.Wait() }()
	await := func(event string) {
		t.Helper()
		timeout := time.After(5 * time.Second)
		for {
			select {
			case line := <-events:
				if strings.Contains(line, `"event":"`+event+`"`) {
					return
				}
			case <-timeout:
				t.Fatalf("no %s event", event)
			}
		}
	}
	if _, err = connection.Write([]byte("to a closed port")); err != nil {
		t.Fatal(err)
	}
	await("udp_read_failed")
	peer, err = net.ListenUDP("udp4", address)
	if err != nil {
		t.Skipf("port was taken: %v", err)
	}
	defer peer.Close()
	if _, err = peer.WriteToUDP([]byte("hello"), connection.LocalAddr().(*net.UDPAddr)); err != nil {
		t.Fatal(err)
	}
	await("message_received")
}

type lineChannel chan string

func (lines lineChannel) Write(data []byte) (int, error) {
	select {
	case lines <- string(data):
	default:
	}
	return len(data), nil
}
