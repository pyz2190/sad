package main

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestPrepare(t *testing.T) {
	in, err := os.ReadFile("../../contracts/v1/prepare.request.json")
	if err != nil {
		t.Fatal(err)
	}
	expected, err := os.ReadFile("../../contracts/v1/prepare.response.empty.json")
	if err != nil {
		t.Fatal(err)
	}
	var want bytes.Buffer
	if err := json.Compact(&want, expected); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"off", "observe", "suggest"} {
		for _, host := range []string{"dsh", "codex", "claude-code"} {
			req := strings.NewReplacer("suggest", mode, "dsh", host).Replace(string(in))
			var out bytes.Buffer
			err := run([]string{"prepare", "--json"}, strings.NewReader(req), &out)
			if err != nil || strings.TrimSpace(out.String()) != want.String() {
				t.Errorf("%s %s: got %s err=%v", host, mode, out.String(), err)
			}
		}
	}
}

func TestRejectInvalidInput(t *testing.T) {
	const minimal = `{"v":1,"request":"r","host":"dsh","task":"t","attempt":1,"epoch":0,"repo":"checkout","mode":"suggest"}`
	var ok bytes.Buffer
	if err := run([]string{"prepare", "--json"}, strings.NewReader(minimal), &ok); err != nil {
		t.Fatal(err)
	}
	for name, req := range map[string]string{
		"invalid":           "{",
		"array":             "[]",
		"extra object":      minimal + "{}",
		"case alias":        strings.Replace(minimal, "request", "Request", 1),
		"duplicate":         strings.Replace(minimal, `"v":1`, `"v":2,"v":1`, 1),
		"escaped duplicate": strings.Replace(minimal, `"v":1`, `"\u0076":2,"v":1`, 1),
		"unknown version":   strings.Replace(minimal, `"v":1`, `"v":2`, 1),
		"unknown host":      strings.Replace(minimal, "dsh", "other", 1),
		"unknown mode":      strings.Replace(minimal, "suggest", "force", 1),
		"forged safety":     strings.Replace(minimal, "}", `,"retry_safe":true}`, 1),
		"forged approval":   strings.Replace(minimal, "}", `,"approved":true}`, 1),
		"null optional":     strings.Replace(minimal, "}", `,"test":null}`, 1),
		"invalid key":       strings.Replace(minimal, "checkout", "../checkout", 1),
		"missing epoch":     strings.Replace(minimal, `"epoch":0,`, "", 1),
		"null epoch":        strings.Replace(minimal, `"epoch":0`, `"epoch":null`, 1),
		"unsafe integer":    strings.Replace(minimal, `"epoch":0`, `"epoch":9007199254740992`, 1),
		"zero attempt":      strings.Replace(minimal, `"attempt":1`, `"attempt":0`, 1),
		"invalid utf8":      strings.Replace(minimal, "checkout", string([]byte{0xff}), 1),
		"oversize":          minimal + strings.Repeat(" ", 65536),
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			err := run([]string{"prepare", "--json"}, strings.NewReader(req), &out)
			if err == nil || out.Len() != 0 {
				t.Fatalf("err=%v, stdout=%q", err, out.String())
			}
		})
	}
}
