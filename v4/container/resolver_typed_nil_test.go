package container

import (
    "context"
    "fmt"
    "reflect"
    "strings"
    "testing"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
)

type typedNilService struct{}

type typedNilContract interface {
    TypedNil()
}

func (instance *typedNilService) TypedNil() {}

type typedNilResolver struct {
    containercontract.Resolver
    value any
}

func (instance *typedNilResolver) Get(ctx context.Context, serviceName string) (any, error) {
    return instance.value, nil
}

func (instance *typedNilResolver) GetByType(ctx context.Context, targetType reflect.Type) (any, error) {
    return instance.value, nil
}

func TestFromResolver_RefusesATypedNilAForeignResolverAnswers(t *testing.T) {
    var nilPointer *typedNilService
    var nilContract typedNilContract = nilPointer
    resolver := &typedNilResolver{value: nilContract}

    refusals := map[string]func() error{
        "pointer by name":   func() error { _, err := FromResolver[*typedNilService](t.Context(), resolver, "service.typed_nil"); return err },
        "contract by name":  func() error { _, err := FromResolver[typedNilContract](t.Context(), resolver, "service.typed_nil"); return err },
        "pointer by type":   func() error { _, err := FromResolverByType[*typedNilService](t.Context(), resolver); return err },
        "contract by type":  func() error { _, err := FromResolverByType[typedNilContract](t.Context(), resolver); return err },
    }
    for name, refusal := range refusals {
        if err := refusal(); nil == err || false == strings.Contains(err.Error(), "resolver returned nil value") {
            t.Fatalf("%s: expected the typed nil refused, got %v", name, err)
        }
    }

    panics := map[string]func(){
        "must by name": func() { MustFromResolver[*typedNilService](t.Context(), resolver, "service.typed_nil") },
        "must by type": func() { MustFromResolverByType[typedNilContract](t.Context(), resolver) },
    }
    for name, call := range panics {
        recovered := func() (recovered any) {
            defer func() { recovered = recover() }()
            call()

            return nil
        }()

        if nil == recovered || false == strings.Contains(fmt.Sprint(recovered), "resolver returned nil value") {
            t.Fatalf("%s: expected a panic naming the typed nil, got %v", name, recovered)
        }
    }
}
