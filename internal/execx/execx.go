// Package execx runs external commands behind an interface so the code that
// drives system tools (ufw, mysql, tar, ...) can be tested with a fake.
package execx

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
)

type sinkKey struct{}

// WithSink returns a context whose commands also report their output, line by
// line while they run, to fn. It lets the UI show a live log of an install.
func WithSink(ctx context.Context, fn func(line string)) context.Context {
	return context.WithValue(ctx, sinkKey{}, fn)
}

// lineWriter splits what a command prints into lines (progress bars that use a
// carriage return count as lines too) and passes each one on.
type lineWriter struct {
	mu  sync.Mutex
	buf []byte
	fn  func(string)
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf = append(w.buf, p...)
	for {
		i := bytes.IndexAny(w.buf, "\r\n")
		if i < 0 {
			break
		}
		if line := strings.TrimSpace(string(w.buf[:i])); line != "" {
			w.fn(line)
		}
		w.buf = w.buf[i+1:]
	}
	if len(w.buf) > 8192 {
		w.fn(string(w.buf))
		w.buf = nil
	}
	return len(p), nil
}

func (w *lineWriter) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if l := strings.TrimSpace(string(w.buf)); l != "" {
		w.fn(l)
	}
	w.buf = nil
}

// Runner executes a command and returns its combined stdout+stderr.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) (string, error)
	// RunInput is like Run but feeds input to the command's stdin.
	RunInput(ctx context.Context, input, name string, args ...string) (string, error)
}

// Exec is the real Runner.
type Exec struct{}

func (Exec) Run(ctx context.Context, name string, args ...string) (string, error) {
	return Exec{}.RunInput(ctx, "", name, args...)
}

func (Exec) RunInput(ctx context.Context, input, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "DEBIAN_FRONTEND=noninteractive", "LC_ALL=C")
	if input != "" {
		cmd.Stdin = strings.NewReader(input)
	}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if fn, ok := ctx.Value(sinkKey{}).(func(string)); ok && fn != nil {
		fn("$ " + name + " " + strings.Join(args, " "))
		lw := &lineWriter{fn: fn}
		w := io.MultiWriter(&out, lw) // one writer for both streams, so exec copies them serially
		cmd.Stdout, cmd.Stderr = w, w
		err := cmd.Run()
		lw.flush()
		return out.String(), err
	}
	err := cmd.Run()
	return out.String(), err
}

// Tail returns at most the last n bytes of s, trimmed, for showing in the UI.
func Tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return "…" + s[len(s)-n:]
	}
	return s
}
