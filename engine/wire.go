package engine

import (
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/batiyao-app/AI-Engine/protocol"
	"github.com/gorilla/websocket"
)

// How long the connection to Batiyao may stand still before it counts as
// dead. Both count from the last bytes that moved, never for a whole
// message: on a slow line a person's files, or a long answer, take many
// minutes (DH0K23YKPM, 2027-01-01: a video.recast that was still arriving
// was cut off after 90 s, and lost).
var (
	readWait  = 90 * time.Second // Batiyao pings well within it
	writeWait = 2 * time.Minute
)

// writePiece is how much is written at a time, each with its own writeWait.
const writePiece = 16 << 10

// readFrame reads the next frame, for as long as bytes keep coming.
func readFrame(conn *websocket.Conn, f *protocol.Frame) error {
	_ = conn.SetReadDeadline(time.Now().Add(readWait))
	_, r, err := conn.NextReader()
	if err != nil {
		return err
	}
	err = json.NewDecoder(patientReader{conn, r}).Decode(f)
	if errors.Is(err, io.EOF) {
		err = io.ErrUnexpectedEOF // an empty message
	}
	return err
}

type patientReader struct {
	conn *websocket.Conn
	r    io.Reader
}

func (p patientReader) Read(b []byte) (int, error) {
	_ = p.conn.SetReadDeadline(time.Now().Add(readWait))
	return p.r.Read(b)
}

// writeFrame sends one frame, for as long as the other side keeps taking it.
func writeFrame(conn *websocket.Conn, f protocol.Frame) error {
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	w, err := conn.NextWriter(websocket.TextMessage)
	if err != nil {
		return err
	}
	for len(b) > 0 {
		n := min(len(b), writePiece)
		_ = conn.SetWriteDeadline(time.Now().Add(writeWait))
		if _, err := w.Write(b[:n]); err != nil {
			return err
		}
		b = b[n:]
	}
	_ = conn.SetWriteDeadline(time.Now().Add(writeWait))
	return w.Close()
}

// ackWait is how long a sent answer waits for its ack before it is
// forgotten. "Sent" means handed to the system, which may still hold some
// megabytes of it: on a slow line those take minutes more.
func ackWait(f protocol.Frame) time.Duration {
	const held, slowest = 4 << 20, 16 << 10 // bytes, and bytes a second
	n := len(f.Result)
	for _, file := range f.Files {
		n += len(file.Data)
	}
	return AckWait + time.Duration(min(n, held)/slowest)*time.Second
}
