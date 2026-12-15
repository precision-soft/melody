package internal

import (
    "fmt"

    "github.com/precision-soft/melody/v4/internal/textvalue"
)

/* DescribeRecoveredValue renders a recovered panic value as %v does, a self-holding container as the cycle marker and a value whose rendering panics by its type */
func DescribeRecoveredValue(value any) (text string) {
    defer func() {
        if nil == recover() {
            return
        }

        text = fmt.Sprintf("a value of type %T whose rendering panicked", value)
    }()

    return textvalue.Render(value)
}
