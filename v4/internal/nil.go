package internal

import (
    "github.com/precision-soft/melody/v4/exception"
)

func IsNilInterface(value any) bool {
    return exception.IsNil(value)
}
