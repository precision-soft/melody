package validation

import (
    "context"

    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
)

func ValidatorMustFromRuntime(runtimeInstance containercontract.Runtime) *Validator {
    return runtime.MustFromRuntime[*Validator](runtimeInstance, ServiceValidator)
}

func ValidatorMustFromResolver(ctx context.Context, resolver containercontract.Resolver) *Validator {
    return container.MustFromResolver[*Validator](ctx, resolver, ServiceValidator)
}

/* ValidatorFromRuntime answers the validator, or the resolution's error when it cannot. */
func ValidatorFromRuntime(runtimeInstance containercontract.Runtime) (*Validator, error) {
    return runtime.FromRuntime[*Validator](runtimeInstance, ServiceValidator)
}

/* ValidatorFromResolver answers the validator, or the resolution's error when it cannot. */
func ValidatorFromResolver(ctx context.Context, resolver containercontract.Resolver) (*Validator, error) {
    return container.FromResolver[*Validator](ctx, resolver, ServiceValidator)
}
