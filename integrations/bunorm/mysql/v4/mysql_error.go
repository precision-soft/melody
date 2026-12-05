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

/* IsConnectionFailure answers the shape the driver gives a connection it found broken mid-query, ErrInvalidConn, for a read/write splitter to verify the replica; the shapes every driver shares are read by the splitter itself. */
func (instance *Provider) IsConnectionFailure(err error) bool {
    return errors.Is(err, driver.ErrInvalidConn)
}
