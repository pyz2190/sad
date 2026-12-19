package domain_test

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/pyz2190/sad/internal/domain"
)

// Each fixture is shared with non-Go adapters. Catch renamed tags, lost
// optional fields, nil instead of [] and extra attributes on either side.
func TestProtocolRoundTrip(t *testing.T) {
	for file, dst := range map[string]any{
		"prepare.request":        &domain.PrepareRequest{},
		"prepare.response":       &domain.PrepareResponse{},
		"prepare.response.apply": &domain.PrepareResponse{},
		"prepare.response.empty": &domain.PrepareResponse{},
		"event":                  &domain.Event{},
	} {
		t.Run(file, func(t *testing.T) {
			raw, err := os.ReadFile("../../contracts/v1/" + file + ".json")
			if err != nil {
				t.Fatal(err)
			}
			dec := json.NewDecoder(bytes.NewReader(raw))
			dec.DisallowUnknownFields()
			if err := dec.Decode(dst); err != nil {
				t.Fatal(err)
			}
			encoded, err := json.Marshal(dst)
			if err != nil {
				t.Fatal(err)
			}
			var want, got any
			if err := json.Unmarshal(raw, &want); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(encoded, &got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("want %s, got %s", raw, encoded)
			}
		})
	}
}
