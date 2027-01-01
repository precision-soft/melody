package internal

import (
    "context"
    "errors"
    "fmt"
    "net"
    "os"
    "syscall"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/exception"
)

/* a nil one panics when it is unwrapped */
type dereferencingError struct{ err error }

func (instance *dereferencingError) Error() string { return "dereferencing" }

func (instance *dereferencingError) Unwrap() error { return instance.err }

type selfWrappingError struct{ err error }

func (instance *selfWrappingError) Error() string { return "self" }

func (instance *selfWrappingError) Unwrap() error { return instance.err }

func TestIsClientHangup_AnswersOnlyForACancelledRequestAndACancelledChain(t *testing.T) {
    cancelledContext, cancel := context.WithCancel(context.Background())
    cancel()

    expiredContext, expire := context.WithDeadline(context.Background(), time.Unix(0, 0))
    defer expire()

    ownedContext, cancelWithCause := context.WithCancelCause(context.Background())
    cancelWithCause(errors.New("draining"))

    cancelledCause := exception.NewError("load", nil, context.Canceled)

    selfWrapped := &selfWrappingError{}
    selfWrapped.err = selfWrapped

    rows := []struct {
        name           string
        requestContext context.Context
        err            error
        expected       bool
    }{
        {"cancelled request, cancelled chain", cancelledContext, cancelledCause, true},
        {"live request, cancelled chain", context.Background(), cancelledCause, false},
        {"cancelled request, other chain", cancelledContext, exception.NewError("load", nil, nil), false},
        {"expired request, cancelled chain", expiredContext, cancelledCause, false},
        {"request cancelled with a cause of the application's, cancelled chain", ownedContext, cancelledCause, false},
        {"cancelled request, a refused dial beside the cancellation", cancelledContext, errors.Join(context.Canceled, &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}), false},
        {"cancelled request, a deadline beside the cancellation", cancelledContext, errors.Join(context.Canceled, context.DeadlineExceeded), false},
        {"cancelled request, a reset of the store's connection beside the cancellation", cancelledContext, errors.Join(context.Canceled, syscall.ECONNRESET), false},
        {"cancelled request, a network timeout beside the cancellation", cancelledContext, fmt.Errorf("%w: %w", context.Canceled, &net.OpError{Op: "read", Err: os.ErrDeadlineExceeded}), false},
        {"cancelled request, a dial the cancellation cut", cancelledContext, &net.OpError{Op: "dial", Err: cancelledCause}, true},
        {"cancelled request, two cancellations", cancelledContext, errors.Join(cancelledCause, context.Canceled), true},
        {"cancelled request, a typed nil beside the cancellation", cancelledContext, errors.Join(context.Canceled, (*exception.Error)(nil)), false},
        {"cancelled request, a link that panics when unwrapped", cancelledContext, errors.Join(context.Canceled, (*dereferencingError)(nil)), false},
        {"cancelled request, a chain that holds itself", cancelledContext, selfWrapped, false},
        {"cancelled request, no error", cancelledContext, nil, false},
        {"nil request context", nil, cancelledCause, false},
    }

    for _, row := range rows {
        if actual := IsClientHangup(row.requestContext, row.err); row.expected != actual {
            t.Fatalf("%s: expected %v, got %v", row.name, row.expected, actual)
        }
    }
}
