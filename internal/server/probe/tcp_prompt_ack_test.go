//go:build linux || windows

package probe

import (
	"io"
	"net"
	"sort"
	"sync/atomic"
	"testing"
	"time"
)

// secondWriteDelay sends two small packets back to back with Nagle's algorithm
// on, as the 5.2 client does, and returns the median time until the second one
// is handled. Each round is answered, which is what makes a TCP stack treat the
// connection as interactive and start delaying acknowledgements.
func secondWriteDelay(t *testing.T, client *net.TCPConn, handled func() (round, part byte), answer func()) time.Duration {
	t.Helper()
	if err := client.SetNoDelay(false); err != nil {
		t.Fatal(err)
	}
	const rounds = 30
	reply := make([]byte, 1)
	delays := make([]time.Duration, 0, rounds)
	for round := range byte(rounds) {
		started := time.Now()
		for part := byte(1); part <= 2; part++ {
			if _, err := client.Write([]byte{0, 0, 0, 6, round, part}); err != nil {
				t.Fatal(err)
			}
		}
		for {
			if lastRound, lastPart := handled(); lastRound == round && lastPart == 2 {
				break
			}
			if time.Since(started) > 2*time.Second {
				t.Fatalf("second write of round %d was not handled", round)
			}
			time.Sleep(200 * time.Microsecond)
		}
		delays = append(delays, time.Since(started))
		answer()
		if _, err := io.ReadFull(client, reply); err != nil {
			t.Fatal(err)
		}
	}
	sort.Slice(delays, func(i, j int) bool { return delays[i] < delays[j] })
	return delays[len(delays)/2]
}

// plainSecondWriteDelay is the control: the same exchange with a socket that
// keeps the operating system's default acknowledgement behavior.
func plainSecondWriteDelay(t *testing.T) time.Duration {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	client, err := net.Dial("tcp4", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	accepted, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer accepted.Close()
	var last atomic.Uint32
	go func() {
		packet := make([]byte, 6)
		for {
			if _, readErr := io.ReadFull(accepted, packet); readErr != nil {
				return
			}
			last.Store(uint32(packet[4])<<8 | uint32(packet[5]))
		}
	}()
	return secondWriteDelay(t, client.(*net.TCPConn),
		func() (byte, byte) { value := last.Load(); return byte(value >> 8), byte(value) },
		func() { _, _ = accepted.Write([]byte{1}) })
}

// A delayed acknowledgement here turns directly into input lag for reliable
// actions such as using an item.
func TestSmallClientWritesAreNotHeldByDelayedAcknowledgement(t *testing.T) {
	server := startTCPDeliveryServer(t)
	client, session := dialTCPDeliveryClient(t, server, 1)
	delay := secondWriteDelay(t, client, func() (byte, byte) {
		last := session.packetTemplate()
		if len(last) != 6 {
			return 0, 0
		}
		return last[4], last[5]
	}, func() {
		server.writeTCP(session.connection, session.connectionID, "", "", []byte{1}, "event-ack")
	})
	t.Logf("second small write handled after median %s; operating system default %s", delay, plainSecondWriteDelay(t))
	if delay > 20*time.Millisecond {
		t.Fatalf("second small write waited %s for a delayed acknowledgement", delay)
	}
}
