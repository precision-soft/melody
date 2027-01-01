package messagebus

import (
    "testing"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/internal/testhelper"
    messagebuscontract "github.com/precision-soft/melody/v4/messagebus/contract"
)

func TestRouting_RouteTypeDispatchesToTransport(t *testing.T) {
    transport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(4)})

    routing := NewRouting()
    RouteType[taskCreated](routing, "async", transport)

    dispatchBus := NewManager("default", []messagebuscontract.Middleware{NewSendMessageMiddleware(routing)}, ManagerConfig{})

    sentEnvelope, dispatchErr := dispatchBus.Dispatch(newTestRuntime(), taskCreated{TaskId: 9}, messagebuscontract.DispatchOptions{})
    if nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    _, hasSentStamp := LastStampOfType[SentStamp](sentEnvelope)
    if false == hasSentStamp {
        t.Fatalf("expected a sent stamp on the envelope routed via RouteType")
    }
}

func TestRouting_BuildSnapshotIgnoresRoutesAddedAfterBuild(t *testing.T) {
    lateTransport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(4)})

    routing := NewRouting()
    middleware := NewSendMessageMiddleware(routing)

    RouteType[taskCreated](routing, "async", lateTransport)

    dispatchBus := NewManager("default", []messagebuscontract.Middleware{middleware}, ManagerConfig{})

    sentEnvelope, dispatchErr := dispatchBus.Dispatch(newTestRuntime(), taskCreated{TaskId: 7}, messagebuscontract.DispatchOptions{})
    if nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    if _, hasSentStamp := LastStampOfType[SentStamp](sentEnvelope); true == hasSentStamp {
        t.Fatalf("middleware routed a message via a route registered after the middleware was built; build() must take a snapshot")
    }
}

func TestRouteType_RefusesANilTransportAtRegistration(t *testing.T) {
    testhelper.AssertPanicsWithError(t, func() {
        RouteType[taskCreated](NewRouting(), "async", nil)
    }, "messagebus route transport is nil")
}

func TestRouteType_RefusesAnInterfaceTypeTheRouteLookupNeverReads(t *testing.T) {
    testhelper.AssertPanicsWithError(t, func() {
        RouteType[locatorInterfaceMessage](NewRouting(), "async", NewInMemoryTransport(InMemoryTransportConfig{}))
    }, "messagebus route type is an interface")

    testhelper.AssertPanicsWithError(t, func() {
        RouteType[any](NewRouting(), "async", NewInMemoryTransport(InMemoryTransportConfig{}))
    }, "messagebus route type is an interface")
}

func TestRouteType_RefusesATypedNilTransportAtRegistration(t *testing.T) {
    var typedNil *InMemoryTransport

    testhelper.AssertPanicsWithError(t, func() {
        RouteType[taskCreated](NewRouting(), "async", typedNil)
    }, "messagebus route transport is nil")
}

func TestRouteType_RefusesANilRoutingByNameAndAdmitsAZeroOne(t *testing.T) {
    transport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(4)})

    testhelper.AssertPanicsWithError(t, func() {
        RouteType[taskCreated](nil, "async", transport)
    }, "messagebus routing is nil")

    routing := RouteType[taskCreated](&Routing{}, "async", transport)
    if 1 != len(routing.build()) {
        t.Fatalf("expected the zero routing to take the route, got %v", routing.build())
    }
}

func TestRouteType_RefusesASecondRouteOfOneTypeToAnotherTransport(t *testing.T) {
    first := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(4)})
    second := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(4)})

    testhelper.AssertPanicsWithError(t, func() {
        RouteType[taskCreated](RouteType[taskCreated](NewRouting(), "async", first), "audit", second)
    }, "messagebus route type is already routed to another transport")

    testhelper.AssertPanicsWithError(t, func() {
        RouteType[taskCreated](RouteType[taskCreated](NewRouting(), "async", first), "async", second)
    }, "messagebus route type is already routed to another transport")

    testhelper.AssertPanicsWithError(t, func() {
        RouteType[taskCreated](RouteType[taskCreated](NewRouting(), "async", first), "audit", first)
    }, "messagebus route type is already routed to another transport")

    routing := RouteType[taskCreated](RouteType[taskCreated](NewRouting(), "async", first), "async", first)
    if 1 != len(routing.build()) {
        t.Fatalf("expected the same route repeated to stay one route, got %v", routing.build())
    }
}
