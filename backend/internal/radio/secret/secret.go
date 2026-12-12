// Package secret holds a credential that is redacted by default when it is
// formatted, logged, or JSON-encoded. Reveal is the only way to obtain the
// plaintext, so call sites that handle credentials are easy to audit.
package secret

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
)

// Value is a credential value. The zero value is empty.
type Value struct {
	value string
}

// New wraps a plaintext credential.
func New(value string) Value {
	return Value{value: value}
}

// Reveal returns the plaintext credential. Callers must not log or persist the
// result outside the credential's intended destination.
func (v Value) Reveal() string {
	return v.value
}

// IsZero reports whether the value is empty.
func (v Value) IsZero() bool {
	return v.value == ""
}

// String implements fmt.Stringer without exposing the credential.
func (v Value) String() string {
	return "[redacted]"
}

// GoString implements fmt.GoStringer without exposing the credential.
func (v Value) GoString() string {
	return "secret.Value{[redacted]}"
}

// LogValue implements slog.LogValuer without exposing the credential.
func (v Value) LogValue() slog.Value {
	return slog.StringValue("[redacted]")
}

// MarshalJSON refuses to serialize a credential.
func (v Value) MarshalJSON() ([]byte, error) {
	return nil, errors.New("secret: refusing to marshal credential")
}

// Format implements fmt.Formatter so every verb, including %x and %q, is
// redacted.
func (v Value) Format(state fmt.State, verb rune) {
	_, _ = io.WriteString(state, "[redacted]")
}
