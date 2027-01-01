package bunorm

import (
    "context"
    "database/sql/driver"
    "io"
    "net"

    "github.com/precision-soft/melody/v4/exception"
)

/* IsOutage judges a failure of the connection name as its database not answering; a caller that left or ran out of time past the dial says nothing about the database, and an unknown name or a nil registry is judged without a provider's classifier */
func (instance *ManagerRegistry) IsOutage(name string, failure error) bool {
    if nil == failure {
        return false
    }

    /* read before the deadline: an open filed unreachable carries the open budget's own */
    if true == exception.ChainIs(failure, ErrDatabaseUnreachable) {
        return true
    }

    if true == exception.ChainIs(failure, context.Canceled) {
        return false
    }

    if true == exception.ChainIs(failure, context.DeadlineExceeded) {
        return isUnansweredDial(failure)
    }

    if true == exception.ChainIs(failure, driver.ErrBadConn) || true == exception.ChainIs(failure, io.EOF) || true == exception.ChainIs(failure, io.ErrUnexpectedEOF) {
        return true
    }

    var networkErr net.Error
    if true == exception.ChainAs(failure, &networkErr) {
        return true
    }

    if nil == instance {
        return false
    }

    if classifier, isClassifier := instance.providerOf(name).(ConnectionFailureClassifier); true == isClassifier {
        return classifier.IsConnectionFailure(failure)
    }

    return false
}

/* isUnansweredDial reads a dial that ran out of time: net answers its own timeout as context.DeadlineExceeded, and a host that never answered the dial is the outage, whichever clock ended the wait */
func isUnansweredDial(failure error) bool {
    var operationErr *net.OpError

    return true == exception.ChainAs(failure, &operationErr) && "dial" == operationErr.Op
}

/* MarkOutage marks a failure IsOutage judges an outage as an infrastructure failure, which the error renderer answers 503; any other failure comes back as it was */
func (instance *ManagerRegistry) MarkOutage(name string, failure error) error {
    if false == instance.IsOutage(name, failure) {
        return failure
    }

    return exception.MarkInfrastructureFailure(failure)
}
