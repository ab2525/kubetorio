package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	var out bytes.Buffer
	run(&out)
	if !strings.Contains(out.String(), version) {
		t.Fatalf("run() output %q does not contain version %q", out.String(), version)
	}
}
