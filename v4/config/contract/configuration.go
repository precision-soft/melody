package contract

type Configuration interface {
    Get(name string) Parameter

    MustGet(name string) Parameter

    RegisterRuntime(name string, value any)

    RegisterRuntimeSecret(name string, value any)

    MarkSecret(name string) bool

    /* MarkPublic exempts a parameter with the declared key feeding it, or a key with the parameter it feeds, from the secret name patterns, whenever it is registered or declared; an explicit mark stands. It answers whether the name names a registered parameter or a known environment key, and panics once the application serves. */
    MarkPublic(name string) bool

    Resolve() error

    Cli() CliConfiguration

    Kernel() KernelConfiguration

    Http() HttpConfiguration

    Names() []string
}
