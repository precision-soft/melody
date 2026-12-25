package contract

/* GoroutineResolver is the optional capability handing out a resolver for a goroutine a provider starts. */
type GoroutineResolver interface {
    ForGoroutine() Resolver
}
