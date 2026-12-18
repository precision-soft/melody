package event

import (
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

/* StoppedBeforeDispatch is the stoppedByListener of a RequiredListenerSkippedError for an event its caller dispatched already stopped, so no listener ran. */
const StoppedBeforeDispatch = "stoppedBeforeDispatch"

func newRequiredListenerSkippedError(eventName string, stoppedByListenerName string, cause error) *RequiredListenerSkippedError {
    return &RequiredListenerSkippedError{
        exceptionErr: exception.NewError(
            "event propagation stopped before a required listener ran",
            exceptioncontract.Context{
                "eventName":         eventName,
                "stoppedByListener": stoppedByListenerName,
            },
            cause,
        ),
    }
}

/* RequiredListenerSkippedError reports a dispatch that ended while a Required listener was still behind it; see .documentation/package/EVENT.md. */
type RequiredListenerSkippedError struct {
    exceptionErr *exception.Error
}

func (instance *RequiredListenerSkippedError) Error() string {
    /* the zero value is constructible outside the constructors, which always set the field */
    if nil == instance.exceptionErr {
        return "required listener skipped error carries no error value"
    }

    return instance.exceptionErr.Error()
}

func (instance *RequiredListenerSkippedError) Unwrap() error {
    /* returning the nil field through the interface would box a typed nil that passes every nil comparison downstream */
    if nil == instance.exceptionErr {
        return nil
    }

    return instance.exceptionErr
}
