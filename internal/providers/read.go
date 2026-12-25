package providers

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/pyz2190/sad/internal/gate"
)

const maxObservationBytes = 64 << 10

// readStrictFile reads a small regular local observation file and rejects
// symlinks, unknown fields, duplicate keys and trailing data.
func readStrictFile(path string, dst any) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("providers: %s is not a regular file", path)
	}
	if info.Size() > maxObservationBytes {
		return fmt.Errorf("providers: %s is too large", path)
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, maxObservationBytes+1))
	if err != nil {
		return fmt.Errorf("providers: read %s: %w", path, err)
	}
	if len(raw) > maxObservationBytes {
		return fmt.Errorf("providers: %s is too large", path)
	}
	if !json.Valid(raw) {
		return fmt.Errorf("providers: %s is not valid JSON", path)
	}
	if err := gate.CheckDuplicateKeys(raw); err != nil {
		return fmt.Errorf("providers: %s: %w", path, err)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return fmt.Errorf("providers: decode %s: %w", path, err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return fmt.Errorf("providers: %s has trailing data", path)
	}
	return nil
}
