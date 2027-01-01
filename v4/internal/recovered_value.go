package internal

import (
    "fmt"

    "github.com/precision-soft/melody/v4/exception"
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

/* RecoverToError turns a recovered panic value into the error a recovery reports, nil for none */
func RecoverToError(recoveredValue any) error {
    if nil == recoveredValue {
        return nil
    }

    /* a typed-nil error takes the generic branch, as the exit handler's resolver reads it, so no reader dereferences its nil receiver inside the recovery defer */
    err, ok := recoveredValue.(error)
    if true == ok && false == exception.IsNil(err) {
        return err
    }

    stringValue, ok := recoveredValue.(string)
    if true == ok {
        return exception.NewError(stringValue, map[string]any{}, nil)
    }

    return exception.NewError(
        "panic recovered",
        map[string]any{
            "value": DescribeRecoveredValue(recoveredValue),
        },
        nil,
    )
}
