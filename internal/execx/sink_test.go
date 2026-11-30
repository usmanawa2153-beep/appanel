package execx

import (
	"context"
	"strings"
	"testing"
)

func TestSinkStreamsLines(t *testing.T) {
	var lines []string
	ctx := WithSink(context.Background(), func(l string) { lines = append(lines, l) })
	out, err := Exec{}.Run(ctx, "sh", "-c", "echo one; printf 'two\\rthree\\n'; echo four >&2; printf last >&2")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "one") {
		t.Errorf("output kept: %q", out)
	}
	got := strings.Join(lines, "|")
	if got != "$ sh -c echo one; printf 'two\\rthree\\n'; echo four >&2; printf last >&2|one|two|three|four|last" {
		t.Errorf("lines: %q", got)
	}
}
