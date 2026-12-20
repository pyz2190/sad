package store

import (
	"errors"
	"strings"
	"testing"
)

func TestDecodeRuleManifestRejectsInvalidDocuments(t *testing.T) {
	valid := validRulesManifest("TRUSTED-HINT")
	cases := map[string]string{
		"unknown manifest field": strings.Replace(valid, `"v": 1,`, `"v": 1, "extra": true,`, 1),
		"unknown rule field":     strings.Replace(valid, `"id": "payment.retry",`, `"id": "payment.retry", "unexpected": true,`, 1),
		"manifest version":       strings.Replace(valid, `"v": 1,`, `"v": 2,`, 1),
		"illegal operator":       strings.Replace(valid, `"op": "prefix"`, `"op": "glob"`, 1),
		"too many eq values":     strings.Replace(valid, `"op": "eq", "values": ["true"]`, `"op": "eq", "values": ["true", "false"]`, 1),
		"duplicate rule id":      strings.Replace(valid, `"id": "cache.warm"`, `"id": "payment.retry"`, 1),
		"zero revision":          strings.Replace(valid, `"revision": 3`, `"revision": 0`, 1),
		"empty hint":             validRulesManifest(""),
		"unsafe watch path":      strings.Replace(valid, `"service/payment/charge.go"`, `"../outside.txt"`, 1),
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := decodeRuleManifest([]byte(raw)); !errors.Is(err, ErrRuleFormat) {
				t.Fatalf("err = %v, want ErrRuleFormat", err)
			}
		})
	}
}

func TestDecodeRuleManifestComputesStableDigests(t *testing.T) {
	first, err := decodeRuleManifest([]byte(validRulesManifest("TRUSTED-HINT")))
	if err != nil {
		t.Fatal(err)
	}
	second, err := decodeRuleManifest([]byte(validRulesManifest("TRUSTED-HINT")))
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 2 || first[0].ID != "cache.warm" || first[1].ID != "payment.retry" {
		t.Fatalf("rules = %+v", first)
	}
	if first[0].Digest == "" || first[1].Digest == "" ||
		first[0].Digest != second[0].Digest || first[1].Digest != second[1].Digest {
		t.Fatalf("digests are not stable: %+v / %+v", first, second)
	}
	if first[1].Digest == first[0].Digest {
		t.Fatal("different rules have the same digest")
	}
	changed, err := decodeRuleManifest([]byte(validRulesManifest("CHANGED-HINT")))
	if err != nil {
		t.Fatal(err)
	}
	if changed[1].Digest == first[1].Digest {
		t.Fatal("changing the hint did not change the rule digest")
	}
}
