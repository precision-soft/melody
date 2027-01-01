package messagebus

import (
    "reflect"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/logging"
    messagebuscontract "github.com/precision-soft/melody/v4/messagebus/contract"
)

/* ManagerConfig is empty; it keeps the constructor open to a later option. */
type ManagerConfig struct{}

/* NewManager builds the bus named name over the middlewares, run in order; nil is a bus with no middleware. A nil middleware is refused by its index. */
func NewManager(name string, middlewares []messagebuscontract.Middleware, config ManagerConfig) *Manager {
    for index, middleware := range middlewares {
        if nil == middleware {
            exception.Panic(
                exception.NewError(
                    "message bus middleware is nil",
                    exceptioncontract.Context{
                        "bus":   name,
                        "index": index,
                    },
                    nil,
                ),
            )
        }
    }

    return &Manager{
        name:        name,
        middlewares: append([]messagebuscontract.Middleware(nil), middlewares...),
    }
}

type Manager struct {
    name        string
    middlewares []messagebuscontract.Middleware
}

func (instance *Manager) Dispatch(
    runtimeInstance containercontract.Runtime,
    message any,
    options messagebuscontract.DispatchOptions,
) (messagebuscontract.Envelope, error) {
    if refuseErr := containercontract.RefuseNilRuntime(runtimeInstance, "messagebus.Manager.Dispatch"); nil != refuseErr {
        return nil, refuseErr
    }

    if nil == message {
        return nil, exception.NewError("cannot dispatch a nil message", nil, nil)
    }

    /* a typed-nil envelope would be taken as the envelope and its stamps read through a nil pointer */
    if envelopeValue, isEnvelope := message.(messagebuscontract.Envelope); true == isEnvelope && true == exception.IsNil(envelopeValue) {
        return nil, exception.NewError("cannot dispatch a nil message", map[string]any{"messageType": reflect.TypeOf(message).String()}, nil)
    }

    envelopeInstance := EnsureEnvelope(message).WithStamps(options.Stamps)
    envelopeInstance = envelopeInstance.WithStamps([]messagebuscontract.Stamp{BusNameStamp{BusName: instance.name}})

    chain := instance.buildChain(0)

    result, chainErr := chain(runtimeInstance, envelopeInstance)
    if true == exception.IsNil(chainErr) {
        chainErr = nil
    }

    if nil == chainErr && false == exception.IsNil(result) {
        instance.warnWhenUntouched(runtimeInstance, result)
    }

    return result, chainErr
}

/* warnWhenUntouched records a dispatch that succeeded while nothing sent, handled or received the message, a type with no route or a bus with no middlewares: the terminal chain answers success by construction, so otherwise the message ceases to exist with a nil error. A received envelope is exempt, since the handle middleware owns that verdict. */
func (instance *Manager) warnWhenUntouched(
    runtimeInstance containercontract.Runtime,
    envelopeInstance messagebuscontract.Envelope,
) {
    if _, sent := LastStampOfType[SentStamp](envelopeInstance); true == sent {
        return
    }
    if _, handled := LastStampOfType[HandledStamp](envelopeInstance); true == handled {
        return
    }
    if _, received := LastStampOfType[ReceivedStamp](envelopeInstance); true == received {
        return
    }

    logger := logging.LoggerFromRuntime(runtimeInstance)

    messageType := "<nil>"
    if message := envelopeInstance.Message(); nil != message {
        messageType = reflect.TypeOf(message).String()
    }

    logger.Warning(
        "message bus dispatch succeeded but nothing sent or handled the message",
        map[string]any{"bus": instance.name, "type": messageType},
    )
}

func (instance *Manager) buildChain(index int) messagebuscontract.StackNext {
    if index >= len(instance.middlewares) {
        return func(
            runtimeInstance containercontract.Runtime,
            envelopeInstance messagebuscontract.Envelope,
        ) (messagebuscontract.Envelope, error) {
            return envelopeInstance, nil
        }
    }

    middleware := instance.middlewares[index]
    next := instance.buildChain(index + 1)

    return func(
        runtimeInstance containercontract.Runtime,
        envelopeInstance messagebuscontract.Envelope,
    ) (messagebuscontract.Envelope, error) {
        return middleware(runtimeInstance, envelopeInstance, next)
    }
}

var _ messagebuscontract.Bus = (*Manager)(nil)
