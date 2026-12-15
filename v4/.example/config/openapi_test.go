package config

import (
    "context"
    nethttp "net/http"
    "reflect"
    "regexp"
    "strings"
    "testing"
    "time"

    melodyawss3 "github.com/precision-soft/melody/integrations/aws/s3/v4"
    handlerevent "github.com/precision-soft/melody/v4/.example/handler/event"
    handlerproduct "github.com/precision-soft/melody/v4/.example/handler/product"
    "github.com/precision-soft/melody/v4/.example/route"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodyopenapi "github.com/precision-soft/melody/v4/openapi"
)

func TestOpenApiDocument_CarriesTheApplicationVersion(t *testing.T) {
    info := (&Module{applicationVersion: "9.9.9"}).openApiDocumentInfo()

    if "9.9.9" != info.Version || "Melody Example API" != info.Title {
        t.Fatalf("expected the document versioned with the application, got %+v", info)
    }
}

func openApiDocumentOverTheRegisteredRoutes(t *testing.T) (*melodyopenapi.Document, *melodyhttp.Router, *Module) {
    t.Helper()

    moduleInstance := moduleWithEnvironment(t, map[string]string{})
    moduleInstance.trustedProxyResolver = newTrustedProxyResolver("", time.Now)
    moduleInstance.catalogueWired = true
    moduleInstance.eventStreamSlots = handlerevent.NewStreamSlots(1)

    client, clientErr := melodyawss3.NewClient("127.0.0.1:9", melodyawss3.Config{AccessKey: "test", SecretKey: "test", Region: "us-east-1", Insecure: true})
    if nil != clientErr {
        t.Fatalf("client: %v", clientErr)
    }
    moduleInstance.storageClient = client
    moduleInstance.storageBucket = "melody-test"

    router := melodyhttp.NewRouter()
    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    t.Cleanup(func() { _ = containerInstance.CloseWithContext(context.Background()) })
    moduleInstance.RegisterHttpRoutes(&routeKernel{router: router, container: containerInstance})

    /* the opentelemetry and websocket modules contribute these two routes in the application */
    for name, pattern := range map[string]string{MetricsRouteName: metricsPath, route.WebsocketName: route.WebsocketPattern} {
        router.Handle(pattern, func(melodycontainercontract.Runtime, nethttp.ResponseWriter, melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
            return nil, nil
        }, melodyhttp.RouteOptions{Name: name, Methods: []string{"GET"}})
    }

    moduleInstance.buildOpenApi()

    if verifyErr := melodyopenapi.VerifyDescriptors(router.RouteDefinitions(), moduleInstance.openApiRegistry); nil != verifyErr {
        t.Fatalf("expected the descriptors to pass the boot's check, got %v", verifyErr)
    }

    document, generateErr := melodyopenapi.Generate(melodyopenapi.GenerateOptions{Info: moduleInstance.openApiDocumentInfo(), RouteDefinitions: router.RouteDefinitions(), Registry: moduleInstance.openApiRegistry})
    if nil != generateErr {
        t.Fatalf("expected the document generated, got %v", generateErr)
    }

    return document, router, moduleInstance
}

func operationsOf(pathItem melodyopenapi.PathItem) map[string]*melodyopenapi.Operation {
    operations := map[string]*melodyopenapi.Operation{}
    for method, operation := range map[string]*melodyopenapi.Operation{"get": pathItem.Get, "post": pathItem.Post, "put": pathItem.Put, "delete": pathItem.Delete} {
        if nil != operation {
            operations[method] = operation
        }
    }

    return operations
}

func componentOf(t *testing.T, document *melodyopenapi.Document, schema *melodyopenapi.Schema) *melodyopenapi.Schema {
    t.Helper()

    if nil == schema || false == strings.HasPrefix(schema.Reference, "#/components/schemas/") {
        t.Fatalf("expected a component reference, got %+v", schema)
    }

    component := document.Components.Schemas[strings.TrimPrefix(schema.Reference, "#/components/schemas/")]
    if nil == component {
        t.Fatalf("expected the component %s", schema.Reference)
    }

    return component
}

func TestOpenApiDocument_DescribesEveryRegisteredDoor(t *testing.T) {
    _, router, moduleInstance := openApiDocumentOverTheRegisteredRoutes(t)

    for _, definition := range router.RouteDefinitions() {
        if _, described := moduleInstance.openApiRegistry.Get(definition.Name()); false == described {
            t.Errorf("expected %s (%s) to be described", definition.Name(), definition.Pattern())
        }
    }
}

func TestOpenApiDocument_DescribesEveryJsonAnswerInTheEnvelopeTheDoorsWrite(t *testing.T) {
    document, _, _ := openApiDocumentOverTheRegisteredRoutes(t)

    bareDoorOperationIds := map[string]bool{
        route.AccessTokenIssueName:        true,
        route.AccessTokenRevokeDeviceName: true,
        route.AccessTokenRevokeUserName:   true,
        route.PlatformCheckName:           true,
    }

    for path, pathItem := range document.Paths {
        for _, operation := range operationsOf(pathItem) {
            if true == bareDoorOperationIds[operation.OperationId] {
                continue
            }

            for status, response := range operation.Responses {
                if "default" == status {
                    continue
                }

                component := componentOf(t, document, response.Content["application/json"].Schema)
                for _, property := range []string{"success", "payload", "errors"} {
                    if nil == component.Properties[property] {
                        t.Errorf("expected %s %s %s described in the envelope, missing %s, got %v", path, operation.OperationId, status, property, component.Properties)
                    }
                }
            }
        }
    }

    created := document.Paths["/categories/api/create"].Post.Responses["201"]
    payload := componentOf(t, document, created.Content["application/json"].Schema).Properties["payload"]
    if nil == componentOf(t, document, payload).Properties["name"] {
        t.Fatalf("expected the created category inside the envelope's payload, got %+v", payload)
    }
}

func TestOpenApiDocument_DescribesTheRefusalsOfEveryApiDoor(t *testing.T) {
    document, _, _ := openApiDocumentOverTheRegisteredRoutes(t)

    for path, pathItem := range document.Paths {
        if false == strings.Contains(path, "/api/") {
            continue
        }

        for _, operation := range operationsOf(pathItem) {
            if _, held := operation.Responses["401"]; false == held {
                t.Errorf("expected %s %s to describe its 401", path, operation.OperationId)
            }

            if _, held := operation.Responses["403"]; false == held {
                t.Errorf("expected %s %s to describe its 403", path, operation.OperationId)
            }
        }
    }

    deletion := document.Paths["/categories/api/delete/{id}"].Delete
    if _, held := deletion.Responses["409"]; false == held {
        t.Fatalf("expected the category delete to describe its 409, got %v", deletion.Responses)
    }
}

func TestOpenApiDocument_DescribesTheSecuritySchemesAndTheCsrfTokenOnEveryWrite(t *testing.T) {
    document, _, _ := openApiDocumentOverTheRegisteredRoutes(t)

    schemes := document.Components.SecuritySchemes
    for _, schemeName := range []string{OpenApiSecuritySession, OpenApiSecurityCsrf, OpenApiSecurityJwt, OpenApiSecurityDevice, OpenApiSecurityInternal} {
        if nil == schemes[schemeName] {
            t.Fatalf("expected the security scheme %s, got %v", schemeName, schemes)
        }
    }

    if "X-CSRF-Token" != schemes[OpenApiSecurityCsrf].Name || "header" != schemes[OpenApiSecurityCsrf].In {
        t.Fatalf("unexpected csrf scheme %+v", schemes[OpenApiSecurityCsrf])
    }

    for path, pathItem := range document.Paths {
        for method, operation := range operationsOf(pathItem) {
            if "get" == method || strings.HasPrefix(path, route.InternalPrefix) {
                continue
            }

            if 1 != len(operation.Security) || nil == operation.Security[0][OpenApiSecurityCsrf] || nil == operation.Security[0][OpenApiSecuritySession] {
                t.Errorf("expected the write %s %s to require the session and the csrf token, got %v", method, path, operation.Security)
            }

            /* the csrf check answers 403, so every write guarded by it names that refusal */
            if _, held := operation.Responses["403"]; false == held {
                t.Errorf("expected the write %s %s to describe the 403 its csrf check answers", method, path)
            }
        }
    }
}

func TestOpenApiDocument_NamesEveryRequestTypeUniquely(t *testing.T) {
    document, _, _ := openApiDocumentOverTheRegisteredRoutes(t)

    numberedName := regexp.MustCompile(`[A-Za-z]\d+$`)
    for componentName := range document.Components.Schemas {
        if true == numberedName.MatchString(componentName) {
            t.Errorf("expected no component renumbered by registration order, got %s", componentName)
        }
    }

    for _, componentName := range []string{"CreateProductRequest", "UpdateProductRequest", "CreateCategoryRequest", "UpdateCategoryRequest", "CreateCurrencyRequest", "UpdateCurrencyRequest", "CreateUserRequest", "UpdateUserRequest"} {
        if nil == document.Components.Schemas[componentName] {
            t.Errorf("expected the component %s", componentName)
        }
    }
}

func TestOpenApiRegistry_DescribesThePictureUploadAsAMultipartBodyWithItsPicturePart(t *testing.T) {
    module := &Module{applicationVersion: "9.9.9"}
    module.buildOpenApi()

    descriptor, exists := module.openApiRegistry.Get(route.ProductsApiPictureUploadName)
    if false == exists || nil == descriptor.RequestBody || nil != descriptor.RequestType || true != descriptor.RequestBody.Required {
        t.Fatalf("expected the upload described by a required body and no request type, got %+v", descriptor)
    }

    multipart, held := descriptor.RequestBody.Content["multipart/form-data"]
    if false == held || 1 != len(descriptor.RequestBody.Content) || nil == multipart.Schema {
        t.Fatalf("expected a multipart/form-data body alone, got %v", descriptor.RequestBody.Content)
    }

    picture := multipart.Schema.Properties[handlerproduct.PictureFormField]
    if nil == picture || "binary" != picture.Format || false == reflect.DeepEqual([]string{handlerproduct.PictureFormField}, multipart.Schema.Required) {
        t.Fatalf("expected the required binary part %s, got %+v", handlerproduct.PictureFormField, multipart.Schema)
    }
}

func TestOpenApiRegistry_LeavesTheDoorsOfAnUnwiredCatalogueUndescribed(t *testing.T) {
    module := &Module{applicationVersion: "9.9.9"}
    module.buildOpenApi()

    for _, routeName := range []string{route.TwoFactorEnrollName, route.TwoFactorPageName, route.OutboxRelayName} {
        if _, described := module.openApiRegistry.Get(routeName); true == described {
            t.Fatalf("expected %s undescribed while the catalogue is not wired", routeName)
        }
    }
}

func TestOpenApiRegistry_DescribesTheMetricsAndWebsocketDoorsUnderTheirSecurity(t *testing.T) {
    for _, testCase := range []struct {
        name     string
        token    string
        security string
    }{
        {name: "metrics token configured", token: "a-scraper-token-long-enough-to-pass-0001", security: OpenApiSecurityMetrics},
        {name: "metrics public", token: ""},
    } {
        t.Run(testCase.name, func(t *testing.T) {
            moduleInstance := moduleWithEnvironment(t, map[string]string{})
            moduleInstance.metricsToken = testCase.token
            moduleInstance.buildOpenApi()

            metrics, described := moduleInstance.openApiRegistry.Get(MetricsRouteName)
            if false == described {
                t.Fatalf("expected %s described", MetricsRouteName)
            }

            if "" == testCase.security && 0 != len(metrics.Security) {
                t.Fatalf("expected a public exposition described without security, got %v", metrics.Security)
            }

            if "" != testCase.security && (1 != len(metrics.Security) || nil == metrics.Security[0][testCase.security]) {
                t.Fatalf("expected the exposition to require %s, got %v", testCase.security, metrics.Security)
            }

            websocket, described := moduleInstance.openApiRegistry.Get(route.WebsocketName)
            if false == described || 1 != len(websocket.Security) || nil == websocket.Security[0][OpenApiSecuritySession] {
                t.Fatalf("expected the websocket to require the session, got %+v", websocket)
            }
        })
    }
}

func TestRegisterHttpRoutes_TheOpenApiDocumentIsZonedInternalAsItsAdminRuleSays(t *testing.T) {
    _, router, _ := openApiDocumentOverTheRegisteredRoutes(t)

    for _, definition := range router.RouteDefinitions() {
        if route.OpenApiName != definition.Name() {
            continue
        }

        if melodyhttp.RouteZoneInternal != definition.Attributes()[melodyhttp.RouteAttributeZone] {
            t.Fatalf("expected %s zoned %s, got %v", route.OpenApiName, melodyhttp.RouteZoneInternal, definition.Attributes())
        }

        return
    }

    t.Fatalf("expected the %s route registered", route.OpenApiName)
}
