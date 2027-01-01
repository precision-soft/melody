package http

import (
    "errors"
    "fmt"
    nethttp "net/http"
    "net/http/httptest"
    "reflect"
    "strings"
    "sync"
    "testing"

    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal/routeseam"
    "github.com/precision-soft/melody/v4/internal/testhelper"
)

func TestRouter_HandleAndServeHttp_HappyPath(t *testing.T) {
    router := NewRouter()

    router.Handle(
        "/hello",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            return TextResponse(200, "ok"), nil
        },
        RouteOptions{Methods: []string{nethttp.MethodGet}},
    )

    handler := NewKernel(router, KernelConfig{}).ServeHttp(newHttpTestContainer())

    request := httptest.NewRequest(nethttp.MethodGet, "/hello", nil)
    recorder := httptest.NewRecorder()

    handler.ServeHTTP(recorder, request)

    if 200 != recorder.Code {
        t.Fatalf("unexpected status")
    }
    if "ok" != recorder.Body.String() {
        t.Fatalf("unexpected body")
    }
}

func TestRouter_MethodNotAllowed(t *testing.T) {
    router := NewRouter()

    router.Handle(
        "/hello",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            return TextResponse(200, "ok"), nil
        },
        RouteOptions{Methods: []string{nethttp.MethodGet}},
    )

    handler := NewKernel(router, KernelConfig{}).ServeHttp(newHttpTestContainer())

    request := httptest.NewRequest(nethttp.MethodPost, "/hello", nil)
    recorder := httptest.NewRecorder()

    handler.ServeHTTP(recorder, request)

    if 405 != recorder.Code {
        t.Fatalf("unexpected status")
    }
}

func TestRouter_NotFound(t *testing.T) {
    router := NewRouter()

    handler := NewKernel(router, KernelConfig{}).ServeHttp(newHttpTestContainer())

    request := httptest.NewRequest(nethttp.MethodGet, "/missing", nil)
    recorder := httptest.NewRecorder()

    handler.ServeHTTP(recorder, request)

    if 404 != recorder.Code {
        t.Fatalf("unexpected status")
    }
}

func TestRouter_PanicConvertedTo500(t *testing.T) {
    router := NewRouter()

    router.Handle(
        "/panic",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            exception.Panic(exception.NewError("boom", nil, nil))
            return nil, nil
        },
        RouteOptions{Methods: []string{nethttp.MethodGet}},
    )

    handler := NewKernel(router, KernelConfig{}).ServeHttp(newHttpTestContainer())

    request := httptest.NewRequest(nethttp.MethodGet, "/panic", nil)
    recorder := httptest.NewRecorder()

    handler.ServeHTTP(recorder, request)

    if 500 != recorder.Code {
        t.Fatalf("unexpected status")
    }
}

func TestRouter_HandlerErrorConvertedTo500(t *testing.T) {
    router := NewRouter()

    router.Handle(
        "/err",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            return nil, errors.New("handler error")
        },
        RouteOptions{Methods: []string{nethttp.MethodGet}},
    )

    handler := NewKernel(router, KernelConfig{}).ServeHttp(newHttpTestContainer())

    request := httptest.NewRequest(nethttp.MethodGet, "/err", nil)
    recorder := httptest.NewRecorder()

    handler.ServeHTTP(recorder, request)

    if 500 != recorder.Code {
        t.Fatalf("unexpected status")
    }
}

func TestRouter_ParameterExtraction(t *testing.T) {
    router := NewRouter()

    router.Handle(
        "/user/:id",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            value, exists := request.Parameter("id")
            if false == exists {
                return TextResponse(500, "missing id"), nil
            }

            return TextResponse(200, value), nil
        },
        RouteOptions{Methods: []string{nethttp.MethodGet}},
    )

    handler := NewKernel(router, KernelConfig{}).ServeHttp(newHttpTestContainer())

    request := httptest.NewRequest(nethttp.MethodGet, "/user/123", nil)
    recorder := httptest.NewRecorder()

    handler.ServeHTTP(recorder, request)

    if 200 != recorder.Code {
        t.Fatalf("unexpected status")
    }
    if "123" != recorder.Body.String() {
        t.Fatalf("unexpected body")
    }
}

func TestRouter_RequirementWithAlternationMatchesTheWholeSegment(t *testing.T) {
    router := NewRouter()

    router.Handle(
        "/shop/:locale/list",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            return TextResponse(200, "ok"), nil
        },
        RouteOptions{
            Name:         "shop.list",
            Methods:      []string{nethttp.MethodGet},
            Requirements: map[string]string{"locale": "en|de|fr"},
        },
    )

    handler := NewKernel(router, KernelConfig{}).ServeHttp(newHttpTestContainer())

    accepted := []string{"en", "de", "fr"}
    for _, locale := range accepted {
        recorder := httptest.NewRecorder()
        handler.ServeHTTP(recorder, httptest.NewRequest(nethttp.MethodGet, "/shop/"+locale+"/list", nil))

        if 200 != recorder.Code {
            t.Fatalf("expected the whitelisted locale %q to route, got %d", locale, recorder.Code)
        }
    }

    rejected := []string{"aden", "frfr", "xxde", "enen", "en..%2fetc%2fpasswd"}
    for _, locale := range rejected {
        recorder := httptest.NewRecorder()
        handler.ServeHTTP(recorder, httptest.NewRequest(nethttp.MethodGet, "/shop/"+locale+"/list", nil))

        if 200 == recorder.Code {
            t.Fatalf("expected the non-whitelisted locale %q to be refused, but it routed", locale)
        }
    }
}

func TestRouter_RequirementIsEnforcedOnCatchAllWildcard(t *testing.T) {
    router := NewRouter()

    router.Handle(
        "/files/*path",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            return TextResponse(200, "ok"), nil
        },
        RouteOptions{
            Name:         "files.serve",
            Methods:      []string{nethttp.MethodGet},
            Requirements: map[string]string{"path": `[a-z0-9/]+`},
        },
    )

    handler := NewKernel(router, KernelConfig{}).ServeHttp(newHttpTestContainer())

    recorder := httptest.NewRecorder()
    handler.ServeHTTP(recorder, httptest.NewRequest(nethttp.MethodGet, "/files/a/b/c", nil))
    if 200 != recorder.Code {
        t.Fatalf("expected a conforming catch-all value to route, got %d", recorder.Code)
    }

    rejected := httptest.NewRecorder()
    handler.ServeHTTP(rejected, httptest.NewRequest(nethttp.MethodGet, "/files/A..%2fetc", nil))
    if 200 == rejected.Code {
        t.Fatal("expected a catch-all value violating the requirement to be refused")
    }
}

func TestRouter_Match_WhitespacePaddedRequestPathDoesNotAliasTheRoute(t *testing.T) {
    router := NewRouter()

    router.Handle(
        "/admin",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            return TextResponse(200, "admin"), nil
        },
        RouteOptions{Methods: []string{nethttp.MethodGet}},
    )

    for _, requestPath := range []string{"/admin ", "/admin\t", "/admin\n", "/admin\u00a0", " /admin"} {
        if _, matched := router.Match(nethttp.MethodGet, requestPath, "", ""); true == matched {
            t.Fatalf("expected the padded path %q not to match the route", requestPath)
        }
    }

    if _, matched := router.Match(nethttp.MethodGet, "/admin", "", ""); false == matched {
        t.Fatalf("expected the exact path to match the route")
    }
}

func TestRouter_Match_EmptySegmentDoesNotSatisfyNamedParameter(t *testing.T) {
    router := NewRouter()

    router.Handle(
        "/users/:id/profile",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            return TextResponse(200, "profile"), nil
        },
        RouteOptions{Methods: []string{nethttp.MethodGet}},
    )

    if _, matched := router.Match(nethttp.MethodGet, "/users//profile", "", ""); true == matched {
        t.Fatalf("expected an empty identifier segment not to match")
    }

    routeMatch, matched := router.Match(nethttp.MethodGet, "/users/7/profile", "", "")
    if false == matched {
        t.Fatalf("expected a supplied identifier to match")
    }

    if "7" != routeMatch.Parameters["id"] {
        t.Fatalf("expected the identifier to be bound, got %q", routeMatch.Parameters["id"])
    }
}

func TestRouter_AddRoute_RejectsOptionalSegmentBeforeAnotherSegment(t *testing.T) {
    for _, pattern := range []string{"/blog/:locale?/posts", "/:locale?/blog", "/blog/:locale?/:page?"} {
        router := NewRouter()

        assertPanicWithExceptionMessage(
            t,
            func() {
                router.Handle(
                    pattern,
                    func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
                        return TextResponse(200, "blog"), nil
                    },
                    RouteOptions{Methods: []string{nethttp.MethodGet}},
                )
            },
            "optional route parameter must be the last pattern segment unless it has a default",
        )
    }
}

func TestRouter_AddRoute_AcceptsANonTrailingOptionalSegmentThatHasADefault(t *testing.T) {
    routeRegistry := NewRouteRegistry()
    router := NewRouterWithRouteRegistry(routeRegistry)

    router.Handle(
        "/:locale?/list/:page",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            return TextResponse(200, "list"), nil
        },
        RouteOptions{
            Name:    "list",
            Methods: []string{nethttp.MethodGet},
            Defaults: map[string]string{
                "locale": "en",
            },
        },
    )

    urlGenerator := NewUrlGenerator(routeRegistry, UrlGeneratorConfig{})

    generatedPath, generateErr := urlGenerator.GeneratePath("list", httpcontract.PathOptions{Parameters: map[string]string{"page": "2"}})
    if nil != generateErr {
        t.Fatalf("unexpected generate error: %v", generateErr)
    }
    if "/en/list/2" != generatedPath {
        t.Fatalf("expected the default to be substituted, got %q", generatedPath)
    }

    if _, matched := router.Match(nethttp.MethodGet, generatedPath, "", ""); false == matched {
        t.Fatalf("expected the generated path %q to match the route it came from", generatedPath)
    }
}

func TestRouter_AddRoute_AcceptsOptionalSegmentAtTheTail(t *testing.T) {
    router := NewRouter()

    router.Handle(
        "/blog/posts/:locale?",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            return TextResponse(200, "blog"), nil
        },
        RouteOptions{Methods: []string{nethttp.MethodGet}},
    )

    for _, requestPath := range []string{"/blog/posts", "/blog/posts/en"} {
        if _, matched := router.Match(nethttp.MethodGet, requestPath, "", ""); false == matched {
            t.Fatalf("expected %q to match a route with a trailing optional segment", requestPath)
        }
    }
}

func TestRouter_AddRoute_NonTrailingOptionalWithADefaultSurvivesASuppliedEmptyValue(t *testing.T) {
    routeRegistry := NewRouteRegistry()
    router := NewRouterWithRouteRegistry(routeRegistry)

    router.Handle(
        "/:locale?/list/:page",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            return TextResponse(200, "list"), nil
        },
        RouteOptions{
            Name:    "list",
            Methods: []string{nethttp.MethodGet},
            Defaults: map[string]string{
                "locale": "en",
            },
        },
    )

    urlGenerator := NewUrlGenerator(routeRegistry, UrlGeneratorConfig{})

    generatedPath, generateErr := urlGenerator.GeneratePath("list", httpcontract.PathOptions{Parameters: map[string]string{
        "locale": "",
        "page":   "2",
    }})
    if nil != generateErr {
        t.Fatalf("unexpected generate error: %v", generateErr)
    }

    if "/en/list/2" != generatedPath {
        t.Fatalf("expected the default to fill in for the supplied empty value, got %q", generatedPath)
    }

    routeMatch, matched := router.Match(nethttp.MethodGet, generatedPath, "", "")
    if false == matched {
        t.Fatalf("expected the generated path %q to match the route it came from", generatedPath)
    }

    if "en" != routeMatch.Parameters["locale"] {
        t.Fatalf("expected the locale to be bound to the default, got %q", routeMatch.Parameters["locale"])
    }

    if "2" != routeMatch.Parameters["page"] {
        t.Fatalf("expected the page to be bound, got %q", routeMatch.Parameters["page"])
    }
}

func TestRouter_AddRoute_NonTrailingOptionalWithAGroupSuppliedDefaultSurvivesASuppliedEmptyValue(t *testing.T) {
    routeRegistry := NewRouteRegistry()
    router := NewRouterWithRouteRegistry(routeRegistry)

    group := router.Group(
        GroupConfig{
            PathPrefix: "/shop",
            Defaults: map[string]string{
                "locale": "en",
            },
        },
    )

    group.Handle(
        "/:locale?/list/:page",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            return TextResponse(200, "list"), nil
        },
        RouteOptions{Name: "shop.list", Methods: []string{nethttp.MethodGet}},
    )

    urlGenerator := NewUrlGenerator(routeRegistry, UrlGeneratorConfig{})

    for _, parameters := range []map[string]string{
        {"page": "2"},
        {"locale": "", "page": "2"},
    } {
        generatedPath, generateErr := urlGenerator.GeneratePath("shop.list", httpcontract.PathOptions{Parameters: parameters})
        if nil != generateErr {
            t.Fatalf("unexpected generate error: %v", generateErr)
        }

        if "/shop/en/list/2" != generatedPath {
            t.Fatalf("expected the group default to be substituted, got %q", generatedPath)
        }

        if _, matched := router.Match(nethttp.MethodGet, generatedPath, "", ""); false == matched {
            t.Fatalf("expected the generated path %q to match the route it came from", generatedPath)
        }
    }
}

func TestRouter_AddRoute_RejectsANonTrailingOptionalWhoseDefaultIsEmpty(t *testing.T) {
    router := NewRouter()

    assertPanicWithExceptionMessage(
        t,
        func() {
            router.Handle(
                "/:locale?/list/:page",
                func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
                    return TextResponse(200, "list"), nil
                },
                RouteOptions{
                    Name:    "list",
                    Methods: []string{nethttp.MethodGet},
                    Defaults: map[string]string{
                        "locale": "",
                    },
                },
            )
        },
        "optional route parameter must be the last pattern segment unless it has a default",
    )
}
func TestRouter_AddRoute_ServesATrailingOptionalReachedThroughTheRoot(t *testing.T) {
    routeRegistry := NewRouteRegistry()
    router := NewRouterWithRouteRegistry(routeRegistry)

    router.Handle(
        "/:page?",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            return TextResponse(200, "home"), nil
        },
        RouteOptions{
            Name:    "home",
            Methods: []string{nethttp.MethodGet},
        },
    )

    urlGenerator := NewUrlGenerator(routeRegistry, UrlGeneratorConfig{})

    generatedPath, generateErr := urlGenerator.GeneratePath("home", httpcontract.PathOptions{})
    if nil != generateErr {
        t.Fatalf("unexpected generate error: %v", generateErr)
    }

    if "/" != generatedPath {
        t.Fatalf("expected the omitted optional to generate the root path, got %q", generatedPath)
    }

    matchResult, matched := router.Match(nethttp.MethodGet, generatedPath, "", "")
    if false == matched {
        t.Fatalf("expected the generated path %q to match the route it came from", generatedPath)
    }

    if _, bound := matchResult.Parameters["page"]; true == bound {
        t.Fatalf("expected the omitted optional to stay unbound, got %v", matchResult.Parameters)
    }
}

func TestRouter_Handle_RefusesAMethodOrASchemeNoRequestCarries(t *testing.T) {
    for name, testCase := range map[string]struct {
        options RouteOptions
        message string
    }{
        "empty method":       {options: RouteOptions{Methods: []string{""}}, message: "route method must be one http method token"},
        "two methods in one": {options: RouteOptions{Methods: []string{"GET, POST"}}, message: "route method must be one http method token"},
        "empty scheme":       {options: RouteOptions{Schemes: []string{""}}, message: "route scheme must be http or https"},
        "foreign scheme":     {options: RouteOptions{Schemes: []string{"ftp"}}, message: "route scheme must be http or https"},
        "host as a url":      {options: RouteOptions{Host: "https://api.example.com"}, message: "route host must be a host name, with a port or without"},
        "wildcard host":      {options: RouteOptions{Host: "*.example.com"}, message: "route host must be a host name, with a port or without"},
        "two hosts in one":   {options: RouteOptions{Host: "a.example.com b.example.com"}, message: "route host must be a host name, with a port or without"},
    } {
        t.Run(name, func(t *testing.T) {
            testhelper.AssertPanicsWithError(t, func() {
                NewRouter().Handle("/items", routeRegistryTestHandler(), testCase.options)
            }, testCase.message)
        })
    }

    NewRouter().Handle("/items", routeRegistryTestHandler(), RouteOptions{Methods: []string{" get ", "PROPFIND"}, Schemes: []string{"HTTPS", "http"}})
    NewRouter().Handle("/items", routeRegistryTestHandler(), RouteOptions{Host: " Api.Example.com:8443 "})
    NewRouter().Handle("/items", routeRegistryTestHandler(), RouteOptions{Host: "[::1]:8443"})
}

func TestRouter_Handle_RefusesAnOptionalLocaleWithoutADefault(t *testing.T) {
    testhelper.AssertPanicsWithError(t, func() {
        NewRouter().Handle("/:_locale?", routeRegistryTestHandler(), RouteOptions{Locales: []string{"en", "ro"}})
    }, "route pattern makes _locale optional without a default, so the omitted form never matches")

    NewRouter().Handle("/:_locale?", routeRegistryTestHandler(), RouteOptions{Locales: []string{"en", "ro"}, Defaults: map[string]string{"_locale": "en"}})
}

func TestRouter_Handle_RefusesACatchAllBeforeTheLastSegment(t *testing.T) {
    testhelper.AssertPanicsWithError(t, func() {
        NewRouter().Handle("/files/*path.../edit", routeRegistryTestHandler(), RouteOptions{})
    }, "catch-all route parameter must be the last pattern segment")

    router := NewRouter()
    router.Handle("/files/*name/edit", routeRegistryTestHandler(), RouteOptions{})
    router.Handle("/files/*path...", routeRegistryTestHandler(), RouteOptions{})
}

func TestRouter_Handle_RefusesAnUnusableRequirement(t *testing.T) {
    for name, testCase := range map[string]struct {
        requirements map[string]string
        message      string
    }{
        "empty name":        {requirements: map[string]string{"": "[0-9]+"}, message: "route requirement parameter name may not be empty"},
        "empty pattern":     {requirements: map[string]string{"id": ""}, message: "route requirement pattern may not be empty"},
        "escapes the group": {requirements: map[string]string{"id": "a)|(b"}, message: "route requirement regex is invalid"},
        "no such parameter": {requirements: map[string]string{"slug": "[a-z]+"}, message: "route requirement names a parameter the pattern does not carry"},
    } {
        t.Run(name, func(t *testing.T) {
            testhelper.AssertPanicsWithError(t, func() {
                NewRouter().Handle("/items/:id", routeRegistryTestHandler(), RouteOptions{Requirements: testCase.requirements})
            }, testCase.message)
        })
    }

    NewRouter().Handle("/items/:id/*rest...", routeRegistryTestHandler(), RouteOptions{Requirements: map[string]string{"id": "[0-9]+", "rest": ".*"}})
}

func TestRouter_Handle_RefusesAnEmptyDefaultOrAttributeKey(t *testing.T) {
    testhelper.AssertPanicsWithError(t, func() {
        NewRouter().Handle("/items/:id", routeRegistryTestHandler(), RouteOptions{Defaults: map[string]string{"": "1"}})
    }, "route default key may not be empty")

    testhelper.AssertPanicsWithError(t, func() {
        NewRouter().Handle("/items/:id", routeRegistryTestHandler(), RouteOptions{Attributes: map[string]any{"": "value"}})
    }, "route attribute key may not be empty")
}

func TestRouter_Handle_RefusesAZoneAttributeThatIsNotAString(t *testing.T) {
    testhelper.AssertPanicsWithError(t, func() {
        NewRouter().Handle(
            "/typo",
            routeRegistryTestHandler(),
            RouteOptions{Name: "typo", Methods: []string{nethttp.MethodGet}, Attributes: map[string]any{RouteAttributeExpose: true, RouteAttributeZone: 1}},
        )
    }, "route zone attribute must be a string")
}

func TestRouter_AllowHeaderRespectsMethodPolicy(t *testing.T) {
    newGetOnlyKernel := func() *Kernel {
        router := NewRouter()
        router.Handle(
            "/hello",
            func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
                return TextResponse(200, "ok"), nil
            },
            RouteOptions{Methods: []string{nethttp.MethodGet}},
        )

        return NewKernel(router, KernelConfig{})
    }

    allowFor := func(kernel *Kernel) string {
        handler := kernel.ServeHttp(newHttpTestContainer())
        request := httptest.NewRequest(nethttp.MethodPost, "/hello", nil)
        recorder := httptest.NewRecorder()
        handler.ServeHTTP(recorder, request)

        if 405 != recorder.Code {
            t.Fatalf("expected 405, got %d", recorder.Code)
        }

        return recorder.Header().Get("Allow")
    }

    defaultAllow := allowFor(newGetOnlyKernel())
    if false == strings.Contains(defaultAllow, nethttp.MethodOptions) || false == strings.Contains(defaultAllow, nethttp.MethodHead) {
        t.Fatalf("default policy Allow must advertise OPTIONS and HEAD, got %q", defaultAllow)
    }

    restricted := newGetOnlyKernel()
    restricted.policies.methodPolicy.AutomaticOptionsDisabled = true
    restricted.policies.methodPolicy.HeadFallbackDisabled = true
    restrictedAllow := allowFor(restricted)

    if true == strings.Contains(restrictedAllow, nethttp.MethodOptions) {
        t.Fatalf("Allow must not advertise OPTIONS when AutomaticOptionsDisabled is set, got %q", restrictedAllow)
    }
    if true == strings.Contains(restrictedAllow, nethttp.MethodHead) {
        t.Fatalf("Allow must not advertise HEAD when HeadFallbackDisabled is set, got %q", restrictedAllow)
    }
    if false == strings.Contains(restrictedAllow, nethttp.MethodGet) {
        t.Fatalf("Allow must still advertise the real GET method, got %q", restrictedAllow)
    }
}

func TestControllerHandler_RegistersTheControllerUnderItsMethod(t *testing.T) {
    router := NewRouter()

    router.Handle(
        "/articles",
        ControllerHandler(func(request httpcontract.Request) (httpcontract.Response, error) {
            return TextResponse(nethttp.StatusOK, "from the controller"), nil
        }),
        RouteOptions{Methods: []string{nethttp.MethodGet}},
    )

    handler := NewKernel(router, KernelConfig{}).ServeHttp(newHttpTestContainer())

    recorder := httptest.NewRecorder()
    handler.ServeHTTP(recorder, httptest.NewRequest(nethttp.MethodGet, "/articles", nil))

    if nethttp.StatusOK != recorder.Code {
        t.Fatalf("expected the controller to answer, got: %d", recorder.Code)
    }

    if "from the controller" != recorder.Body.String() {
        t.Fatalf("unexpected body: %q", recorder.Body.String())
    }

    otherMethodRecorder := httptest.NewRecorder()
    handler.ServeHTTP(otherMethodRecorder, httptest.NewRequest(nethttp.MethodPost, "/articles", nil))

    if nethttp.StatusOK == otherMethodRecorder.Code {
        t.Fatalf("expected the controller to be bound to its method alone")
    }
}

func TestControllerHandler_ANamedRouteServesTheControllerUnderTheNameTheGeneratorResolves(t *testing.T) {
    router := NewRouter()

    router.Handle(
        "/articles/:id",
        ControllerHandler(func(request httpcontract.Request) (httpcontract.Response, error) {
            identifier, _ := request.Parameter("id")

            return TextResponse(nethttp.StatusOK, identifier), nil
        }),
        RouteOptions{Name: "article.show", Methods: []string{nethttp.MethodGet}},
    )

    definition, found := router.RouteDefinition("article.show")
    if false == found {
        t.Fatalf("expected the named controller route to be registered under its name")
    }

    if "/articles/:id" != definition.Pattern() {
        t.Fatalf("unexpected pattern: %q", definition.Pattern())
    }

    handler := NewKernel(router, KernelConfig{}).ServeHttp(newHttpTestContainer())

    recorder := httptest.NewRecorder()
    handler.ServeHTTP(recorder, httptest.NewRequest(nethttp.MethodGet, "/articles/42", nil))

    if "42" != recorder.Body.String() {
        t.Fatalf("expected the route parameter to reach the controller, got: %q", recorder.Body.String())
    }
}

func TestRouter_RouteRegistryIsTheOneItRegistersInto(t *testing.T) {
    routeRegistry := NewRouteRegistry()
    router := NewRouterWithRouteRegistry(routeRegistry)

    router.Handle("/articles", routeRegistryTestHandler(), RouteOptions{Name: "article.show", Methods: []string{nethttp.MethodGet}})

    if routeRegistry != router.RouteRegistry() {
        t.Fatalf("expected the router to report the registry it was built with")
    }

    if 1 != len(router.RouteRegistry().RouteDefinitions()) {
        t.Fatalf("expected the registration to be visible through the reported registry")
    }
}

func TestRouter_MatchHandsOutACopyOfTheRouteAttributes(t *testing.T) {
    router := NewRouter()
    router.Handle(
        "/aliased",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            return TextResponse(nethttp.StatusOK, "ok"), nil
        },
        RouteOptions{Methods: []string{nethttp.MethodGet}},
    )

    firstResult, matched := router.Match(nethttp.MethodGet, "/aliased", "", "http")
    if false == matched || nil == firstResult {
        t.Fatalf("expected a match")
    }

    firstMethods, ok := firstResult.RouteAttributes[RouteAttributeMethods].([]string)
    if false == ok || 0 == len(firstMethods) {
        t.Fatalf("expected the methods attribute")
    }

    firstMethods[0] = "HACKED"
    firstResult.RouteAttributes["injected"] = "yes"

    secondResult, _ := router.Match(nethttp.MethodGet, "/aliased", "", "http")

    secondMethods, ok := secondResult.RouteAttributes[RouteAttributeMethods].([]string)
    if false == ok || nethttp.MethodGet != secondMethods[0] {
        t.Fatalf("expected the registry slice to be untouched by the caller's mutation, got %v", secondMethods)
    }

    if _, exists := secondResult.RouteAttributes["injected"]; true == exists {
        t.Fatalf("expected the registry map to be untouched by the caller's mutation")
    }
}

func TestRouterRegistration_RefusesADuplicateParameterName(t *testing.T) {
    testhelper.AssertPanicsWithError(
        t,
        func() {
            NewRouter().Handle(
                "/orgs/:id/members/:id",
                func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
                    return nil, nil
                },
                RouteOptions{Methods: []string{nethttp.MethodGet}},
            )
        },
        "route parameter name is declared twice in one pattern",
    )
}

func TestRouterRegistration_RefusesAParameterDeclaredTwiceThroughAnOptionalOrACatchAllSegment(t *testing.T) {
    handler := func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        return nil, nil
    }

    for _, pattern := range []string{"/a/:id/b/:id?", "/a/:path/*path..."} {
        testhelper.AssertPanicsWithError(
            t,
            func() {
                NewRouter().Handle(pattern, handler, RouteOptions{Methods: []string{nethttp.MethodGet}})
            },
            "route parameter name is declared twice in one pattern",
        )
    }

    for _, pattern := range []string{"/a/:id/b/:other?", "/a/:id/*rest..."} {
        NewRouter().Handle(pattern, handler, RouteOptions{Methods: []string{nethttp.MethodGet}})
    }
}

func TestRouterRegistration_RefusesAParameterWithNoName(t *testing.T) {
    testhelper.AssertPanicsWithError(
        t,
        func() {
            NewRouter().Handle(
                "/orgs/:",
                func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
                    return nil, nil
                },
                RouteOptions{Methods: []string{nethttp.MethodGet}},
            )
        },
        "route parameter must be named",
    )
}

func TestRouterRegistration_AcceptsAnUnnamedCatchAll(t *testing.T) {
    router := NewRouter()
    router.Handle(
        "/files/*...",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            return TextResponse(nethttp.StatusOK, "ok"), nil
        },
        RouteOptions{Methods: []string{nethttp.MethodGet}},
    )

    if _, matched := router.Match(nethttp.MethodGet, "/files/a/b", "", "http"); false == matched {
        t.Fatalf("expected the unnamed catch-all to match")
    }
}

func TestRouterRegistration_RefusesBraceParameterSyntax(t *testing.T) {
    router := NewRouter()

    testhelper.AssertPanicsWithError(t, func() {
        router.Handle("/users/{id}", routeRegistryTestHandler(), RouteOptions{Methods: []string{nethttp.MethodGet}})
    }, "route parameter must be written as :name, not {name}")
}

func TestRouterRegistration_AcceptsALiteralSegmentThatOnlyOpensABrace(t *testing.T) {
    router := NewRouter()

    router.Handle("/users/{id", routeRegistryTestHandler(), RouteOptions{Methods: []string{nethttp.MethodGet}})

    handler, _, _ := router.match(nethttp.MethodGet, "/users/{id", "", "https")
    if nil == handler {
        t.Fatalf("expected a segment that is not a brace pair to stay a literal segment")
    }
}

func TestRouterRegistration_RefusesLocalesWithoutALocaleParameter(t *testing.T) {
    router := NewRouter()

    testhelper.AssertPanicsWithError(t, func() {
        router.Handle(
            "/articles",
            routeRegistryTestHandler(),
            RouteOptions{Name: "article.list", Methods: []string{nethttp.MethodGet}, Locales: []string{"en", "de"}},
        )
    }, "route declares locales but neither its pattern nor its defaults supply _locale")
}

func TestRouterRegistration_RefusesADefaultLocaleOutsideItsLocales(t *testing.T) {
    for _, pattern := range []string{"/articles", "/articles/:_locale?"} {
        router := NewRouter()

        testhelper.AssertPanicsWithError(t, func() {
            router.Handle(
                pattern,
                routeRegistryTestHandler(),
                RouteOptions{Name: "article.list", Methods: []string{nethttp.MethodGet}, Defaults: map[string]string{RouteAttributeLocale: "fr"}, Locales: []string{"en", "de"}},
            )
        }, "route default _locale is not one of its locales, so it never matches")
    }
}

func TestRouterRegistration_AcceptsLocalesSuppliedByADefault(t *testing.T) {
    router := NewRouter()

    router.Handle(
        "/articles",
        routeRegistryTestHandler(),
        RouteOptions{
            Name:     "article.list",
            Methods:  []string{nethttp.MethodGet},
            Defaults: map[string]string{RouteAttributeLocale: "en"},
            Locales:  []string{"en", "de"},
        },
    )

    handler, parameters, _ := router.match(nethttp.MethodGet, "/articles", "", "https")
    if nil == handler {
        t.Fatalf("expected a route whose locale comes from a default to be reachable")
    }

    if "en" != parameters[RouteAttributeLocale] {
        t.Fatalf("expected the default locale to reach the handler, got %q", parameters[RouteAttributeLocale])
    }
}

func TestRouterRegistration_RefusesALocaleParameterWithNoLocaleList(t *testing.T) {
    router := NewRouter()

    testhelper.AssertPanicsWithError(t, func() {
        router.Handle("/:_locale/articles", routeRegistryTestHandler(), RouteOptions{Methods: []string{nethttp.MethodGet}})
    }, "route pattern carries _locale but declares no locales to validate it against")
}

func TestRouterRegistration_AnEmptyPatternRegistersTheRootRoute(t *testing.T) {
    router := NewRouter()

    router.Handle("", routeRegistryTestHandler(), RouteOptions{Methods: []string{nethttp.MethodGet}})

    handler, _, _ := router.match(nethttp.MethodGet, "/", "", "https")
    if nil == handler {
        t.Fatalf("expected an empty pattern to register the root route rather than an unreachable one")
    }
}

func TestRouterMatch_AnEmptyPathReachesTheRootRoute(t *testing.T) {
    router := NewRouter()

    router.Handle("/", routeRegistryTestHandler(), RouteOptions{Methods: []string{nethttp.MethodGet}})

    handler, _, _ := router.match(nethttp.MethodGet, "", "", "https")
    if nil == handler {
        t.Fatalf("expected an empty path to be read as the root")
    }
}

func TestRouterMatch_TheAsteriskFormIsNotPathRouted(t *testing.T) {
    router := NewRouter()

    router.Handle("/:anything", routeRegistryTestHandler(), RouteOptions{Methods: []string{nethttp.MethodOptions}})

    handler, parameters, _ := router.match(nethttp.MethodOptions, "*", "", "https")
    if nil != handler {
        t.Fatalf("expected the asterisk-form target not to be offered to a parameter route, bound %v", parameters)
    }
}

func TestRouterMatch_AnEncodedSlashNeitherSplitsASegmentNorBindsASingleSegmentParameter(t *testing.T) {
    router := NewRouter()

    router.Handle("/admin/users", routeRegistryTestHandler(), RouteOptions{Methods: []string{nethttp.MethodGet}})
    router.Handle("/:name", routeRegistryTestHandler(), RouteOptions{Methods: []string{nethttp.MethodGet}})
    router.Handle("/single/*segment/end", routeRegistryTestHandler(), RouteOptions{Methods: []string{nethttp.MethodGet}})
    router.Handle("/files/*path...", routeRegistryTestHandler(), RouteOptions{Methods: []string{nethttp.MethodGet}})

    for _, path := range []string{"/admin%2Fusers", "/..%2F..%2Fetc", "/single/a%2Fb/end"} {
        if handler, parameters, _ := router.match(nethttp.MethodGet, path, "", "https"); nil != handler {
            t.Fatalf("expected %s to match no route, bound %v", path, parameters)
        }
    }

    handler, parameters, _ := router.match(nethttp.MethodGet, "/files/a%2Fb", "", "https")
    if nil == handler || "a%2Fb" != parameters["path"] {
        t.Fatalf("expected the catch-all to keep the decoded separator, got %v", parameters)
    }
}

func TestRouterMatch_AnEncodedSegmentIsUnescapedForTheHandler(t *testing.T) {
    router := NewRouter()

    router.Handle("/article/:slug", routeRegistryTestHandler(), RouteOptions{Methods: []string{nethttp.MethodGet}})

    _, parameters, _ := router.match(nethttp.MethodGet, "/article/hello%20world", "", "https")
    if "hello world" != parameters["slug"] {
        t.Fatalf("expected the segment to be unescaped for the handler, got %q", parameters["slug"])
    }
}

func TestRouterAddRoute_ADeclinedDuplicateDoesNotEnterTheMatchingTree(t *testing.T) {
    router := NewRouter()

    handler := func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        return nil, nil
    }

    recordedCollisions := []string{}
    router.routeRegistry.InstallBootCollisionRecorder(routeseam.NewToken(), func(kind string, name string) {
        recordedCollisions = append(recordedCollisions, name)
    })

    router.Handle("/alpha", handler, RouteOptions{Methods: []string{nethttp.MethodGet}})
    router.Handle("/beta", handler, RouteOptions{Methods: []string{nethttp.MethodGet}})
    router.Handle("/alpha", handler, RouteOptions{Methods: []string{nethttp.MethodGet}})

    if 1 != len(recordedCollisions) {
        t.Fatalf("expected the duplicate to be recorded once, got %v", recordedCollisions)
    }

    registeredRoutes := router.routeRegistry.routesInternal()
    alphaNode := router.routeTreeRoot.staticChildren["alpha"]
    if nil == alphaNode {
        t.Fatal("expected a tree node for the alpha segment")
    }

    for _, registeredIndex := range alphaNode.routeIndices {
        if "/alpha" != registeredRoutes[registeredIndex].pattern {
            t.Fatalf("expected every entry of the alpha node to name /alpha, got %q at index %d", registeredRoutes[registeredIndex].pattern, registeredIndex)
        }
    }
}

func TestRouterAddRoute_SchemesAndHostAreTrimmedAndLowered(t *testing.T) {
    router := NewRouter()

    handler := func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        return nil, nil
    }

    recordedCollisions := []string{}
    router.routeRegistry.InstallBootCollisionRecorder(routeseam.NewToken(), func(kind string, name string) {
        recordedCollisions = append(recordedCollisions, name)
    })

    router.Handle("/alpha", handler, RouteOptions{Methods: []string{nethttp.MethodGet}, Host: " Example.COM ", Schemes: []string{" HTTPS"}})
    router.Handle("/alpha", handler, RouteOptions{Methods: []string{nethttp.MethodGet}, Host: "example.com", Schemes: []string{"https"}})

    if 1 != len(recordedCollisions) {
        t.Fatalf("expected the duplicate differing in case and spaces to be recorded, got %v", recordedCollisions)
    }

    matchResult, _ := router.Match(nethttp.MethodGet, "/alpha", "example.com", "https")
    if nil == matchResult {
        t.Fatal("expected a scheme written with a leading space to match")
    }

    definition := router.RouteDefinitions()[0]
    if "example.com" != definition.Host() || "https" != definition.Schemes()[0] {
        t.Fatalf("expected the host and the scheme stored normalized, got %q %v", definition.Host(), definition.Schemes())
    }
}

func TestRouter_CatchAllKeepsAnEncodedSeparatorInsideItsSegment(t *testing.T) {
    router := NewRouter()

    captured := make([]string, 0, 2)

    router.Handle(
        "/files/*path",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            pathValue, _ := request.Parameter("path")
            captured = append(captured, pathValue)

            return TextResponse(200, "ok"), nil
        },
        RouteOptions{
            Name:    "files.serve",
            Methods: []string{nethttp.MethodGet},
        },
    )

    handler := NewKernel(router, KernelConfig{}).ServeHttp(newHttpTestContainer())

    for _, target := range []string{"/files/a%2Fb/c", "/files/a/b/c"} {
        recorder := httptest.NewRecorder()
        handler.ServeHTTP(recorder, httptest.NewRequest(nethttp.MethodGet, target, nil))
        if 200 != recorder.Code {
            t.Fatalf("expected %q to route, got %d", target, recorder.Code)
        }
    }

    if 2 != len(captured) {
        t.Fatalf("expected both requests to reach the handler, got %d", len(captured))
    }

    if captured[0] == captured[1] {
        t.Fatalf("expected the encoded separator to keep the two targets apart, both bound %q", captured[0])
    }
}

func TestRouter_CatchAllKeepsALiteralEncodedSeparatorApartFromAnEncodedSeparator(t *testing.T) {
    router := NewRouter()

    captured := make([]string, 0, 2)

    router.Handle(
        "/files/*path",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            pathValue, _ := request.Parameter("path")
            captured = append(captured, pathValue)

            return TextResponse(200, "ok"), nil
        },
        RouteOptions{
            Name:    "files.serve",
            Methods: []string{nethttp.MethodGet},
        },
    )

    handler := NewKernel(router, KernelConfig{}).ServeHttp(newHttpTestContainer())

    for _, target := range []string{"/files/a%252Fb", "/files/a%2Fb"} {
        recorder := httptest.NewRecorder()
        handler.ServeHTTP(recorder, httptest.NewRequest(nethttp.MethodGet, target, nil))
        if 200 != recorder.Code {
            t.Fatalf("expected %q to route, got %d", target, recorder.Code)
        }
    }

    if 2 != len(captured) {
        t.Fatalf("expected both requests to reach the handler, got %d", len(captured))
    }

    if "a%252Fb" != captured[0] || "a%2Fb" != captured[1] {
        t.Fatalf("expected the literal a%%252Fb and the encoded separator a%%2Fb bound apart, got %q and %q", captured[0], captured[1])
    }

    generator := NewUrlGenerator(router.RouteRegistry(), UrlGeneratorConfig{})
    for index, target := range []string{"/files/a%252Fb", "/files/a%2Fb"} {
        generated, generateErr := generator.GeneratePath("files.serve", httpcontract.PathOptions{Parameters: map[string]string{"path": captured[index]}})
        if nil != generateErr || target != generated {
            t.Fatalf("expected the bound %q to generate %q, got %q (%v)", captured[index], target, generated, generateErr)
        }
    }
}

func TestRouter_RegistrationGuardReadsTheServingFlagRaisedByAnotherGoroutine(t *testing.T) {
    const readerCount = 8

    router := NewRouter()
    release := make(chan struct{})

    var ready sync.WaitGroup
    var done sync.WaitGroup

    ready.Add(readerCount)
    done.Add(readerCount)

    for index := 0; index < readerCount; index++ {
        go func() {
            defer done.Done()

            ready.Done()
            <-release

            for {
                refused := false

                func() {
                    defer func() {
                        if nil != recover() {
                            refused = true
                        }
                    }()

                    router.refuseRegistrationWhileServing("/late")
                }()

                if true == refused {
                    return
                }
            }
        }()
    }

    ready.Wait()
    close(release)
    router.freezeForServing()
    done.Wait()
}

func TestRouter_RefusesAReservedAttributeKeyAtRegistration(t *testing.T) {
    for _, key := range []string{RouteAttributeName, RouteAttributePattern, RouteAttributeMethods, RouteAttributeHost, RouteAttributeSchemes, RouteAttributeLocales, RouteAttributeLocale, requestAttributeSession, RequestAttributeScheme, "_anything"} {
        func() {
            defer func() {
                recoveredErr, isError := recover().(error)
                if false == isError || "route attribute key is reserved by the framework" != recoveredErr.Error() {
                    t.Fatalf("%s: expected the key refused, got %v", key, recoveredErr)
                }

                if key != exception.LogContext(recoveredErr, exception.LogContextOptions{})["key"] {
                    t.Fatalf("%s: expected the refusal to name the key, got %v", key, exception.LogContext(recoveredErr, exception.LogContextOptions{}))
                }
            }()

            NewRouter().Handle("/attributes", func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
                return nil, nil
            }, httpcontract.RouteOptions{Attributes: map[string]any{key: "value"}})
        }()
    }
}

func TestRouteHandler_DeclaresOneRegistrationDoor(t *testing.T) {
    routeHandlerType := reflect.TypeFor[httpcontract.RouteHandler]()
    if 1 != routeHandlerType.NumMethod() {
        t.Fatalf("expected one registration door, got %d methods", routeHandlerType.NumMethod())
    }

    method := routeHandlerType.Method(0)
    if "Handle" != method.Name || 3 != method.Type.NumIn() {
        t.Fatalf("expected Handle(pattern, handler, options), got %s %s", method.Name, method.Type)
    }

    if reflect.TypeFor[string]() != method.Type.In(0) || reflect.TypeFor[httpcontract.Handler]() != method.Type.In(1) || reflect.TypeFor[httpcontract.RouteOptions]() != method.Type.In(2) {
        t.Fatalf("expected Handle(string, Handler, RouteOptions), got %s", method.Type)
    }
}

func TestRouter_Protection_StoresACopyUnderTheReservedAttribute(t *testing.T) {
    router := NewRouter()
    options := RouteOptions{Methods: []string{nethttp.MethodPost}, Protection: RouteProtectionConfig{CsrfDisabled: true}}
    router.Handle("/upload", csrfProtectionTestHandler, options)

    options.Protection.CsrfDisabled = false

    matchResult, matched := router.Match(nethttp.MethodPost, "/upload", "", "http")
    if false == matched {
        t.Fatalf("expected a match")
    }

    protection, isProtection := matchResult.RouteAttributes[RouteAttributeProtection].(RouteProtectionConfig)
    if false == isProtection || false == protection.CsrfDisabled {
        t.Fatalf("expected the declared protection under %s, got %#v", RouteAttributeProtection, matchResult.RouteAttributes[RouteAttributeProtection])
    }
}

func TestRouter_Protection_ZeroProtection_WritesNoAttribute(t *testing.T) {
    router := NewRouter()
    router.Handle("/plain", csrfProtectionTestHandler, RouteOptions{Methods: []string{nethttp.MethodPost}})

    matchResult, _ := router.Match(nethttp.MethodPost, "/plain", "", "http")
    if _, exists := matchResult.RouteAttributes[RouteAttributeProtection]; true == exists {
        t.Fatalf("expected no protection attribute on a route that turns nothing off")
    }
}

func TestRouter_Protection_CsrfDisabledOnASafeOnlyRoute_Refused(t *testing.T) {
    defer func() {
        refusal, isError := recover().(*exception.Error)
        if false == isError || "route turns the csrf check off but serves only safe methods" != refusal.Error() || "RouteOptions.Protection.CsrfDisabled" != refusal.Context()["field"] {
            t.Fatalf("expected the safe-only refusal naming the field, got %v", refusal)
        }
    }()

    NewRouter().Handle("/read", csrfProtectionTestHandler, RouteOptions{Methods: []string{"get", nethttp.MethodHead}, Protection: RouteProtectionConfig{CsrfDisabled: true}})
}

func TestRouter_Protection_CsrfDisabledOnARouteOfEveryMethod_Admitted(t *testing.T) {
    router := NewRouter()
    router.Handle("/every", csrfProtectionTestHandler, RouteOptions{Protection: RouteProtectionConfig{CsrfDisabled: true}})
    router.Handle("/mixed", csrfProtectionTestHandler, RouteOptions{Methods: []string{nethttp.MethodGet, nethttp.MethodPost}, Protection: RouteProtectionConfig{CsrfDisabled: true}})

    if _, matched := router.Match(nethttp.MethodDelete, "/every", "", "http"); false == matched {
        t.Fatalf("expected the route of every method registered")
    }
}

func TestRouter_Protection_ReservedProtectionAttributeWrittenByHand_Refused(t *testing.T) {
    defer func() {
        refusal, isError := recover().(*exception.Error)
        if false == isError || "route attribute key is reserved by the framework" != refusal.Error() {
            t.Fatalf("expected the reserved-key refusal, got %v", refusal)
        }
    }()

    NewRouter().Handle("/forged", csrfProtectionTestHandler, RouteOptions{Attributes: map[string]any{RouteAttributeProtection: RouteProtectionConfig{CsrfDisabled: true}}})
}

func TestRouter_AnUnknownHmacCheckOrderIsRefused(t *testing.T) {
    defer func() {
        refusal, isError := recover().(*exception.Error)
        if false == isError || "unknown route hmac check order" != refusal.Error() || "RouteOptions.Protection.HmacCheckOrder" != refusal.Context()["field"] || "body-first" != refusal.Context()["value"] || "/internal" != refusal.Context()["pattern"] {
            t.Fatalf("expected the unknown order refused naming the field, the value and the pattern, got %v", refusal)
        }
    }()

    NewRouter().Handle("/internal", csrfProtectionTestHandler, RouteOptions{Protection: RouteProtectionConfig{HmacCheckOrder: "body-first"}})
}

func TestRouter_TheRetiredHmacAttributeIsRefusedNamingItsSuccessor(t *testing.T) {
    defer func() {
        refusal, isError := recover().(*exception.Error)
        if false == isError || "route attribute is retired: declare RouteOptions.Protection.HmacCheckOrder" != refusal.Error() || "security.hmac.verifyBodyBeforeNonce" != refusal.Context()["attribute"] || "/internal" != refusal.Context()["pattern"] {
            t.Fatalf("expected the retired attribute refused naming its successor, got %v", refusal)
        }
    }()

    NewRouter().Handle("/internal", csrfProtectionTestHandler, RouteOptions{Attributes: map[string]any{"security.hmac.verifyBodyBeforeNonce": true}})
}

func TestRouter_AnHmacCheckOrderTravelsInTheProtection(t *testing.T) {
    router := NewRouter()
    router.Handle("/inherited", csrfProtectionTestHandler, RouteOptions{Protection: RouteProtectionConfig{HmacCheckOrder: HmacCheckOrderInherited}})
    router.Handle("/nonce", csrfProtectionTestHandler, RouteOptions{Protection: RouteProtectionConfig{HmacCheckOrder: HmacCheckOrderNonceFirst}})
    router.Handle("/body", csrfProtectionTestHandler, RouteOptions{Protection: RouteProtectionConfig{HmacCheckOrder: HmacCheckOrderBodyFirst}})

    inherited, _ := router.Match(nethttp.MethodPost, "/inherited", "", "http")
    if _, carried := inherited.RouteAttributes[RouteAttributeProtection]; true == carried {
        t.Fatalf("expected an inherited order to write no protection attribute")
    }

    for path, expected := range map[string]HmacCheckOrder{"/nonce": HmacCheckOrderNonceFirst, "/body": HmacCheckOrderBodyFirst} {
        match, _ := router.Match(nethttp.MethodPost, path, "", "http")
        protection, _ := match.RouteAttributes[RouteAttributeProtection].(RouteProtectionConfig)
        if expected != protection.HmacCheckOrder {
            t.Fatalf("expected %s to carry %q, got %q", path, expected, protection.HmacCheckOrder)
        }
    }
}

func assertSecurityHeadersDisabledRefused(t *testing.T, names []string, expectedMessage string, expectedValue string) {
    t.Helper()

    defer func() {
        t.Helper()

        refusal, isError := recover().(*exception.Error)
        if false == isError || expectedMessage != refusal.Error() || "RouteOptions.Protection.SecurityHeadersDisabled" != refusal.Context()["field"] || "/page" != refusal.Context()["pattern"] || expectedValue != refusal.Context()["value"] {
            t.Fatalf("expected %q naming the field, the pattern and %q, got %v", expectedMessage, expectedValue, refusal)
        }
    }()

    NewRouter().Handle("/page", csrfProtectionTestHandler, RouteOptions{Protection: RouteProtectionConfig{SecurityHeadersDisabled: names}})
}

func TestRouter_Protection_UnknownSecurityHeader_Refused(t *testing.T) {
    assertSecurityHeadersDisabledRefused(t, []string{HeaderFrameOptions, "X-XSS-Protection"}, "route turns off a header the framework does not send", "X-XSS-Protection")
}

func TestRouter_Protection_SecurityHeaderNamedTwice_Refused(t *testing.T) {
    assertSecurityHeadersDisabledRefused(t, []string{HeaderFrameOptions, "x-frame-options"}, "route names a security header twice", "x-frame-options")
}

func TestRouter_Protection_SecurityHeadersDisabled_CopiedAtRegistration(t *testing.T) {
    router := NewRouter()
    names := []string{"content-security-policy", " x-frame-options "}
    router.Handle("/page", csrfProtectionTestHandler, RouteOptions{Protection: RouteProtectionConfig{SecurityHeadersDisabled: names}})

    names[0] = HeaderReferrerPolicy

    matchResult, matched := router.Match(nethttp.MethodGet, "/page", "", "http")
    if false == matched {
        t.Fatalf("expected a match")
    }

    protection, isProtection := matchResult.RouteAttributes[RouteAttributeProtection].(RouteProtectionConfig)
    if false == isProtection || false != protection.CsrfDisabled || 2 != len(protection.SecurityHeadersDisabled) || HeaderContentSecurityPolicy != protection.SecurityHeadersDisabled[0] || HeaderFrameOptions != protection.SecurityHeadersDisabled[1] {
        t.Fatalf("expected the route's own canonical copy under %s, got %#v", RouteAttributeProtection, matchResult.RouteAttributes[RouteAttributeProtection])
    }
}

func TestRouter_Protection_MaxBodyBytesUnlimited_Refused(t *testing.T) {
    assertPanicsNamingField(t, func() {
        NewRouter().Handle("/upload", csrfProtectionTestHandler, RouteOptions{Methods: []string{nethttp.MethodPost}, Protection: RouteProtectionConfig{MaxBodyBytes: bound.UnlimitedCount()}})
    }, "the limit does not admit unlimited", "RouteOptions.Protection.MaxBodyBytes")
}

func TestRouter_Protection_MaxBodyBytesBelowOne_RefusedNamingThePattern(t *testing.T) {
    defer func() {
        recoveredErr, _ := recover().(*exception.Error)
        if nil == recoveredErr || "RouteOptions.Protection.MaxBodyBytes" != recoveredErr.Context()["field"] || "/upload" != recoveredErr.Context()["pattern"] {
            t.Fatalf("expected the refusal naming the field and the pattern, got %v", recoveredErr)
        }
    }()

    NewRouter().Handle("/upload", csrfProtectionTestHandler, RouteOptions{Methods: []string{nethttp.MethodPost}, Protection: RouteProtectionConfig{MaxBodyBytes: bound.Of(0)}})
}

func TestRouter_Protection_MaxBodyBytes_CarriedUnderTheReservedAttribute(t *testing.T) {
    router := NewRouter()
    router.Handle("/upload", csrfProtectionTestHandler, RouteOptions{Methods: []string{nethttp.MethodPost}, Protection: RouteProtectionConfig{MaxBodyBytes: bound.Of(1)}})

    matchResult, _ := router.Match(nethttp.MethodPost, "/upload", "", "http")

    protection, _ := matchResult.RouteAttributes[RouteAttributeProtection].(RouteProtectionConfig)
    if routeCap, isSet := protection.MaxBodyBytes.Value(); false == isSet || 1 != routeCap {
        t.Fatalf("expected the cap under %s, got %#v", RouteAttributeProtection, matchResult.RouteAttributes[RouteAttributeProtection])
    }
}

type routerRequestTypeBody struct {
    Name string `json:"name"`
}

func TestRouter_RequestType_ReachesTheDefinition(t *testing.T) {
    router := NewRouter()
    router.Handle("/items", csrfProtectionTestHandler, RouteOptions{Name: "items", RequestType: reflect.TypeFor[routerRequestTypeBody]()})

    definition, exists := router.RouteDefinition("items")
    if false == exists || reflect.TypeFor[routerRequestTypeBody]() != definition.RequestType() {
        t.Fatalf("expected the declared request type on the definition, got %v", definition)
    }

    if reflect.TypeFor[routerRequestTypeBody]() != router.RouteDefinitions()[0].RequestType() {
        t.Fatalf("expected the declared request type in the listed definitions")
    }
}

func TestRouter_RequestType_Undeclared_Nil(t *testing.T) {
    router := NewRouter()
    router.Handle("/items", csrfProtectionTestHandler, RouteOptions{Name: "items"})

    definition, _ := router.RouteDefinition("items")
    if nil != definition.RequestType() {
        t.Fatalf("expected no request type, got %v", definition.RequestType())
    }
}

func TestRouter_ABoundCatchAllWhoseEncodedSeparatorsSurroundADotDotGeneratesItsPath(t *testing.T) {
    router := NewRouter()

    var captured string
    router.Handle(
        "/files/*path",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            captured, _ = request.Parameter("path")

            return TextResponse(200, "ok"), nil
        },
        RouteOptions{
            Name:    "files.serve",
            Methods: []string{nethttp.MethodGet},
        },
    )

    handler := NewKernel(router, KernelConfig{}).ServeHttp(newHttpTestContainer())

    recorder := httptest.NewRecorder()
    handler.ServeHTTP(recorder, httptest.NewRequest(nethttp.MethodGet, "/files/a%2F..%2Fb", nil))
    if 200 != recorder.Code {
        t.Fatalf("expected the kernel to serve an encoded separator around a dot-dot inside one segment, got %d", recorder.Code)
    }

    generator := NewUrlGenerator(router.RouteRegistry(), UrlGeneratorConfig{})
    generated, generateErr := generator.GeneratePath("files.serve", httpcontract.PathOptions{Parameters: map[string]string{"path": captured}})
    if nil != generateErr || "/files/a%2F..%2Fb" != generated {
        t.Fatalf("expected the bound %q to generate the path it was served on, got %q (%v)", captured, generated, generateErr)
    }

    if _, refusedErr := generator.GeneratePath("files.serve", httpcontract.PathOptions{Parameters: map[string]string{"path": "a/../b"}}); nil == refusedErr {
        t.Fatalf("expected a dot-dot segment of its own still refused")
    }
}

func TestRouter_APercentSignInAStaticSegmentIsServedAndGeneratedEscaped(t *testing.T) {
    routeRegistry := NewRouteRegistry()
    router := NewRouterWithRouteRegistry(routeRegistry)
    urlGenerator := NewUrlGenerator(routeRegistry, UrlGeneratorConfig{})

    router.Handle(
        "/sale/50%off",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            return EmptyResponse(200), nil
        },
        RouteOptions{Name: "sale", Methods: []string{nethttp.MethodGet}},
    )

    generatedPath, generateErr := urlGenerator.GeneratePath("sale", httpcontract.PathOptions{})
    if nil != generateErr || "/sale/50%25off" != generatedPath {
        t.Fatalf("expected /sale/50%%25off, got %q %v", generatedPath, generateErr)
    }

    recorder := httptest.NewRecorder()
    NewKernel(router, KernelConfig{}).ServeHttp(newHttpTestContainer()).ServeHTTP(recorder, httptest.NewRequest(nethttp.MethodGet, generatedPath, nil))
    if 200 != recorder.Code {
        t.Fatalf("expected the generated path served, got %d", recorder.Code)
    }
}

func TestRouter_Handle_RefusesAPatternWithASegmentNoServedPathCarries(t *testing.T) {
    handler := func(containercontract.Runtime, nethttp.ResponseWriter, httpcontract.Request) (httpcontract.Response, error) {
        return nil, nil
    }

    for _, pattern := range []string{"/api//users", "//users", "/a/./b", "/a/../b", "/a/..", "."} {
        testhelper.AssertPanicsWithError(t, func() { NewRouter().Handle(pattern, handler, httpcontract.RouteOptions{}) }, "route pattern holds an empty, \".\" or \"..\" segment, which no served request path carries")
    }

    for _, pattern := range []string{"", "/", "//", "/a/", "/a//", "/.well-known/x", "/a...b"} {
        NewRouter().Handle(pattern, handler, httpcontract.RouteOptions{})
    }
}

func TestRouter_Handle_RefusesAPercentEscapedStaticSegment(t *testing.T) {
    for _, pattern := range []string{"/a%20b", "/files/%2Fx", "/x/y%7e", "/x/%252F"} {
        func() {
            defer func() {
                recovered := recover()
                if nil == recovered || false == strings.Contains(fmt.Sprint(recovered), "must be written decoded") {
                    t.Fatalf("%s: expected the escaped static refused, got %v", pattern, recovered)
                }
            }()

            NewRouter().Handle(
                pattern,
                func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
                    return EmptyResponse(200), nil
                },
                RouteOptions{Methods: []string{nethttp.MethodGet}},
            )
        }()
    }
}
