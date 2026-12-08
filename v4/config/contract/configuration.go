package contract

type Configuration interface {
    Get(name string) Parameter

    MustGet(name string) Parameter

    RegisterRuntime(name string, value any)

    RegisterRuntimeSecret(name string, value any)

    MarkSecret(name string) bool

    /* MarkPublic exempts a name from the secret name patterns; see .documentation/package/CONFIG.md. */
    MarkPublic(name string) bool

    Resolve() error

    Cli() CliConfiguration

    Kernel() KernelConfiguration

    Http() HttpConfiguration

    Names() []string
}
