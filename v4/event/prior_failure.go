package event

import (
    "context"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
)

/* PriorFailureOf reads a value the runtime carries, so it resolves no service and answers no error of its own: it answers the failure that ended the dispatch ahead of the listener the dispatcher handed this runtime to, joined with the failures of the listeners that ran after it and before this one; nil for every listener of a dispatch nothing failed in, and for a runtime no dispatch handed. Only a listener an EventConfig.TagsToRunAfterFailure selected reads a non-nil one; it is the very failure the dispatch answers its caller, so a listener that logs or marks it has filed the caller's record. */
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
