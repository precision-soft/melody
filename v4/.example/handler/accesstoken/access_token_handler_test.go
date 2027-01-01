package accesstoken

import (
    "context"
    "encoding/json"
    "errors"
    nethttp "net/http"
    "net/http/httptest"
    "strings"
    "testing"
    "time"

    melodyrueidis "github.com/precision-soft/melody/integrations/rueidis/v4"
    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/persistence"
    "github.com/precision-soft/melody/v4/.example/repository"
    melodybound "github.com/precision-soft/melody/v4/bound"
    melodyclock "github.com/precision-soft/melody/v4/clock"
    melodyclockcontract "github.com/precision-soft/melody/v4/clock/contract"
    melodyconfig "github.com/precision-soft/melody/v4/config"
    melodyconfigcontract "github.com/precision-soft/melody/v4/config/contract"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodylogging "github.com/precision-soft/melody/v4/logging"
    melodyloggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
    melodyvalidation "github.com/precision-soft/melody/v4/validation"
)

type emptyEnvironmentSource struct{}

func (instance emptyEnvironmentSource) Load(ctx context.Context) (map[string]string, error) {
    return map[string]string{}, nil
}

type accessTokenDoorCall struct {
    handler        melodyhttpcontract.Handler
    path           string
    body           string
    userIdentifier string
    tokenStore     melodysecuritycontract.GenerationRevocableTokenStore
    handlerErr     *error
    userRepository repository.UserRepository
    logger         melodyloggingcontract.Logger
}

func callAccessTokenDoor(t *testing.T, call accessTokenDoorCall) int {
    t.Helper()

    userRepository := call.userRepository
    if nil == userRepository {
        built, repositoryErr := repository.NewUserRepository(persistence.NewCatalogStorage(nil).WithAccountSeed(), &persistence.CatalogSchema{})
        if nil != repositoryErr {
            t.Fatalf("build the user repository: %v", repositoryErr)
        }

        userRepository = built
    }

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    t.Cleanup(func() { _ = containerInstance.CloseWithContext(context.Background()) })
    melodycontainer.MustRegister(containerInstance, repository.ServiceUserRepository, func(resolver melodycontainercontract.Resolver) (repository.UserRepository, error) {
        return userRepository, nil
    }, melodycontainer.RegisterOptions{})
    melodycontainer.MustRegister(containerInstance, melodyrueidis.ServiceTokenStore, func(resolver melodycontainercontract.Resolver) (melodysecuritycontract.GenerationRevocableTokenStore, error) {
        return call.tokenStore, nil
    }, melodycontainer.RegisterOptions{})
    logger := call.logger
    if nil == logger {
        logger = melodylogging.NewNopLogger()
    }
    melodycontainer.MustRegister(containerInstance, melodylogging.ServiceLogger, func(resolver melodycontainercontract.Resolver) (melodyloggingcontract.Logger, error) {
        return logger, nil
    }, melodycontainer.RegisterOptions{})
    melodycontainer.MustRegister(containerInstance, melodyclock.ServiceClock, func(resolver melodycontainercontract.Resolver) (melodyclockcontract.Clock, error) {
        return melodyclock.NewSystemClock(), nil
    }, melodycontainer.RegisterOptions{})

    environment, environmentErr := melodyconfig.NewEnvironment(context.Background(), emptyEnvironmentSource{})
    if nil != environmentErr {
        t.Fatalf("new environment: %v", environmentErr)
    }

    configuration, configurationErr := melodyconfig.NewConfiguration(environment, t.TempDir(), melodyconfig.ConfigurationConfig{})
    if nil != configurationErr {
        t.Fatalf("new configuration: %v", configurationErr)
    }

    melodycontainer.MustRegister(containerInstance, melodyconfig.ServiceConfig, func(resolver melodycontainercontract.Resolver) (melodyconfigcontract.Configuration, error) {
        return configuration, nil
    }, melodycontainer.RegisterOptions{})

    melodycontainer.MustRegister(containerInstance, melodyvalidation.ServiceValidator, func(resolver melodycontainercontract.Resolver) (*melodyvalidation.Validator, error) {
        return melodyvalidation.NewValidator(melodyvalidation.ValidatorConfig{}), nil
    }, melodycontainer.RegisterOptions{})

    runtimeInstance := melodyruntime.NewRequest(context.Background(), containerInstance.NewScope())

    httpRequest := httptest.NewRequest(nethttp.MethodPost, call.path, strings.NewReader(call.body))
    httpRequest.Header.Set("Content-Type", "application/json")
    request := melodyhttp.NewRequest(httpRequest, runtimeInstance, melodyhttp.RequestConfig{RequestContext: melodyhttp.NewRequestContext("access-token-test", time.Now())})

    firewall := melodysecurity.NewCompiledFirewall(melodysecurity.CompiledFirewallConfig{
        TokenSource:        melodysecurity.NewResolverTokenSource(func(melodycontainercontract.Runtime, melodyhttpcontract.Request) (melodysecuritycontract.Token, error) { return melodysecurity.NewAnonymousToken(), nil }, melodysecurity.ResolverTokenSourceConfig{}),
        Name:               "main",
        Matcher:            melodysecurity.NewPathPrefixMatcher("/"),
        MatcherDescription: "prefix /",
    })
    melodysecurity.SecurityContextSetOnRuntime(
        runtimeInstance,
        melodysecurity.NewSecurityContext(firewall, melodysecurity.NewAuthenticatedToken(call.userIdentifier, []string{"ROLE_EDITOR"}, nil)),
    )

    response, handlerErr := call.handler(runtimeInstance, httptest.NewRecorder(), request)
    if nil != call.handlerErr {
        *call.handlerErr = handlerErr
    }

    if nil != handlerErr {
        return nethttp.StatusInternalServerError
    }

    if nil == response {
        t.Fatal("expected the door to answer")
    }

    return response.StatusCode()
}

func issueAs(t *testing.T, userIdentifier string) (int, *melodysecurity.InMemoryTokenStore) {
    t.Helper()

    tokenStore := melodysecurity.NewInMemoryTokenStore(melodysecurity.InMemoryTokenStoreConfig{})

    status := callAccessTokenDoor(t, accessTokenDoorCall{
        handler:        melodyhttp.JsonHandler(Issue(defaultTestDeviceIdentifierMaximumBytes), melodyhttp.JsonHandlerConfig{}),
        path:           "/access-token/issue/",
        body:           `{"deviceIdentifier":"phone"}`,
        userIdentifier: userIdentifier,
        tokenStore:     tokenStore,
    })

    return status, tokenStore
}

func issueDevice(t *testing.T, deviceIdentifier string) (int, *melodysecurity.InMemoryTokenStore) {
    t.Helper()

    tokenStore := melodysecurity.NewInMemoryTokenStore(melodysecurity.InMemoryTokenStoreConfig{})
    body, _ := json.Marshal(map[string]string{"deviceIdentifier": deviceIdentifier})

    status := callAccessTokenDoor(t, accessTokenDoorCall{
        handler:        melodyhttp.JsonHandler(Issue(defaultTestDeviceIdentifierMaximumBytes), melodyhttp.JsonHandlerConfig{}),
        path:           "/access-token/issue/",
        body:           string(body),
        userIdentifier: "user-2",
        tokenStore:     tokenStore,
    })

    return status, tokenStore
}

const defaultTestDeviceIdentifierMaximumBytes = 64

type lookupFailingTokenStore struct {
    *melodysecurity.InMemoryTokenStore
    lookupErr    error
    deleteErr    error
    deletedCount int
}

func (instance *lookupFailingTokenStore) Lookup(runtimeInstance melodycontainercontract.Runtime, tokenString string) (melodysecuritycontract.Claims, bool, error) {
    return melodysecuritycontract.Claims{}, false, instance.lookupErr
}

func (instance *lookupFailingTokenStore) Delete(runtimeInstance melodycontainercontract.Runtime, tokenString string) error {
    instance.deletedCount++

    if nil != instance.deleteErr {
        return instance.deleteErr
    }

    return instance.InMemoryTokenStore.Delete(runtimeInstance, tokenString)
}

type putFailingTokenStore struct {
    *melodysecurity.InMemoryTokenStore
    putErr error
}

func (instance *putFailingTokenStore) Put(_ melodycontainercontract.Runtime, _ string, _ melodysecuritycontract.Claims, _ melodybound.Duration) error {
    return instance.putErr
}

func heldTokens(t *testing.T, store melodysecuritycontract.RevocableTokenStore, userIdentifier string) int {
    t.Helper()

    held, deleteErr := store.DeleteByUser(accessTokenTestRuntime(), userIdentifier)
    if nil != deleteErr {
        t.Fatalf("delete by user: %v", deleteErr)
    }

    return held
}

func accessTokenTestRuntime() melodycontainercontract.Runtime {
    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})

    return melodyruntime.NewRequest(context.Background(), containerInstance.NewScope())
}

func TestIssueHandler_AFailedLookupOverAStoreThatCannotDeleteStillAnswersTheLookupError(t *testing.T) {
    lookupErr := errors.New("lookup unavailable")
    deleteErr := errors.New("delete unavailable")
    tokenStore := &lookupFailingTokenStore{InMemoryTokenStore: melodysecurity.NewInMemoryTokenStore(melodysecurity.InMemoryTokenStoreConfig{}), lookupErr: lookupErr, deleteErr: deleteErr}

    var handlerErr error
    callAccessTokenDoor(t, accessTokenDoorCall{
        handler:        melodyhttp.JsonHandler(Issue(defaultTestDeviceIdentifierMaximumBytes), melodyhttp.JsonHandlerConfig{}),
        path:           "/access-token/issue/",
        body:           `{"deviceIdentifier":"phone"}`,
        userIdentifier: "user-2",
        tokenStore:     tokenStore,
        handlerErr:     &handlerErr,
    })

    if false == errors.Is(handlerErr, lookupErr) || true == errors.Is(handlerErr, deleteErr) || 1 != tokenStore.deletedCount {
        t.Fatalf("expected the lookup error answered after one failed delete, got %v after %d deletes", handlerErr, tokenStore.deletedCount)
    }
}

func TestIssueHandler_AFailedPutIsReturned(t *testing.T) {
    putErr := errors.New("put unavailable")
    tokenStore := &putFailingTokenStore{InMemoryTokenStore: melodysecurity.NewInMemoryTokenStore(melodysecurity.InMemoryTokenStoreConfig{}), putErr: putErr}

    var handlerErr error
    callAccessTokenDoor(t, accessTokenDoorCall{
        handler:        melodyhttp.JsonHandler(Issue(defaultTestDeviceIdentifierMaximumBytes), melodyhttp.JsonHandlerConfig{}),
        path:           "/access-token/issue/",
        body:           `{"deviceIdentifier":"phone"}`,
        userIdentifier: "user-2",
        tokenStore:     tokenStore,
        handlerErr:     &handlerErr,
    })

    if false == errors.Is(handlerErr, putErr) {
        t.Fatalf("expected the failed put returned, got %v", handlerErr)
    }
}

func TestIssueHandler_TakesBackATokenWhoseAccountIsGoneAfterTheWrite(t *testing.T) {
    status, tokenStore := issueAs(t, "user-9")
    if nethttp.StatusUnauthorized != status {
        t.Fatalf("expected a gone account answered 401, got %d", status)
    }

    if left := heldTokens(t, tokenStore, "user-9"); 0 != left {
        t.Fatalf("expected no token left for the gone account, found %d", left)
    }

    status, tokenStore = issueAs(t, "user-2")
    if nethttp.StatusCreated != status {
        t.Fatalf("expected an existing account issued its token with 201, got %d", status)
    }

    if held := heldTokens(t, tokenStore, "user-2"); 1 != held {
        t.Fatalf("expected the existing account to hold the one token issued, found %d", held)
    }
}

func TestIssueHandler_RefusesADeviceIdentifierPastTheBound(t *testing.T) {
    status, tokenStore := issueDevice(t, strings.Repeat("a", defaultTestDeviceIdentifierMaximumBytes+1))
    if nethttp.StatusBadRequest != status {
        t.Fatalf("expected an identifier past the bound refused with 400, got %d", status)
    }

    if held := heldTokens(t, tokenStore, "user-2"); 0 != held {
        t.Fatalf("expected no token stored for a refused identifier, found %d", held)
    }
}

func TestIssueHandler_RefusesADeviceIdentifierOutsideTheAlphabet(t *testing.T) {
    for _, deviceIdentifier := range []string{"", "my phone", "phone:1", "phone/1", "téléphone", " phone", "phone\n"} {
        if status, _ := issueDevice(t, deviceIdentifier); nethttp.StatusBadRequest != status {
            t.Fatalf("expected %q refused with 400, got %d", deviceIdentifier, status)
        }
    }
}

func TestIssueHandler_AdmitsTheBound(t *testing.T) {
    for _, deviceIdentifier := range []string{strings.Repeat("a", defaultTestDeviceIdentifierMaximumBytes), "Phone-1.work_2"} {
        if status, _ := issueDevice(t, deviceIdentifier); nethttp.StatusCreated != status {
            t.Fatalf("expected %q issued with 201, got %d", deviceIdentifier, status)
        }
    }
}

func TestRevokeDeviceHandler_RefusesADeviceIdentifierOutsideTheCeiling(t *testing.T) {
    for _, deviceIdentifier := range []string{strings.Repeat("a", DeviceIdentifierMaximumBytesCeiling+1), "phone:1"} {
        body, _ := json.Marshal(map[string]string{"deviceIdentifier": deviceIdentifier})

        status := callAccessTokenDoor(t, accessTokenDoorCall{
            handler:        melodyhttp.JsonHandler(RevokeDevice, melodyhttp.JsonHandlerConfig{}),
            path:           "/access-token/revoke-device/",
            body:           string(body),
            userIdentifier: "user-2",
            tokenStore:     melodysecurity.NewInMemoryTokenStore(melodysecurity.InMemoryTokenStoreConfig{}),
        })
        if nethttp.StatusBadRequest != status {
            t.Fatalf("expected %q refused with 400, got %d", deviceIdentifier, status)
        }
    }

    for _, deviceIdentifier := range []string{"phone", strings.Repeat("a", DeviceIdentifierMaximumBytesCeiling)} {
        body, _ := json.Marshal(map[string]string{"deviceIdentifier": deviceIdentifier})

        status := callAccessTokenDoor(t, accessTokenDoorCall{
            handler:        melodyhttp.JsonHandler(RevokeDevice, melodyhttp.JsonHandlerConfig{}),
            path:           "/access-token/revoke-device/",
            body:           string(body),
            userIdentifier: "user-2",
            tokenStore:     melodysecurity.NewInMemoryTokenStore(melodysecurity.InMemoryTokenStoreConfig{}),
        })
        if nethttp.StatusOK != status {
            t.Fatalf("expected %q inside the ceiling revoked with 200, got %d", deviceIdentifier, status)
        }
    }
}

func TestIssueHandler_DeletesTheTokenWhenTheLookupFails(t *testing.T) {
    tokenStore := &lookupFailingTokenStore{InMemoryTokenStore: melodysecurity.NewInMemoryTokenStore(melodysecurity.InMemoryTokenStoreConfig{}), lookupErr: errors.New("store unavailable")}

    status := callAccessTokenDoor(t, accessTokenDoorCall{
        handler:        melodyhttp.JsonHandler(Issue(defaultTestDeviceIdentifierMaximumBytes), melodyhttp.JsonHandlerConfig{}),
        path:           "/access-token/issue/",
        body:           `{"deviceIdentifier":"phone"}`,
        userIdentifier: "user-2",
        tokenStore:     tokenStore,
    })
    if nethttp.StatusInternalServerError != status {
        t.Fatalf("expected a failed lookup answered as an error, got %d", status)
    }

    if 1 != tokenStore.deletedCount || 0 != heldTokens(t, tokenStore, "user-2") {
        t.Fatalf("expected the minted token deleted once, deleted %d", tokenStore.deletedCount)
    }
}

func TestIssueHandler_DeletesTheTokenAndAnswers401WhenTheLookupFindsNothing(t *testing.T) {
    tokenStore := &lookupFailingTokenStore{InMemoryTokenStore: melodysecurity.NewInMemoryTokenStore(melodysecurity.InMemoryTokenStoreConfig{})}

    status := callAccessTokenDoor(t, accessTokenDoorCall{
        handler:        melodyhttp.JsonHandler(Issue(defaultTestDeviceIdentifierMaximumBytes), melodyhttp.JsonHandlerConfig{}),
        path:           "/access-token/issue/",
        body:           `{"deviceIdentifier":"phone"}`,
        userIdentifier: "user-2",
        tokenStore:     tokenStore,
    })
    if nethttp.StatusUnauthorized != status {
        t.Fatalf("expected a lookup that found nothing answered 401, got %d", status)
    }

    if 1 != tokenStore.deletedCount || 0 != heldTokens(t, tokenStore, "user-2") {
        t.Fatalf("expected the minted token deleted once, deleted %d", tokenStore.deletedCount)
    }
}

type revokingAfterPutTokenStore struct {
    *melodysecurity.InMemoryTokenStore
}

func (instance *revokingAfterPutTokenStore) Put(runtimeInstance melodycontainercontract.Runtime, tokenString string, claims melodysecuritycontract.Claims, lifetime melodybound.Duration) error {
    if putErr := instance.InMemoryTokenStore.Put(runtimeInstance, tokenString, claims, lifetime); nil != putErr {
        return putErr
    }

    _, revokeErr := instance.InMemoryTokenStore.RevokeAll(runtimeInstance, claims.UserIdentifier, melodysecuritycontract.RevocationOptions{})

    return revokeErr
}

func TestIssueHandler_ARevocationBetweenThePutAndTheLookupAnswers401(t *testing.T) {
    tokenStore := &revokingAfterPutTokenStore{InMemoryTokenStore: melodysecurity.NewInMemoryTokenStore(melodysecurity.InMemoryTokenStoreConfig{})}

    status := callAccessTokenDoor(t, accessTokenDoorCall{
        handler:        melodyhttp.JsonHandler(Issue(defaultTestDeviceIdentifierMaximumBytes), melodyhttp.JsonHandlerConfig{}),
        path:           "/access-token/issue/",
        body:           `{"deviceIdentifier":"phone"}`,
        userIdentifier: "user-2",
        tokenStore:     tokenStore,
    })
    if nethttp.StatusUnauthorized != status {
        t.Fatalf("expected a token revoked before it was answered refused 401, got %d", status)
    }
}

func TestRevokeUserHandler_RefusesAnIdentifierNoKeyCanCarry(t *testing.T) {
    body, _ := json.Marshal(map[string]string{"userIdentifier": strings.Repeat("u", 256)})

    status := callAccessTokenDoor(t, accessTokenDoorCall{
        handler:        melodyhttp.JsonHandler(RevokeUser, melodyhttp.JsonHandlerConfig{}),
        path:           "/access-token/revoke-user/",
        body:           string(body),
        userIdentifier: "user-1",
        tokenStore:     melodysecurity.NewInMemoryTokenStore(melodysecurity.InMemoryTokenStoreConfig{}),
    })
    if nethttp.StatusBadRequest != status {
        t.Fatalf("expected an identifier no key can carry refused with 400, got %d", status)
    }
}

func TestWithdrawMintedToken_ACancelledRequestStillWithdrawsTheToken(t *testing.T) {
    store := melodysecurity.NewInMemoryTokenStore(melodysecurity.InMemoryTokenStoreConfig{})
    if putErr := store.Put(accessTokenTestRuntime(), "minted", melodysecuritycontract.Claims{UserIdentifier: "user-9"}, melodybound.UnlimitedDuration()); nil != putErr {
        t.Fatalf("put: %v", putErr)
    }

    cancelledContext, cancel := context.WithCancel(context.Background())
    cancel()
    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})

    withdrawMintedToken(melodysecurity.TokenStoreFor(melodyruntime.NewRequest(cancelledContext, containerInstance.NewScope()), store), "minted")

    if _, found, _ := store.Lookup(accessTokenTestRuntime(), "minted"); true == found {
        t.Fatalf("expected the minted token withdrawn although the request was cancelled")
    }
}

type contextRefusingTokenStore struct {
    *melodysecurity.InMemoryTokenStore
}

func (instance *contextRefusingTokenStore) RevokeAll(runtimeInstance melodycontainercontract.Runtime, userIdentifier string, options melodysecuritycontract.RevocationOptions) (melodysecuritycontract.RevocationGeneration, error) {
    if contextErr := runtimeInstance.Context().Err(); nil != contextErr {
        return melodysecuritycontract.RevocationGeneration{}, contextErr
    }

    return instance.InMemoryTokenStore.RevokeAll(runtimeInstance, userIdentifier, options)
}

func TestRevokeAll_ADevicesRevocationRaisesTheDevicesGenerationAlone(t *testing.T) {
    store := melodysecurity.NewInMemoryTokenStore(melodysecurity.InMemoryTokenStoreConfig{})

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    t.Cleanup(func() { _ = containerInstance.CloseWithContext(context.Background()) })
    melodycontainer.MustRegister(containerInstance, melodyrueidis.ServiceTokenStore, func(resolver melodycontainercontract.Resolver) (melodysecuritycontract.GenerationRevocableTokenStore, error) {
        return store, nil
    }, melodycontainer.RegisterOptions{})
    melodycontainer.MustRegister(containerInstance, melodyclock.ServiceClock, func(resolver melodycontainercontract.Resolver) (melodyclockcontract.Clock, error) {
        return melodyclock.NewSystemClock(), nil
    }, melodycontainer.RegisterOptions{})

    if _, revokeErr := revokeAll(melodyruntime.NewRequest(context.Background(), containerInstance.NewScope()), "user-9", "phone"); nil != revokeErr {
        t.Fatalf("expected the device's generation raised, got %v", revokeErr)
    }

    if generation, _ := store.RevocationGeneration(accessTokenTestRuntime(), "user-9", melodysecuritycontract.RevocationOptions{DeviceIdentifier: "phone"}); (melodysecuritycontract.RevocationGeneration{Device: 1}) != (melodysecuritycontract.RevocationGeneration{User: generation.User, Device: generation.Device}) {
        t.Fatalf("expected the device's generation alone raised, got %+v", generation)
    }
}

func TestRevokeAll_ACancelledRequestStillRaisesTheGeneration(t *testing.T) {
    store := &contextRefusingTokenStore{InMemoryTokenStore: melodysecurity.NewInMemoryTokenStore(melodysecurity.InMemoryTokenStoreConfig{})}

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    t.Cleanup(func() { _ = containerInstance.CloseWithContext(context.Background()) })
    melodycontainer.MustRegister(containerInstance, melodyrueidis.ServiceTokenStore, func(resolver melodycontainercontract.Resolver) (melodysecuritycontract.GenerationRevocableTokenStore, error) {
        return store, nil
    }, melodycontainer.RegisterOptions{})
    melodycontainer.MustRegister(containerInstance, melodyclock.ServiceClock, func(resolver melodycontainercontract.Resolver) (melodyclockcontract.Clock, error) {
        return melodyclock.NewSystemClock(), nil
    }, melodycontainer.RegisterOptions{})

    cancelledContext, cancel := context.WithCancel(context.Background())
    cancel()

    if _, revokeErr := revokeAll(melodyruntime.NewRequest(cancelledContext, containerInstance.NewScope()), "user-9", ""); nil != revokeErr {
        t.Fatalf("expected the generation raised although the request was cancelled, got %v", revokeErr)
    }

    generation, generationErr := store.RevocationGeneration(accessTokenTestRuntime(), "user-9", melodysecuritycontract.RevocationOptions{})
    if nil != generationErr || 1 != generation.User {
        t.Fatalf("expected the user's generation raised, got %+v %v", generation, generationErr)
    }
}

func TestRevokeUserHandler_RefusesAnIdentifierNamingNoAccountAndKeepsNoCounterForIt(t *testing.T) {
    tokenStore := melodysecurity.NewInMemoryTokenStore(melodysecurity.InMemoryTokenStoreConfig{})

    status := callAccessTokenDoor(t, accessTokenDoorCall{
        handler:        melodyhttp.JsonHandler(RevokeUser, melodyhttp.JsonHandlerConfig{}),
        path:           "/access-token/revoke/user/",
        body:           `{"userIdentifier":"user-9"}`,
        userIdentifier: "user-1",
        tokenStore:     tokenStore,
    })
    if nethttp.StatusBadRequest != status {
        t.Fatalf("expected an identifier naming no account refused with 400, got %d", status)
    }

    generation, generationErr := tokenStore.RevocationGeneration(accessTokenTestRuntime(), "user-9", melodysecuritycontract.RevocationOptions{})
    if nil != generationErr || 0 != generation.User {
        t.Fatalf("expected no counter kept for the identifier naming no account, got %+v %v", generation, generationErr)
    }

    status = callAccessTokenDoor(t, accessTokenDoorCall{
        handler:        melodyhttp.JsonHandler(RevokeUser, melodyhttp.JsonHandlerConfig{}),
        path:           "/access-token/revoke/user/",
        body:           `{"userIdentifier":"user-2"}`,
        userIdentifier: "user-1",
        tokenStore:     tokenStore,
    })
    if nethttp.StatusOK != status {
        t.Fatalf("expected an existing account's tokens revoked with 200, got %d", status)
    }
}

type paddingUserRepository struct {
    repository.UserRepository
}

func (instance paddingUserRepository) FindById(runtimeInstance melodycontainercontract.Runtime, id string) (*entity.User, bool, error) {
    return instance.UserRepository.FindById(runtimeInstance, strings.TrimRight(id, " "))
}

func TestRevokeUserHandler_RefusesARowMatchedUnderAnotherSpellingAndRaisesNoCounter(t *testing.T) {
    userRepository, repositoryErr := repository.NewUserRepository(persistence.NewCatalogStorage(nil).WithAccountSeed(), &persistence.CatalogSchema{})
    if nil != repositoryErr {
        t.Fatalf("build the user repository: %v", repositoryErr)
    }

    tokenStore := melodysecurity.NewInMemoryTokenStore(melodysecurity.InMemoryTokenStoreConfig{})
    status := callAccessTokenDoor(t, accessTokenDoorCall{
        handler:        melodyhttp.JsonHandler(RevokeUser, melodyhttp.JsonHandlerConfig{}),
        path:           "/access-token/revoke/user/",
        body:           `{"userIdentifier":"user-2 "}`,
        userIdentifier: "user-1",
        tokenStore:     tokenStore,
        userRepository: paddingUserRepository{UserRepository: userRepository},
    })
    if nethttp.StatusBadRequest != status {
        t.Fatalf("expected a padded spelling refused with 400, got %d", status)
    }

    for _, spelling := range []string{"user-2 ", "user-2"} {
        generation, generationErr := tokenStore.RevocationGeneration(accessTokenTestRuntime(), spelling, melodysecuritycontract.RevocationOptions{})
        if nil != generationErr || 0 != generation.User {
            t.Fatalf("expected no counter raised under %q, got %+v %v", spelling, generation, generationErr)
        }
    }
}

func TestRevokeUserHandler_RevokesTheTokensOfADeletedAccount(t *testing.T) {
    userRepository, repositoryErr := repository.NewUserRepository(persistence.NewCatalogStorage(nil).WithAccountSeed(), &persistence.CatalogSchema{})
    if nil != repositoryErr {
        t.Fatalf("build the user repository: %v", repositoryErr)
    }

    if removed, deleteErr := userRepository.DeleteById(accessTokenTestRuntime(), "user-2", nil); nil != deleteErr || nil == removed {
        t.Fatalf("delete the account: %v %v", removed, deleteErr)
    }

    tokenStore := melodysecurity.NewInMemoryTokenStore(melodysecurity.InMemoryTokenStoreConfig{})
    status := callAccessTokenDoor(t, accessTokenDoorCall{
        handler:        melodyhttp.JsonHandler(RevokeUser, melodyhttp.JsonHandlerConfig{}),
        path:           "/access-token/revoke/user/",
        body:           `{"userIdentifier":"user-2"}`,
        userIdentifier: "user-1",
        tokenStore:     tokenStore,
        userRepository: userRepository,
    })
    if nethttp.StatusOK != status {
        t.Fatalf("expected a deleted account's tokens revoked with 200, got %d", status)
    }

    generation, generationErr := tokenStore.RevocationGeneration(accessTokenTestRuntime(), "user-2", melodysecuritycontract.RevocationOptions{})
    if nil != generationErr || 0 == generation.User {
        t.Fatalf("expected the deleted account's counter raised, got %+v %v", generation, generationErr)
    }
}

type journalRecordingLogger struct {
    melodyloggingcontract.Logger
    messages []string
    contexts []melodyloggingcontract.Context
}

func (instance *journalRecordingLogger) Info(message string, context melodyloggingcontract.Context) {
    instance.messages = append(instance.messages, message)
    instance.contexts = append(instance.contexts, context)
}

func (instance *journalRecordingLogger) Warning(message string, context melodyloggingcontract.Context) {
    instance.messages = append(instance.messages, message)
    instance.contexts = append(instance.contexts, context)
}

func TestTheDeviceDoorsJournalTheMintAndTheRevocation(t *testing.T) {
    tokenStore := melodysecurity.NewInMemoryTokenStore(melodysecurity.InMemoryTokenStoreConfig{})
    for _, door := range []struct {
        handler melodyhttpcontract.Handler
        path    string
        status  int
        message string
    }{
        {handler: melodyhttp.JsonHandler(Issue(defaultTestDeviceIdentifierMaximumBytes), melodyhttp.JsonHandlerConfig{}), path: "/access-token/issue/", status: nethttp.StatusCreated, message: "an access token was issued to a device"},
        {handler: melodyhttp.JsonHandler(RevokeDevice, melodyhttp.JsonHandlerConfig{}), path: "/access-token/revoke-device/", status: nethttp.StatusOK, message: "the access tokens of a device were revoked"},
    } {
        logger := &journalRecordingLogger{Logger: melodylogging.NewNopLogger()}
        status := callAccessTokenDoor(t, accessTokenDoorCall{
            handler:        door.handler,
            path:           door.path,
            body:           `{"deviceIdentifier":"kitchen-tablet"}`,
            userIdentifier: "user-2",
            tokenStore:     tokenStore,
            logger:         logger,
        })
        if door.status != status {
            t.Fatalf("%s: expected %d, got %d", door.path, door.status, status)
        }

        if 1 != len(logger.messages) || door.message != logger.messages[0] || "user-2" != logger.contexts[0]["userIdentifier"] || "kitchen-tablet" != logger.contexts[0]["deviceIdentifier"] {
            t.Fatalf("%s: expected one %q line naming the account and the device, got %v %v", door.path, door.message, logger.messages, logger.contexts)
        }
    }
}
