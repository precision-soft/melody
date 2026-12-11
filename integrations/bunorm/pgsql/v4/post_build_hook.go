package pgsql

import (
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/uptrace/bun/driver/pgdriver"
)

/* PostBuildHook configures the driver during the open, under the opener's runtime; see the README. */
type PostBuildHook func(
    runtimeInstance containercontract.Runtime,
    connector *pgdriver.Connector,
) error
