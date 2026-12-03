package pgsql

import (
    "github.com/precision-soft/melody/v4/exception"
)

/* sqlStateCarrier is the shape of a PostgreSQL protocol error as pgdriver spells it — pgdriver.Error implements it — matched as an interface because the driver exports no constructor for its error type. */
type sqlStateCarrier interface {
    Field(field byte) string
}

/* sqlStateReporter is the protocol error as pgx's pgconn.PgError and lib/pq's Error spell it, answering the SQLSTATE through SQLState() with no Field, so bun over those drivers gets the same answers. */
type sqlStateReporter interface {
    SQLState() string
}

/* IsDuplicateKey answers on the typed SQLSTATE alone — 23505, unique_violation — read through whichever of the two driver shapes the chain carries. A rendered message is no identity: any error whose text happens to contain those digits (a quoted value, a constraint name) would pass a substring probe, while a driver error wrapped in an exception whose message hides its cause would fail one; errors.As sees through the wrapping either way. */
func IsDuplicateKey(err error) bool {
    return "23505" == sqlStateOf(err)
}

/* sqlStateOf reads the SQLSTATE a PostgreSQL protocol error carries, from pgdriver's Field('C') or from the SQLState() the other drivers answer, and an empty string when the chain holds neither. */
func sqlStateOf(err error) string {
    var carrier sqlStateCarrier
    if true == exception.ChainAs(err, &carrier) {
        return carrier.Field('C')
    }

    var reporter sqlStateReporter
    if true == exception.ChainAs(err, &reporter) {
        return reporter.SQLState()
    }

    return ""
}

/* IsConnectionFailure answers the SQLSTATE a PostgreSQL server gives a session it ends or refuses, the connection exception class 08 and admin_shutdown, crash_shutdown and cannot_connect_now (57P01, 57P02, 57P03), for a read/write splitter to verify the replica; pgdriver answers these on the failing query itself rather than a bad connection. */
func (instance *Provider) IsConnectionFailure(err error) bool {
    sqlState := sqlStateOf(err)
    if 5 != len(sqlState) {
        return false
    }

    return "08" == sqlState[:2] || "57P01" == sqlState || "57P02" == sqlState || "57P03" == sqlState
}
