package internal

import (
    "errors"
    "strconv"
    "strings"
    "time"

    "github.com/precision-soft/melody/v4/exception"
)

func ParseError(
    parameterName string,
    expectedType string,
    value any,
    causeErr error,
) *exception.Error {
    message := "parameter is not a '" + expectedType + "'"
    if nil != causeErr {
        message = "parameter is not a valid '" + expectedType + "'"
    }

    context := map[string]any{
        "parameterName": parameterName,
        "expectedType":  expectedType,
        "actualType":    StringifyType(value),
    }

    /* the refused value enters the context for the scalar shapes; a secret parameter withholds the whole error from the log on the config path */
    switch typedValue := value.(type) {
    case string:
        /* a parameter's text is the operator's, of any length, so the record keeps a bounded cut */
        context["value"] = BoundDiagnosticText(typedValue)
        causeErr = boundParseCause(causeErr, typedValue)
    case int, int64, float32, float64, time.Duration:
        context["value"] = typedValue
    }

    return exception.NewError(message, context, causeErr)
}

/* boundParseCause cuts the refused text a strconv or time parse error quotes whole, as the context's value is cut; a strconv.NumError or a time.ParseError, wrapped or not, keeps its type and its sentinel */
func boundParseCause(causeErr error, value string) error {
    if nil == causeErr || DiagnosticTextMaxLength >= len(value) {
        return causeErr
    }

    text := causeErr.Error()
    if true == strings.Contains(text, value) {
        text = strings.ReplaceAll(text, value, BoundDiagnosticText(value))
    } else {
        text = BoundDiagnosticText(text)
    }

    var parseCause error
    var numberErr *strconv.NumError
    var timeErr *time.ParseError
    if true == errors.As(causeErr, &numberErr) {
        parseCause = &strconv.NumError{Func: numberErr.Func, Num: BoundDiagnosticText(numberErr.Num), Err: numberErr.Err}
        if causeErr == error(numberErr) {
            return parseCause
        }
    } else if true == errors.As(causeErr, &timeErr) {
        parseCause = &time.ParseError{
            Layout:     timeErr.Layout,
            Value:      BoundDiagnosticText(timeErr.Value),
            LayoutElem: timeErr.LayoutElem,
            ValueElem:  BoundDiagnosticText(timeErr.ValueElem),
            Message:    boundParseMessage(timeErr.Message, value),
        }
        if causeErr == error(timeErr) {
            return parseCause
        }
    }

    if nil == parseCause {
        return errors.New(text)
    }

    return &boundedParseCause{text: text, cause: parseCause}
}

func boundParseMessage(message string, value string) string {
    if true == strings.Contains(message, value) {
        return strings.ReplaceAll(message, value, BoundDiagnosticText(value))
    }

    return BoundDiagnosticText(message)
}

/* boundedParseCause is a wrapper's text, the refused value cut, unwrapping to the cut parse error it carried */
type boundedParseCause struct {
    text  string
    cause error
}

func (instance *boundedParseCause) Error() string {
    return instance.text
}

func (instance *boundedParseCause) Unwrap() error {
    return instance.cause
}
