package credstore

import (
	"errors"
	"testing"
)

func TestLookupResult(t *testing.T) {
	exit := errors.New("exit status")
	cases := []struct {
		name   string
		err    error
		code   int
		stderr string
		out    []byte
		want   error
	}{
		{"found", nil, 0, "", []byte(`{"a":1}`), nil},
		{"missing", exit, 1, "", nil, ErrNotFound},
		{"missing with blank stderr", exit, 1, " \n", nil, ErrNotFound},
		{"locked store", exit, 1, "Cannot autolaunch D-Bus without X11", nil, ErrUnavailable},
		{"other exit", exit, 2, "", nil, ErrUnavailable},
		{"did not start", exit, -1, "", nil, ErrUnavailable},
		{"empty item", nil, 0, "", nil, ErrUnavailable},
	}
	for _, tc := range cases {
		got := lookupResult(tc.err, tc.code, tc.stderr, tc.out)
		if (tc.want == nil) != (got == nil) || (tc.want != nil && !errors.Is(got, tc.want)) {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}
