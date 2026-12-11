package messagebus

import (
    "reflect"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/logging"
    messagebuscontract "github.com/precision-soft/melody/v4/messagebus/contract"
)

/* HandleMiddlewareConfig is what NewHandleMessageMiddleware declares; the zero value refuses a message with no handler. */
type HandleMiddlewareConfig struct {
    /* AllowMissingHandler lets a message with no registered handler pass through with a warning instead of failing the dispatch. The default refuses, since on the consume path a pass-through is acked, and a forgotten registration would drain a queue past the retry and dead-letter machinery. */
    AllowMissingHandler bool
}

/* NewHandleMessageMiddleware runs every handler the locator answers for the message; a nil locator is refused. */
func NewHandleMessageMiddleware(
    locator messagebuscontract.HandlerLocator,
    config HandleMiddlewareConfig,
) messagebuscontract.Middleware {
    if true == exception.IsNil(locator) {
        exception.Panic(exception.NewError("message handler locator is nil", nil, nil))
    }

    return func(
        runtimeInstance containercontract.Runtime,
        envelopeInstance messagebuscontract.Envelope,
        next messagebuscontract.StackNext,
    ) (messagebuscontract.Envelope, error) {
        handlers := locator.HandlersFor(envelopeInstance.Message())

        if 0 == len(handlers) {
            if missingErr := noHandler(runtimeInstance, envelopeInstance, config); nil != missingErr {
                return envelopeInstance, missingErr
            }

            return next(runtimeInstance, envelopeInstance)
        }

        for _, handler := range handlers {
            handleErr := handler.Handle(runtimeInstance, envelopeInstance)
            if nil != handleErr {
                return envelopeInstance, handleErr
            }

            envelopeInstance = envelopeInstance.WithStamps([]messagebuscontract.Stamp{HandledStamp{HandlerName: handlerNameOf(handler)}})
        }

        return next(runtimeInstance, envelopeInstance)
    }
}

/* namedHandler is a handler that names itself, as a function handler does by its function */
type namedHandler interface {
    handlerName() string
}

/* handlerNameOf answers the name a HandledStamp carries: a function handler's function, else the handler's type */
func handlerNameOf(handler messagebuscontract.MessageHandler) string {
    if named, isNamed := handler.(namedHandler); true == isNamed {
        return named.handlerName()
    }

    return reflect.TypeOf(handler).String()
}

func noHandler(
    runtimeInstance containercontract.Runtime,
    envelopeInstance messagebuscontract.Envelope,
    config HandleMiddlewareConfig,
) error {
    if _, handled := LastStampOfType[HandledStamp](envelopeInstance); true == handled {
        return nil
    }

    messageType := "<nil>"
    if message := envelopeInstance.Message(); nil != message {
        messageType = reflect.TypeOf(message).String()
    }

    if false == config.AllowMissingHandler {
        return exception.NewError(
            "no handler is registered for the message",
            map[string]any{"type": messageType},
            nil,
        )
    }

    if logger := logging.LoggerFromRuntime(runtimeInstance); false == exception.IsNil(logger) {
        logger.Warning(
            "no handler is registered for the message; it passes through unhandled",
            map[string]any{"type": messageType},
        )
    }

    return nil
}
