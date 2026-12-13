package main

import (
	"bytes"
	"errors"
	"flag"
	"io"
	"strings"
	"testing"
)

func TestReplacementArgs(t *testing.T) {
	for _, command := range []string{"upgrade", "rollback"} {
		source := "--from"
		if command == "rollback" {
			source = "--backup"
		}
		valid := []string{source, "/local/binary", "--target", "/local/conduit", "--sha256", strings.Repeat("1", 64)}
		if command == "rollback" {
			valid = append(valid, "--current-sha256", strings.Repeat("2", 64))
		}
		req, err := parseReplacement(command, valid, io.Discard)
		if err != nil || req.Source != valid[1] || req.Target != valid[3] || req.SHA256 != valid[5] ||
			command == "rollback" && req.CurrentSHA256 != valid[7] {
			t.Fatalf("%s: %+v %v", command, req, err)
		}
		for i := 0; i < len(valid); i += 2 {
			omitted := append(valid[:i:i], valid[i+2:]...)
			if _, err := parseReplacement(command, omitted, io.Discard); err == nil {
				t.Errorf("%s accepted missing %s", command, valid[i])
			}
		}
		if _, err := parseReplacement(command, append(valid, "extra"), io.Discard); err == nil {
			t.Errorf("%s accepted positional arguments", command)
		}
		var usage bytes.Buffer
		if _, err := parseReplacement(command, []string{"--help"}, &usage); !errors.Is(err, flag.ErrHelp) ||
			!strings.Contains(usage.String(), "stop Conduit") {
			t.Errorf("%s help: %v, %s", command, err, &usage)
		}
	}
}
