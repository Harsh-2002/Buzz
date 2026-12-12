package secret

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

const plaintext = "super-secret-token-value"

func TestValueRedactsEveryFormat(t *testing.T) {
	value := New(plaintext)
	for _, format := range []string{"%v", "%s", "%q", "%x", "%X", "%#v", "%+v"} {
		rendered := fmt.Sprintf(format, value)
		if strings.Contains(rendered, plaintext) {
			t.Errorf("%s leaked the credential: %s", format, rendered)
		}
	}
	if value.Reveal() != plaintext {
		t.Errorf("Reveal = %q", value.Reveal())
	}
	if value.IsZero() {
		t.Error("IsZero = true")
	}
	if !New("").IsZero() {
		t.Error("empty value is not zero")
	}
}

func TestValueRedactsInSlog(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))
	logger.Info("test", "credential", New(plaintext))
	if strings.Contains(buf.String(), plaintext) {
		t.Fatalf("slog leaked the credential: %s", buf.String())
	}
	if !strings.Contains(buf.String(), "[redacted]") {
		t.Fatalf("slog output = %s", buf.String())
	}
}

func TestValueRefusesJSON(t *testing.T) {
	if _, err := json.Marshal(New(plaintext)); err == nil {
		t.Fatal("Marshal unexpectedly succeeded")
	}
	if _, err := json.Marshal(map[string]any{"token": New(plaintext)}); err == nil {
		t.Fatal("nested Marshal unexpectedly succeeded")
	}
}
