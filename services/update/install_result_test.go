package update

import (
	"syscall"
	"testing"
)

func TestWithCOM(t *testing.T) {
	for _, tc := range []struct {
		name      string
		result    error
		wantCalls string
		wantErr   error
	}{
		{"S_OK", nil, "init run uninit", nil},
		{"S_FALSE", syscall.Errno(1), "init run uninit", nil},
		{"RPC_E_CHANGED_MODE", syscall.Errno(0x80010106), "init", syscall.Errno(0x80010106)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls string
			err := withCOM(func() error {
				calls += "init"
				return tc.result
			}, func() {
				calls += " uninit"
			}, func() {
				calls += " run"
			})
			if err != tc.wantErr || calls != tc.wantCalls {
				t.Fatalf("err=%v, calls=%q", err, calls)
			}
		})
	}
}
