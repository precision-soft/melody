package contract

/* ScopedRegistrar registers services whose lifetime is one scope; see .documentation/package/CONTAINER.md. */
type ScopedRegistrar interface {
    RegisterScoped(serviceName string, provider any, options RegisterOptions) error

    MustRegisterScoped(serviceName string, provider any, options RegisterOptions)
}
