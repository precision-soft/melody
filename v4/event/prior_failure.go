package event

import (
    "context"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
)

/* PriorFailureOf reads the failure of a listener ahead of this one off the runtime; see .documentation/package/EVENT.md. */
func PriorFailureOf(runtimeInstance containercontract.Runtime) error {
    if true == exception.IsNil(runtimeInstance) {
        return nil
    }

    ctx := runtimeInstance.Context()
    if nil == ctx {
        return nil
    }

    carrier, carries := ctx.Value(priorFailureContextKey{}).(priorFailureCarrier)
    if false == carries {
        return nil
    }

    return carrier.failure
}

type priorFailureContextKey struct{}

type priorFailureCarrier struct {
    failure error
}

/* runtimeWithPriorFailure answers the runtime over a context carrying the failure; a nil failure shadows the one an enclosing dispatch carries. */
func runtimeWithPriorFailure(runtimeInstance containercontract.Runtime, failure error) containercontract.Runtime {
    return runtime.WithContext(
        runtimeInstance,
        context.WithValue(
            runtimeInstance.Context(),
            priorFailureContextKey{},
            priorFailureCarrier{failure: failure},
        ),
    )
}
