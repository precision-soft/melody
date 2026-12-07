package security

import (
    "context"
    "errors"
    nethttp "net/http"
    "net/http/httptest"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/route"
    "github.com/precision-soft/melody/v4/bound"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyconfig "github.com/precision-soft/melody/v4/config"
    melodyconfigcontract "github.com/precision-soft/melody/v4/config/contract"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
    melodysession "github.com/precision-soft/melody/v4/session"
    melodysessioncontract "github.com/precision-soft/melody/v4/session/contract"
)

func TestSessionLoginHandlerWritesTheIdentityOnTheSessionTheRequestCarries(t *testing.T) {
    managerStorage := melodysession.NewInMemoryStorage(melodysession.InMemoryStorageConfig{})
    manager := melodysession.NewManager(managerStorage, melodysession.ManagerConfig{Ttl: bound.Of(time.Hour)})

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    melodycontainer.MustRegister[melodysessioncontract.Storage](containerInstance, melodysession.ServiceSessionStorage, func(resolver melodycontainercontract.Resolver) (melodysessioncontract.Storage, error) {
        return managerStorage, nil
    }, melodycontainer.RegisterOptions{})

    registerErr := melodycontainer.Register[melodysessioncontract.Manager](
        containerInstance,
        melodysession.ServiceSessionManager,
        func(resolver melodycontainercontract.Resolver) (melodysessioncontract.Manager, error) {
            return manager, nil
        },
        melodycontainer.RegisterOptions{},
    )
    if nil != registerErr {
        t.Fatalf("register session manager: %v", registerErr)
    }

    registerAdmissionClock(t, containerInstance)
    registerLandingUrlGenerator(t, containerInstance)

    runtimeInstance := melodyruntime.NewRequest(context.Background(), containerInstance.NewScope())

    request := melodyhttp.NewRequest(httptest.NewRequest(nethttp.MethodPost, "/login", nil), runtimeInstance, melodyhttp.RequestConfig{})

    arrivedSession := mustSession(manager.NewSession(exampleTestRuntime()))
    arrivedSession.Set("cart", "kept across the login")
    _ = melodyhttp.SetRequestSession(request, arrivedSession)

    result, loginErr := NewSessionLoginHandler(currentAccountLookup).Login(
        runtimeInstance,
        request,
        melodysecuritycontract.LoginInput{Token: melodysecurity.NewAuthenticatedToken("user-1", []string{"ROLE_USER"}, nil)},
    )
    if nil != loginErr {
        t.Fatalf("the login door failed: %v", loginErr)
    }

    if nil == result || nil == result.Response || nethttp.StatusOK != result.Response.StatusCode() {
        t.Fatalf("expected the login door to answer 200, got %+v", result)
    }

    publishedSession := sessionOnRequest(request)
    if nil == publishedSession {
        t.Fatal("the request carries no session after the login")
    }

    if "user-1" != publishedSession.String(SessionKeySecurityUserId) {
        t.Fatalf("expected the identity on the rotated session, got %q", publishedSession.String(SessionKeySecurityUserId))
    }

    if "kept across the login" != publishedSession.String("cart") {
        t.Fatal("the values the client held before the login did not stay")
    }
}

func TestSessionLoginHandlerRefusesARequestWithoutASession(t *testing.T) {
    result, loginErr := NewSessionLoginHandler(currentAccountLookup).Login(
        nil,
        plainRequest(t),
        melodysecuritycontract.LoginInput{Token: melodysecurity.NewAuthenticatedToken("user-1", []string{"ROLE_USER"}, nil)},
    )
    if nil != result || nil == loginErr {
        t.Fatalf("expected a refusal, so no success is announced and no token published, got %+v and %v", result, loginErr)
    }
}

func loginRequest(t *testing.T) (melodycontainercontract.Runtime, melodyhttpcontract.Request) {
    t.Helper()

    managerStorage := melodysession.NewInMemoryStorage(melodysession.InMemoryStorageConfig{})
    manager := melodysession.NewManager(managerStorage, melodysession.ManagerConfig{Ttl: bound.Of(time.Hour)})

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    melodycontainer.MustRegister[melodysessioncontract.Storage](containerInstance, melodysession.ServiceSessionStorage, func(resolver melodycontainercontract.Resolver) (melodysessioncontract.Storage, error) {
        return managerStorage, nil
    }, melodycontainer.RegisterOptions{})

    registerErr := melodycontainer.Register[melodysessioncontract.Manager](
        containerInstance,
        melodysession.ServiceSessionManager,
        func(resolver melodycontainercontract.Resolver) (melodysessioncontract.Manager, error) {
            return manager, nil
        },
        melodycontainer.RegisterOptions{},
    )
    if nil != registerErr {
        t.Fatalf("register session manager: %v", registerErr)
    }

    registerAdmissionClock(t, containerInstance)
    registerLandingUrlGenerator(t, containerInstance)

    runtimeInstance := melodyruntime.NewRequest(context.Background(), containerInstance.NewScope())

    request := melodyhttp.NewRequest(httptest.NewRequest(nethttp.MethodPost, "/login", nil), runtimeInstance, melodyhttp.RequestConfig{})
    _ = melodyhttp.SetRequestSession(request, mustSession(manager.NewSession(exampleTestRuntime())))

    return runtimeInstance, request
}

func TestSessionLoginHandlerAnswersTheLookupsFailureAsUnavailable(t *testing.T) {
    runtimeInstance, request := loginRequest(t)

    _, loginErr := NewSessionLoginHandler(refusingAccountLookup).Login(
        runtimeInstance,
        request,
        melodysecuritycontract.LoginInput{Token: melodysecurity.NewAuthenticatedToken("user-2", []string{"ROLE_EDITOR"}, nil)},
    )
    if false == errors.Is(loginErr, errAccountRepositoryUnavailable) || false == melodyexception.AnswersUnavailable(loginErr) {
        t.Fatalf("expected the lookup's failure answered as unavailable, got %v", loginErr)
    }
}

func TestSessionLoginHandlerOpensASessionThePasswordChangeRevokes(t *testing.T) {
    runtimeInstance, request := loginRequest(t)

    account := entity.NewUser("user-2", "editor", "", "original-hash", []string{"ROLE_EDITOR"})
    lookup := func(runtimeInstance melodycontainercontract.Runtime, userId string) (*entity.User, bool, error) {
        return account, true, nil
    }

    _, loginErr := NewSessionLoginHandler(lookup).Login(
        runtimeInstance,
        request,
        melodysecuritycontract.LoginInput{Token: melodysecurity.NewAuthenticatedToken("user-2", []string{"ROLE_ADMIN"}, nil)},
    )
    if nil != loginErr {
        t.Fatalf("the login door failed: %v", loginErr)
    }

    publishedSession := sessionOnRequest(request)
    roles, _ := getStringSliceFromSession(publishedSession, SessionKeySecurityRoles)
    if 1 != len(roles) || "ROLE_EDITOR" != roles[0] {
        t.Fatalf("expected the account's roles in the session, got %v", roles)
    }

    token := resolveToken(SessionTokenResolver(lookup), request)
    if false == token.IsAuthenticated() || "user-2" != token.UserIdentifier() {
        t.Fatalf("expected the new session to authenticate the account, got %v", token.IsAuthenticated())
    }

    account.Password = "replacement-hash"

    if true == resolveToken(SessionTokenResolver(lookup), request).IsAuthenticated() {
        t.Fatal("the session outlived the password change")
    }
}

func TestSessionLoginHandlerRefusesATokenThatIsNotAuthenticated(t *testing.T) {
    for name, token := range map[string]melodysecuritycontract.Token{
        "no token":        nil,
        "anonymous token": melodysecurity.NewAnonymousToken(),
    } {
        t.Run(name, func(t *testing.T) {
            runtimeInstance, request := loginRequest(t)

            _, loginErr := NewSessionLoginHandler(currentAccountLookup).Login(runtimeInstance, request, melodysecuritycontract.LoginInput{Token: token})
            if nil == loginErr {
                t.Fatal("expected the login door to refuse a token that is not authenticated")
            }

            if true == sessionOnRequest(request).Has(SessionKeySecurityUserId) {
                t.Fatal("an identity was written for a token that is not authenticated")
            }
        })
    }
}

func TestSessionLoginHandlerRefusesAnAccountThatIsNotAvailable(t *testing.T) {
    for name, lookup := range map[string]SessionUserLookup{
        "a failing lookup": refusingAccountLookup,
        "an absent account": func(runtimeInstance melodycontainercontract.Runtime, userId string) (*entity.User, bool, error) {
            return nil, false, nil
        },
        "an account the lookup did not find": func(runtimeInstance melodycontainercontract.Runtime, userId string) (*entity.User, bool, error) {
            return entity.NewUser(userId, "editor", "", testPasswordHash, []string{"ROLE_EDITOR"}), false, nil
        },
        "another account": func(runtimeInstance melodycontainercontract.Runtime, userId string) (*entity.User, bool, error) {
            return entity.NewUser("another-user", "editor", "", testPasswordHash, []string{"ROLE_EDITOR"}), true, nil
        },
        "an account without a password hash": func(runtimeInstance melodycontainercontract.Runtime, userId string) (*entity.User, bool, error) {
            return entity.NewUser(userId, "editor", "", "", []string{"ROLE_EDITOR"}), true, nil
        },
        "an account without roles": func(runtimeInstance melodycontainercontract.Runtime, userId string) (*entity.User, bool, error) {
            return entity.NewUser(userId, "editor", "", testPasswordHash, nil), true, nil
        },
    } {
        t.Run(name, func(t *testing.T) {
            runtimeInstance, request := loginRequest(t)

            _, loginErr := NewSessionLoginHandler(lookup).Login(
                runtimeInstance,
                request,
                melodysecuritycontract.LoginInput{Token: melodysecurity.NewAuthenticatedToken("user-2", []string{"ROLE_EDITOR"}, nil)},
            )
            if nil == loginErr {
                t.Fatal("expected the login door to refuse an account that is not available")
            }

            if true == sessionOnRequest(request).Has(SessionKeySecurityUserId) {
                t.Fatal("an identity was written for an account that is not available")
            }
        })
    }
}

func registerLandingUrlGenerator(t *testing.T, containerInstance melodycontainercontract.Container) {
    t.Helper()

    router := melodyhttp.NewRouter()
    for name, pattern := range map[string]string{route.CataloguePageName: route.CataloguePagePattern, route.ProductsListPageName: route.ProductsListPagePattern} {
        router.Handle(pattern, func(melodycontainercontract.Runtime, nethttp.ResponseWriter, melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
            return nil, nil
        }, melodyhttp.RouteOptions{Name: name, Methods: []string{"GET"}})
    }

    registerUrlGeneratorOver(containerInstance, router)
}

func registerUrlGeneratorOver(containerInstance melodycontainercontract.Container, router *melodyhttp.Router) {
    melodycontainer.MustRegister[melodyhttpcontract.UrlGenerator](containerInstance, melodyhttp.ServiceUrlGenerator, func(resolver melodycontainercontract.Resolver) (melodyhttpcontract.UrlGenerator, error) {
        return melodyhttp.NewUrlGenerator(router.RouteRegistry(), melodyhttp.UrlGeneratorConfig{}), nil
    }, melodycontainer.RegisterOptions{})
}

func TestSessionLoginHandlerReadsTheAccountThroughTheRuntimeItWasHanded(t *testing.T) {
    managerStorage := melodysession.NewInMemoryStorage(melodysession.InMemoryStorageConfig{})
    manager := melodysession.NewManager(managerStorage, melodysession.ManagerConfig{Ttl: bound.Of(time.Hour)})

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    melodycontainer.MustRegister[melodysessioncontract.Storage](containerInstance, melodysession.ServiceSessionStorage, func(resolver melodycontainercontract.Resolver) (melodysessioncontract.Storage, error) {
        return managerStorage, nil
    }, melodycontainer.RegisterOptions{})
    melodycontainer.MustRegister[melodysessioncontract.Manager](containerInstance, melodysession.ServiceSessionManager, func(resolver melodycontainercontract.Resolver) (melodysessioncontract.Manager, error) {
        return manager, nil
    }, melodycontainer.RegisterOptions{})

    registerAdmissionClock(t, containerInstance)
    registerLandingUrlGenerator(t, containerInstance)

    handedRuntime := melodyruntime.NewRequest(context.Background(), containerInstance.NewScope())
    otherRuntime := melodyruntime.NewRequest(context.Background(), containerInstance.NewScope())
    request := melodyhttp.NewRequest(httptest.NewRequest(nethttp.MethodPost, "/login", nil), otherRuntime, melodyhttp.RequestConfig{})
    _ = melodyhttp.SetRequestSession(request, mustSession(manager.NewSession(exampleTestRuntime())))

    var lookupRuntimes []melodycontainercontract.Runtime
    lookup := func(runtimeInstance melodycontainercontract.Runtime, userId string) (*entity.User, bool, error) {
        lookupRuntimes = append(lookupRuntimes, runtimeInstance)

        return currentAccountLookup(runtimeInstance, userId)
    }
    _, loginErr := NewSessionLoginHandler(lookup).Login(
        handedRuntime,
        request,
        melodysecuritycontract.LoginInput{Token: melodysecurity.NewAuthenticatedToken("user-1", []string{"ROLE_USER"}, nil)},
    )
    if nil != loginErr {
        t.Fatalf("the login door failed: %v", loginErr)
    }

    if 1 != len(lookupRuntimes) || handedRuntime != lookupRuntimes[0] {
        t.Fatalf("expected the account read through the handed runtime, got %v", lookupRuntimes)
    }
}

type rememberMeEnvironmentSource struct {
    values map[string]string
}

func (instance *rememberMeEnvironmentSource) Load(ctx context.Context) (map[string]string, error) {
    return instance.values, nil
}

func rememberMeLoginRequest(t *testing.T, manager *melodysession.Manager, arrivedSession melodysessioncontract.Session, rememberMe bool) (melodycontainercontract.Runtime, melodyhttpcontract.Request) {
    t.Helper()

    source := &rememberMeEnvironmentSource{values: map[string]string{
        melodyconfig.EnvironmentNameKey:   melodyconfig.EnvironmentDevelopment,
        melodyconfig.HttpSessionMaxTtlKey: "720h",
    }}

    environment, environmentErr := melodyconfig.NewEnvironment(context.Background(), source)
    if nil != environmentErr {
        t.Fatalf("new environment: %v", environmentErr)
    }

    configuration, configurationErr := melodyconfig.NewConfiguration(environment, t.TempDir(), melodyconfig.ConfigurationConfig{})
    if nil != configurationErr {
        t.Fatalf("new configuration: %v", configurationErr)
    }

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    melodycontainer.MustRegister[melodyconfigcontract.Configuration](containerInstance, melodyconfig.ServiceConfig, func(resolver melodycontainercontract.Resolver) (melodyconfigcontract.Configuration, error) {
        return configuration, nil
    }, melodycontainer.RegisterOptions{})
    melodycontainer.MustRegister[melodysessioncontract.Manager](containerInstance, melodysession.ServiceSessionManager, func(resolver melodycontainercontract.Resolver) (melodysessioncontract.Manager, error) {
        return manager, nil
    }, melodycontainer.RegisterOptions{})

    registerAdmissionClock(t, containerInstance)
    registerLandingUrlGenerator(t, containerInstance)

    runtimeInstance := melodyruntime.NewRequest(context.Background(), containerInstance.NewScope())
    request := melodyhttp.NewRequest(httptest.NewRequest(nethttp.MethodPost, "/login", nil), runtimeInstance, melodyhttp.RequestConfig{})
    request.Attributes().Set(RequestAttributeLoginRememberMe, rememberMe)
    _ = melodyhttp.SetRequestSession(request, arrivedSession)

    return runtimeInstance, request
}

func TestSessionLoginHandlerARememberedSignInTakesTheMaximumAndAPlainOneOverItTheManagersTtl(t *testing.T) {
    manager := melodysession.NewManager(melodysession.NewInMemoryStorage(melodysession.InMemoryStorageConfig{}), melodysession.ManagerConfig{Ttl: bound.Of(time.Hour), MaxSessionTtl: bound.Of(720 * time.Hour)})
    browserSession := mustSession(manager.NewSession(exampleTestRuntime()))

    runtimeInstance, request := rememberMeLoginRequest(t, manager, browserSession, true)
    if _, loginErr := NewSessionLoginHandler(currentAccountLookup).Login(runtimeInstance, request, melodysecuritycontract.LoginInput{Token: melodysecurity.NewAuthenticatedToken("user-1", []string{"ROLE_USER"}, nil)}); nil != loginErr {
        t.Fatalf("the remembered login failed: %v", loginErr)
    }

    if value, _ := browserSession.(*melodysession.Session).Ttl().Value(); 720*time.Hour != value {
        t.Fatalf("expected the remembered sign-in under the 720h maximum, got %s", browserSession.(*melodysession.Session).Ttl())
    }

    runtimeInstance, request = rememberMeLoginRequest(t, manager, browserSession, false)
    if _, loginErr := NewSessionLoginHandler(currentAccountLookup).Login(runtimeInstance, request, melodysecuritycontract.LoginInput{Token: melodysecurity.NewAuthenticatedToken("user-1", []string{"ROLE_USER"}, nil)}); nil != loginErr {
        t.Fatalf("the plain login failed: %v", loginErr)
    }

    if false == browserSession.(*melodysession.Session).Ttl().IsAbsent() {
        t.Fatalf("expected a plain sign-in over a remembered session back on the manager's ttl, got %s", browserSession.(*melodysession.Session).Ttl())
    }
}

func TestSessionLoginHandlerFailsWhenTheLandingPageCannotBeGenerated(t *testing.T) {
    managerStorage := melodysession.NewInMemoryStorage(melodysession.InMemoryStorageConfig{})
    manager := melodysession.NewManager(managerStorage, melodysession.ManagerConfig{Ttl: bound.Of(time.Hour)})

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    melodycontainer.MustRegister[melodysessioncontract.Storage](containerInstance, melodysession.ServiceSessionStorage, func(resolver melodycontainercontract.Resolver) (melodysessioncontract.Storage, error) {
        return managerStorage, nil
    }, melodycontainer.RegisterOptions{})

    registerErr := melodycontainer.Register[melodysessioncontract.Manager](
        containerInstance,
        melodysession.ServiceSessionManager,
        func(resolver melodycontainercontract.Resolver) (melodysessioncontract.Manager, error) {
            return manager, nil
        },
        melodycontainer.RegisterOptions{},
    )
    if nil != registerErr {
        t.Fatalf("register session manager: %v", registerErr)
    }

    registerAdmissionClock(t, containerInstance)
    registerUrlGeneratorOver(containerInstance, melodyhttp.NewRouter())

    runtimeInstance := melodyruntime.NewRequest(context.Background(), containerInstance.NewScope())

    request := melodyhttp.NewRequest(httptest.NewRequest(nethttp.MethodPost, "/login", nil), runtimeInstance, melodyhttp.RequestConfig{})

    _ = melodyhttp.SetRequestSession(request, mustSession(manager.NewSession(exampleTestRuntime())))

    result, loginErr := NewSessionLoginHandler(currentAccountLookup).Login(
        runtimeInstance,
        request,
        melodysecuritycontract.LoginInput{Token: melodysecurity.NewAuthenticatedToken("user-1", []string{"ROLE_USER"}, nil)},
    )
    if nil == loginErr || nil != result {
        t.Fatalf("expected the sign-in to fail without a landing route, got %+v, %v", result, loginErr)
    }
}
