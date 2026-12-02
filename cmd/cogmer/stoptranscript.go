package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
)

// transcriptCursor is where a session's last stop finished reading its transcript: the
// transcript's path, the byte after the last complete line read, and the SHA-256 of the bytes
// just before that byte. The hash tells a transcript that was only appended to from one that was
// rewritten in place, which a length alone cannot when the rewrite is longer.
type transcriptCursor struct {
	Path   string
	Offset int64
	Sum    string
}

// cursorSumWindow is how many bytes before a cursor's offset its hash covers.
const cursorSumWindow = 1024

// stopTranscript is the part of a session's transcript that one stop reads: the complete lines
// after the session's cursor, so that a stop's work grows with its own turn and not with the
// session (D-318, a stop reads its transcript from where the session's last stop finished). The
// whole transcript is read when there is no cursor for this path, when the file is shorter than
// the cursor or the bytes before the cursor have changed, and when the part after the cursor
// holds no start of the turn. Rereading a line is harmless, since confirming a block twice
// changes nothing, and skipping one would leave an injection unconfirmed, so every uncertain
// case reads more.
//
// The file is opened at the first read, so a session whose hooks send no transcript path, such as a Cowork task's,
// never opens a path that names nothing on this machine.
type stopTranscript struct {
	path   string
	cursor transcriptCursor

	opened   bool
	err      error
	f        *os.File
	from, to int64
}

func newStopTranscript(path string, cursor transcriptCursor) *stopTranscript {
	return &stopTranscript{path: path, cursor: cursor}
}

func (t *stopTranscript) open() error {
	if t.opened {
		return t.err
	}
	t.opened = true
	f, err := openTranscript(t.path)
	if err != nil {
		t.err = err
		return err
	}
	t.f = f
	fi, err := f.Stat()
	if err != nil {
		t.err = err
		return err
	}
	size := fi.Size()
	c := t.cursor
	if c.Path == t.path && c.Offset > 0 && c.Offset <= size {
		if sum, err := sumBefore(f, c.Offset); err == nil && sum == c.Sum {
			t.from = c.Offset
		}
	}
	// A line still being written when the stop reads is left for the next stop, which reads
	// it whole.
	t.to, t.err = lastLineEnd(f, t.from, size)
	return t.err
}

// reader holds the complete lines this stop reads.
func (t *stopTranscript) reader() (io.Reader, error) {
	if err := t.open(); err != nil {
		return nil, err
	}
	return io.NewSectionReader(t.f, t.from, t.to-t.from), nil
}

// head holds the transcript from its first byte, for a host that names what a transcript is in
// its first line. The caller has opened t.
func (t *stopTranscript) head() io.Reader { return io.NewSectionReader(t.f, 0, t.to) }

// whole reports whether the reader starts at the beginning of the transcript.
func (t *stopTranscript) whole() bool { return t.from == 0 }

// widen makes the reader start at the beginning of the transcript, for a stop whose turn
// began before the cursor.
func (t *stopTranscript) widen() { t.from = 0 }

// next is the cursor the following stop of the session starts from. ok is false when the
// transcript was not read, so the stored cursor is left as it is.
func (t *stopTranscript) next() (c transcriptCursor, ok bool) {
	if !t.opened || t.err != nil || t.to == 0 {
		return transcriptCursor{}, false
	}
	sum, err := sumBefore(t.f, t.to)
	if err != nil {
		return transcriptCursor{}, false
	}
	return transcriptCursor{Path: t.path, Offset: t.to, Sum: sum}, true
}

func (t *stopTranscript) Close() {
	if t.f != nil {
		t.f.Close()
	}
}

// sumBefore is the hex SHA-256 of up to cursorSumWindow bytes ending at off.
func sumBefore(f io.ReaderAt, off int64) (string, error) {
	start := max(0, off-cursorSumWindow)
	buf := make([]byte, off-start)
	if _, err := f.ReadAt(buf, start); err != nil {
		return "", err
	}
	sum := sha256.Sum256(buf)
	return hex.EncodeToString(sum[:]), nil
}

// lastLineEnd is the offset just after the last newline in [from, size), or from when there
// is none.
func lastLineEnd(f io.ReaderAt, from, size int64) (int64, error) {
	buf := make([]byte, 64*1024)
	for end := size; end > from; {
		start := max(from, end-int64(len(buf)))
		n, err := f.ReadAt(buf[:end-start], start)
		if err != nil && err != io.EOF {
			return 0, err
		}
		if i := bytes.LastIndexByte(buf[:n], '\n'); i >= 0 {
			return start + int64(i) + 1, nil
		}
		end = start
	}
	return from, nil
}
