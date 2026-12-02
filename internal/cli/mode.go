// Package cli shares input conventions between the launcher and its commands.
package cli

import (
	"bufio"
	"errors"
	"io"
	"os"
	"strings"

	"github.com/mattn/go-isatty"
)

type Mode int

const (
	Auto Mode = iota
	Interactive
	Batch
	JSON
)

func (m Mode) NoPrompts() bool { return m == Batch || m == JSON }

var ErrInteractive = errors.New("this command requires an interactive session")
var ErrInput = errors.New("pass a JSON filename or - to read stdin")

func Terminal(stream any) bool {
	f, ok := stream.(*os.File)
	return ok && (isatty.IsTerminal(f.Fd()) || isatty.IsCygwinTerminal(f.Fd()))
}

// Session owns one scanner across the launcher and both guided apps. A scanner
// can read several answers at once when a frontend supplies buffered input.
type Session struct {
	io.Reader
	lines *bufio.Scanner
}

func NewSession(in io.Reader) *Session {
	if in == nil {
		in = strings.NewReader("")
	}
	return &Session{Reader: in, lines: bufio.NewScanner(in)}
}

// GroupInput preserves scripted wizard answers and lets an empty redirected
// stream open the command directory. Explicit batch mode never reads stdin.
func GroupInput(in io.Reader, out io.Writer, mode Mode) (io.Reader, bool) {
	if mode.NoPrompts() {
		return in, true
	}
	if mode == Interactive {
		return in, false
	}
	if _, ok := in.(*Session); ok {
		return in, false
	}
	if in == nil {
		return in, true
	}
	if Terminal(in) {
		return in, !Terminal(out)
	}
	buffered := bufio.NewReader(in)
	_, err := buffered.Peek(1)
	return buffered, errors.Is(err, io.EOF)
}

func Lines(in io.Reader) *bufio.Scanner {
	if s, ok := in.(*Session); ok {
		return s.lines
	}
	if in == nil {
		in = strings.NewReader("")
	}
	return bufio.NewScanner(in)
}
