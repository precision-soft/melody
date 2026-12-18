package mysql

import (
    driver "github.com/go-sql-driver/mysql"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
)

/* PostBuildHook configures the driver during the open, under the opener's runtime; see the README. */
type PostBuildHook func(
    runtimeInstance containercontract.Runtime,
    driverConfig *driver.Config,
) error
