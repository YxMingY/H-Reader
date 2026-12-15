package syncer

import "testing"

func TestDefaultSyncConnectionStatus(t *testing.T) {
	for _, tc := range []struct {
		name       string
		version    int
		generation string
		want       string
	}{
		{"low protocol", 1, "current", "unsupported"},
		{"low protocol and legacy pairing", 1, "", "unsupported"},
		{"legacy pairing", 2, "", "repair"},
		{"supported pairing", 2, "current", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := defaultSyncConnectionStatus(tc.version, tc.generation); got != tc.want {
				t.Fatalf("status = %q, want %q", got, tc.want)
			}
		})
	}
}
