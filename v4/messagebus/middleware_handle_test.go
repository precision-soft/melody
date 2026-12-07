package messagebus

import (
    "go/ast"
    "go/parser"
    "go/token"
    "reflect"
    "strings"
    "testing"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/internal/testhelper"
    messagebuscontract "github.com/precision-soft/melody/v4/messagebus/contract"
)

func TestHandle_NoHandlerIsRefusedByDefault(t *testing.T) {
    locator := NewHandlerLocator()

    bus := NewManager("default", []messagebuscontract.Middleware{NewHandleMessageMiddleware(locator, HandleMiddlewareConfig{})})

    if _, dispatchErr := bus.Dispatch(newTestRuntime(), taskCreated{TaskId: 1}, messagebuscontract.DispatchOptions{}); nil == dispatchErr {
        t.Fatalf("expected the default middleware to refuse an unhandled message: on the consume path a pass-through is Acked and the message is drained")
    }
}

func TestHandle_AllowMissingHandlerPassesUnhandledMessageThrough(t *testing.T) {
    locator := NewHandlerLocator()

    bus := NewManager(
        "default",
        []messagebuscontract.Middleware{
            NewHandleMessageMiddleware(locator, HandleMiddlewareConfig{AllowMissingHandler: true}),
        },
    )

    if _, dispatchErr := bus.Dispatch(newTestRuntime(), taskCreated{TaskId: 1}, messagebuscontract.DispatchOptions{}); nil != dispatchErr {
        t.Fatalf("expected the opted-in middleware to pass an unhandled message through, got: %v", dispatchErr)
    }
}

func TestHandle_ZeroOptionsRefuse(t *testing.T) {
    locator := NewHandlerLocator()

    bus := NewManager(
        "default",
        []messagebuscontract.Middleware{
            NewHandleMessageMiddleware(locator, HandleMiddlewareConfig{}),
        },
    )

    if _, dispatchErr := bus.Dispatch(newTestRuntime(), taskCreated{TaskId: 1}, messagebuscontract.DispatchOptions{}); nil == dispatchErr {
        t.Fatalf("expected the zero options to refuse an unhandled message")
    }
}

func TestNewHandleMessageMiddleware_RefusesANilLocator(t *testing.T) {
    testhelper.AssertPanicsWithError(t, func() {
        NewHandleMessageMiddleware(nil, HandleMiddlewareConfig{})
    }, "message handler locator is nil")
}

func TestNewHandleMessageMiddleware_TakesAHandleMiddlewareConfig(t *testing.T) {
    constructorType := reflect.TypeOf(NewHandleMessageMiddleware)
    if 2 != constructorType.NumIn() || reflect.TypeOf(HandleMiddlewareConfig{}) != constructorType.In(1) {
        t.Fatalf("expected NewHandleMessageMiddleware(locator, HandleMiddlewareConfig), got %v", constructorType)
    }

    packages, parseErr := parser.ParseDir(token.NewFileSet(), ".", nil, 0)
    if nil != parseErr {
        t.Fatalf("unexpected parse error: %v", parseErr)
    }

    for _, parsedPackage := range packages {
        for fileName, parsedFile := range parsedPackage.Files {
            ast.Inspect(parsedFile, func(node ast.Node) bool {
                typeSpec, isTypeSpec := node.(*ast.TypeSpec)
                if true == isTypeSpec && "HandleOptions" == typeSpec.Name.Name {
                    t.Fatalf("expected no HandleOptions type, found one in %s", fileName)
                }

                return true
            })
        }
    }
}

func TestHandle_TwoFunctionHandlersOfOneMessageTypeStampTwoNames(t *testing.T) {
    locator := NewHandlerLocator()
    RegisterHandler(locator, func(runtimeInstance containercontract.Runtime, message taskCreated, envelope messagebuscontract.Envelope) error { return nil })
    RegisterHandler(locator, func(runtimeInstance containercontract.Runtime, message taskCreated, envelope messagebuscontract.Envelope) error { return nil })

    middleware := NewHandleMessageMiddleware(locator, HandleMiddlewareConfig{})
    handled, handleErr := middleware(newTestRuntime(), NewEnvelope(taskCreated{TaskId: 1}, nil), func(runtimeInstance containercontract.Runtime, envelope messagebuscontract.Envelope) (messagebuscontract.Envelope, error) {
        return envelope, nil
    })
    if nil != handleErr {
        t.Fatalf("handle: %v", handleErr)
    }

    names := map[string]bool{}
    for _, stamp := range handled.Stamps() {
        if handledStamp, isHandled := stamp.(HandledStamp); true == isHandled {
            names[handledStamp.HandlerName] = true
        }
    }

    if 2 != len(names) {
        t.Fatalf("expected two distinct handler names, got %v", names)
    }

    for name := range names {
        if false == strings.Contains(name, "TestHandle_TwoFunctionHandlersOfOneMessageTypeStampTwoNames") {
            t.Fatalf("expected the function's own name, got %q", name)
        }
    }
}
