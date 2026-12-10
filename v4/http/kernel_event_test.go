package http

import (
    "errors"
    "fmt"
    "io"
    nethttp "net/http"
    "net/http/httptest"
    "reflect"
    "strings"
    "sync"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/clock"
    "github.com/precision-soft/melody/v4/config"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/event"
    eventcontract "github.com/precision-soft/melody/v4/event/contract"
    "github.com/precision-soft/melody/v4/exception"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal/eventseam"
    "github.com/precision-soft/melody/v4/internal/testhelper"
    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

func TestKernelEvents_ReportTheInstancesTheyWereBuiltWith(t *testing.T) {
    runtimeInstance := newTestRuntime()
    request := testhelper.NewHttpTestRequestFromHttpRequest(httptest.NewRequest(nethttp.MethodGet, "/articles", nil))
    response := NewResponse(nethttp.StatusOK, []byte("ok"))

    requestEvent := NewKernelRequestEvent(runtimeInstance, request)

    if runtimeInstance != requestEvent.Runtime() {
        t.Fatalf("the request event reported another runtime")
    }

    if request != requestEvent.Request() {
        t.Fatalf("the request event reported another request")
    }

    if nil != requestEvent.Response() {
        t.Fatalf("expected the request event to carry no response before a listener sets one")
    }

    controllerEvent := NewKernelControllerEvent(runtimeInstance, request)

    if runtimeInstance != controllerEvent.Runtime() {
        t.Fatalf("the controller event reported another runtime")
    }

    if request != controllerEvent.Request() {
        t.Fatalf("the controller event reported another request")
    }

    responseEvent := NewKernelResponseEvent(request, response)

    if request != responseEvent.Request() {
        t.Fatalf("the response event reported another request")
    }

    if response != responseEvent.Response() {
        t.Fatalf("the response event reported another response")
    }

    terminateEvent := NewKernelTerminateEvent(runtimeInstance, request, response)

    if runtimeInstance != terminateEvent.Runtime() {
        t.Fatalf("the terminate event reported another runtime")
    }

    if request != terminateEvent.Request() {
        t.Fatalf("the terminate event reported another request")
    }

    if response != terminateEvent.Response() {
        t.Fatalf("the terminate event reported another response")
    }
}

func TestKernelExceptionEvent_CarriesTheFailureAndStartsWithoutAResponse(t *testing.T) {
    runtimeInstance := newTestRuntime()
    request := testhelper.NewHttpTestRequestFromHttpRequest(httptest.NewRequest(nethttp.MethodGet, "/articles", nil))
    failure := exception.NewHttpException(nethttp.StatusTeapot, "short and stout")

    exceptionEvent := NewKernelExceptionEvent(runtimeInstance, request, failure, KernelExceptionEventConfig{})

    if runtimeInstance != exceptionEvent.Runtime() {
        t.Fatalf("the exception event reported another runtime")
    }

    if request != exceptionEvent.Request() {
        t.Fatalf("the exception event reported another request")
    }

    if failure != exceptionEvent.Err() {
        t.Fatalf("the exception event reported another failure")
    }

    if nil != exceptionEvent.Response() {
        t.Fatalf("expected no response before a listener sets one")
    }

    answer := NewResponse(nethttp.StatusTeapot, []byte("short and stout"))
    exceptionEvent.SetResponse(answer)

    if answer != exceptionEvent.Response() {
        t.Fatalf("expected the response a listener set to be reported back")
    }
}

func TestKernelEvents_SetResponseStoresTheNilATypedNilMeans(t *testing.T) {
    runtimeInstance := newTestRuntime()
    request := NewRequest(httptest.NewRequest(nethttp.MethodGet, "/hello", nil), runtimeInstance, RequestConfig{})

    var unassignedResponse *Response

    requestEvent := NewKernelRequestEvent(runtimeInstance, request)
    requestEvent.SetResponse(unassignedResponse)
    if nil != requestEvent.Response() {
        t.Fatalf("expected the request event to store the nil a typed nil means")
    }

    controllerEvent := NewKernelControllerEvent(runtimeInstance, request)
    controllerEvent.SetResponse(unassignedResponse)
    if nil != controllerEvent.Response() {
        t.Fatalf("expected the controller event to store the nil a typed nil means")
    }

    exceptionEvent := NewKernelExceptionEvent(runtimeInstance, request, exception.NewError("failed", nil, nil), KernelExceptionEventConfig{})
    exceptionEvent.SetResponse(unassignedResponse)
    if nil != exceptionEvent.Response() {
        t.Fatalf("expected the exception event to store the nil a typed nil means")
    }

    responseEvent := NewKernelResponseEvent(request, unassignedResponse)
    if nil != responseEvent.Response() {
        t.Fatalf("expected the response event constructor to store the nil a typed nil means")
    }

    responseEvent.SetResponse(TextResponse(nethttp.StatusOK, "live"))
    responseEvent.SetResponse(unassignedResponse)
    if nil != responseEvent.Response() {
        t.Fatalf("expected the response event to store the nil a typed nil means")
    }

    terminateEvent := NewKernelTerminateEvent(runtimeInstance, request, unassignedResponse)
    if nil != terminateEvent.Response() {
        t.Fatalf("expected the terminate event constructor to store the nil a typed nil means")
    }
}

func TestKernelExceptionEvent_SetResponseStopsPropagation(t *testing.T) {
    runtimeInstance := newTestRuntime()
    dispatcher := event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clock.NewSystemClock()})

    secondRan := 0

    dispatcher.AddListener(
        kernelcontract.EventKernelException,
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            eventValue.Payload().(*KernelExceptionEvent).SetResponse(TextResponse(nethttp.StatusTeapot, "first"))

            return nil
        },
        eventcontract.ListenerConfig{Priority: 10},
    )
    dispatcher.AddListener(
        kernelcontract.EventKernelException,
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            secondRan++

            return nil
        },
        eventcontract.ListenerConfig{},
    )

    request := testhelper.NewHttpTestRequestFromHttpRequest(httptest.NewRequest(nethttp.MethodGet, "/articles", nil))
    exceptionEvent := NewKernelExceptionEvent(runtimeInstance, request, exception.NotFound("gone"), KernelExceptionEventConfig{})

    if true == exceptionEvent.IsPropagationStopped() {
        t.Fatalf("expected a fresh event to report propagation live")
    }

    if _, dispatchErr := dispatcher.DispatchName(runtimeInstance, kernelcontract.EventKernelException, exceptionEvent); nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    if 0 != secondRan {
        t.Fatalf("expected the first responder to win, the second listener ran %d times", secondRan)
    }

    if false == exceptionEvent.IsPropagationStopped() {
        t.Fatalf("expected the answered event to report its stop")
    }
}

func newKernelRequestEventForTest() *KernelRequestEvent {
    return NewKernelRequestEvent(newTestRuntime(), testhelper.NewHttpTestRequestFromHttpRequest(httptest.NewRequest(nethttp.MethodGet, "/articles", nil)))
}

func TestKernelRequestEvent_RefuseKeepsTheFirstRefusal(t *testing.T) {
    requestEvent := newKernelRequestEventForTest()

    if nil != requestEvent.Refusal() {
        t.Fatalf("expected a fresh event to carry no refusal")
    }

    first := exception.Forbidden("first")

    requestEvent.Refuse(first)
    requestEvent.Refuse(exception.Conflict("second"))

    if first != requestEvent.Refusal() {
        t.Fatalf("expected the first refusal kept, got %v", requestEvent.Refusal())
    }
}

func TestKernelRequestEvent_RefuseRefusesANilAndATypedNilError(t *testing.T) {
    for _, err := range []error{nil, (*exception.HttpException)(nil)} {
        requestEvent := newKernelRequestEventForTest()

        testhelper.AssertPanicsWithError(
            t,
            func() { requestEvent.Refuse(err) },
            "a kernel.request listener refused a request with no error",
        )

        if false == requestEvent.decisionRefused {
            t.Fatalf("expected the kernel to be told the decision was refused")
        }
    }
}

func TestKernelRequestEvent_AResponseAndARefusalAreRefusedInEitherOrder(t *testing.T) {
    answered := newKernelRequestEventForTest()
    answered.SetResponse(TextResponse(nethttp.StatusTeapot, "answered"))

    testhelper.AssertPanicsWithError(
        t,
        func() { answered.Refuse(exception.Forbidden("refused")) },
        "a kernel.request listener refused a request that already has a response; a listener answers or refuses, and stands aside once Response is set",
    )

    if false == answered.decisionRefused {
        t.Fatalf("expected the second decision marked")
    }

    refused := newKernelRequestEventForTest()
    refused.Refuse(exception.Forbidden("refused"))

    testhelper.AssertPanicsWithError(
        t,
        func() { refused.SetResponse(TextResponse(nethttp.StatusTeapot, "answered")) },
        "a kernel.request listener set a response on a refused request; a listener answers or refuses, and stands aside once Refusal is set",
    )

    if false == refused.decisionRefused {
        t.Fatalf("expected the second decision marked")
    }
}

func firstResponderDispatch(t *testing.T, eventName string, payload any, decide func(payload any)) bool {
    t.Helper()

    dispatcher := event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clock.NewSystemClock()})
    dispatcher.AddListener(eventName, func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        decide(eventValue.Payload())

        return nil
    }, eventcontract.ListenerConfig{Priority: 20})

    behindRan := false
    dispatcher.AddListener(eventName, func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        behindRan = true

        return nil
    }, eventcontract.ListenerConfig{Priority: 10})

    if _, dispatchErr := dispatcher.DispatchName(newTestRuntime(), eventName, payload); nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    return behindRan
}

func firstResponderRequest() *KernelRequestEvent {
    return NewKernelRequestEvent(newTestRuntime(), testhelper.NewHttpTestRequestFromHttpRequest(httptest.NewRequest(nethttp.MethodGet, "/x", nil)))
}

func TestKernelRequestEvent_AnAnswerStopsTheDispatch(t *testing.T) {
    if true == firstResponderDispatch(t, kernelcontract.EventKernelRequest, firstResponderRequest(), func(payload any) {
        payload.(*KernelRequestEvent).SetResponse(EmptyResponse(nethttp.StatusNoContent))
    }) {
        t.Fatalf("expected no kernel.request listener behind an answer to run")
    }
}

func TestKernelRequestEvent_ARefusalStopsTheDispatch(t *testing.T) {
    if true == firstResponderDispatch(t, kernelcontract.EventKernelRequest, firstResponderRequest(), func(payload any) {
        payload.(*KernelRequestEvent).Refuse(exception.Forbidden("no"))
    }) {
        t.Fatalf("expected no kernel.request listener behind a refusal to run")
    }
}

func TestKernelRequestEvent_AnUndecidedRequestRunsEveryListener(t *testing.T) {
    if false == firstResponderDispatch(t, kernelcontract.EventKernelRequest, firstResponderRequest(), func(payload any) {}) {
        t.Fatalf("expected the listener behind an undecided request to run")
    }
}

func TestKernelControllerEvent_AnAnswerStopsTheDispatch(t *testing.T) {
    payload := NewKernelControllerEvent(newTestRuntime(), testhelper.NewHttpTestRequestFromHttpRequest(httptest.NewRequest(nethttp.MethodGet, "/x", nil)))
    if true == firstResponderDispatch(t, kernelcontract.EventKernelController, payload, func(payload any) {
        payload.(*KernelControllerEvent).SetResponse(EmptyResponse(nethttp.StatusNoContent))
    }) {
        t.Fatalf("expected no kernel.controller listener behind an answer to run")
    }
}

func TestKernelResponseEvent_AReplacementDoesNotStopTheDispatch(t *testing.T) {
    request := testhelper.NewHttpTestRequestFromHttpRequest(httptest.NewRequest(nethttp.MethodGet, "/x", nil))
    payload := NewKernelResponseEvent(request, EmptyResponse(nethttp.StatusOK))

    if false == firstResponderDispatch(t, kernelcontract.EventKernelResponse, payload, func(payload any) {
        payload.(*KernelResponseEvent).SetResponse(EmptyResponse(nethttp.StatusAccepted))
    }) {
        t.Fatalf("expected the kernel.response chain to run on after a replacement")
    }

    if _, isStopper := any(payload).(eventcontract.PropagationStopper); true == isStopper {
        t.Fatalf("expected the kernel.response payload to be no propagation stopper")
    }
}

func TestKernel_ADecisionAheadOfARequiredRequestListener(t *testing.T) {
    for _, testCase := range []struct {
        name           string
        maySkip        bool
        answers        bool
        expectedStatus int
        devMessage     string
    }{
        {"an answer fails closed", false, true, nethttp.StatusInternalServerError, "event propagation stopped before a required listener ran (stopped by deciding)"},
        {"a refusal fails closed", false, false, nethttp.StatusInternalServerError, "refused: 403 not you; then: event propagation stopped before a required listener ran (stopped by deciding)"},
        {"an answer with the opt-out is served", true, true, nethttp.StatusTeapot, ""},
        {"a refusal with the opt-out is raised", true, false, nethttp.StatusForbidden, ""},
    } {
        for _, environment := range []string{config.EnvironmentDevelopment, config.EnvironmentProduction} {
            serviceContainer := newHttpTestContainerInEnvironment(environment)

            answer, answerBody := responseWithClosingBody(nethttp.StatusTeapot, "decided")

            eventDispatcher := event.EventDispatcherMustFromResolver(t.Context(), serviceContainer)
            eventDispatcher.AddListener(kernelcontract.EventKernelRequest, func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
                requestEvent := eventValue.Payload().(*KernelRequestEvent)
                if true == testCase.answers {
                    requestEvent.SetResponse(answer)
                } else {
                    requestEvent.Refuse(exception.Forbidden("not you"))
                }

                return nil
            }, eventcontract.ListenerConfig{Priority: 50, Name: "deciding", Failure: eventcontract.ListenerFailureConfig{MaySkipRequiredListeners: testCase.maySkip}})

            requiredRan := false
            eventDispatcher.AddListener(kernelcontract.EventKernelRequest, func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
                requiredRan = true

                return nil
            }, eventcontract.ListenerConfig{Priority: 10, Failure: eventcontract.ListenerFailureConfig{Required: true}})

            handlerRan := false
            router := NewRouter()
            router.Handle("/guarded", func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
                handlerRan = true

                return EmptyResponse(nethttp.StatusOK), nil
            }, RouteOptions{Methods: []string{nethttp.MethodGet}})

            recorder := httptest.NewRecorder()
            NewKernel(router, KernelConfig{}).ServeHttp(serviceContainer).ServeHTTP(recorder, httptest.NewRequest(nethttp.MethodGet, "/guarded", nil))

            if testCase.expectedStatus != recorder.Code || true == requiredRan || true == handlerRan {
                t.Fatalf("%s %s: expected %d without the required listener or the handler, got %d (required ran %v, handler ran %v)", testCase.name, environment, testCase.expectedStatus, recorder.Code, requiredRan, handlerRan)
            }

            if "" != testCase.devMessage && config.EnvironmentDevelopment == environment && false == strings.Contains(recorder.Body.String(), testCase.devMessage) {
                t.Fatalf("%s: expected the development page to name %q, got %s", testCase.name, testCase.devMessage, recorder.Body.String())
            }

            if true == testCase.answers && false == testCase.maySkip && 1 != answerBody.closed {
                t.Fatalf("%s %s: expected the half-made answer closed once, closed %d", testCase.name, environment, answerBody.closed)
            }
        }
    }
}

func TestEventHttpRequestProfile_IsTheProfilersEventName(t *testing.T) {
    if "http.request.profile" != httpcontract.EventHttpRequestProfile {
        t.Fatalf("expected the profiler's event name, got %q", httpcontract.EventHttpRequestProfile)
    }
}

func TestKernel_AnAnswerAheadOfARequiredControllerListenerFailsClosed(t *testing.T) {
    serviceContainer := newHttpTestContainer()

    eventDispatcher := event.EventDispatcherMustFromResolver(t.Context(), serviceContainer)
    eventDispatcher.AddListener(kernelcontract.EventKernelController, func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        eventValue.Payload().(*KernelControllerEvent).SetResponse(EmptyResponse(nethttp.StatusTeapot))

        return nil
    }, eventcontract.ListenerConfig{Priority: 50})
    eventDispatcher.AddListener(kernelcontract.EventKernelController, func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        return nil
    }, eventcontract.ListenerConfig{Priority: 10, Failure: eventcontract.ListenerFailureConfig{Required: true}})

    router := NewRouter()
    router.Handle("/guarded", func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        return EmptyResponse(nethttp.StatusOK), nil
    }, RouteOptions{Methods: []string{nethttp.MethodGet}})

    recorder := httptest.NewRecorder()
    NewKernel(router, KernelConfig{}).ServeHttp(serviceContainer).ServeHTTP(recorder, httptest.NewRequest(nethttp.MethodGet, "/guarded", nil))

    if nethttp.StatusInternalServerError != recorder.Code {
        t.Fatalf("expected the fail-closed 500, got %d", recorder.Code)
    }
}

type afterFailureRecordingLogger struct {
    errorContextRecordingLogger

    warningMutex    sync.Mutex
    warningMessages []string
    warningContexts []loggingcontract.Context
    infoMessages    []string
}

func (instance *afterFailureRecordingLogger) Warning(message string, context loggingcontract.Context) {
    instance.warningMutex.Lock()
    defer instance.warningMutex.Unlock()

    instance.warningMessages = append(instance.warningMessages, message)
    instance.warningContexts = append(instance.warningContexts, context)
}

func (instance *afterFailureRecordingLogger) Info(message string, context loggingcontract.Context) {
    instance.warningMutex.Lock()
    defer instance.warningMutex.Unlock()

    instance.infoMessages = append(instance.infoMessages, message)
}

func (instance *afterFailureRecordingLogger) warnings() ([]string, []loggingcontract.Context) {
    instance.warningMutex.Lock()
    defer instance.warningMutex.Unlock()

    return append([]string(nil), instance.warningMessages...), append([]loggingcontract.Context(nil), instance.warningContexts...)
}

type closeRecordingBody struct {
    io.Reader
    closed int
}

func (instance *closeRecordingBody) Close() error {
    instance.closed = instance.closed + 1

    return nil
}

func responseWithClosingBody(status int, text string) (httpcontract.Response, *closeRecordingBody) {
    body := &closeRecordingBody{Reader: strings.NewReader(text)}
    response := TextResponse(status, text)
    response.SetBodyReader(body)

    return response, body
}

func TestKernelResponseEvent_AReplacementAfterAFailureIsRefusedWithoutTheDoor(t *testing.T) {
    original := TextResponse(nethttp.StatusOK, "original")
    other := TextResponse(nethttp.StatusTeapot, "other")
    payload := NewKernelResponseEvent(nil, original)

    leave := payload.EnterAfterFailureListener(eventseam.NewToken(), eventseam.AfterFailureListener{EventName: kernelcontract.EventKernelResponse, ListenerName: "late"})
    payload.SetResponse(other)
    leave()

    if original != payload.Response() {
        t.Fatalf("expected the standing response kept")
    }

    replacements := payload.takeAfterFailureWrites()
    if 1 != len(replacements) || true == replacements[0].admitted || other != replacements[0].written || original != replacements[0].standing || afterFailureWriteResponse != replacements[0].write {
        t.Fatalf("expected one refused replacement recorded, got %+v", replacements)
    }

    third := TextResponse(nethttp.StatusAccepted, "third")
    payload.SetResponse(third)
    if third != payload.Response() || 0 != len(payload.takeAfterFailureWrites()) {
        t.Fatalf("expected a replacement outside the pass taken without a record")
    }
}

func TestKernelResponseEvent_AReplacementAfterAFailureIsServedThroughTheDoor(t *testing.T) {
    original := TextResponse(nethttp.StatusOK, "original")
    other := TextResponse(nethttp.StatusTeapot, "other")
    payload := NewKernelResponseEvent(nil, original)

    leave := payload.EnterAfterFailureListener(eventseam.NewToken(), eventseam.AfterFailureListener{ListenerName: "late", ReplacesResponse: true})
    payload.SetResponse(other)
    leave()

    replacements := payload.takeAfterFailureWrites()
    if other != payload.Response() || 1 != len(replacements) || false == replacements[0].admitted || original != replacements[0].standing || other != replacements[0].written {
        t.Fatalf("expected the replacement served and recorded, got %+v", replacements)
    }
}

func TestKernelResponseEvent_SettingTheStandingResponseAfterAFailureIsNoReplacement(t *testing.T) {
    original := TextResponse(nethttp.StatusOK, "original")
    payload := NewKernelResponseEvent(nil, original)

    leave := payload.EnterAfterFailureListener(eventseam.NewToken(), eventseam.AfterFailureListener{ListenerName: "late"})
    payload.SetResponse(original)
    leave()

    if 0 != len(payload.takeAfterFailureWrites()) {
        t.Fatalf("expected no record for the standing response set again")
    }

    leaveOpen := payload.EnterAfterFailureListener(eventseam.NewToken(), eventseam.AfterFailureListener{ListenerName: "open", ReplacesResponse: true})
    leaveClosed := payload.EnterAfterFailureListener(eventseam.NewToken(), eventseam.AfterFailureListener{ListenerName: "closed"})
    leaveClosed()

    other := TextResponse(nethttp.StatusTeapot, "other")
    payload.SetResponse(other)
    leaveOpen()

    replacements := payload.takeAfterFailureWrites()
    if other != payload.Response() || 1 != len(replacements) || "open" != replacements[0].listener.ListenerName {
        t.Fatalf("expected the outer listener's door to judge after the inner one left, got %+v", replacements)
    }
}

func newReplacementKernelFixture(t *testing.T, door bool) (*httptest.ResponseRecorder, *afterFailureRecordingLogger, *closeRecordingBody, *closeRecordingBody) {
    t.Helper()

    handlerResponse, handlerBody := responseWithClosingBody(nethttp.StatusOK, "handler")
    replacement, replacementBody := responseWithClosingBody(nethttp.StatusTeapot, "replaced")

    router := NewRouter()
    router.Handle("/replaced", func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        return handlerResponse, nil
    }, RouteOptions{Methods: []string{nethttp.MethodGet}})

    recordingLogger := &afterFailureRecordingLogger{}
    serviceContainer := newHttpTestContainer()
    serviceContainer.MustOverrideProtectedInstance(logging.ServiceLogger, recordingLogger, container.OverrideOptions{})

    dispatcher := event.EventDispatcherMustFromResolver(t.Context(), serviceContainer)
    dispatcher.DeclareEvent(kernelcontract.EventKernelResponse, eventcontract.EventConfig{TagsToRunAfterFailure: []string{"cleanup"}})
    dispatcher.AddListener(kernelcontract.EventKernelResponse, func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        return errors.New("the response listener failed")
    }, eventcontract.ListenerConfig{Priority: 10})
    dispatcher.AddListener(kernelcontract.EventKernelResponse, func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        eventValue.Payload().(*KernelResponseEvent).SetResponse(replacement)

        return nil
    }, eventcontract.ListenerConfig{Priority: 0, Name: "replacing", Tags: []string{"cleanup"}, Failure: eventcontract.ListenerFailureConfig{ReplacesResponseAfterFailure: door}})

    recorder := httptest.NewRecorder()
    NewKernel(router, KernelConfig{}).ServeHttp(serviceContainer).ServeHTTP(recorder, httptest.NewRequest(nethttp.MethodGet, "/replaced", nil))

    return recorder, recordingLogger, handlerBody, replacementBody
}

func TestKernel_AListenerReplacingTheResponseAfterAFailureIsRefusedAndWarned(t *testing.T) {
    recorder, recordingLogger, _, replacementBody := newReplacementKernelFixture(t, false)

    if nethttp.StatusOK != recorder.Code || "handler" != recorder.Body.String() {
        t.Fatalf("expected the handler's response served, got %d %q", recorder.Code, recorder.Body.String())
    }

    messages, contexts := recordingLogger.warnings()
    if 1 != len(messages) || "a listener's response replacement after a failure is refused" != messages[0] {
        t.Fatalf("expected one refusal warning, got %v", messages)
    }

    context := contexts[0]
    if kernelcontract.EventKernelResponse != context["eventName"] || "replacing" != context["listenerName"] || nethttp.StatusOK != context["servedResponseStatus"] || nethttp.StatusTeapot != context["refusedResponseStatus"] || "ListenerConfig.Failure.ReplacesResponseAfterFailure" != context["door"] || afterFailureRefusedByDoor != context["refusedBy"] || afterFailureWriteResponse != context["write"] {
        t.Fatalf("expected the warning to name the listener, the statuses and the door, got %v", context)
    }

    if 1 != replacementBody.closed {
        t.Fatalf("expected the refused response closed once, got %d", replacementBody.closed)
    }
}

func TestKernel_AListenerReplacingTheResponseAfterAFailureThroughTheDoorIsServedAndWarned(t *testing.T) {
    recorder, recordingLogger, handlerBody, _ := newReplacementKernelFixture(t, true)

    if nethttp.StatusTeapot != recorder.Code || "replaced" != recorder.Body.String() {
        t.Fatalf("expected the replacement served, got %d %q", recorder.Code, recorder.Body.String())
    }

    messages, contexts := recordingLogger.warnings()
    if 1 != len(messages) || "a listener replaced the response after a failure" != messages[0] || nethttp.StatusTeapot != contexts[0]["servedResponseStatus"] || nethttp.StatusOK != contexts[0]["replacedResponseStatus"] {
        t.Fatalf("expected one replacement warning with the statuses, got %v %v", messages, contexts)
    }

    if 1 != handlerBody.closed {
        t.Fatalf("expected the replaced response closed once, got %d", handlerBody.closed)
    }
}

func TestKernel_AReplacementInACleanDispatchWritesNoWarning(t *testing.T) {
    for _, door := range []bool{true, false} {
        router := NewRouter()
        router.Handle("/clean", func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            return TextResponse(nethttp.StatusOK, "handler"), nil
        }, RouteOptions{Methods: []string{nethttp.MethodGet}})

        recordingLogger := &afterFailureRecordingLogger{}
        serviceContainer := newHttpTestContainer()
        serviceContainer.MustOverrideProtectedInstance(logging.ServiceLogger, recordingLogger, container.OverrideOptions{})

        dispatcher := event.EventDispatcherMustFromResolver(t.Context(), serviceContainer)
        dispatcher.DeclareEvent(kernelcontract.EventKernelResponse, eventcontract.EventConfig{TagsToRunAfterFailure: []string{"cleanup"}})
        dispatcher.AddListener(kernelcontract.EventKernelResponse, func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            eventValue.Payload().(*KernelResponseEvent).SetResponse(TextResponse(nethttp.StatusTeapot, "replaced"))

            return nil
        }, eventcontract.ListenerConfig{Tags: []string{"cleanup"}, Failure: eventcontract.ListenerFailureConfig{ReplacesResponseAfterFailure: door}})

        recorder := httptest.NewRecorder()
        NewKernel(router, KernelConfig{}).ServeHttp(serviceContainer).ServeHTTP(recorder, httptest.NewRequest(nethttp.MethodGet, "/clean", nil))

        messages, _ := recordingLogger.warnings()
        if nethttp.StatusTeapot != recorder.Code || 0 != len(messages) {
            t.Fatalf("door %v: expected the replacement served without a warning, got %d %v", door, recorder.Code, messages)
        }
    }
}

func TestKernel_TheAccessLogStillRunsAfterAFailedTerminateListener(t *testing.T) {
    for _, declared := range []bool{true, false} {
        router := NewRouter()
        router.Handle("/logged", func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            return TextResponse(nethttp.StatusOK, "handler"), nil
        }, RouteOptions{Methods: []string{nethttp.MethodGet}})

        recordingLogger := &afterFailureRecordingLogger{}
        serviceContainer := newHttpTestContainer()
        serviceContainer.MustOverrideProtectedInstance(logging.ServiceLogger, recordingLogger, container.OverrideOptions{})

        dispatcher := event.EventDispatcherMustFromResolver(t.Context(), serviceContainer)
        if true == declared {
            dispatcher.DeclareEvent(kernelcontract.EventKernelTerminate, eventcontract.EventConfig{TagsToRunAfterFailure: []string{kernelcontract.ListenerTagKernelAccessLog}})
        }
        dispatcher.AddListener(kernelcontract.EventKernelTerminate, func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            return errors.New("the terminate listener failed")
        }, eventcontract.ListenerConfig{Priority: 0})
        RegisterKernelTerminateAccessLogListener(dispatcher, AccessLogConfig{})

        recorder := httptest.NewRecorder()
        NewKernel(router, KernelConfig{}).ServeHttp(serviceContainer).ServeHTTP(recorder, httptest.NewRequest(nethttp.MethodGet, "/logged", nil))

        recordingLogger.warningMutex.Lock()
        accessLogged := 0
        for _, message := range recordingLogger.infoMessages {
            if "request completed" == message {
                accessLogged = accessLogged + 1
            }
        }
        recordingLogger.warningMutex.Unlock()

        expected := 0
        if true == declared {
            expected = 1
        }

        if expected != accessLogged {
            t.Fatalf("declared %v: expected %d access log records, got %d (%v)", declared, expected, accessLogged, recordingLogger.infoMessages)
        }

        if _, journaled := recordingLogger.errorContextFor("kernel terminate error"); false == journaled {
            t.Fatalf("declared %v: expected the terminate failure journaled, got %v", declared, recordingLogger.errorMessages)
        }
    }
}

func TestKernel_ARefusingListenerThatFailsAheadOfARequiredListenerNamesBothCausesInDevelopment(t *testing.T) {
    for _, environment := range []string{config.EnvironmentDevelopment, config.EnvironmentProduction} {
        serviceContainer := newHttpTestContainerInEnvironment(environment)

        eventDispatcher := event.EventDispatcherMustFromResolver(t.Context(), serviceContainer)
        eventDispatcher.AddListener(kernelcontract.EventKernelRequest, func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            eventValue.Payload().(*KernelRequestEvent).Refuse(exception.Forbidden("not you"))

            return errors.New("the refusing listener failed")
        }, eventcontract.ListenerConfig{Priority: 50, Name: "failing", Failure: eventcontract.ListenerFailureConfig{MaySkipRequiredListeners: true}})
        eventDispatcher.AddListener(kernelcontract.EventKernelRequest, func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            return nil
        }, eventcontract.ListenerConfig{Priority: 10, Failure: eventcontract.ListenerFailureConfig{Required: true}})

        recorder := httptest.NewRecorder()
        NewKernel(NewRouter(), KernelConfig{}).ServeHttp(serviceContainer).ServeHTTP(recorder, httptest.NewRequest(nethttp.MethodGet, "/guarded", nil))

        if nethttp.StatusInternalServerError != recorder.Code {
            t.Fatalf("%s: expected the fail-closed 500, got %d", environment, recorder.Code)
        }

        body := recorder.Body.String()
        if config.EnvironmentDevelopment == environment {
            if false == strings.Contains(body, "refused: 403 not you; then: event propagation stopped before a required listener ran (stopped by failing): event listener returned error: the refusing listener failed") {
                t.Fatalf("expected both causes named in development, got %s", body)
            }

            continue
        }

        if false == strings.Contains(body, "internal server error") || true == strings.Contains(body, "not you") || true == strings.Contains(body, "failing") {
            t.Fatalf("expected the production message alone, got %s", body)
        }
    }
}

type unavailableRefusal struct{}

func (instance unavailableRefusal) Error() string {
    return "the store is down"
}

func dispatchSkippingARequiredListener(t *testing.T, listenerName string, listenerErr error) error {
    t.Helper()

    dispatcher := event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clock.NewSystemClock()})

    dispatcher.AddListener(
        kernelcontract.EventKernelRequest,
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            if nil == listenerErr {
                eventValue.StopPropagation()
            }

            return listenerErr
        },
        eventcontract.ListenerConfig{Priority: 100, Name: listenerName},
    )
    dispatcher.AddListener(
        kernelcontract.EventKernelRequest,
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            return nil
        },
        eventcontract.ListenerConfig{Failure: eventcontract.ListenerFailureConfig{Required: true}},
    )

    _, dispatchErr := dispatcher.Dispatch(newTestRuntime(), event.NewEvent(kernelcontract.EventKernelRequest, nil, time.Now()))

    var skippedErr *event.RequiredListenerSkippedError
    if false == errors.As(dispatchErr, &skippedErr) {
        t.Fatalf("expected the dispatch to refuse with a skipped required listener, got %T (%v)", dispatchErr, dispatchErr)
    }

    return skippedErr
}

func TestDebugKernelRequestFailureMessage(t *testing.T) {
    plainErr := errors.New("plain failure")
    skippedWithCause := dispatchSkippingARequiredListener(t, "failing", errors.New("the cause"))
    skippedByStop := dispatchSkippingARequiredListener(t, "stopping", nil)

    for _, testCase := range []struct {
        name     string
        refusal  error
        err      error
        expected string
    }{
        {"no refusal, a plain failure", nil, plainErr, "plain failure"},
        {"no refusal, a skipped listener with a cause", nil, skippedWithCause, "event propagation stopped before a required listener ran (stopped by failing): event listener returned error: the cause"},
        {"no refusal, a skipped listener by a stop", nil, skippedByStop, "event propagation stopped before a required listener ran (stopped by stopping)"},
        {"a plain refusal", errors.New("plain refusal"), plainErr, "refused: plain refusal; then: plain failure"},
        {"an unavailable refusal", exception.MarkInfrastructureFailure(unavailableRefusal{}), plainErr, "refused: 503 service unavailable; then: plain failure"},
        {"a 429 refusal", exception.NewHttpError(nethttp.StatusTooManyRequests, exception.HttpErrorConfig{Message: "slow down"}), plainErr, "refused: 429 slow down; then: plain failure"},
    } {
        if message := debugKernelRequestFailureMessage(testCase.refusal, testCase.err); testCase.expected != message {
            t.Fatalf("%s: expected %q, got %q", testCase.name, testCase.expected, message)
        }
    }
}

func TestKernelResponseEvent_AZeroTokenEntersNothing(t *testing.T) {
    original := TextResponse(nethttp.StatusOK, "original")
    payload := NewKernelResponseEvent(nil, original)

    leave := payload.EnterAfterFailureListener(eventseam.Token{}, eventseam.AfterFailureListener{ListenerName: "forged", ReplacesResponse: true})
    defer leave()

    payload.SetResponse(TextResponse(nethttp.StatusTeapot, "forged"))
    if nethttp.StatusTeapot != payload.Response().StatusCode() || 0 != len(payload.takeAfterFailureWrites()) {
        t.Fatalf("expected a zero token to change nothing")
    }

    tokenType := reflect.TypeOf(eventseam.Token{})
    for index := 0; index < tokenType.NumField(); index++ {
        if true == tokenType.Field(index).IsExported() {
            t.Fatalf("expected the token to carry unexported fields alone, so no type outside v4 is assignable to it")
        }
    }

    if 0 == tokenType.NumField() {
        t.Fatalf("expected the token to carry an unexported field")
    }
}

func TestKernel_AResponseRefusedTwiceIsClosedOnceAndWarnedTwice(t *testing.T) {
    replacement, replacementBody := responseWithClosingBody(nethttp.StatusTeapot, "replaced")

    router := NewRouter()
    router.Handle("/twice", func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        return TextResponse(nethttp.StatusOK, "handler"), nil
    }, RouteOptions{Methods: []string{nethttp.MethodGet}})

    recordingLogger := &afterFailureRecordingLogger{}
    serviceContainer := newHttpTestContainer()
    serviceContainer.MustOverrideProtectedInstance(logging.ServiceLogger, recordingLogger, container.OverrideOptions{})

    dispatcher := event.EventDispatcherMustFromResolver(t.Context(), serviceContainer)
    dispatcher.DeclareEvent(kernelcontract.EventKernelResponse, eventcontract.EventConfig{TagsToRunAfterFailure: []string{"cleanup"}})
    dispatcher.AddListener(kernelcontract.EventKernelResponse, func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        return errors.New("the response listener failed")
    }, eventcontract.ListenerConfig{Priority: 10})
    dispatcher.AddListener(kernelcontract.EventKernelResponse, func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        eventValue.Payload().(*KernelResponseEvent).SetResponse(replacement)
        eventValue.Payload().(*KernelResponseEvent).SetResponse(replacement)

        return nil
    }, eventcontract.ListenerConfig{Tags: []string{"cleanup"}})

    recorder := httptest.NewRecorder()
    NewKernel(router, KernelConfig{}).ServeHttp(serviceContainer).ServeHTTP(recorder, httptest.NewRequest(nethttp.MethodGet, "/twice", nil))

    messages, _ := recordingLogger.warnings()
    if nethttp.StatusOK != recorder.Code || 2 != len(messages) || 1 != replacementBody.closed {
        t.Fatalf("expected 200, two warnings and one close, got %d %v %d", recorder.Code, messages, replacementBody.closed)
    }
}

func TestKernel_AnExitAfterARefusedReplacementStillWarnsAndClosesIt(t *testing.T) {
    replacement, replacementBody := responseWithClosingBody(nethttp.StatusTeapot, "replaced")

    router := NewRouter()
    router.Handle("/exiting", func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        return TextResponse(nethttp.StatusOK, "handler"), nil
    }, RouteOptions{Methods: []string{nethttp.MethodGet}})

    recordingLogger := &afterFailureRecordingLogger{}
    serviceContainer := newHttpTestContainer()
    serviceContainer.MustOverrideProtectedInstance(logging.ServiceLogger, recordingLogger, container.OverrideOptions{})

    dispatcher := event.EventDispatcherMustFromResolver(t.Context(), serviceContainer)
    dispatcher.DeclareEvent(kernelcontract.EventKernelResponse, eventcontract.EventConfig{TagsToRunAfterFailure: []string{"cleanup"}})
    dispatcher.AddListener(kernelcontract.EventKernelResponse, func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        return errors.New("the response listener failed")
    }, eventcontract.ListenerConfig{Priority: 10})
    replaced := false
    dispatcher.AddListener(kernelcontract.EventKernelResponse, func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        if false == replaced {
            replaced = true
            eventValue.Payload().(*KernelResponseEvent).SetResponse(replacement)
        }

        return nil
    }, eventcontract.ListenerConfig{Priority: 5, Tags: []string{"cleanup"}})
    exited := false
    dispatcher.AddListener(kernelcontract.EventKernelResponse, func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        if false == exited {
            exited = true
            exception.Exit(exception.NewExitError(3, exception.NewError("the process is done", nil, nil)))
        }

        return nil
    }, eventcontract.ListenerConfig{Priority: 0, Tags: []string{"cleanup"}})

    recorder := httptest.NewRecorder()
    func() {
        defer func() {
            _ = recover()
        }()

        NewKernel(router, KernelConfig{}).ServeHttp(serviceContainer).ServeHTTP(recorder, httptest.NewRequest(nethttp.MethodGet, "/exiting", nil))
    }()

    messages, _ := recordingLogger.warnings()
    if 1 != len(messages) || 1 != replacementBody.closed {
        t.Fatalf("expected the refused replacement warned and closed once on the exit, got %v and %d closes", messages, replacementBody.closed)
    }
}

func TestKernelResponseEvent_AnAdmittedNilResponseIsWarnedAs204(t *testing.T) {
    payload := NewKernelResponseEvent(nil, TextResponse(nethttp.StatusOK, "original"))

    leave := payload.EnterAfterFailureListener(eventseam.NewToken(), eventseam.AfterFailureListener{ListenerName: "emptying", ReplacesResponse: true})
    payload.SetResponse(nil)
    leave()

    recordingLogger := &afterFailureRecordingLogger{}
    warnAfterFailureWrites(recordingLogger, payload.takeAfterFailureWrites(), afterFailureVerdict{nilResponseStatus: nethttp.StatusNoContent})

    messages, contexts := recordingLogger.warnings()
    if 1 != len(messages) || nethttp.StatusNoContent != contexts[0]["servedResponseStatus"] || nethttp.StatusOK != contexts[0]["replacedResponseStatus"] {
        t.Fatalf("expected the nil response read as the 204 the kernel writes, got %v %v", messages, contexts)
    }
}

type valueHeaderResponse struct {
    headers nethttp.Header
}

func (instance valueHeaderResponse) StatusCode() int                  { return 200 }
func (instance valueHeaderResponse) SetStatusCode(statusCode int)     {}
func (instance valueHeaderResponse) Headers() nethttp.Header          { return instance.headers }
func (instance valueHeaderResponse) SetHeaders(headers nethttp.Header) {}
func (instance valueHeaderResponse) BodyReader() io.Reader            { return nil }
func (instance valueHeaderResponse) SetBodyReader(reader io.Reader)   {}

func TestKernelEvent_ANonComparableResponseIsRefusedNamingItsType(t *testing.T) {
    response := valueHeaderResponse{headers: nethttp.Header{}}

    for name, setResponse := range map[string]func(){
        "request":    func() { (&KernelRequestEvent{}).SetResponse(response) },
        "controller": func() { (&KernelControllerEvent{}).SetResponse(response) },
        "response":   func() { (&KernelResponseEvent{}).SetResponse(response) },
        "exception":  func() { (&KernelExceptionEvent{}).SetResponse(response) },
    } {
        func() {
            defer func() {
                recovered := recover()
                if nil == recovered || false == strings.Contains(fmt.Sprint(recovered), "comparable type") {
                    t.Fatalf("%s: expected the refusal naming the cause, got %v", name, recovered)
                }
            }()

            setResponse()
        }()
    }
}

func TestKernel_AHandlerAnsweringANonComparableResponseIsAnswered500(t *testing.T) {
    router := NewRouter()
    router.Handle(
        "/value",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            return valueHeaderResponse{headers: nethttp.Header{}}, nil
        },
        RouteOptions{Methods: []string{nethttp.MethodGet}},
    )

    recorder := httptest.NewRecorder()
    NewKernel(router, KernelConfig{}).ServeHttp(newHttpTestContainer()).ServeHTTP(recorder, httptest.NewRequest(nethttp.MethodGet, "/value", nil))
    if nethttp.StatusInternalServerError != recorder.Code {
        t.Fatalf("expected 500, got %d", recorder.Code)
    }
}
