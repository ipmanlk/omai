// Package jsonutil contains the strict JSON decoding rule shared by OMAI's
// on-disk files: exactly one value, with no unknown fields.
package jsonutil

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// DecodeStrict decodes exactly one JSON value into target. Unknown fields and
// trailing values are rejected. label appears in error messages so callers
// can identify the offending file without wrapping every error again.
func DecodeStrict(data []byte, target any, label string) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("parse %s: %w", label, err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return fmt.Errorf("parse %s: multiple JSON values", label)
		}
		return fmt.Errorf("parse %s: %w", label, err)
	}
	return nil
}
