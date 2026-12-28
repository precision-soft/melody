package messagebus

import (
    "reflect"

    "github.com/precision-soft/melody/v3/exception"
    "github.com/precision-soft/melody/v3/internal"
    "github.com/precision-soft/melody/v3/logging"
    messagebuscontract "github.com/precision-soft/melody/v3/messagebus/contract"
    runtimecontract "github.com/precision-soft/melody/v3/runtime/contract"
)

type HandleOptions struct {
    /* Deprecated: the default refuses a message without a handler; RequireHandler is read only for the released spelling, where true keeps refusing and wins over AllowMissingHandler, and AllowMissingHandler is the door to the pass-through. */
    RequireHandler bool

    /* AllowMissingHandler lets a message with no registered handler pass through with a warning instead of failing the dispatch. The default refuses, since on the consume path a pass-through is acked, and a forgotten registration would drain a queue past the retry and dead-letter machinery. */
    AllowMissingHandler bool
}

func NewHandleMessageMiddleware(locator messagebuscontract.HandlerLocator) messagebuscontract.Middleware {
    return NewHandleMessageMiddlewareWithOptions(locator, HandleOptions{})
}

func NewHandleMessageMiddlewareWithOptions(
    locator messagebuscontract.HandlerLocator,
    options HandleOptions,
) messagebuscontract.Middleware {
    return func(
        runtimeInstance runtimecontract.Runtime,
        envelopeInstance messagebuscontract.Envelope,
        next messagebuscontract.StackNext,
    ) (messagebuscontract.Envelope, error) {
        handlers := locator.HandlersFor(envelopeInstance.Message())

        if 0 == len(handlers) {
            if missingErr := noHandler(runtimeInstance, envelopeInstance, options); nil != missingErr {
                return envelopeInstance, missingErr
            }

            return next(runtimeInstance, envelopeInstance)
        }

        for _, handler := range handlers {
            handleErr := handler.Handle(runtimeInstance, envelopeInstance.Message())
            if false == internal.IsNilInterface(handleErr) {
                return envelopeInstance, handleErr
            }

            envelopeInstance = envelopeInstance.WithStamp(HandledStamp{HandlerName: reflect.TypeOf(handler).String()})
        }

        return next(runtimeInstance, envelopeInstance)
    }
}

func noHandler(
    runtimeInstance runtimecontract.Runtime,
    envelopeInstance messagebuscontract.Envelope,
    options HandleOptions,
) error {
    if _, handled := LastStampOfType[HandledStamp](envelopeInstance); true == handled {
        return nil
    }

    messageType := "<nil>"
    if message := envelopeInstance.Message(); nil != message {
        messageType = reflect.TypeOf(message).String()
    }

    /* a struct asking both to require a handler and to allow a missing one refuses, the safer reading */
    if false == options.AllowMissingHandler || true == options.RequireHandler {
        return exception.NewError(
            "no handler is registered for the message",
            map[string]any{"type": messageType},
            nil,
        )
    }

    if logger := logging.LoggerFromRuntime(runtimeInstance); false == internal.IsNilInterface(logger) {
        logger.Warning(
            "no handler is registered for the message; it passes through unhandled",
            map[string]any{"type": messageType},
        )
    }

    return nil
}
