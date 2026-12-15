package http

import (
    "io"
    nethttp "net/http"
    "reflect"
    "testing"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal/routeseam"
    "github.com/precision-soft/melody/v4/internal/testhelper"
)

func TestRouteRegistry_RefusesAnExactDispatchDuplicate(t *testing.T) {
    router := NewRouter()

    router.Handle("/health", routeRegistryTestHandler(), RouteOptions{Methods: []string{nethttp.MethodGet}})

    testhelper.AssertPanicsWithError(t, func() {
        router.Handle("/health", routeRegistryTestHandler(), RouteOptions{Methods: []string{nethttp.MethodGet}})
    }, "route already registered")
}

func TestRouteRegistry_RefusesADuplicateThatDiffersOnlyInTheCaseOfItsMethod(t *testing.T) {
    router := NewRouter()

    router.Handle("/cased", routeRegistryTestHandler(), RouteOptions{Methods: []string{"get"}})

    testhelper.AssertPanicsWithError(t, func() {
        router.Handle("/cased", routeRegistryTestHandler(), RouteOptions{Methods: []string{nethttp.MethodGet}})
    }, "route already registered")
}

func TestRouteRegistry_RefusesADuplicateThatDiffersOnlyInName(t *testing.T) {
    router := NewRouter()

    router.Handle("/named", routeRegistryTestHandler(), RouteOptions{Name: "first.name", Methods: []string{nethttp.MethodGet}})

    testhelper.AssertPanicsWithError(t, func() {
        router.Handle("/named", routeRegistryTestHandler(), RouteOptions{Name: "second.name", Methods: []string{nethttp.MethodGet}})
    }, "route already registered")
}

func TestRouteRegistry_ARecorderDefersTheDispatchDuplicateAndTheFirstRegistrationWins(t *testing.T) {
    registry := NewRouteRegistry()
    router := NewRouterWithRouteRegistry(registry)

    recorded := make([][2]string, 0, 1)
    registry.InstallBootCollisionRecorder(routeseam.NewToken(), func(kind string, name string) {
        recorded = append(recorded, [2]string{kind, name})
    })

    router.Handle("/health", routeRegistryTestHandler(), RouteOptions{Methods: []string{nethttp.MethodGet}})
    router.Handle("/health", routeRegistryTestHandler(), RouteOptions{Methods: []string{nethttp.MethodGet}})

    if 1 != len(recorded) {
        t.Fatalf("expected exactly one recorded collision, got %d", len(recorded))
    }

    if BootCollisionKindHttpRoute != recorded[0][0] {
        t.Fatalf("expected the dispatch-duplicate kind, got %q", recorded[0][0])
    }

    if "GET /health" != recorded[0][1] {
        t.Fatalf("expected the collision to carry the human spelling of the route, got %q", recorded[0][1])
    }

    if 1 != len(registry.RouteDefinitions()) {
        t.Fatalf("expected the first registration to win, got %d routes", len(registry.RouteDefinitions()))
    }

    registry.InstallBootCollisionRecorder(routeseam.NewToken(), nil)

    testhelper.AssertPanicsWithError(t, func() {
        router.Handle("/health", routeRegistryTestHandler(), RouteOptions{Methods: []string{nethttp.MethodGet}})
    }, "route already registered")
}

func TestRouteRegistry_ARecorderDefersTheNameDuplicateAndBothRoutesStayDispatchable(t *testing.T) {
    registry := NewRouteRegistry()
    router := NewRouterWithRouteRegistry(registry)

    recorded := make([][2]string, 0, 1)
    registry.InstallBootCollisionRecorder(routeseam.NewToken(), func(kind string, name string) {
        recorded = append(recorded, [2]string{kind, name})
    })

    router.Handle("/first", routeRegistryTestHandler(), RouteOptions{Name: "claimed.name", Methods: []string{nethttp.MethodGet}})
    router.Handle("/second", routeRegistryTestHandler(), RouteOptions{Name: "claimed.name", Methods: []string{nethttp.MethodGet}})

    if 1 != len(recorded) {
        t.Fatalf("expected exactly one recorded collision, got %d", len(recorded))
    }

    if BootCollisionKindHttpRouteName != recorded[0][0] {
        t.Fatalf("expected the name-duplicate kind, got %q", recorded[0][0])
    }

    if "claimed.name" != recorded[0][1] {
        t.Fatalf("expected the collision to carry the claimed name, got %q", recorded[0][1])
    }

    if 2 != len(registry.RouteDefinitions()) {
        t.Fatalf("expected both dispatch-distinct routes to stay registered, got %d", len(registry.RouteDefinitions()))
    }

    definition, exists := registry.RouteDefinition("claimed.name")
    if false == exists {
        t.Fatal("expected the claimed name to keep resolving")
    }

    if "/first" != definition.Pattern() {
        t.Fatalf("expected the name to keep pointing at the first claimant, got %q", definition.Pattern())
    }
}

func TestRouteRegistry_AcceptsTheSamePatternUnderAnotherMethod(t *testing.T) {
    registry := NewRouteRegistry()
    router := NewRouterWithRouteRegistry(registry)

    router.Handle("/health", routeRegistryTestHandler(), RouteOptions{Methods: []string{nethttp.MethodGet}})
    router.Handle("/health", routeRegistryTestHandler(), RouteOptions{Methods: []string{nethttp.MethodPost}})

    if 2 != len(registry.RouteDefinitions()) {
        t.Fatalf("expected both methods to stay registered, got %d routes", len(registry.RouteDefinitions()))
    }

    for _, method := range []string{nethttp.MethodGet, nethttp.MethodPost} {
        if _, matched := router.Match(method, "/health", "", ""); false == matched {
            t.Fatalf("expected %s /health to be reachable", method)
        }
    }

    if _, matched := router.Match(nethttp.MethodDelete, "/health", "", ""); true == matched {
        t.Fatalf("expected a method neither registration names to stay unmatched")
    }
}

func TestRouteRegistry_AcceptsTheSamePatternUnderAnotherHost(t *testing.T) {
    registry := NewRouteRegistry()
    router := NewRouterWithRouteRegistry(registry)

    router.Handle(
        "/health",
        routeRegistryTestHandler(),
        RouteOptions{Methods: []string{nethttp.MethodGet}, Host: "one.example.test"},
    )

    router.Handle(
        "/health",
        routeRegistryTestHandler(),
        RouteOptions{Methods: []string{nethttp.MethodGet}, Host: "two.example.test"},
    )

    if 2 != len(registry.RouteDefinitions()) {
        t.Fatalf("expected both hosts to stay registered, got %d routes", len(registry.RouteDefinitions()))
    }

    for _, host := range []string{"one.example.test", "two.example.test"} {
        if _, matched := router.Match(nethttp.MethodGet, "/health", host, ""); false == matched {
            t.Fatalf("expected /health on %s to be reachable", host)
        }
    }

    if _, matched := router.Match(nethttp.MethodGet, "/health", "three.example.test", ""); true == matched {
        t.Fatalf("expected a host neither registration names to stay unmatched")
    }
}

func TestRouteRegistry_AcceptsTheSamePatternUnderAnotherRequirement(t *testing.T) {
    registry := NewRouteRegistry()
    router := NewRouterWithRouteRegistry(registry)

    router.Handle(
        "/item/:id",
        routeRegistryTestHandler(),
        RouteOptions{Methods: []string{nethttp.MethodGet}, Requirements: map[string]string{"id": "[0-9]+"}},
    )

    router.Handle(
        "/item/:id",
        routeRegistryTestHandler(),
        RouteOptions{Methods: []string{nethttp.MethodGet}, Requirements: map[string]string{"id": "[a-z]+"}},
    )

    if 2 != len(registry.RouteDefinitions()) {
        t.Fatalf("expected both requirements to stay registered, got %d routes", len(registry.RouteDefinitions()))
    }

    for _, identifier := range []string{"7", "abc"} {
        routeMatch, matched := router.Match(nethttp.MethodGet, "/item/"+identifier, "", "")
        if false == matched {
            t.Fatalf("expected /item/%s to be reachable", identifier)
        }

        if identifier != routeMatch.Parameters["id"] {
            t.Fatalf("expected the identifier to be bound to %q, got %q", identifier, routeMatch.Parameters["id"])
        }
    }

    if _, matched := router.Match(nethttp.MethodGet, "/item/7a", "", ""); true == matched {
        t.Fatalf("expected a spelling neither requirement admits to stay unmatched")
    }
}

func TestRouteRegistry_AcceptsTheSamePatternUnderAnotherPriority(t *testing.T) {
    registry := NewRouteRegistry()
    router := NewRouterWithRouteRegistry(registry)

    router.Handle(
        "/ranked",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            return TextResponse(200, "declared-first"), nil
        },
        RouteOptions{Methods: []string{nethttp.MethodGet}},
    )

    router.Handle(
        "/ranked",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            return TextResponse(200, "higher-priority"), nil
        },
        RouteOptions{Methods: []string{nethttp.MethodGet}, Priority: 10},
    )

    if 2 != len(registry.RouteDefinitions()) {
        t.Fatalf("expected both priorities to stay registered, got %d routes", len(registry.RouteDefinitions()))
    }

    routeMatch, matched := router.Match(nethttp.MethodGet, "/ranked", "", "")
    if false == matched {
        t.Fatalf("expected /ranked to be reachable")
    }

    response, handlerErr := routeMatch.Handler(nil, nil, nil)
    if nil != handlerErr {
        t.Fatalf("unexpected handler error: %v", handlerErr)
    }

    body, readErr := io.ReadAll(response.BodyReader())
    if nil != readErr {
        t.Fatalf("read body: %v", readErr)
    }

    if "higher-priority" != string(body) {
        t.Fatalf("expected the higher priority route to answer, got %q", string(body))
    }
}

func TestDeclareRouteDefinition_IsPublishedAndNeverMatched(t *testing.T) {
    router := NewRouter()
    router.DeclareRouteDefinition("/login/check/", httpcontract.RouteOptions{Name: "door.login", Methods: []string{nethttp.MethodPost}, Attributes: ExposedRouteAttributes(RouteZonePublic)})

    definition, exists := router.RouteRegistry().RouteDefinition("door.login")
    if false == exists || "/login/check" != definition.Pattern() {
        t.Fatalf("expected the definition published, got %v", definition)
    }

    url, generateErr := NewUrlGenerator(router.RouteRegistry(), UrlGeneratorConfig{}).GeneratePath("door.login", httpcontract.PathOptions{})
    if nil != generateErr || "/login/check" != url {
        t.Fatalf("expected the door's url, got %q and %v", url, generateErr)
    }

    if 1 != len(BuildRouteManifest(router.RouteDefinitions()).Routes) {
        t.Fatalf("expected the exposed door in the manifest, got %+v", BuildRouteManifest(router.RouteDefinitions()))
    }

    matchResult, matched := router.Match(nethttp.MethodPost, "/login/check", "", "http")
    if true == matched || nil != matchResult.Handler {
        t.Fatal("expected no handler for a definition-only route")
    }

    if "door.login" != matchResult.RouteAttributes[RouteAttributeName] || true != matchResult.RouteAttributes[RouteAttributeDefinitionOnly] {
        t.Fatalf("expected the definition named on its method, got %+v", matchResult.RouteAttributes)
    }

    if _, declaresMethods := matchResult.RouteAttributes[RouteAttributeMethods]; true == declaresMethods {
        t.Fatal("expected no allowed methods, which the kernel would answer as a 405")
    }
}

func TestDeclareRouteDefinition_AnswersOnlyItsMethodAndItsSegments(t *testing.T) {
    router := NewRouter()
    router.DeclareRouteDefinition("/login/check", httpcontract.RouteOptions{Name: "door.login", Methods: []string{nethttp.MethodPost}})

    for _, testCase := range []struct {
        method string
        path   string
    }{
        {nethttp.MethodGet, "/login/check"},
        {nethttp.MethodPost, "/login%2Fcheck"},
        {nethttp.MethodPost, "/login%00check"},
        {nethttp.MethodPost, "/login"},
    } {
        matchResult, _ := router.Match(testCase.method, testCase.path, "", "http")
        if _, named := matchResult.RouteAttributes[RouteAttributeDefinitionOnly]; true == named {
            t.Fatalf("expected %s %s not to name the definition", testCase.method, testCase.path)
        }
    }

    matchResult, _ := router.Match(nethttp.MethodPost, "/login/check/", "", "http")
    if _, named := matchResult.RouteAttributes[RouteAttributeDefinitionOnly]; false == named {
        t.Fatal("expected the trailing slash to name the definition, as the router reads it")
    }
}

func TestDeclareRouteDefinition_RefusesAReservedAttributeAndADuplicateName(t *testing.T) {
    router := NewRouter()

    func() {
        defer func() {
            if nil == recover() {
                t.Fatal("expected the reserved attribute refused")
            }
        }()

        router.DeclareRouteDefinition("/door", httpcontract.RouteOptions{Name: "door", Attributes: map[string]any{"_private": true}})
    }()

    router.DeclareRouteDefinition("/door", httpcontract.RouteOptions{Name: "door", Methods: []string{nethttp.MethodPost}})

    func() {
        defer func() {
            if nil == recover() {
                t.Fatal("expected the duplicate name refused")
            }
        }()

        router.Handle("/elsewhere", routeRegistryTestHandler(), RouteOptions{Methods: []string{nethttp.MethodGet}})
        router.Handle("/other", routeRegistryTestHandler(), RouteOptions{Name: "door", Methods: []string{nethttp.MethodGet}})
    }()
}

func TestDeclareRouteDefinition_TwoOnOnePathAnswerTheirOwnMethodsAndCarryTheirAttributes(t *testing.T) {
    router := NewRouter()
    router.DeclareRouteDefinition("/auth", httpcontract.RouteOptions{Name: "door.in", Methods: []string{nethttp.MethodPost}, Attributes: map[string]any{"tenant": "private"}})
    router.DeclareRouteDefinition("/auth", httpcontract.RouteOptions{Name: "door.out", Methods: []string{nethttp.MethodDelete}})

    posted, _ := router.Match(nethttp.MethodPost, "/auth", "", "http")
    if "door.in" != posted.RouteAttributes[RouteAttributeName] || "private" != posted.RouteAttributes["tenant"] {
        t.Fatalf("expected the first definition with its attributes, got %+v", posted.RouteAttributes)
    }

    deleted, _ := router.Match(nethttp.MethodDelete, "/auth", "", "http")
    if "door.out" != deleted.RouteAttributes[RouteAttributeName] {
        t.Fatalf("expected the second definition, got %+v", deleted.RouteAttributes)
    }
}

func TestRoutesClaimingPath_AnswersEveryRouteThatMatchesWhateverItsMethodHostOrScheme(t *testing.T) {
    router := NewRouter()
    router.DeclareRouteDefinition("/login/check", httpcontract.RouteOptions{Name: "door.login", Methods: []string{nethttp.MethodPost}})
    router.Handle("/login/check/", routeRegistryTestHandler(), RouteOptions{Name: "literal", Methods: []string{nethttp.MethodGet}})
    router.Handle("/login/:step", routeRegistryTestHandler(), RouteOptions{Name: "parameter", Methods: []string{nethttp.MethodPut}})
    router.Handle("/*rest...", routeRegistryTestHandler(), httpcontract.RouteOptions{Name: "catchAll", Host: "other.example", Methods: []string{nethttp.MethodGet}})
    router.Handle("/login", routeRegistryTestHandler(), RouteOptions{Name: "elsewhere", Methods: []string{nethttp.MethodGet}})
    router.Handle("/login/:digits", routeRegistryTestHandler(), httpcontract.RouteOptions{Name: "constrained", Requirements: map[string]string{"digits": "[0-9]+"}})
    router.Handle("/:_locale/check", routeRegistryTestHandler(), httpcontract.RouteOptions{Name: "localized", Locales: []string{"en"}})

    names := map[string]bool{}
    for _, definition := range router.RoutesClaimingPath("/login/check") {
        names[definition.Name()] = true
    }

    if 3 != len(names) || false == names["literal"] || false == names["parameter"] || false == names["catchAll"] {
        t.Fatalf("expected the literal, the parameter and the catch-all, got %v", names)
    }
}

func TestRouteRegistry_TheCollisionRecorderIsInstalledThroughTheSeamOnly(t *testing.T) {
    registryType := reflect.TypeOf(NewRouteRegistry())

    for index := 0; index < registryType.NumMethod(); index++ {
        method := registryType.Method(index)
        if 2 == method.Type.NumIn() && reflect.Func == method.Type.In(1).Kind() {
            t.Errorf("RouteRegistry.%s takes only a func: the collision recorder is installed through the seam token", method.Name)
        }
    }

    installer, hasInstaller := registryType.MethodByName("InstallBootCollisionRecorder")
    if false == hasInstaller {
        t.Fatal("expected RouteRegistry.InstallBootCollisionRecorder")
    }

    if 3 != installer.Type.NumIn() || reflect.TypeOf(routeseam.Token{}) != installer.Type.In(1) {
        t.Fatalf("expected InstallBootCollisionRecorder to take the routeseam token first, got %s", installer.Type)
    }
}

func TestRouteRegistry_RefusesADuplicateThatDiffersOnlyInItsParameterNames(t *testing.T) {
    for name, patterns := range map[string][2]string{
        "parameter":           {"/users/:id", "/users/:name"},
        "optional parameter":  {"/users/:id?", "/users/:name?"},
        "catch-all":           {"/files/*path...", "/files/*rest..."},
        "trailing wildcard":   {"/files/*path", "/files/*rest..."},
        "wildcard in between": {"/files/*path/meta", "/files/*rest/meta"},
    } {
        router := NewRouter()
        router.Handle(patterns[0], routeRegistryTestHandler(), RouteOptions{Methods: []string{nethttp.MethodGet}})

        testhelper.AssertPanicsWithError(t, func() {
            router.Handle(patterns[1], routeRegistryTestHandler(), RouteOptions{Methods: []string{nethttp.MethodGet}})
        }, "route already registered")

        _ = name
    }

    router := NewRouter()
    router.Handle("/orders/:id", routeRegistryTestHandler(), RouteOptions{Methods: []string{nethttp.MethodGet}, Requirements: map[string]string{"id": `\d+`}})

    testhelper.AssertPanicsWithError(t, func() {
        router.Handle("/orders/:number", routeRegistryTestHandler(), RouteOptions{Methods: []string{nethttp.MethodGet}, Requirements: map[string]string{"number": `\d+`}})
    }, "route already registered")
}

func TestRouteRegistry_AdmitsRoutesWhoseParametersDifferInRequirementOrOptionality(t *testing.T) {
    router := NewRouter()

    router.Handle("/users/:id", routeRegistryTestHandler(), RouteOptions{Methods: []string{nethttp.MethodGet}, Requirements: map[string]string{"id": `\d+`}})
    router.Handle("/users/:name", routeRegistryTestHandler(), RouteOptions{Methods: []string{nethttp.MethodGet}, Requirements: map[string]string{"name": `[a-z]+`}})
    router.Handle("/users/:name?", routeRegistryTestHandler(), RouteOptions{Methods: []string{nethttp.MethodPost}})
    router.Handle("/users/:id/:name", routeRegistryTestHandler(), RouteOptions{Methods: []string{nethttp.MethodGet}, Requirements: map[string]string{"id": `\d+`}})
    router.Handle("/users/:id/:name", routeRegistryTestHandler(), RouteOptions{Methods: []string{nethttp.MethodPut}})
    router.Handle("/users/:first/:second", routeRegistryTestHandler(), RouteOptions{Methods: []string{nethttp.MethodGet}, Requirements: map[string]string{"second": `\d+`}})
    router.Handle("/items/:id", routeRegistryTestHandler(), RouteOptions{Methods: []string{nethttp.MethodGet}})
    router.Handle("/items/:id?", routeRegistryTestHandler(), RouteOptions{Methods: []string{nethttp.MethodGet}})
    router.Handle("/items/*rest", routeRegistryTestHandler(), RouteOptions{Methods: []string{nethttp.MethodGet}})
    router.Handle("/blobs/*key/meta", routeRegistryTestHandler(), RouteOptions{Methods: []string{nethttp.MethodGet}})
    router.Handle("/blobs/:key/meta", routeRegistryTestHandler(), RouteOptions{Methods: []string{nethttp.MethodGet}})
}
