package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestProfileTypedControlIdenticalWire(t *testing.T) {
	f := dataset(1000)
	for _, p := range [][2]int{{0, 1}, {0, 8}, {3, 16}, {0, 1000}} {
		if !bytes.Equal(typedPayloadOriginal(f, p[0], p[1]), typedPayloadDirect(f, p[0], p[1])) {
			t.Fatalf("wire differs at slice %v", p)
		}
	}
}
func TestProfileServerCounters(t *testing.T) {
	p := t.TempDir()
	os.Mkdir(filepath.Join(p, "123"), 0700)
	os.WriteFile(filepath.Join(p, "pids"), []byte("[123]"), 0600)
	os.WriteFile(filepath.Join(p, "123", "stat"), []byte("123 (process with spaces) S 0 0 0 0 0 0 0 0 0 0 7 9 0"), 0600)
	os.WriteFile(filepath.Join(p, "123", "io"), []byte("rchar: 20\nwchar: 30\nsyscr: 4\nsyscw: 5\nread_bytes: 6\nwrite_bytes: 7\n"), 0600)
	v, e := profileServerCounters(p, filepath.Join(p, "pids"))
	if e != nil || v["user_ticks"] != 7 || v["system_ticks"] != 9 || v["write_bytes"] != 7 {
		t.Fatalf("counters=%v err=%v", v, e)
	}
}

func TestPerfAcknowledgmentFraming(t *testing.T) {
	for _, s := range []string{"ack\n", "\x00ack\n", "ack\n\x00"} {
		if !perfAcknowledgment(s) {
			t.Fatalf("valid acknowledgment refused: %q", s)
		}
	}
	for _, s := range []string{"", "enabled\n", "acknowledged\n"} {
		if perfAcknowledgment(s) {
			t.Fatalf("invalid acknowledgment accepted: %q", s)
		}
	}
}
