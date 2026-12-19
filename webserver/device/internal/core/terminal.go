package core

import (
	"errors"
	"io"
)

// TerminalMessageType identifies a terminal control frame. WebSocket binary
// frames always carry raw terminal data; JSON control frames ride on text
// frames so the PTY stream stays byte-exact.
type TerminalMessageType string

const (
	// TerminalMessageResize asks the PTY to adopt a new window size.
	TerminalMessageResize TerminalMessageType = "resize"
	// TerminalMessageExit reports the remote process exit code.
	TerminalMessageExit TerminalMessageType = "exit"
	// TerminalMessageError reports that the shell could not be started.
	TerminalMessageError TerminalMessageType = "error"
)

// TerminalMessage is the JSON envelope of a terminal control frame.
type TerminalMessage struct {
	Type    TerminalMessageType `json:"type"`
	Rows    uint16              `json:"rows,omitempty"`
	Cols    uint16              `json:"cols,omitempty"`
	Code    *int                `json:"code,omitempty"`
	Message string              `json:"message,omitempty" example:"shell exited"`
}

// TerminalSession is an interactive shell bridged to a websocket. Read returns
// the process output, Write forwards stdin, Resize updates the window size and
// Wait blocks until the remote process exits.
type TerminalSession interface {
	io.Reader
	io.Writer
	Resize(rows, cols uint16) error
	Wait() (int, error)
	Close() error
}

// ErrTerminalUnsupported is returned when a device cannot host a terminal.
var ErrTerminalUnsupported = errors.New("this device does not support an interactive terminal")

// TerminalReadBufferSize is the read buffer used when pumping a terminal.
const TerminalReadBufferSize = 32 * 1024
