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

func Lines(in io.Reader) *bufio.Scanner {
	if s, ok := in.(*Session); ok {
		return s.lines
	}
	if in == nil {
		in = strings.NewReader("")
	}
	return bufio.NewScanner(in)
}
