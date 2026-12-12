package api_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

type parityStep struct {
	Name    string            `json:"name"`
	Method  string            `json:"method"`
	Path    string            `json:"path"`
	Body    any               `json:"body"`
	Status  int               `json:"status"`
	Expect  map[string]any    `json:"expect"`
	Absent  []string          `json:"absent"`
	Capture map[string]string `json:"capture"`
}

type parityTable struct {
	Steps []parityStep `json:"steps"`
}

func fixtureRepoFile(t *testing.T, relative string) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		candidate := filepath.Join(dir, filepath.FromSlash(relative))
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("%s not found above %s", relative, dir)
		}
		dir = parent
	}
}

func parityLookup(value any, path string) (any, bool) {
	current := value
	for _, part := range strings.Split(path, ".") {
		switch typed := current.(type) {
		case map[string]any:
			next, ok := typed[part]
			if !ok {
				return nil, false
			}
			current = next
		case []any:
			index, err := strconv.Atoi(part)
			if err != nil || index < 0 || index >= len(typed) {
				return nil, false
			}
			current = typed[index]
		default:
			return nil, false
		}
	}
	return current, true
}

var parityPlaceholder = regexp.MustCompile(`\{([A-Za-z0-9_]+)\}`)

// paritySubstitute replaces {name} placeholders captured by an earlier step.
// Paths and bodies both use it so a scenario can address a runtime playlist
// and its entry IDs.
func paritySubstitute(value any, vars map[string]string) any {
	switch typed := value.(type) {
	case string:
		return parityPlaceholder.ReplaceAllStringFunc(typed, func(match string) string {
			name := parityPlaceholder.FindStringSubmatch(match)[1]
			if resolved, ok := vars[name]; ok {
				return resolved
			}
			return match
		})
	case []any:
		out := make([]any, len(typed))
		for index, item := range typed {
			out[index] = paritySubstitute(item, vars)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			out[key] = paritySubstitute(item, vars)
		}
		return out
	default:
		return value
	}
}

// TestPlaylistFixtureParity runs the shared scenario table against the Go API.
// fixtures/app/test/contract.mjs runs the same table against the Node
// fixture, so a status or shape divergence fails both suites.
func TestPlaylistFixtureParity(t *testing.T) {
	body, err := os.ReadFile(fixtureRepoFile(t, "fixtures/app/test/playlist-parity.json"))
	if err != nil {
		t.Fatal(err)
	}
	var table parityTable
	if err := json.Unmarshal(body, &table); err != nil {
		t.Fatal(err)
	}
	if len(table.Steps) == 0 {
		t.Fatal("parity table has no steps")
	}

	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "parity-device-a")
	vars := map[string]string{}

	for _, step := range table.Steps {
		t.Run(step.Name, func(t *testing.T) {
			path := paritySubstitute(step.Path, vars).(string)
			body := paritySubstitute(step.Body, vars)
			resp, data := h.do(step.Method, path, h.csrf, body)
			wantStatus(t, resp, data, step.Status)
			var decoded any
			if len(data) > 0 {
				if err := json.Unmarshal(data, &decoded); err != nil {
					t.Fatalf("decode: %v (%s)", err, string(data))
				}
			}
			for path, want := range step.Expect {
				got, ok := parityLookup(decoded, path)
				if !ok {
					t.Fatalf("%s is missing: %s", path, string(data))
				}
				if !reflect.DeepEqual(got, paritySubstitute(want, vars)) {
					t.Fatalf("%s = %#v, want %#v (%s)", path, got, paritySubstitute(want, vars), string(data))
				}
			}
			for _, path := range step.Absent {
				if _, ok := parityLookup(decoded, path); ok {
					t.Fatalf("%s should be absent: %s", path, string(data))
				}
			}
			for name, lookup := range step.Capture {
				value, ok := parityLookup(decoded, lookup)
				if !ok {
					t.Fatalf("capture %s: %s is missing: %s", name, lookup, string(data))
				}
				text, ok := value.(string)
				if !ok || text == "" {
					t.Fatalf("capture %s: %#v is not a non-empty string", name, value)
				}
				vars[name] = text
			}
		})
	}
}
