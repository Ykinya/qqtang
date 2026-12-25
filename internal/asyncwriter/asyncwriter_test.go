package asyncwriter

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

type gatedSink struct {
	gate   chan struct{}
	output bytes.Buffer
	err    error
}

func (sink *gatedSink) Write(data []byte) (int, error) {
	<-sink.gate
	if sink.err != nil {
		return 0, sink.err
	}
	return sink.output.Write(data)
}

func TestWriteReturnsWhileSinkIsStuckAndKeepsOrder(t *testing.T) {
	sink := &gatedSink{gate: make(chan struct{})}
	writer := New(sink, 1<<20, nil)
	want := strings.Builder{}
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		for index := range 1000 {
			line := fmt.Sprintf("record %d\n", index)
			want.WriteString(line)
			if n, err := writer.Write([]byte(line)); n != len(line) || err != nil {
				t.Errorf("Write = %d, %v", n, err)
			}
		}
	}()
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("Write waited for a stuck sink")
	}
	close(sink.gate)
	if err := writer.Close(5 * time.Second); err != nil {
		t.Fatal(err)
	}
	if sink.output.String() != want.String() {
		t.Fatal("records were lost, reordered or split")
	}
}

func TestFullBacklogDropsWholeRecordsAndReportsThem(t *testing.T) {
	sink := &gatedSink{gate: make(chan struct{})}
	writer := New(sink, 40, func(records uint64) []byte { return fmt.Appendf(nil, "dropped %d\n", records) })
	for range 100 {
		_, _ = writer.Write([]byte("0123456789\n"))
	}
	close(sink.gate)
	if err := writer.Close(5 * time.Second); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(sink.output.String()), "\n")
	kept, dropped := 0, 0
	for _, line := range lines {
		var count int
		if _, err := fmt.Sscanf(line, "dropped %d", &count); err == nil {
			dropped += count
		} else if line == "0123456789" {
			kept++
		} else {
			t.Fatalf("partial record %q", line)
		}
	}
	if dropped == 0 || kept+dropped != 100 {
		t.Fatalf("kept %d and reported %d dropped, want 100 in total", kept, dropped)
	}
}

func TestSinkErrorIsReportedOnceAndCloseDoesNotHang(t *testing.T) {
	want := errors.New("disk full")
	sink := &gatedSink{gate: make(chan struct{}, 1), err: want}
	sink.gate <- struct{}{}
	writer := New(sink, 1<<20, nil)
	_, _ = writer.Write([]byte("lost\n"))
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := writer.Write([]byte("x\n")); errors.Is(err, want) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("sink error was never reported")
		}
		time.Sleep(time.Millisecond)
	}
	// The gate is empty again, so the sink is stuck while Close runs.
	started := time.Now()
	_ = writer.Close(50 * time.Millisecond)
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("Close waited %s for a stuck sink", elapsed)
	}
	if _, err := writer.Write([]byte("late\n")); err == nil {
		t.Fatal("Write after Close succeeded")
	}
}
