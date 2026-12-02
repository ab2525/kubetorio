package protocol

import (
	"errors"
	"testing"
)

func TestParseVersion(t *testing.T) {
	cases := []struct {
		in           string
		major, minor int
		ok           bool
	}{
		{in: "1", major: 1, minor: 0, ok: true},
		{in: "1.0", major: 1, minor: 0, ok: true},
		{in: "1.12", major: 1, minor: 12, ok: true},
		{in: "2.0", major: 2, minor: 0, ok: true},
		{in: "", ok: false},
		{in: "one.0", ok: false},
		{in: "1.0.0", ok: false},
		{in: "-1.0", ok: false},
	}
	for _, tc := range cases {
		major, minor, err := ParseVersion(tc.in)
		if tc.ok && err != nil {
			t.Errorf("ParseVersion(%q) unexpected error: %v", tc.in, err)
		}
		if !tc.ok {
			if err == nil {
				t.Errorf("ParseVersion(%q) expected error", tc.in)
			}
			continue
		}
		if major != tc.major || minor != tc.minor {
			t.Errorf("ParseVersion(%q) = %d.%d, want %d.%d", tc.in, major, minor, tc.major, tc.minor)
		}
	}
}

func TestHelloCheckCompatible(t *testing.T) {
	if err := (Hello{ProtocolVersion: "1.0"}).CheckCompatible(); err != nil {
		t.Fatalf("same version refused: %v", err)
	}
	if err := (Hello{ProtocolVersion: "1.99"}).CheckCompatible(); err != nil {
		t.Fatalf("minor mismatch refused: %v", err)
	}

	err := (Hello{ProtocolVersion: "2.0"}).CheckCompatible()
	var mismatch *MajorMismatchError
	if !errors.As(err, &mismatch) {
		t.Fatalf("major mismatch error = %v, want MajorMismatchError", err)
	}

	if err := (Hello{ProtocolVersion: "garbage"}).CheckCompatible(); err == nil {
		t.Fatal("invalid version accepted")
	}
}

func TestParseHello(t *testing.T) {
	raw := `{"mod":"kubetorio","mod_version":"0.0.1","protocol_version":"1.0","generations":{"kind-a":3}}`
	hello, err := ParseHello(raw)
	if err != nil {
		t.Fatalf("ParseHello: %v", err)
	}
	if hello.Mod != "kubetorio" || hello.ModVersion != "0.0.1" || hello.ProtocolVersion != "1.0" {
		t.Fatalf("unexpected hello: %+v", hello)
	}
	if len(hello.Generations) != 1 || hello.Generations["kind-a"] != 3 {
		t.Fatalf("unexpected generations: %+v", hello.Generations)
	}

	if _, err := ParseHello(`{"mod":"kubetorio"}`); err == nil {
		t.Fatal("missing protocol_version accepted")
	}
	if _, err := ParseHello(`{"mod":"some-other-mod","protocol_version":"1.0"}`); err == nil {
		t.Fatal("foreign mod accepted")
	}
	if _, err := ParseHello(`{"protocol_version":"1.0"}`); err == nil {
		t.Fatal("missing mod accepted")
	}
	if _, err := ParseHello(`not json`); err == nil {
		t.Fatal("invalid JSON accepted")
	}
}
