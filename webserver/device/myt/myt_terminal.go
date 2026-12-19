package myt

import (
	"context"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"cnb.cool/openmyt/myt-sdk-golang/rpa"
	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
)

// mytLineTerminal is a line-mode shell (no PTY) for a MYT cloud phone. It
// echoes typed characters, buffers a line until Enter, runs it through RPA
// ExecCmd and writes the output back over the terminal WebSocket.
type mytLineTerminal struct {
	client rpa.RPA
	output *io.PipeReader
	input  *io.PipeWriter

	mu         sync.Mutex
	line       []byte
	finishOnce sync.Once
	done       chan struct{}
	exitCode   int
	closed     atomic.Bool
}

func (d *MYTDevice) OpenTerminal(rows, cols uint16) (core.TerminalSession, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client, err := d.dialRPA(ctx)
	if err != nil {
		return nil, err
	}
	reader, writer := io.Pipe()
	terminal := &mytLineTerminal{
		client: client,
		output: reader,
		input:  writer,
		done:   make(chan struct{}),
	}
	go terminal.writeOutput("$ ")
	return terminal, nil
}

func (t *mytLineTerminal) Read(p []byte) (int, error) {
	return t.output.Read(p)
}

func (t *mytLineTerminal) writeOutput(text string) {
	if text == "" {
		return
	}
	_, _ = t.input.Write([]byte(text))
}

func (t *mytLineTerminal) finish(code int) {
	t.finishOnce.Do(func() {
		t.exitCode = code
		_ = t.input.Close()
		close(t.done)
	})
}

func (t *mytLineTerminal) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed.Load() {
		return 0, io.ErrClosedPipe
	}
	for _, b := range p {
		switch b {
		case '\r', '\n':
			line := strings.TrimSpace(string(t.line))
			t.line = t.line[:0]
			t.writeOutput("\r\n")
			if line == "" {
				t.writeOutput("$ ")
				continue
			}
			if line == "exit" || line == "quit" {
				t.finish(0)
				return len(p), nil
			}
			out, code, err := mytExecRPA(context.Background(), t.client, line)
			if err != nil {
				t.writeOutput("error: " + err.Error() + "\r\n$ ")
				continue
			}
			if out != "" {
				display := strings.ReplaceAll(out, "\r\n", "\n")
				display = strings.ReplaceAll(display, "\n", "\r\n")
				t.writeOutput(display)
				if !strings.HasSuffix(display, "\r\n") {
					t.writeOutput("\r\n")
				}
			}
			if code != 0 {
				t.writeOutput("[exit " + strconv.Itoa(code) + "]\r\n")
			}
			t.writeOutput("$ ")
		case 0x7f, 0x08:
			if len(t.line) > 0 {
				_, size := utf8.DecodeLastRune(t.line)
				if size <= 0 {
					size = 1
				}
				t.line = t.line[:len(t.line)-size]
				t.writeOutput("\b \b")
			}
		case 0x03:
			t.line = t.line[:0]
			t.writeOutput("^C\r\n$ ")
		default:
			if b < 0x20 && b != '\t' {
				continue
			}
			t.line = append(t.line, b)
			t.writeOutput(string([]byte{b}))
		}
	}
	return len(p), nil
}

func (t *mytLineTerminal) Resize(rows, cols uint16) error {
	return nil
}

func (t *mytLineTerminal) Wait() (int, error) {
	<-t.done
	return t.exitCode, nil
}

func (t *mytLineTerminal) Close() error {
	if t.closed.Swap(true) {
		return nil
	}
	// Finish before touching t.mu: Write may hold the lock while blocked on
	// the output pipe if the browser went away, and closing the pipe unblocks
	// it.
	t.finish(0)
	var err error
	if t.client != nil {
		err = t.client.Close()
	}
	return err
}
