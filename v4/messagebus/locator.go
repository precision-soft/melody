package messagebus

import (
    "reflect"
    "sync"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/internal"
    messagebuscontract "github.com/precision-soft/melody/v4/messagebus/contract"
)

func NewHandlerLocator() *HandlerLocator {
    return &HandlerLocator{
        handlersByType: make(map[reflect.Type][]messagebuscontract.MessageHandler),
    }
}

type HandlerLocator struct {
    mutex          sync.RWMutex
    handlersByType map[reflect.Type][]messagebuscontract.MessageHandler
}

/* Register files the handler under the message type; a nil type or a nil or typed-nil handler is refused with a panic, since it would fail only at the first delivery. */
func (instance *HandlerLocator) Register(messageType reflect.Type, handler messagebuscontract.MessageHandler) {
    if nil == messageType {
        exception.Panic(exception.NewError("message handler type is nil", nil, nil))
    }

    if true == internal.IsNilInterface(handler) {
        exception.Panic(exception.NewError("message handler is nil", map[string]any{"messageType": messageType.String()}, nil))
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    existing := instance.handlersByType[messageType]

    updated := make([]messagebuscontract.MessageHandler, 0, len(existing)+1)
    updated = append(updated, existing...)
    updated = append(updated, handler)

    instance.handlersByType[messageType] = updated
}

func (instance *HandlerLocator) HandlersFor(message any) []messagebuscontract.MessageHandler {
    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    return instance.handlersByType[reflect.TypeOf(message)]
}

func RegisterHandler[T any](
    locator *HandlerLocator,
    handle func(runtimeInstance containercontract.Runtime, message T, envelope messagebuscontract.Envelope) error,
) {
    if nil == handle {
        exception.Panic(exception.NewError("message handler function is nil", map[string]any{"messageType": reflect.TypeOf((*T)(nil)).Elem().String()}, nil))
    }

    messageType := reflect.TypeOf((*T)(nil)).Elem()
    locator.Register(messageType, &functionHandler[T]{handle: handle})
}

type functionHandler[T any] struct {
    handle func(runtimeInstance containercontract.Runtime, message T, envelope messagebuscontract.Envelope) error
}

func (instance *functionHandler[T]) Handle(runtimeInstance containercontract.Runtime, envelope messagebuscontract.Envelope) error {
    var message any
    if false == internal.IsNilInterface(envelope) {
        message = envelope.Message()
    }

    typed, isType := message.(T)
    if false == isType {
        actualType := "<nil>"
        if nil != message {
            actualType = reflect.TypeOf(message).String()
        }

        return exception.NewError(
            "message handler received unexpected message type",
            map[string]any{
                "expectedType": reflect.TypeOf((*T)(nil)).Elem().String(),
                "actualType":   actualType,
            },
            nil,
        )
    }

    return instance.handle(runtimeInstance, typed, envelope)
}

var _ messagebuscontract.HandlerLocator = (*HandlerLocator)(nil)
