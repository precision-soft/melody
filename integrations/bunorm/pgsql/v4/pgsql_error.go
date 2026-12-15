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

/* IsDuplicateKey answers whether the chain carries the SQLSTATE 23505, unique_violation; see the README. */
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

/* IsConnectionFailure answers the SQLSTATE of a session the server ended or refused, class 08 and 57P01 to 57P03. */
func (instance *Provider) IsConnectionFailure(err error) bool {
    sqlState := sqlStateOf(err)
    if 5 != len(sqlState) {
        return false
    }

    return "08" == sqlState[:2] || "57P01" == sqlState || "57P02" == sqlState || "57P03" == sqlState
}

/* SQLSTATE 53300, too_many_connections */
func isConnectionCapRefusal(err error) bool {
    return "53300" == sqlStateOf(err)
}
