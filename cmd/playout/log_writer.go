package main

import (
	"bytes"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"
)

const (
	// maxSessionLogLines strictly caps data/playout.log per session.
	maxSessionLogLines = 50000
	// trimKeepLogLines retains the newest lines when compacting at the cap
	// so the active root cause of a freeze/desync is never discarded.
	trimKeepLogLines = 45000
	// maxTrimReadBytes bounds memory read during compaction even for unusually long lines.
	maxTrimReadBytes = 24 * 1024 * 1024
)

type cappedLogWriter struct {
	mu        sync.Mutex
	path      string
	f         *os.File
	lineCount int
	maxLines  int
	keepLines int
	compacted int
}

func newCappedLogWriter(path string, maxLines, keepLines int) (*cappedLogWriter, error) {
	if maxLines <= 0 {
		maxLines = maxSessionLogLines
	}
	if keepLines <= 0 || keepLines >= maxLines {
		keepLines = maxLines * 9 / 10
		if keepLines < 1 {
			keepLines = 1
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	// Delete any previous session's log so every launch starts completely fresh.
	_ = os.Remove(path)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o644)
	if err != nil {
		return nil, err
	}
	return &cappedLogWriter{
		path:      path,
		f:         f,
		maxLines:  maxLines,
		keepLines: keepLines,
	}, nil
}

func (w *cappedLogWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return len(p), nil
	}
	added := bytes.Count(p, []byte{'\n'})
	if w.lineCount+added >= w.maxLines {
		w.compactLocked()
	}
	n, err := w.f.Write(p)
	if n > 0 {
		w.lineCount += bytes.Count(p[:n], []byte{'\n'})
	}
	return n, err
}

func (w *cappedLogWriter) compactLocked() {
	if w.f == nil {
		return
	}
	st, err := w.f.Stat()
	if err != nil || st.Size() == 0 {
		return
	}
	readStart := int64(0)
	if st.Size() > maxTrimReadBytes {
		readStart = st.Size() - maxTrimReadBytes
	}
	if _, err := w.f.Seek(readStart, io.SeekStart); err != nil {
		return
	}
	data, err := io.ReadAll(w.f)
	if err != nil {
		return
	}
	// If we started mid-file, drop the partial first line.
	if readStart > 0 {
		if idx := bytes.IndexByte(data, '\n'); idx >= 0 && idx+1 < len(data) {
			data = data[idx+1:]
		}
	}

	// Keep the last keepLines complete lines (walk backward from end).
	keep := w.keepLines
	cut := len(data)
	found := 0
	// Ignore a trailing newline when counting lines.
	i := len(data) - 1
	if i >= 0 && data[i] == '\n' {
		i--
	}
	for ; i >= 0; i-- {
		if data[i] == '\n' {
			found++
			if found >= keep {
				cut = i + 1
				break
			}
		}
	}
	if found < keep {
		cut = 0
	}
	tail := data[cut:]
	w.compacted++
	marker := []byte("[LOG] 50000 satir sinirina ulasildi, eski satirlar temizlendi (son 45000 satir korundu).\n")

	if err := w.f.Truncate(0); err != nil {
		return
	}
	if _, err := w.f.Seek(0, io.SeekStart); err != nil {
		return
	}
	_, _ = w.f.Write(marker)
	_, _ = w.f.Write(tail)
	w.lineCount = 1 + bytes.Count(tail, []byte{'\n'})
}

func (w *cappedLogWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return nil
	}
	err := w.f.Close()
	w.f = nil
	return err
}

func setupSessionLogFile(logPath string) func() {
	writer, err := newCappedLogWriter(logPath, maxSessionLogLines, trimKeepLogLines)
	if err != nil {
		return func() {}
	}
	log.SetFlags(log.Ldate | log.Ltime | log.Lmicroseconds)
	log.SetOutput(writer)
	return func() { _ = writer.Close() }
}
