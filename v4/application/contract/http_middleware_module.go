package contract

import (
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/http/middleware/pipeline"
    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
)

type HttpMiddlewareModule interface {
    Module
    RegisterHttpMiddlewares(kernelInstance kernelcontract.Kernel, registrar HttpMiddlewareRegistrar)
}

/* MiddlewareRegistration is what one Use installs: the middlewares and the factories, in the order given, middlewares first, at one priority. The zero value installs nothing at priority zero, the default; a higher priority sits further out. */
type MiddlewareRegistration struct {
    /* Priority orders the registration in the pipeline, the higher first and so the further out, as RouteOptions.Priority and ListenerConfig.Priority; 0 is the default, the static file server sits at 1000. */
    Priority int

    /* Middlewares are installed as given; a nil entry is refused. */
    Middlewares []httpcontract.Middleware

    /* Factories build their middleware against the booted kernel, after the Middlewares; a nil factory is refused here, and one that answers an error or a nil middleware refuses the build. */
    Factories []pipeline.MiddlewareFactory
}

/* HttpMiddlewareRegistrar is handed to a module for the length of RegisterHttpMiddlewares; Use after the hook returned panics, since a middleware added then would never be installed. */
type HttpMiddlewareRegistrar interface {
    Use(registration MiddlewareRegistration)
}
