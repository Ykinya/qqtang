// Package asyncwriter moves diagnostic output off latency-sensitive paths.
package asyncwriter

import (
	"io"
	"sync"
	"time"
)

// DefaultLimit bounds the memory held for a sink that has stopped accepting
// data. Healthy sinks keep the backlog at a few kilobytes.
const DefaultLimit = 8 << 20

// Writer queues complete records in memory and writes them from its own
// goroutine. Write never waits for the sink: a disk busy with a virus scan or
// a Windows console paused by a text selection must not hold up the game.
// Once the backlog reaches the limit, new records are dropped and counted.
type Writer struct {
	sink      io.Writer
	limit     int
	onDropped func(records uint64) []byte

	mu      sync.Mutex
	wake    *sync.Cond
	pending []byte
	spare   []byte
	dropped uint64
	err     error
	started bool
	closed  bool
	done    chan struct{}
}

// New returns a writer for sink. When records were dropped, onDropped supplies
// the line that reports the gap; it may be nil.
func New(sink io.Writer, limit int, onDropped func(records uint64) []byte) *Writer {
	writer := &Writer{sink: sink, limit: limit, onDropped: onDropped, done: make(chan struct{})}
	writer.wake = sync.NewCond(&writer.mu)
	return writer
}

// Write queues one record. The returned error belongs to an earlier record
// whose sink write failed; it is reported once.
func (writer *Writer) Write(record []byte) (int, error) {
	writer.mu.Lock()
	defer writer.mu.Unlock()
	if writer.closed {
		return 0, io.ErrClosedPipe
	}
	if !writer.started {
		writer.started = true
		go writer.run()
	}
	if len(writer.pending)+len(record) > writer.limit {
		writer.dropped++
	} else {
		writer.pending = append(writer.pending, record...)
	}
	writer.wake.Signal()
	err := writer.err
	writer.err = nil
	return len(record), err
}

func (writer *Writer) run() {
	defer close(writer.done)
	for {
		writer.mu.Lock()
		for len(writer.pending) == 0 && writer.dropped == 0 && !writer.closed {
			writer.wake.Wait()
		}
		if len(writer.pending) == 0 && writer.dropped == 0 {
			writer.mu.Unlock()
			return
		}
		batch := writer.pending
		if writer.dropped != 0 {
			if writer.onDropped != nil {
				batch = append(batch, writer.onDropped(writer.dropped)...)
			}
			writer.dropped = 0
		}
		writer.pending, writer.spare = writer.spare[:0], nil
		writer.mu.Unlock()

		_, err := writer.sink.Write(batch)

		writer.mu.Lock()
		if err != nil && writer.err == nil {
			writer.err = err
		}
		// Do not keep the memory of a rare large backlog.
		if cap(batch) <= 1<<20 {
			writer.spare = batch[:0]
		}
		writer.mu.Unlock()
	}
}

// Close flushes queued records, waiting at most timeout for a stuck sink. It
// returns a sink error that no Write has reported yet.
func (writer *Writer) Close(timeout time.Duration) error {
	writer.mu.Lock()
	writer.closed = true
	started := writer.started
	writer.wake.Signal()
	writer.mu.Unlock()
	if started {
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		select {
		case <-writer.done:
		case <-timer.C:
		}
	}
	writer.mu.Lock()
	defer writer.mu.Unlock()
	err := writer.err
	writer.err = nil
	return err
}
