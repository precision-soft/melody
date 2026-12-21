package mysql

import (
    "errors"

    driver "github.com/go-sql-driver/mysql"

    "github.com/precision-soft/melody/v4/exception"
)

func IsDuplicateKey(err error) bool {
    var mysqlError *driver.MySQLError
    if false == exception.ChainAs(err, &mysqlError) {
        return false
    }

    if 1062 == mysqlError.Number {
        return true
    }

    return false
}

/* IsConnectionFailure answers the shape the driver gives a connection it found broken mid-query, ErrInvalidConn, and 1053 ER_SERVER_SHUTDOWN, a server refusing the statement as it stops, for a read/write splitter to verify the replica; the shapes every driver shares are read by the splitter itself. */
func (instance *Provider) IsConnectionFailure(err error) bool {
    if true == errors.Is(err, driver.ErrInvalidConn) {
        return true
    }

    var mysqlError *driver.MySQLError

    return true == exception.ChainAs(err, &mysqlError) && 1053 == mysqlError.Number
}

/* 1040 ER_CON_COUNT_ERROR, 1203 ER_TOO_MANY_USER_CONNECTIONS */
func isConnectionCapRefusal(err error) bool {
    var mysqlError *driver.MySQLError
    if false == exception.ChainAs(err, &mysqlError) {
        return false
    }

    return 1040 == mysqlError.Number || 1203 == mysqlError.Number
}
