package chat

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"hreader/services/acp"
)

func TestACPPromptFailure(t *testing.T) {
	live := context.Background()
	userStopped, cancel := context.WithCancel(context.Background())
	cancel()
	timedOut, cancelTimeout := context.WithCancelCause(live)
	cancelTimeout(errACPPromptTimeout)
	other := errors.New("synthetic prompt failure")
	processErr := &acp.ProcessError{Err: other}
	cases := []struct {
		name    string
		parent  context.Context
		prompt  context.Context
		err     error
		message string
		retire  bool
	}{
		{"user stop", userStopped, userStopped, context.Canceled, context.Canceled.Error(), false},
		{"idle timeout", live, timedOut, nil, errACPPromptTimeout.Error(), true},
		{"total timeout", live, timedOut, context.DeadlineExceeded, errACPPromptTimeout.Error(), true},
		{"agent cancelled", live, live, nil, "外部 Agent 已取消本次请求", false},
		{"bare cancellation", live, live, context.Canceled, "外部 Agent 已取消本次请求", false},
		{"closed connection", live, live, acp.ErrConnectionClosed, acp.ErrConnectionClosed.Error(), true},
		{"process failure", live, live, processErr, processErr.Error(), true},
		{"user stop unacknowledged", userStopped, userStopped, acp.ErrCancelNotAcknowledged, context.Canceled.Error(), true},
		{"unacknowledged cancel", live, timedOut, fmt.Errorf("%w: %w", context.Canceled, acp.ErrCancelNotAcknowledged), acp.ErrCancelNotAcknowledged.Error(), true},
		{"prompt failure", live, live, other, other.Error(), false},
	}
	for _, test := range cases {
		err, retire := acpPromptFailure(test.parent, test.prompt, test.err)
		if err.Error() != test.message || retire != test.retire {
			t.Fatalf("%s: got %q (retire=%v), want %q (retire=%v)",
				test.name, err, retire, test.message, test.retire)
		}
	}
}
