package bunorm

import (
    "context"
    "database/sql/driver"
    "io"
    "net"

    "github.com/precision-soft/melody/v4/exception"
)

/* IsOutage judges a failure of the connection name as its database not answering; a caller that left or ran out of time says nothing about the database, and an unknown name or a nil registry is judged without a provider's classifier */
func (instance *ManagerRegistry) IsOutage(name string, failure error) bool {
    if nil == failure {
        return false
    }

    if true == exception.ChainIs(failure, context.Canceled) || true == exception.ChainIs(failure, context.DeadlineExceeded) {
        return false
    }

    if true == exception.ChainIs(failure, ErrDatabaseUnreachable) {
        return true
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

/* MarkOutage marks a failure IsOutage judges an outage as an infrastructure failure, which the error renderer answers 503; any other failure comes back as it was */
func (instance *ManagerRegistry) MarkOutage(name string, failure error) error {
    if false == instance.IsOutage(name, failure) {
        return failure
    }

    return exception.MarkInfrastructureFailure(failure)
}
