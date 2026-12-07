package openapi

import (
    "encoding/json"
    "reflect"
    "strings"
    "testing"

    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal/openapiseam"
    "github.com/precision-soft/melody/v4/internal/testhelper"
)

func TestGenerate_PublishesTheDescribedSecuritySchemesAndEachOperationsRequirements(t *testing.T) {
    registry := NewRegistry().
        DescribeSecurityScheme("session", SecurityScheme{Type: SecuritySchemeTypeApiKey, Name: "MELODYSESSID", In: SecuritySchemeInCookie}).
        DescribeSecurityScheme("bearer", SecurityScheme{Type: SecuritySchemeTypeHttp, Scheme: "bearer", BearerFormat: "JWT"})
    registry.Describe("thing.read", Descriptor{Security: []SecurityRequirement{{"session": {}}, {"bearer": {"read"}}}})

    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "thing.read", pattern: "/thing/", methods: []string{"GET"}},
        fakeRoute{name: "thing.public", pattern: "/public/", methods: []string{"GET"}},
    }

    document := Generate(Info{Title: "Example", Version: "1.0.0"}, routes, registry)

    if nil == document.Components || 2 != len(document.Components.SecuritySchemes) {
        t.Fatalf("expected both schemes published, got %+v", document.Components)
    }

    if "cookie" != document.Components.SecuritySchemes["session"].In || "JWT" != document.Components.SecuritySchemes["bearer"].BearerFormat {
        t.Fatalf("unexpected schemes %+v %+v", document.Components.SecuritySchemes["session"], document.Components.SecuritySchemes["bearer"])
    }

    expected := []SecurityRequirement{{"session": {}}, {"bearer": {"read"}}}
    if false == reflect.DeepEqual(expected, document.Paths["/thing/"].Get.Security) {
        t.Fatalf("expected the operation's requirements, got %v", document.Paths["/thing/"].Get.Security)
    }

    if nil != document.Paths["/public/"].Get.Security {
        t.Fatalf("expected an undescribed operation to carry no requirement, got %v", document.Paths["/public/"].Get.Security)
    }

    body, marshalErr := json.Marshal(document)
    if nil != marshalErr {
        t.Fatalf("unexpected marshal error %v", marshalErr)
    }

    if false == strings.Contains(string(body), `"securitySchemes":{"bearer":{"type":"http","scheme":"bearer","bearerFormat":"JWT"}`) || false == strings.Contains(string(body), `"security":[{"session":[]},{"bearer":["read"]}]`) {
        t.Fatalf("unexpected document %s", body)
    }
}

func TestGenerate_TheOperationsOfOneRouteDoNotShareTheirSecurityRequirements(t *testing.T) {
    registry := NewRegistry().DescribeSecurityScheme("bearer", SecurityScheme{Type: SecuritySchemeTypeHttp, Scheme: "bearer"})
    registry.Describe("thing.handle", Descriptor{Security: []SecurityRequirement{{"bearer": {"read"}}}})

    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "thing.handle", pattern: "/thing/", methods: []string{"GET", "POST"}},
    }

    pathItem := Generate(Info{Title: "Example", Version: "1.0.0"}, routes, registry).Paths["/thing/"]
    pathItem.Get.Security[0]["bearer"][0] = "x"

    if "read" != pathItem.Post.Security[0]["bearer"][0] {
        t.Fatalf("expected the POST operation to keep its own requirements, got %v", pathItem.Post.Security)
    }
}

func TestVerifyDescriptors_RefusesARequirementNamingAnUndescribedScheme(t *testing.T) {
    registry := NewRegistry().DescribeSecurityScheme("session", SecurityScheme{Type: SecuritySchemeTypeApiKey, Name: "id", In: SecuritySchemeInCookie})
    registry.Describe("thing.read", Descriptor{Security: []SecurityRequirement{{"session": {}, "bearer": {}}}})

    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "thing.read", pattern: "/thing/", methods: []string{"GET"}},
    }

    verifyErr := VerifyDescriptors(routes, registry)
    if nil == verifyErr || false == strings.Contains(verifyErr.Error(), "names a security scheme the registry does not describe") {
        t.Fatalf("expected the undescribed scheme refused, got %v", verifyErr)
    }

    testhelper.AssertPanicsWithError(
        t,
        func() {
            Generate(Info{Title: "Example", Version: "1.0.0"}, routes, registry)
        },
        "an openapi descriptor names a security scheme the registry does not describe",
    )
}

func TestRegistry_DescribeSecuritySchemeIsRefusedUnderAnEmptyNameAndOnceServing(t *testing.T) {
    testhelper.AssertPanicsWithError(
        t,
        func() {
            NewRegistry().DescribeSecurityScheme("", SecurityScheme{Type: SecuritySchemeTypeHttp, Scheme: "bearer"})
        },
        "an openapi security scheme is described under an empty name",
    )

    registry := NewRegistry()
    registry.MarkServing(openapiseam.NewToken())

    testhelper.AssertPanicsWithError(
        t,
        func() {
            registry.DescribeSecurityScheme("bearer", SecurityScheme{Type: SecuritySchemeTypeHttp, Scheme: "bearer"})
        },
        "may not describe a security scheme after the application started serving",
    )

    if _, described := registry.SecurityScheme("bearer"); true == described {
        t.Fatal("expected the refused scheme to have written nothing")
    }
}

func TestRegistry_DescribeCopiesTheSecurityRequirements(t *testing.T) {
    requirements := []SecurityRequirement{{"bearer": {"read"}}}
    registry := NewRegistry().Describe("thing.read", Descriptor{Security: requirements})

    requirements[0]["bearer"][0] = "x"

    descriptor, _ := registry.Get("thing.read")
    if "read" != descriptor.Security[0]["bearer"][0] {
        t.Fatalf("expected the stored requirement detached from the caller's, got %v", descriptor.Security)
    }
}
