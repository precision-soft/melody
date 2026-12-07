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

/* RouteType routes the messages of type T to the named transport; a nil routing and a nil or typed-nil transport panic naming what is missing, and a zero Routing is usable as NewRouting's. */
func RouteType[T any](routing *Routing, name string, transport messagebuscontract.Transport) *Routing {
    if nil == routing {
        exception.Panic(exception.NewError("messagebus routing is nil; build it with NewRouting", map[string]any{"name": name}, nil))
    }

    /* a nil or typed-nil transport is refused at registration, as RegisterTransports refuses a nil entry, so a mis-wired route fails at boot rather than on its first message */
    if true == exception.IsNil(transport) {
        exception.Panic(exception.NewError("messagebus route transport is nil", map[string]any{"name": name}, nil))
    }

    if nil == routing.routes {
        routing.routes = make(map[reflect.Type]transportRouting)
    }

    routing.routes[reflect.TypeOf((*T)(nil)).Elem()] = transportRouting{
        Name:      name,
        Transport: transport,
    }

    return routing
}

func (instance *Routing) build() map[reflect.Type]transportRouting {
    copied := make(map[reflect.Type]transportRouting, len(instance.routes))
    for key, value := range instance.routes {
        copied[key] = value
    }

    return copied
}
