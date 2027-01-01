package security

import (
    "context"
    "testing"
    "time"

    melodyrueidis "github.com/precision-soft/melody/integrations/rueidis/v4"
    "github.com/precision-soft/melody/v4/bound"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
)

func runtimeWithTokenStore(t *testing.T, store melodysecuritycontract.GenerationRevocableTokenStore) melodycontainercontract.Runtime {
    t.Helper()

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    t.Cleanup(func() {
        _ = containerInstance.CloseWithContext(context.Background())
    })

    if nil != store {
        melodycontainer.MustRegister(containerInstance, melodyrueidis.ServiceTokenStore, func(resolver melodycontainercontract.Resolver) (melodysecuritycontract.GenerationRevocableTokenStore, error) {
            return store, nil
        }, melodycontainer.RegisterOptions{})
    }

    return melodyruntime.NewRequest(context.Background(), containerInstance.NewScope())
}

func TestResolvedTokenStore_LookupReadsTheStoreRegisteredUnderTheRueidisName(t *testing.T) {
    store := melodysecurity.NewInMemoryTokenStore(melodysecurity.InMemoryTokenStoreConfig{})
    runtimeInstance := runtimeWithTokenStore(t, store)

    if putErr := store.Put(runtimeInstance, "opaque-1", melodysecuritycontract.Claims{UserIdentifier: "user-1", Roles: []string{"ROLE_EDITOR"}}, bound.Of(time.Hour)); nil != putErr {
        t.Fatalf("put: %v", putErr)
    }

    claims, found, lookupErr := ResolvedTokenStore{}.Lookup(runtimeInstance, "opaque-1")
    if nil != lookupErr || false == found || "user-1" != claims.UserIdentifier || 1 != len(claims.Roles) || "ROLE_EDITOR" != claims.Roles[0] {
        t.Fatalf("expected the registered store's claims, got %+v found=%v err=%v", claims, found, lookupErr)
    }

    if _, found, lookupErr := (ResolvedTokenStore{}).Lookup(runtimeInstance, "opaque-unknown"); nil != lookupErr || true == found {
        t.Fatalf("expected an unknown token to be absent, got found=%v err=%v", found, lookupErr)
    }
}

func TestResolvedTokenStore_RevocationGenerationReadsTheRegisteredStore(t *testing.T) {
    store := melodysecurity.NewInMemoryTokenStore(melodysecurity.InMemoryTokenStoreConfig{})
    runtimeInstance := runtimeWithTokenStore(t, store)

    raised, revokeErr := store.RevokeAll(runtimeInstance, "user-1", melodysecuritycontract.RevocationOptions{DeviceIdentifier: "phone"})
    if nil != revokeErr {
        t.Fatalf("revoke: %v", revokeErr)
    }

    generation, generationErr := ResolvedTokenStore{}.RevocationGeneration(runtimeInstance, "user-1", melodysecuritycontract.RevocationOptions{DeviceIdentifier: "phone"})
    if nil != generationErr || raised != generation || 1 != generation.Device || "" == generation.Incarnation {
        t.Fatalf("expected the store's raised generation %+v, got %+v err=%v", raised, generation, generationErr)
    }
}

func TestResolvedTokenStore_RevokeAllIsRefusedAndRaisesNothing(t *testing.T) {
    store := melodysecurity.NewInMemoryTokenStore(melodysecurity.InMemoryTokenStoreConfig{})
    runtimeInstance := runtimeWithTokenStore(t, store)

    before, beforeErr := store.RevocationGeneration(runtimeInstance, "user-1", melodysecuritycontract.RevocationOptions{})
    if nil != beforeErr {
        t.Fatalf("generation before: %v", beforeErr)
    }

    if _, revokeErr := (ResolvedTokenStore{}).RevokeAll(runtimeInstance, "user-1", melodysecuritycontract.RevocationOptions{}); nil == revokeErr {
        t.Fatal("expected the adapter to refuse a revocation")
    }

    after, afterErr := store.RevocationGeneration(runtimeInstance, "user-1", melodysecuritycontract.RevocationOptions{})
    if nil != afterErr || before != after {
        t.Fatalf("expected the refused revocation to raise nothing, got %+v after %+v (err=%v)", after, before, afterErr)
    }
}

func TestResolvedTokenStore_AStoreNothingRegisteredPanicsAsAWiringDefect(t *testing.T) {
    runtimeInstance := runtimeWithTokenStore(t, nil)

    for name, call := range map[string]func(){
        "Lookup": func() {
            _, _, _ = ResolvedTokenStore{}.Lookup(runtimeInstance, "opaque-1")
        },
        "RevocationGeneration": func() {
            _, _ = ResolvedTokenStore{}.RevocationGeneration(runtimeInstance, "user-1", melodysecuritycontract.RevocationOptions{})
        },
    } {
        t.Run(name, func(t *testing.T) {
            defer func() {
                if nil == recover() {
                    t.Fatalf("expected %s to panic without a registered store rather than answer an error read as an outage", name)
                }
            }()

            call()
        })
    }
}

func TestTokenStoreFromRuntime_AnswersAnErrorWithoutARegisteredStore(t *testing.T) {
    if _, resolveErr := TokenStoreFromRuntime(runtimeWithTokenStore(t, nil)); nil == resolveErr {
        t.Fatal("expected an error without a registered store")
    }

    store := melodysecurity.NewInMemoryTokenStore(melodysecurity.InMemoryTokenStoreConfig{})
    boundStore, resolveErr := TokenStoreFromRuntime(runtimeWithTokenStore(t, store))
    if nil != resolveErr || store != boundStore.TokenStore() {
        t.Fatalf("expected the store registered under the rueidis name, got %v err=%v", boundStore.TokenStore(), resolveErr)
    }
}

type detachedRuntimeTestKey struct{}

func TestDetachedRuntime_KeepsTheRequestsValuesButNotItsCancellation(t *testing.T) {
    requestContext, cancel := context.WithCancel(context.WithValue(context.Background(), detachedRuntimeTestKey{}, "request-value"))
    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    t.Cleanup(func() {
        _ = containerInstance.CloseWithContext(context.Background())
    })
    runtimeInstance := melodyruntime.NewRequest(requestContext, containerInstance.NewScope())

    detached := DetachedRuntime(runtimeInstance)
    cancel()

    if nil == runtimeInstance.Context().Err() {
        t.Fatal("expected the request's own context to be cancelled")
    }

    if nil != detached.Context().Err() {
        t.Fatalf("expected the detached runtime to outlive the request's cancellation, got %v", detached.Context().Err())
    }

    if "request-value" != detached.Context().Value(detachedRuntimeTestKey{}) {
        t.Fatalf("expected the detached runtime to carry the request's values, got %v", detached.Context().Value(detachedRuntimeTestKey{}))
    }
}
