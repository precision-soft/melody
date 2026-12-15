package repository

import (
    "context"
    "database/sql/driver"
    "io"
    "net"

    melodymysql "github.com/precision-soft/melody/integrations/bunorm/mysql/v4"
    melodypgsql "github.com/precision-soft/melody/integrations/bunorm/pgsql/v4"
    melodybunorm "github.com/precision-soft/melody/integrations/bunorm/v4"
    "github.com/precision-soft/melody/v4/exception"
)

var (
    catalogConnectionClassifier melodybunorm.ConnectionFailureClassifier = melodymysql.NewProvider(melodymysql.ProviderConfig{})
    archiveConnectionClassifier melodybunorm.ConnectionFailureClassifier = melodypgsql.NewProvider(melodypgsql.ProviderConfig{})
)

func MarkCatalogOutage(failure error) error {
    return markDatabaseOutage(failure, catalogConnectionClassifier)
}

func MarkArchiveOutage(failure error) error {
    return markDatabaseOutage(failure, archiveConnectionClassifier)
}

func markCatalogOutageOf(resultErr *error) {
    *resultErr = MarkCatalogOutage(*resultErr)
}

func markArchiveOutageOf(resultErr *error) {
    *resultErr = MarkArchiveOutage(*resultErr)
}

func markDatabaseOutage(failure error, classifier melodybunorm.ConnectionFailureClassifier) error {
    if false == isDatabaseOutage(failure, classifier) {
        return failure
    }

    return exception.MarkInfrastructureFailure(failure)
}

/* the context's errors are left out: a caller that left or timed out says nothing about the database */
func isDatabaseOutage(failure error, classifier melodybunorm.ConnectionFailureClassifier) bool {
    if nil == failure {
        return false
    }

    if true == exception.ChainIs(failure, context.Canceled) || true == exception.ChainIs(failure, context.DeadlineExceeded) {
        return false
    }

    if true == exception.ChainIs(failure, melodybunorm.ErrDatabaseUnreachable) {
        return true
    }

    if true == exception.ChainIs(failure, driver.ErrBadConn) || true == exception.ChainIs(failure, io.EOF) || true == exception.ChainIs(failure, io.ErrUnexpectedEOF) {
        return true
    }

    var networkErr net.Error
    if true == exception.ChainAs(failure, &networkErr) {
        return true
    }

    return classifier.IsConnectionFailure(failure)
}
