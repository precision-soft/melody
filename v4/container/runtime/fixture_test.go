package runtime

import (
    "context"
    "errors"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
)

type bootServiceProbe struct{}

type bootScopedServiceProbe struct{}

type failingBootCloser struct{}

func (instance *failingBootCloser) Close() error {
    return errors.New("boot closer failed")
}

func (instance *failingBootCloser) CloseWithContext(closeContext context.Context) error {
    return errors.New("boot closer failed")
}

type phaseProbe struct {
    kind containercontract.Kind
}

type cyclingScopedProbe struct{}
