//go:build linux || windows

package probe

import (
	"io"
	"sort"
	"testing"
	"time"
)

// The 5.2 client leaves Nagle's algorithm on. Its second small write is held
// until the first is acknowledged, so a delayed ACK here turns directly into
// input lag for reliable actions such as using an item.
func TestSmallClientWritesAreNotHeldByDelayedAcknowledgement(t *testing.T) {
	server := startTCPDeliveryServer(t)
	connection, session := dialTCPDeliveryClient(t, server, 1)
	if err := connection.SetNoDelay(false); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, 1)
	const rounds = 30
	delays := make([]time.Duration, 0, rounds)
	for round := range rounds {
		marker := []byte{0, 0, 0, 6, byte(round), 1}
		started := time.Now()
		for part := range 2 {
			marker[5] = byte(part + 1)
			if _, err := connection.Write(marker); err != nil {
				t.Fatal(err)
			}
		}
		for deadline := started.Add(time.Second); ; {
			last := session.packetTemplate()
			if len(last) == 6 && last[4] == byte(round) && last[5] == 2 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("second write of round %d was not handled", round)
			}
			time.Sleep(200 * time.Microsecond)
		}
		delays = append(delays, time.Since(started))
		// Events are answered, which is what makes a TCP stack treat the
		// connection as interactive and start delaying acknowledgements.
		server.writeTCP(session.connection, session.connectionID, "", "", []byte{1}, "event-ack")
		if _, err := io.ReadFull(connection, reply); err != nil {
			t.Fatal(err)
		}
	}
	sort.Slice(delays, func(i, j int) bool { return delays[i] < delays[j] })
	median := delays[len(delays)/2]
	t.Logf("second small write handled after median %s, worst %s", median, delays[len(delays)-1])
	if median > 20*time.Millisecond {
		t.Fatalf("second small write waited %s for a delayed acknowledgement", median)
	}
}
