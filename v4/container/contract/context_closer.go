package contract

import "context"

/* ContextCloser is the one door the teardown closes a service through, handed the remaining budget. */
type ContextCloser interface {
    CloseWithContext(closeContext context.Context) error
}
