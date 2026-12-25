package capture

import (
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"time"

	"qqtang/internal/asyncwriter"
)

const closeFlushTimeout = 10 * time.Second

// Writer appends records to one capture file. The file is written by a
// background goroutine because records are produced on the packet paths.
type Writer struct {
	mu     sync.Mutex
	file   *os.File
	buffer *asyncwriter.Writer
}

func Open(path string) (*Writer, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open capture %s: %w", path, err)
	}
	return &Writer{file: file, buffer: asyncwriter.New(file, asyncwriter.DefaultLimit, nil)}, nil
}

func (w *Writer) Write(record Record) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return fmt.Errorf("capture writer is closed")
	}
	if err := json.NewEncoder(w.buffer).Encode(record); err != nil {
		return fmt.Errorf("write capture: %w", err)
	}
	return nil
}

func (w *Writer) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return nil
	}
	flushErr := w.buffer.Close(closeFlushTimeout)
	closeErr := w.file.Close()
	w.file = nil
	if flushErr != nil {
		return flushErr
	}
	return closeErr
}
