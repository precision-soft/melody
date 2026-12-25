package messagebus

import (
    "reflect"
    goruntime "runtime"
    "sync"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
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

/* Register files the handler under the message type; a nil or interface type or a nil or typed-nil handler is refused with a panic, since it would fail only at the first delivery or never run. */
func (instance *HandlerLocator) Register(messageType reflect.Type, handler messagebuscontract.MessageHandler) {
    if nil == messageType {
        exception.Panic(exception.NewError("message handler type is nil", nil, nil))
    }

    /* a lookup reads the dispatched message's concrete type, which is never an interface, so the handler would never run */
    if reflect.Interface == messageType.Kind() {
        exception.Panic(exception.NewError("message handler type is an interface; register the handler under a concrete message type", map[string]any{"messageType": messageType.String()}, nil))
    }

    if true == exception.IsNil(handler) {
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
    if nil == locator {
        exception.Panic(exception.NewError("message handler locator is nil; build it with NewHandlerLocator", map[string]any{"messageType": reflect.TypeOf((*T)(nil)).Elem().String()}, nil))
    }

    if nil == handle {
        exception.Panic(exception.NewError("message handler function is nil", map[string]any{"messageType": reflect.TypeOf((*T)(nil)).Elem().String()}, nil))
    }

    messageType := reflect.TypeOf((*T)(nil)).Elem()
    locator.Register(messageType, &functionHandler[T]{handle: handle, name: functionName(handle)})
}

type functionHandler[T any] struct {
    handle func(runtimeInstance containercontract.Runtime, message T, envelope messagebuscontract.Envelope) error
    name   string
}

/* handlerName is the function's own name, so the HandledStamp of two function handlers of one message type tells them apart */
func (instance *functionHandler[T]) handlerName() string {
    return instance.name
}

/* functionName answers the name the runtime gives a function, a closure numbered within the function that declares it */
func functionName(function any) string {
    if resolved := goruntime.FuncForPC(reflect.ValueOf(function).Pointer()); nil != resolved {
        return resolved.Name()
    }

    return reflect.TypeOf(function).String()
}

func (instance *functionHandler[T]) Handle(runtimeInstance containercontract.Runtime, envelope messagebuscontract.Envelope) error {
    var message any
    if false == exception.IsNil(envelope) {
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
