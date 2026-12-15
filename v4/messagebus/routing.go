package messagebus

import (
    "reflect"

    "github.com/precision-soft/melody/v4/exception"
    messagebuscontract "github.com/precision-soft/melody/v4/messagebus/contract"
)

func NewRouting() *Routing {
    return &Routing{
        routes: make(map[reflect.Type]transportRouting),
    }
}

type Routing struct {
    routes map[reflect.Type]transportRouting
}

/* RouteType routes the messages of type T to the named transport; a nil routing, an interface T, a nil or typed-nil transport and a T already routed elsewhere panic naming what is wrong, and a zero Routing is usable as NewRouting's. */
func RouteType[T any](routing *Routing, name string, transport messagebuscontract.Transport) *Routing {
    if nil == routing {
        exception.Panic(exception.NewError("messagebus routing is nil; build it with NewRouting", map[string]any{"name": name}, nil))
    }

    /* a nil or typed-nil transport is refused at registration, as RegisterTransports refuses a nil entry, so a mis-wired route fails at boot rather than on its first message */
    if true == exception.IsNil(transport) {
        exception.Panic(exception.NewError("messagebus route transport is nil", map[string]any{"name": name}, nil))
    }

    messageType := reflect.TypeOf((*T)(nil)).Elem()

    /* a route is read under the dispatched message's concrete type, which is never an interface, so the route would never match */
    if reflect.Interface == messageType.Kind() {
        exception.Panic(exception.NewError("messagebus route type is an interface; route a concrete message type", map[string]any{"name": name, "messageType": messageType.String()}, nil))
    }

    if nil == routing.routes {
        routing.routes = make(map[reflect.Type]transportRouting)
    }

    /* one type travels one transport, so a second route of it is a wiring error, not a replacement */
    if existing, routed := routing.routes[messageType]; true == routed && (existing.Name != name || false == sameTransport(existing.Transport, transport)) {
        exception.Panic(exception.NewError(
            "messagebus route type is already routed to another transport",
            map[string]any{"messageType": messageType.String(), "name": name, "routedName": existing.Name},
            nil,
        ))
    }

    routing.routes[messageType] = transportRouting{
        Name:      name,
        Transport: transport,
    }

    return routing
}

/* a transport whose dynamic type is not comparable is never the same one, so comparing it cannot panic */
func sameTransport(left messagebuscontract.Transport, right messagebuscontract.Transport) bool {
    leftType := reflect.TypeOf(left)
    if leftType != reflect.TypeOf(right) || false == leftType.Comparable() {
        return false
    }

    return left == right
}

func (instance *Routing) build() map[reflect.Type]transportRouting {
    copied := make(map[reflect.Type]transportRouting, len(instance.routes))
    for key, value := range instance.routes {
        copied[key] = value
    }

    return copied
}
