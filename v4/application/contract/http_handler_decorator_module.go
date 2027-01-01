package contract

import (
    nethttp "net/http"

    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
)

/* HttpHandlerDecorator wraps the fully built handler the http kernel produces, the outermost seam. */
type HttpHandlerDecorator func(next nethttp.Handler) nethttp.Handler

type HttpHandlerDecoratorModule interface {
    Module
    RegisterHttpHandlerDecorators(kernelInstance kernelcontract.Kernel, registrar HttpHandlerDecoratorRegistrar)
}

/* HttpHandlerDecoratorRegistration is what one AddHttpHandlerDecorator installs; the first decorator added ends up outermost. */
type HttpHandlerDecoratorRegistration struct {
    /* Decorator wraps the built handler; a nil one is refused. */
    Decorator HttpHandlerDecorator
}

/* HttpHandlerDecoratorRegistrar is handed to a module for the length of RegisterHttpHandlerDecorators; AddHttpHandlerDecorator after the hook returned panics, since a decorator added then would never be installed. */
type HttpHandlerDecoratorRegistrar interface {
    AddHttpHandlerDecorator(registration HttpHandlerDecoratorRegistration)
}
