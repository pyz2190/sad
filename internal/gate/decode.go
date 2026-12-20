package gate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// CheckDuplicateKeys rejects duplicate object keys at every nesting level.
// encoding/json otherwise silently keeps the last value.
func CheckDuplicateKeys(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := checkJSONValue(decoder); err != nil {
		return err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return &DecodeError{Reason: ReasonInvalidJSON, Detail: "trailing data"}
	}
	return nil
}

func checkJSONValue(decoder *json.Decoder) error {
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		seen := make(map[string]bool)
		for decoder.More() {
			keyToken, err := decoder.Token()
			if err != nil {
				return err
			}
			key, ok := keyToken.(string)
			if !ok {
				return &DecodeError{Reason: ReasonInvalidJSON, Detail: "object key is not a string"}
			}
			if seen[key] {
				return &DecodeError{Reason: ReasonDuplicateKey, Detail: fmt.Sprintf("duplicate key %q", key)}
			}
			seen[key] = true
			if err := checkJSONValue(decoder); err != nil {
				return err
			}
		}
		_, err := decoder.Token()
		return err
	case '[':
		for decoder.More() {
			if err := checkJSONValue(decoder); err != nil {
				return err
			}
		}
		_, err := decoder.Token()
		return err
	default:
		return &DecodeError{Reason: ReasonInvalidJSON, Detail: "unexpected delimiter"}
	}
}
