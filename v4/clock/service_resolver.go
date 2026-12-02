package clock

import (
    "context"

    clockcontract "github.com/precision-soft/melody/v4/clock/contract"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/internal"
)

const (
    ServiceClock = "service.clock"
)

func ClockMustFromRuntime(runtimeInstance containercontract.Runtime) clockcontract.Clock {
    return runtime.MustFromRuntime[clockcontract.Clock](runtimeInstance, ServiceClock)
}

func ClockMustFromResolver(ctx context.Context, resolver containercontract.Resolver) clockcontract.Clock {
    if true == internal.IsNilInterface(resolver) {
        exception.Panic(
            exception.NewError("resolver may not be nil", nil, nil),
        )
    }

    return container.MustFromResolver[clockcontract.Clock](ctx, resolver, ServiceClock)
}

/* ClockFromRuntime answers the clock, or the resolution's error when it cannot. */
func ClockFromRuntime(runtimeInstance containercontract.Runtime) (clockcontract.Clock, error) {
    return runtime.FromRuntime[clockcontract.Clock](runtimeInstance, ServiceClock)
}

/* ClockFromResolver answers the clock, or the resolution's error when it cannot. */
func ClockFromResolver(ctx context.Context, resolver containercontract.Resolver) (clockcontract.Clock, error) {
    return container.FromResolver[clockcontract.Clock](ctx, resolver, ServiceClock)
}
