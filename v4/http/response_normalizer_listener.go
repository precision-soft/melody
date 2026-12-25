package http

import (
    nethttp "net/http"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    eventcontract "github.com/precision-soft/melody/v4/event/contract"
    "github.com/precision-soft/melody/v4/internal/bootseam"
    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
)

const (
    KernelResponseNormalizerListenerPriority = 100
)

func RegisterKernelResponseNormalizerListener(token bootseam.Token, eventDispatcher eventcontract.EventDispatcher) {
    token.MustBeValid("http.RegisterKernelResponseNormalizerListener")

    eventDispatcher.AddListener(
        kernelcontract.EventKernelResponse,
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            responseEvent, ok := eventValue.Payload().(*KernelResponseEvent)
            if false == ok {
                return nil
            }

            if nil == responseEvent {
                return nil
            }

            /* the kernel replaces a handler's nil with an empty 204 before dispatching, so nil here is a listener that cleared it, which writeResponse answers the same way */
            if nil == responseEvent.Response() {
                return nil
            }

            if 0 == responseEvent.Response().StatusCode() {
                responseEvent.Response().SetStatusCode(nethttp.StatusOK)
            }

            if nil == responseEvent.Response().Headers() {
                responseEvent.Response().SetHeaders(make(nethttp.Header))
            }

            return nil
        },
        eventcontract.ListenerConfig{Priority: KernelResponseNormalizerListenerPriority},
    )
}
