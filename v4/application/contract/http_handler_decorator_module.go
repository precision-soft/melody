package contract

import (
    nethttp "net/http"

    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
)

/* HttpHandlerDecorator wraps the fully built handler the http kernel produces, the outermost seam. */
type HttpHandlerDecorator func(next nethttp.Handler) nethttp.Handler

type HttpHandlerDecoratorModule interface {
    Module
    RegisterHttpHandlerDecorators(kernelInstance kernelcontract.Kernel) []HttpHandlerDecorator
}
