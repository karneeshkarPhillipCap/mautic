package log

import (
	"bytes"
	"strings"
	"testing"
)

func TestNew(t *testing.T) {
	var b bytes.Buffer
	l, err := New(&b, Options{Format: "json", Level: "warn"})
	if err != nil {
		t.Fatal(err)
	}
	l.Info("hidden")
	l.Warn("shown", "k", 1)
	if strings.Contains(b.String(), "hidden") || !strings.Contains(b.String(), `"msg":"shown"`) {
		t.Errorf("output: %s", b.String())
	}
	if _, err := New(&b, Options{Format: "xml"}); err == nil {
		t.Error("bad format must fail")
	}
	if _, err := New(&b, Options{Level: "loud"}); err == nil {
		t.Error("bad level must fail")
	}
}
