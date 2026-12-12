package catalog

import (
	"reflect"
	"testing"
)

func TestCreditMembers(t *testing.T) {
	for _, tc := range []struct {
		name string
		want []string
	}{
		{"Aster Vale; Brine Harbor", []string{"aster vale", "brine harbor"}},
		{"  brine harbor ;  ASTER VALE ", []string{"brine harbor", "aster vale"}},
		{"A;B;C", []string{"a", "b", "c"}},
		{"A; a; B", []string{"a", "b"}}, // repeats collapse
		{"A;", nil},                     // one real part is not a joined credit
		{"A; ;", nil},                   // empty parts are ignored
		{"A; A", nil},                   // the same person twice
		{"Simon & Garfunkel", nil},      // only ';' splits
		{"Earth, Wind & Fire", nil},     // commas are part of real names
		{"Aster Vale feat. Brine Harbor", nil},
		{"", nil},
	} {
		if got := CreditMembers(tc.name); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("CreditMembers(%q) = %v, want %v", tc.name, got, tc.want)
		}
	}
}
