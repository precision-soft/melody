package openapi

import (
    "encoding/json"
    "reflect"
    "strings"
    "testing"

    "github.com/precision-soft/melody/v4/exception"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
)

type fakeRoute struct {
    name         string
    pattern      string
    methods      []string
    priority     int
    requestType  reflect.Type
    requirements map[string]string
}

func (instance fakeRoute) Name() string                    { return instance.name }
func (instance fakeRoute) Pattern() string                 { return instance.pattern }
func (instance fakeRoute) Methods() []string               { return instance.methods }
func (instance fakeRoute) Host() string                    { return "" }
func (instance fakeRoute) Schemes() []string               { return nil }
func (instance fakeRoute) Requirements() map[string]string { return instance.requirements }
func (instance fakeRoute) Defaults() map[string]string     { return nil }
func (instance fakeRoute) Locales() []string               { return nil }
func (instance fakeRoute) Priority() int                   { return instance.priority }
func (instance fakeRoute) Attributes() map[string]any      { return nil }
func (instance fakeRoute) RequestType() reflect.Type       { return instance.requestType }

func keysOf(paths map[string]PathItem) []string {
    keys := make([]string, 0, len(paths))
    for key := range paths {
        keys = append(keys, key)
    }
    return keys
}

func TestGenerate_MultiMethodRouteEmitsDistinctOperationsAndUniqueOperationIds(t *testing.T) {
    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "thing.handle", pattern: "/thing/", methods: []string{"GET", "POST"}},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, nil)

    pathItem, hasPath := document.Paths["/thing/"]
    if false == hasPath {
        t.Fatalf("expected the /thing/ path")
    }

    if nil == pathItem.Get || nil == pathItem.Post {
        t.Fatalf("expected both GET and POST operations")
    }

    if pathItem.Get == pathItem.Post {
        t.Fatalf("expected distinct operation instances per method")
    }

    if pathItem.Get.OperationId == pathItem.Post.OperationId {
        t.Fatalf("expected a unique operationId per method, got %q for both", pathItem.Get.OperationId)
    }

    if "thing.handle.get" != pathItem.Get.OperationId {
        t.Fatalf("unexpected GET operationId: %q", pathItem.Get.OperationId)
    }

    if "thing.handle.post" != pathItem.Post.OperationId {
        t.Fatalf("unexpected POST operationId: %q", pathItem.Post.OperationId)
    }
}

func TestGenerate_TheOperationsOfOneRouteDoNotShareTheirTags(t *testing.T) {
    registry := NewRegistry()
    registry.Describe("thing.handle", Descriptor{Tags: []string{"a"}})

    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "thing.handle", pattern: "/thing/", methods: []string{"GET", "POST"}},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, registry)
    pathItem := document.Paths["/thing/"]

    pathItem.Get.Tags[0] = "x"

    if "a" != pathItem.Post.Tags[0] {
        t.Fatalf("expected the POST operation to keep its own tags, got %v", pathItem.Post.Tags)
    }
}

func TestGenerate_TheOperationsOfOneRouteDoNotShareTheirPathParameters(t *testing.T) {
    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "thing.handle", pattern: "/thing/:id/", methods: []string{"GET", "POST"}},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, NewRegistry())
    pathItem := document.Paths["/thing/{id}/"]

    pathItem.Get.Parameters[0].Name = "x"
    pathItem.Get.Parameters[0].Schema.Type = "integer"

    if "id" != pathItem.Post.Parameters[0].Name || "string" != pathItem.Post.Parameters[0].Schema.Type {
        t.Fatalf("expected the POST operation to keep its own parameters, got %+v", pathItem.Post.Parameters[0])
    }
}

func TestGenerate_BuildsPathsParametersAndSchemas(t *testing.T) {
    registry := NewRegistry()
    registry.Describe("products.create", Descriptor{
        Summary:     "Create a product",
        Tags:        []string{"products"},
        RequestType: TypeOf[createProductRequest](),
        Responses:   []ResponseDescription{Response[productResponse](201)},
    })

    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "products.read", pattern: "/products/api/read/:id/", methods: []string{"GET"}},
        fakeRoute{name: "products.create", pattern: "/products/api/create/", methods: []string{"POST"}},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, registry)

    if "3.0.3" != document.OpenApi {
        t.Fatalf("unexpected openapi version: %s", document.OpenApi)
    }

    readPath, hasReadPath := document.Paths["/products/api/read/{id}/"]
    if false == hasReadPath {
        t.Fatalf("expected converted read path, paths: %v", keysOf(document.Paths))
    }

    if nil == readPath.Get || 1 != len(readPath.Get.Parameters) || "id" != readPath.Get.Parameters[0].Name {
        t.Fatalf("expected an id path parameter on the read operation")
    }

    createPath, hasCreatePath := document.Paths["/products/api/create/"]
    if false == hasCreatePath || nil == createPath.Post {
        t.Fatalf("expected a create POST operation")
    }

    if nil == createPath.Post.RequestBody {
        t.Fatalf("expected a request body on the create operation")
    }

    bodySchema := createPath.Post.RequestBody.Content["application/json"].Schema
    if nil == bodySchema || "#/components/schemas/createProductRequest" != bodySchema.Reference {
        t.Fatalf("expected the request body to reference the component schema, got: %+v", bodySchema)
    }

    if nil == document.Components {
        t.Fatalf("expected components to be populated")
    }

    schema := document.Components.Schemas["createProductRequest"]
    if nil == schema || nil == schema.Properties["name"] || "string" != schema.Properties["name"].Type {
        t.Fatalf("expected a string name property")
    }

    if nil == schema.Properties["name"].MinLength || 2 != *schema.Properties["name"].MinLength {
        t.Fatalf("expected minLength 2 on name")
    }

    if "email" != schema.Properties["email"].Format {
        t.Fatalf("expected email format on email property")
    }

    if false == containsString(schema.Required, "name") {
        t.Fatalf("expected name to be required, got: %v", schema.Required)
    }

    if _, hasResponse := createPath.Post.Responses["201"]; false == hasResponse {
        t.Fatalf("expected a 201 response")
    }
}

type embeddedAudit struct {
    CreatedBy string `json:"createdBy"`
}

type numericRequest struct {
    embeddedAudit
    Quantity int      `json:"quantity" validate:"min=1"`
    Discount *float64 `json:"discount,omitempty"`
    MinTotal float64  `json:"minTotal" validate:"greaterThan=0"`
}

func TestGenerate_NumericConstraintsEmbeddingAndNullability(t *testing.T) {
    registry := NewRegistry()
    registry.Describe("orders.create", Descriptor{
        RequestType: TypeOf[numericRequest](),
    })

    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "orders.create", pattern: "/orders/", methods: []string{"POST"}},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, registry)

    schema := document.Components.Schemas["numericRequest"]
    if nil == schema {
        t.Fatalf("expected the numericRequest component schema")
    }

    quantity := schema.Properties["quantity"]
    if nil == quantity || "integer" != quantity.Type || nil != quantity.MinLength ||
        nil == quantity.Minimum || 0 != *quantity.Minimum || nil == quantity.ExclusiveMinimum ||
        nil == quantity.Maximum || 0 != *quantity.Maximum || nil == quantity.ExclusiveMaximum {
        t.Fatalf("expected min=1 on an integer advertised as the empty exclusive window without a minLength, got: %+v", quantity)
    }
    if false == containsString(schema.Required, "quantity") {
        t.Fatalf("expected the reject-all quantity field listed required, got: %v", schema.Required)
    }

    minTotal := schema.Properties["minTotal"]
    if nil == minTotal || nil == minTotal.Minimum || 0 != *minTotal.Minimum || nil == minTotal.ExclusiveMinimum || false == *minTotal.ExclusiveMinimum {
        t.Fatalf("expected an exclusive minimum of 0 on minTotal, got: %+v", minTotal)
    }

    discount := schema.Properties["discount"]
    if nil == discount || "number" != discount.Type || false == discount.Nullable {
        t.Fatalf("expected a nullable number discount, got: %+v", discount)
    }

    if nil == schema.Properties["createdBy"] {
        t.Fatalf("expected the embedded createdBy field to be promoted, properties: %v", schema.Properties)
    }
}

type shadowedEmbedRequest struct {
    embeddedAudit
    CreatedBy int64 `json:"createdBy"`
}

func TestGenerate_OuterFieldShadowsEmbeddedField(t *testing.T) {
    registry := NewRegistry()
    registry.Describe("shadow.create", Descriptor{
        RequestType: TypeOf[shadowedEmbedRequest](),
    })

    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "shadow.create", pattern: "/shadow/", methods: []string{"POST"}},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, registry)

    createdBy := document.Components.Schemas["shadowedEmbedRequest"].Properties["createdBy"]
    if nil == createdBy || "integer" != createdBy.Type {
        t.Fatalf("expected the outer int64 createdBy to shadow the embedded string field (encoding/json semantics), got: %+v", createdBy)
    }
}

type deepMarker struct {
    Marker string `json:"marker"`
}

type midMarkerEmbed struct {
    deepMarker
}

type shallowMarkerEmbed struct {
    Marker int64 `json:"marker"`
}

type embedDepthRequest struct {
    midMarkerEmbed
    shallowMarkerEmbed
}

func TestGenerate_ShallowerEmbeddedFieldWinsRegardlessOfOrder(t *testing.T) {
    registry := NewRegistry()
    registry.Describe("depth.create", Descriptor{
        RequestType: TypeOf[embedDepthRequest](),
    })

    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "depth.create", pattern: "/depth/", methods: []string{"POST"}},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, registry)

    marker := document.Components.Schemas["embedDepthRequest"].Properties["marker"]
    if nil == marker || "integer" != marker.Type {
        t.Fatalf("expected the shallower (depth-1) int64 marker to win over the deeper string field, got: %+v", marker)
    }
}

type diamondEmbedBase struct {
    Shared string `json:"shared"`
}

type diamondEmbedLeft struct {
    diamondEmbedBase
}

type diamondEmbedRight struct {
    diamondEmbedBase
}

type diamondEmbedRequest struct {
    diamondEmbedLeft
    diamondEmbedRight
    Own string `json:"own"`
}

func TestGenerate_DiamondEmbeddedFieldDroppedAsAmbiguous(t *testing.T) {
    registry := NewRegistry()
    registry.Describe("diamond.create", Descriptor{
        RequestType: TypeOf[diamondEmbedRequest](),
    })

    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "diamond.create", pattern: "/diamond/", methods: []string{"POST"}},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, registry)

    properties := document.Components.Schemas["diamondEmbedRequest"].Properties

    if _, present := properties["shared"]; true == present {
        t.Fatalf("expected the field reachable through two equal-depth embedded paths to be dropped as ambiguous (encoding/json omits it), got: %+v", properties)
    }
    if _, present := properties["own"]; false == present {
        t.Fatalf("expected the root's own field to survive, got: %+v", properties)
    }
}

type nullableReferenceRequest struct {
    Audit *embeddedAudit `json:"audit,omitempty"`
}

func TestGenerate_NullablePointerToStructUsesAllOf(t *testing.T) {
    registry := NewRegistry()
    registry.Describe("nullable.create", Descriptor{
        RequestType: TypeOf[nullableReferenceRequest](),
    })

    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "nullable.create", pattern: "/nullable/", methods: []string{"POST"}},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, registry)

    auditField := document.Components.Schemas["nullableReferenceRequest"].Properties["audit"]
    if nil == auditField {
        t.Fatalf("expected the audit property")
    }

    if "" != auditField.Reference {
        t.Fatalf("a nullable $ref must not set Reference directly (OAS 3.0 ignores $ref siblings): %+v", auditField)
    }

    if false == auditField.Nullable {
        t.Fatalf("expected the audit property to be nullable: %+v", auditField)
    }

    if 1 != len(auditField.AllOf) || "#/components/schemas/embeddedAudit" != auditField.AllOf[0].Reference {
        t.Fatalf("expected allOf wrapping the $ref, got: %+v", auditField)
    }
}

type taggedRequest struct {
    Tags []string `json:"tags" validate:"min=1,max=5"`
    Code string   `json:"code" validate:"min=2,max=8"`
}

func TestGenerate_MinMaxAppliesOnlyToStringLength(t *testing.T) {
    registry := NewRegistry()
    registry.Describe("tags.create", Descriptor{
        RequestType: TypeOf[taggedRequest](),
    })

    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "tags.create", pattern: "/tags/", methods: []string{"POST"}},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, registry)

    tags := document.Components.Schemas["taggedRequest"].Properties["tags"]
    if nil == tags || "array" != tags.Type {
        t.Fatalf("expected an array tags property, got: %+v", tags)
    }

    if nil == tags.MinItems || 1 != *tags.MinItems || nil == tags.MaxItems || 0 != *tags.MaxItems {
        t.Fatalf("expected min/max on an array advertised unsatisfiable (minItems 1, maxItems 0 — the validator refuses a non-string value), got: %+v", tags)
    }

    code := document.Components.Schemas["taggedRequest"].Properties["code"]
    if nil == code || nil == code.MinLength || 2 != *code.MinLength || nil == code.MaxLength || 8 != *code.MaxLength {
        t.Fatalf("expected min/max to set string length bounds on code, got: %+v", code)
    }
}

func firstSameNamedType() reflect.Type {
    type Request struct {
        Alpha string `json:"alpha"`
    }

    return reflect.TypeOf(Request{})
}

func secondSameNamedType() reflect.Type {
    type Request struct {
        Beta int `json:"beta"`
    }

    return reflect.TypeOf(Request{})
}

func TestGenerate_SameNamedTypesGetDistinctComponents(t *testing.T) {
    registry := NewRegistry()
    registry.Describe("first.create", Descriptor{RequestType: firstSameNamedType()})
    registry.Describe("second.create", Descriptor{RequestType: secondSameNamedType()})

    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "first.create", pattern: "/first/", methods: []string{"POST"}},
        fakeRoute{name: "second.create", pattern: "/second/", methods: []string{"POST"}},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, registry)

    first := document.Components.Schemas["Request"]
    second := document.Components.Schemas["Request2"]
    if nil == first || nil == second {
        t.Fatalf("expected two distinct component schemas for the same-named types, got: %v", document.Components.Schemas)
    }

    if nil == first.Properties["alpha"] {
        t.Fatalf("expected the first Request schema to carry its own alpha field, got: %+v", first)
    }

    if nil == second.Properties["beta"] {
        t.Fatalf("expected the disambiguated Request2 schema to carry its own beta field, got: %+v", second)
    }
}

func TestGenerate_NormalizesWildcardSegments(t *testing.T) {
    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "files.read", pattern: "/files/*path", methods: []string{"GET"}},
        fakeRoute{name: "assets.read", pattern: "/assets/*rest...", methods: []string{"GET"}},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, nil)

    if _, ok := document.Paths["/files/{path}"]; false == ok {
        t.Fatalf("expected wildcard segment normalized to /files/{path}, got %v", keysOf(document.Paths))
    }
    if _, ok := document.Paths["/assets/{rest}"]; false == ok {
        t.Fatalf("expected catch-all segment normalized to /assets/{rest}, got %v", keysOf(document.Paths))
    }
    if _, ok := document.Paths["/files/*path"]; true == ok {
        t.Fatalf("raw wildcard path key must not be emitted")
    }

    operation := document.Paths["/files/{path}"].Get
    if nil == operation {
        t.Fatalf("expected a GET operation for /files/{path}")
    }

    found := false
    for _, parameter := range operation.Parameters {
        if "path" == parameter.Name && "path" == parameter.In {
            found = true
        }
    }
    if false == found {
        t.Fatalf("expected a path parameter named 'path', got %+v", operation.Parameters)
    }
}

func TestGenerate_StripsOptionalPathParameterMarker(t *testing.T) {
    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "page.show", pattern: "/page/:slug?", methods: []string{"GET"}},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, nil)

    if _, ok := document.Paths["/page/{slug}"]; false == ok {
        t.Fatalf("expected optional parameter normalized to /page/{slug}, got %v", keysOf(document.Paths))
    }
    if _, ok := document.Paths["/page/{slug?}"]; true == ok {
        t.Fatalf("path template must not contain the optional marker '?'")
    }

    operation := document.Paths["/page/{slug}"].Get
    if nil == operation {
        t.Fatalf("expected a GET operation for /page/{slug}")
    }
    for _, parameter := range operation.Parameters {
        if true == strings.Contains(parameter.Name, "?") {
            t.Fatalf("parameter name must not contain '?': %+v", parameter)
        }
    }
}

func TestGenerate_BraceOptionalMarkerDoesNotMintAShortenedPath(t *testing.T) {
    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "page.show", pattern: "/page/{slug?}", methods: []string{"GET"}},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, nil)

    if _, ok := document.Paths["/page"]; true == ok {
        t.Fatalf("expected no shortened path for a brace segment the router matches literally, got %v", keysOf(document.Paths))
    }

    if 1 != len(document.Paths) {
        t.Fatalf("expected exactly one path, got %v", keysOf(document.Paths))
    }
}

func TestGenerate_BareWildcardGetsPositionalName(t *testing.T) {
    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "catchall", pattern: "/files/*", methods: []string{"GET"}},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, nil)

    for path := range document.Paths {
        if true == strings.Contains(path, "*") {
            t.Fatalf("raw '*' must not appear in a path key, got %v", keysOf(document.Paths))
        }
    }
}

func TestGenerate_EmitsOptionsAndHeadOperations(t *testing.T) {
    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "health", pattern: "/health", methods: []string{"HEAD", "OPTIONS"}},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, nil)

    pathItem, ok := document.Paths["/health"]
    if false == ok {
        t.Fatalf("expected the /health route to appear in the document, got %v", keysOf(document.Paths))
    }
    if nil == pathItem.Head {
        t.Fatalf("expected a HEAD operation for /health")
    }
    if nil == pathItem.Options {
        t.Fatalf("expected an OPTIONS operation for /health")
    }
}

func TestGenerate_NumericConstraintsAreNotEmittedOnStringFields(t *testing.T) {
    type stringConstraintRequest struct {
        Code string `json:"code" validate:"greaterThan=0,regex=^x$"`
    }

    registry := NewRegistry()
    registry.Describe("codes.create", Descriptor{RequestType: TypeOf[stringConstraintRequest]()})

    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "codes.create", pattern: "/codes", methods: []string{"POST"}},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, registry)

    schema := document.Components.Schemas["stringConstraintRequest"]
    if nil == schema {
        t.Fatalf("expected a component schema for the request type, got %v", document.Components)
    }

    codeSchema := schema.Properties["code"]
    if nil == codeSchema {
        t.Fatalf("expected a 'code' property schema")
    }

    if nil != codeSchema.Minimum {
        t.Fatalf("greaterThan must not set a numeric minimum on a string field: %+v", codeSchema)
    }

    if nil == codeSchema.MinLength || 1 != *codeSchema.MinLength || nil == codeSchema.MaxLength || 0 != *codeSchema.MaxLength {
        t.Fatalf("expected greaterThan on a string to advertise an unsatisfiable string (minLength 1, maxLength 0), got %+v", codeSchema)
    }
}

func TestGenerate_NoRequestBodyOnBodylessMethods(t *testing.T) {
    registry := NewRegistry()
    registry.Describe("things.handle", Descriptor{
        RequestType: TypeOf[createProductRequest](),
    })

    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "things.handle", pattern: "/things", methods: []string{"GET", "POST", "DELETE", "HEAD"}},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, registry)

    pathItem := document.Paths["/things"]
    if nil == pathItem.Get || nil == pathItem.Post || nil == pathItem.Delete || nil == pathItem.Head {
        t.Fatalf("expected all four operations to be present")
    }

    if nil != pathItem.Get.RequestBody {
        t.Fatalf("GET must not carry a requestBody")
    }
    if nil != pathItem.Head.RequestBody {
        t.Fatalf("HEAD must not carry a requestBody")
    }
    if nil != pathItem.Delete.RequestBody {
        t.Fatalf("DELETE must not carry a requestBody")
    }
    if nil == pathItem.Post.RequestBody {
        t.Fatalf("POST must carry the request body")
    }
}

type nullableNumericRequest struct {
    MinCount *int     `json:"minCount" validate:"greaterThan=0"`
    MaxScore *float64 `json:"maxScore" validate:"lessThan=100"`
    Optional *int     `json:"optional"`
}

func TestGenerate_PointerNumericWithBoundIsNotNullable(t *testing.T) {
    registry := NewRegistry()
    registry.Describe("metrics.create", Descriptor{
        RequestType: TypeOf[nullableNumericRequest](),
    })

    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "metrics.create", pattern: "/metrics/", methods: []string{"POST"}},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, registry)

    schema := document.Components.Schemas["nullableNumericRequest"]
    if nil == schema {
        t.Fatalf("expected the nullableNumericRequest component schema")
    }

    minCount := schema.Properties["minCount"]
    if nil == minCount || true == minCount.Nullable {
        t.Fatalf("expected minCount to not be nullable (greaterThan rejects null), got: %+v", minCount)
    }
    if nil == minCount.Minimum || 0 != *minCount.Minimum || nil == minCount.ExclusiveMinimum || false == *minCount.ExclusiveMinimum {
        t.Fatalf("expected an exclusive minimum of 0 on minCount, got: %+v", minCount)
    }

    maxScore := schema.Properties["maxScore"]
    if nil == maxScore || true == maxScore.Nullable {
        t.Fatalf("expected maxScore to not be nullable (lessThan rejects null), got: %+v", maxScore)
    }
    if nil == maxScore.Maximum || 100 != *maxScore.Maximum || nil == maxScore.ExclusiveMaximum || false == *maxScore.ExclusiveMaximum {
        t.Fatalf("expected an exclusive maximum of 100 on maxScore, got: %+v", maxScore)
    }

    optional := schema.Properties["optional"]
    if nil == optional || false == optional.Nullable {
        t.Fatalf("expected a bound-less pointer field to remain nullable, got: %+v", optional)
    }
}

func TestGenerate_ResponseWithoutBodyTypeIsDescribed(t *testing.T) {
    registry := NewRegistry()
    registry.Describe("products.delete", Descriptor{
        Responses: []ResponseDescription{{Status: 204}},
    })

    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "products.delete", pattern: "/products/:id/", methods: []string{"DELETE"}},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, registry)

    pathItem, exists := document.Paths["/products/{id}/"]
    if false == exists {
        t.Fatalf("expected the delete path")
    }

    response, hasResponse := pathItem.Delete.Responses["204"]
    if false == hasResponse {
        t.Fatalf("expected the 204 response")
    }

    mediaType, hasMediaType := response.Content["application/json"]
    if false == hasMediaType {
        t.Fatalf("expected the json media type")
    }

    if nil == mediaType.Schema {
        t.Fatalf("expected a schema for the bodyless response")
    }

    if "" != mediaType.Schema.Type {
        t.Fatalf("unexpected schema type: %s", mediaType.Schema.Type)
    }
}

func TestGenerate_OptionalTailSegmentIsMirroredAsBothPaths(t *testing.T) {
    registry := NewRegistry().Describe(
        "page.show",
        Descriptor{
            Summary: "show a page",
            Tags:    []string{"page"},
        },
    )

    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "page.show", pattern: "/page/:slug?", methods: []string{"GET"}},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, registry)

    long, present := document.Paths["/page/{slug}"]
    if false == present {
        t.Fatalf("expected the supplied-parameter path /page/{slug}, got %v", keysOf(document.Paths))
    }

    short, present := document.Paths["/page"]
    if false == present {
        t.Fatalf("expected the omitted-parameter path /page, got %v", keysOf(document.Paths))
    }

    if nil == short.Get || nil == long.Get {
        t.Fatalf("expected a GET operation on both paths")
    }

    if 0 != len(short.Get.Parameters) {
        t.Fatalf("expected no path parameter on the omitted-parameter path, got %+v", short.Get.Parameters)
    }

    if 1 != len(long.Get.Parameters) ||
        "slug" != long.Get.Parameters[0].Name ||
        "path" != long.Get.Parameters[0].In ||
        false == long.Get.Parameters[0].Required {
        t.Fatalf("expected a single required slug path parameter, got %+v", long.Get.Parameters)
    }

    if long.Get.OperationId == short.Get.OperationId {
        t.Fatalf("expected distinct operation ids across the two paths, got %q", long.Get.OperationId)
    }

    if short.Get.Summary != long.Get.Summary || false == containsString(short.Get.Tags, "page") {
        t.Fatalf("expected both paths to share the described operation, got %+v", short.Get)
    }
}

func TestGenerate_OptionalTailSegmentAtTheRootMirrorsTheRootPath(t *testing.T) {
    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "home", pattern: "/:locale?", methods: []string{"GET"}},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, nil)

    for _, path := range []string{"/", "/{locale}"} {
        if _, present := document.Paths[path]; false == present {
            t.Fatalf("expected the path %q, got %v", path, keysOf(document.Paths))
        }
    }
}

func TestGenerate_RequiredTailSegmentEmitsASinglePath(t *testing.T) {
    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "page.show", pattern: "/page/:slug", methods: []string{"GET"}},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, nil)

    if 1 != len(document.Paths) {
        t.Fatalf("expected a single path for a required parameter, got %v", keysOf(document.Paths))
    }
}

func TestGenerate_AMirrorAndARouteOfEqualPriorityAtOnePathGoToTheEarlierRegistration(t *testing.T) {
    for _, testCase := range []struct {
        routes   []httpcontract.RouteDefinition
        expected string
    }{
        {
            routes: []httpcontract.RouteDefinition{
                fakeRoute{name: "page.show", pattern: "/page/:slug?", methods: []string{"GET"}},
                fakeRoute{name: "page.index", pattern: "/page", methods: []string{"GET"}},
            },
            expected: "page.show.without.slug",
        },
        {
            routes: []httpcontract.RouteDefinition{
                fakeRoute{name: "page.index", pattern: "/page", methods: []string{"GET"}},
                fakeRoute{name: "page.show", pattern: "/page/:slug?", methods: []string{"GET"}},
            },
            expected: "page.index",
        },
    } {
        document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, testCase.routes, nil)

        operation := document.Paths["/page"].Get
        if nil == operation {
            t.Fatalf("expected a GET operation on /page")
        }

        if testCase.expected != operation.OperationId {
            t.Fatalf("expected %q to own the operation, got %q", testCase.expected, operation.OperationId)
        }
    }
}

func TestGenerate_ResponsesAreVisitedInStatusOrder(t *testing.T) {
    registry := NewRegistry()
    registry.Describe("pages.read", Descriptor{
        Responses: []ResponseDescription{
            Response[genericPage[*genericPageUser]](409),
            Response[genericPage[genericPageUser]](200),
        },
    })

    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "pages.read", pattern: "/pages/", methods: []string{"GET"}},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, registry)

    operation := document.Paths["/pages/"].Get
    if nil == operation {
        t.Fatalf("expected the GET operation")
    }

    okReference := operation.Responses["200"].Content["application/json"].Schema.Reference
    conflictReference := operation.Responses["409"].Content["application/json"].Schema.Reference

    if okReference+"2" != conflictReference {
        t.Fatalf("expected status 200 to name the component first, got %q and %q", okReference, conflictReference)
    }
}

func TestGenerate_ARouteWithoutMethodsDocumentsEveryPathItemVerb(t *testing.T) {
    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "webhook.catch", pattern: "/webhook/", methods: nil},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, nil)

    pathItem := document.Paths["/webhook/"]

    operations := []*Operation{
        pathItem.Get, pathItem.Post, pathItem.Put, pathItem.Patch,
        pathItem.Delete, pathItem.Options, pathItem.Head, pathItem.Trace,
    }

    for _, operation := range operations {
        if nil == operation {
            t.Fatalf("expected every path item verb to carry an operation, got %+v", pathItem)
        }
    }

    if "webhook.catch.get" != pathItem.Get.OperationId || "webhook.catch.trace" != pathItem.Trace.OperationId {
        t.Fatalf("expected per-verb operationIds, got %q and %q", pathItem.Get.OperationId, pathItem.Trace.OperationId)
    }
}

func TestGenerate_ANonStandardVerbIsNamedOnThePathItem(t *testing.T) {
    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "cache.purge", pattern: "/cache/", methods: []string{"PURGE", "GET"}},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, nil)

    pathItem := document.Paths["/cache/"]

    if nil == pathItem.Get {
        t.Fatalf("expected the representable verb to keep its operation")
    }

    if false == strings.Contains(pathItem.Description, "PURGE") {
        t.Fatalf("expected the undescribed verb named on the path item, got %q", pathItem.Description)
    }
}

func TestGenerate_ACatchAllPatternDropsTheSegmentsTheRouterDrops(t *testing.T) {
    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "assets.read", pattern: "/assets/*rest.../thumbnail", methods: []string{"GET"}},
        fakeRoute{name: "mirrors.read", pattern: "/mirrors/*host/status", methods: []string{"GET"}},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, nil)

    if _, exists := document.Paths["/assets/{rest}"]; false == exists {
        t.Fatalf("expected the catch-all path truncated at the catch-all, got %v", keysOf(document.Paths))
    }

    if _, exists := document.Paths["/assets/{rest}/thumbnail"]; true == exists {
        t.Fatalf("expected no path for the segments the router discards")
    }

    if _, exists := document.Paths["/mirrors/{host}/status"]; false == exists {
        t.Fatalf("expected the single-segment wildcard to keep its tail, got %v", keysOf(document.Paths))
    }
}

func TestGenerate_ALaterRouteDoesNotDisplaceAnEarlierRoutesOperation(t *testing.T) {
    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "users.read", pattern: "/users/:id", methods: []string{"GET"}},
        fakeRoute{name: "users.read.literal", pattern: "/users/{id}", methods: []string{"GET"}},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, nil)

    operation := document.Paths["/users/{id}"].Get
    if nil == operation || "users.read" != operation.OperationId {
        t.Fatalf("expected the earlier route to keep the slot, got %+v", operation)
    }
}

func TestGenerate_AnUnregisteredStatusCodeKeepsADescription(t *testing.T) {
    registry := NewRegistry()
    registry.Describe("things.read", Descriptor{
        Responses: []ResponseDescription{Response[productResponse](599)},
    })

    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "things.read", pattern: "/things/", methods: []string{"GET"}},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, registry)

    response := document.Paths["/things/"].Get.Responses["599"]
    if "response" != response.Description {
        t.Fatalf("expected a non-empty description for the unregistered status, got %q", response.Description)
    }
}

func TestGenerate_TheDocumentDoesNotAliasTheRegistryTags(t *testing.T) {
    registry := NewRegistry()
    registry.Describe("products.read", Descriptor{
        Tags:      []string{"products"},
        Responses: []ResponseDescription{Response[productResponse](200)},
    })

    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "products.read", pattern: "/products/", methods: []string{"GET"}},
    }

    first := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, registry)
    first.Paths["/products/"].Get.Tags[0] = "mutated"

    second := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, registry)

    if "products" != second.Paths["/products/"].Get.Tags[0] {
        t.Fatalf("expected the registry tags untouched by a document write, got %q", second.Paths["/products/"].Get.Tags[0])
    }
}

func TestGenerate_AConvergingRouteWithTheHigherPriorityOwnsTheOperation(t *testing.T) {
    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "users.read", pattern: "/users/:id", methods: []string{"GET"}},
        fakeRoute{name: "users.read.override", pattern: "/users/{id}", methods: []string{"GET"}, priority: 10},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, nil)

    operation := document.Paths["/users/{id}"].Get
    if nil == operation || "users.read.override" != operation.OperationId {
        t.Fatalf("expected the route the router serves to own the slot, got %+v", operation)
    }
}

func TestGenerate_AnEarlierRouteWithTheHigherPriorityKeepsTheOperation(t *testing.T) {
    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "users.read", pattern: "/users/:id", methods: []string{"GET"}, priority: 10},
        fakeRoute{name: "users.read.literal", pattern: "/users/{id}", methods: []string{"GET"}},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, nil)

    operation := document.Paths["/users/{id}"].Get
    if nil == operation || "users.read" != operation.OperationId {
        t.Fatalf("expected the earlier route of the higher priority to keep the slot, got %+v", operation)
    }
}

func TestGenerate_AMirrorOfAHigherPriorityRouteOwnsTheShortenedPathOverALowerRoute(t *testing.T) {
    for _, routes := range [][]httpcontract.RouteDefinition{
        {
            fakeRoute{name: "a.show", pattern: "/a/:x?", methods: []string{"GET"}, priority: 10},
            fakeRoute{name: "a.index", pattern: "/a", methods: []string{"GET"}},
        },
        {
            fakeRoute{name: "a.index", pattern: "/a", methods: []string{"GET"}},
            fakeRoute{name: "a.show", pattern: "/a/:x?", methods: []string{"GET"}, priority: 10},
        },
    } {
        document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, nil)

        operation := document.Paths["/a"].Get
        if nil == operation || "a.show.without.x" != operation.OperationId {
            t.Fatalf("expected the mirror of the higher-priority route to own the shortened path, got %+v", operation)
        }
    }
}

func TestGenerate_AHigherPriorityRouteDisplacesAMirrorWrittenFirst(t *testing.T) {
    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "a.show", pattern: "/a/:x?", methods: []string{"GET"}},
        fakeRoute{name: "a.index", pattern: "/a", methods: []string{"GET"}, priority: 10},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, nil)

    operation := document.Paths["/a"].Get
    if nil == operation || "a.index" != operation.OperationId {
        t.Fatalf("expected the higher-priority route to own the shortened path, got %+v", operation)
    }
}

func TestGenerate_ARunOfTrailingOptionalSegmentsIsMirroredAtEveryPrefix(t *testing.T) {
    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "a.show", pattern: "/a/:x?/:y?", methods: []string{"GET"}},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, nil)

    for path, operationId := range map[string]string{
        "/a":         "a.show.without.x.y",
        "/a/{x}":     "a.show.without.y",
        "/a/{x}/{y}": "a.show",
    } {
        operation := document.Paths[path].Get
        if nil == operation || operationId != operation.OperationId {
            t.Fatalf("expected %s under %s, got %+v (paths %v)", operationId, path, operation, keysOf(document.Paths))
        }
    }

    if 3 != len(document.Paths) {
        t.Fatalf("expected three paths, got %v", keysOf(document.Paths))
    }
}

func TestGenerate_AnOptionalBeforeARequiredSegmentIsNotExpanded(t *testing.T) {
    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "a.show", pattern: "/a/:x?/:y", methods: []string{"GET"}},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, nil)

    if 1 != len(document.Paths) {
        t.Fatalf("expected the pattern described once, got %v", keysOf(document.Paths))
    }
}

func TestGenerate_UnnamedRoutesCarryNoOperationId(t *testing.T) {
    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "", pattern: "/x", methods: []string{"GET", "POST"}},
        fakeRoute{name: "", pattern: "/y/:id?", methods: []string{"GET"}},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, nil)

    for path, pathItem := range document.Paths {
        for _, operation := range []*Operation{pathItem.Get, pathItem.Post} {
            if nil != operation && "" != operation.OperationId {
                t.Fatalf("expected no operationId under %s, got %q", path, operation.OperationId)
            }
        }
    }

    encoded, encodeErr := json.Marshal(document)
    if nil != encodeErr {
        t.Fatalf("encode: %v", encodeErr)
    }

    if true == strings.Contains(string(encoded), "operationId") {
        t.Fatalf("expected no operationId in the serialized document, got %s", encoded)
    }
}

func generateRefusal(routes []httpcontract.RouteDefinition, registry *Registry) error {
    document, generateErr := Generate(GenerateOptions{Info: Info{Title: "Example", Version: "1.0.0"}, RouteDefinitions: routes, Registry: registry})
    if nil != generateErr && nil != document {
        panic("a refused generation answered a document")
    }

    return generateErr
}

/* mustGenerate answers the document of a generation the test expects to succeed */
func mustGenerate(t *testing.T, info Info, routes []httpcontract.RouteDefinition, registry *Registry) *Document {
    t.Helper()

    document, generateErr := Generate(GenerateOptions{Info: info, RouteDefinitions: routes, Registry: registry})
    if nil != generateErr {
        t.Fatalf("unexpected generate refusal: %v", generateErr)
    }

    return document
}

func TestGenerate_TheRoutesDeclaredRequestTypeDescribesTheBodyWhenTheDescriptorNamesNone(t *testing.T) {
    registry := NewRegistry()
    registry.Describe("products.create", Descriptor{Summary: "Create a product"})

    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "products.create", pattern: "/products/", methods: []string{"POST"}, requestType: TypeOf[createProductRequest]()},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, registry)

    operation := document.Paths["/products/"].Post
    if nil == operation || nil == operation.RequestBody {
        t.Fatalf("expected the route's request type to describe the body, got %+v", operation)
    }
}

func TestGenerate_ADescriptorNamingAnotherRequestTypeThanTheRouteIsRefused(t *testing.T) {
    registry := NewRegistry()
    registry.Describe("products.create", Descriptor{RequestType: TypeOf[productResponse]()})

    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "products.create", pattern: "/products/", methods: []string{"POST"}, requestType: TypeOf[createProductRequest]()},
    }

    refusal := generateRefusal(routes, registry)
    if nil == refusal {
        t.Fatalf("expected two request types for one route to be refused")
    }

    if "products.create" != exception.LogContext(refusal, exception.LogContextOptions{})["routeName"] {
        t.Fatalf("expected the refusal to name the route, got %v", exception.LogContext(refusal, exception.LogContextOptions{}))
    }
}

func TestGenerate_ADescribedRequestBodyIsPublishedOnEachOperationAsItsOwnCopy(t *testing.T) {
    content := map[string]MediaType{"multipart/form-data": {Schema: &Schema{Type: "object", Properties: map[string]*Schema{"picture": {Type: "string", Format: "binary"}}, Required: []string{"picture"}}}}

    registry := NewRegistry()
    registry.Describe("products.picture", Descriptor{RequestBody: &RequestBody{Required: true, Content: content}})
    content["text/plain"] = MediaType{}

    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "products.picture", pattern: "/products/picture/", methods: []string{"POST", "PUT"}},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, registry)

    post := document.Paths["/products/picture/"].Post
    put := document.Paths["/products/picture/"].Put
    if nil == post || nil == post.RequestBody || nil == put || nil == put.RequestBody || true != post.RequestBody.Required {
        t.Fatalf("expected the described body on both operations, got %+v, %+v", post, put)
    }

    if _, held := post.RequestBody.Content["multipart/form-data"]; false == held || 1 != len(post.RequestBody.Content) {
        t.Fatalf("expected the multipart body alone, got %v", post.RequestBody.Content)
    }

    post.RequestBody.Content["application/json"] = MediaType{}
    if 1 != len(put.RequestBody.Content) {
        t.Fatalf("expected each operation to hold its own content map, got %v", put.RequestBody.Content)
    }
}

func TestGenerate_TheOperationsOfOneRouteDoNotShareTheSchemaOfADescribedRequestBody(t *testing.T) {
    registry := NewRegistry()
    registry.Describe("products.picture", Descriptor{RequestBody: &RequestBody{Content: map[string]MediaType{"multipart/form-data": {Schema: &Schema{Type: "object", Properties: map[string]*Schema{"picture": {Type: "string"}}}}}}})

    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "products.picture", pattern: "/products/picture/", methods: []string{"POST", "PUT"}},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, registry)
    document.Paths["/products/picture/"].Post.RequestBody.Content["multipart/form-data"].Schema.Properties["picture"].Format = "binary"

    if "" != document.Paths["/products/picture/"].Put.RequestBody.Content["multipart/form-data"].Schema.Properties["picture"].Format {
        t.Fatalf("expected the PUT operation to keep its own schema")
    }

    described, _ := registry.Get("products.picture")
    if "" != described.RequestBody.Content["multipart/form-data"].Schema.Properties["picture"].Format {
        t.Fatalf("expected the registry's descriptor untouched by a write into the document")
    }
}

func TestGenerate_ADescribedRequestBodyOnARouteOfNoMethodTakingABodyIsRefused(t *testing.T) {
    registry := NewRegistry()
    registry.Describe("products.list", Descriptor{RequestBody: &RequestBody{Content: map[string]MediaType{"application/json": {Schema: &Schema{Type: "object"}}}}})

    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "products.list", pattern: "/products/", methods: []string{"GET", "HEAD", "DELETE"}},
    }

    refusal := generateRefusal(routes, registry)
    if nil == refusal || "products.list" != exception.LogContext(refusal, exception.LogContextOptions{})["routeName"] {
        t.Fatalf("expected the body no method carries refused naming the route, got %v", refusal)
    }

    if verifyErr := VerifyDescriptors(routes, registry); nil == verifyErr {
        t.Fatalf("expected VerifyDescriptors to refuse it too")
    }
}

func TestGenerate_TwoOperationsUnderOneOperationIdAreRefused(t *testing.T) {
    for name, routes := range map[string][]httpcontract.RouteDefinition{
        "a method suffix beside a route of that name": {
            fakeRoute{name: "users", pattern: "/users/", methods: []string{"GET", "POST"}},
            fakeRoute{name: "users.get", pattern: "/users/search/", methods: []string{"GET"}},
        },
        "an optional tail's mirror beside a route of that name": {
            fakeRoute{name: "users.show", pattern: "/users/:id?", methods: []string{"GET"}},
            fakeRoute{name: "users.show.without.id", pattern: "/members/", methods: []string{"GET"}},
        },
    } {
        refusal := generateRefusal(routes, nil)
        if nil == refusal || false == strings.Contains(refusal.Error(), "operationId") {
            t.Fatalf("%s: expected the shared operationId refused, got %v", name, refusal)
        }

        if verifyErr := VerifyDescriptors(routes, nil); nil == verifyErr {
            t.Fatalf("%s: expected VerifyDescriptors to refuse it too", name)
        }
    }
}

func TestGenerate_ADescribedRequestBodyBesideARequestTypeIsRefused(t *testing.T) {
    for name, scenario := range map[string]struct {
        descriptor Descriptor
        route      fakeRoute
    }{
        "the descriptor's type": {Descriptor{RequestType: TypeOf[createProductRequest](), RequestBody: &RequestBody{}}, fakeRoute{name: "products.create", pattern: "/products/", methods: []string{"POST"}}},
        "the route's type":      {Descriptor{RequestBody: &RequestBody{}}, fakeRoute{name: "products.create", pattern: "/products/", methods: []string{"POST"}, requestType: TypeOf[createProductRequest]()}},
    } {
        registry := NewRegistry()
        registry.Describe("products.create", scenario.descriptor)

        refusal := generateRefusal([]httpcontract.RouteDefinition{scenario.route}, registry)
        if nil == refusal || "products.create" != exception.LogContext(refusal, exception.LogContextOptions{})["routeName"] {
            t.Fatalf("%s: expected the two sources refused naming the route, got %v", name, refusal)
        }
    }
}

func TestGenerate_ADescriptionOfAnUnknownOrEmptyRouteNameIsRefused(t *testing.T) {
    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "products.create", pattern: "/products/", methods: []string{"POST"}},
        fakeRoute{name: "", pattern: "/unnamed/", methods: []string{"GET"}},
    }

    for _, routeName := range []string{"products.craete", ""} {
        registry := NewRegistry()
        registry.Describe(routeName, Descriptor{Summary: "described"})

        refusal := generateRefusal(routes, registry)
        if nil == refusal {
            t.Fatalf("expected a description of %q to be refused", routeName)
        }

        if routeName != exception.LogContext(refusal, exception.LogContextOptions{})["routeName"] {
            t.Fatalf("expected the refusal to name %q, got %v", routeName, exception.LogContext(refusal, exception.LogContextOptions{}))
        }
    }
}

func TestGenerate_TwoRoutesOfOnePathUnderDifferentParameterNamesAreRefused(t *testing.T) {
    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "items.byId", pattern: "/items/:id", methods: []string{"GET"}},
        fakeRoute{name: "items.bySlug", pattern: "/items/:slug", methods: []string{"GET"}},
    }

    refusal := generateRefusal(routes, nil)
    if nil == refusal {
        t.Fatalf("expected /items/{id} beside /items/{slug} to be refused")
    }

    logContext := exception.LogContext(refusal, exception.LogContextOptions{})
    if "items.bySlug" != logContext["routeName"] || "items.byId" != logContext["otherRouteName"] {
        t.Fatalf("expected the refusal to name both routes, got %v", logContext)
    }

    if verifyErr := VerifyDescriptors(routes, NewRegistry()); nil == verifyErr || false == strings.Contains(verifyErr.Error(), "under different parameter names") {
        t.Fatalf("expected the boot check to refuse the same routes, got %v", verifyErr)
    }

    sameName := []httpcontract.RouteDefinition{
        fakeRoute{name: "items.byId", pattern: "/items/:id", methods: []string{"GET"}},
        fakeRoute{name: "items.byIdDelete", pattern: "/items/:id?", methods: []string{"DELETE"}},
    }
    if nil != generateRefusal(sameName, nil) {
        t.Fatalf("expected routes naming their parameter alike to be described")
    }
}

type displacedRouteResponse struct {
    Displaced string `json:"displaced"`
}

func TestGenerate_ADisplacedRouteLeavesNoSchemaInTheComponents(t *testing.T) {
    registry := NewRegistry()
    registry.Describe("items.lower", Descriptor{Responses: []ResponseDescription{{Status: 200, Type: TypeOf[displacedRouteResponse]()}}})
    registry.Describe("items.higher", Descriptor{Responses: []ResponseDescription{{Status: 200, Type: TypeOf[productResponse]()}}})

    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "items.lower", pattern: "/items/:id", methods: []string{"GET"}},
        fakeRoute{name: "items.higher", pattern: "/items/:id", methods: []string{"GET"}, priority: 10},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, registry)

    if operation := document.Paths["/items/{id}"].Get; nil == operation || "items.higher" != operation.OperationId {
        t.Fatalf("expected the higher priority route to own the operation, got %+v", operation)
    }

    if nil == document.Components {
        t.Fatalf("expected the owner's schema in the components")
    }

    for name := range document.Components.Schemas {
        if true == strings.Contains(name, "displacedRouteResponse") {
            t.Fatalf("expected no schema of the displaced route, got %v", keysOfSchemas(document.Components.Schemas))
        }
    }
}

func keysOfSchemas(schemas map[string]*Schema) []string {
    keys := make([]string, 0, len(schemas))
    for key := range schemas {
        keys = append(keys, key)
    }
    return keys
}

func TestGenerate_PublishesTheDescribedSecuritySchemesAndEachOperationsRequirements(t *testing.T) {
    registry := NewRegistry().
        DescribeSecurityScheme("session", SecurityScheme{Type: SecuritySchemeTypeApiKey, Name: "MELODYSESSID", In: SecuritySchemeInCookie}).
        DescribeSecurityScheme("bearer", SecurityScheme{Type: SecuritySchemeTypeHttp, Scheme: "bearer", BearerFormat: "JWT"})
    registry.Describe("thing.read", Descriptor{Security: []SecurityRequirement{{"session": {}}, {"bearer": {"read"}}}})

    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "thing.read", pattern: "/thing/", methods: []string{"GET"}},
        fakeRoute{name: "thing.public", pattern: "/public/", methods: []string{"GET"}},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, registry)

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

    pathItem := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, registry).Paths["/thing/"]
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

    if generateErr := generateRefusal(routes, registry); nil == generateErr || false == strings.Contains(generateErr.Error(), "an openapi descriptor names a security scheme the registry does not describe") {
        t.Fatalf("expected Generate to answer the undescribed scheme refused, got %v", generateErr)
    }
}

func TestGenerate_ATrailingCatchAllIsMirroredAtItsParentPath(t *testing.T) {
    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "files.read", pattern: "/files/*path", methods: []string{"GET"}},
        fakeRoute{name: "assets.read", pattern: "/assets/*rest.../thumbnail", methods: []string{"GET"}},
        fakeRoute{name: "images.read", pattern: "/images/*name", methods: []string{"GET"}, requirements: map[string]string{"name": ".+"}},
    }

    document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, nil)

    for path, operationId := range map[string]string{
        "/files":         "files.read.without.path",
        "/files/{path}":  "files.read",
        "/assets":        "assets.read.without.rest",
        "/assets/{rest}": "assets.read",
        "/images/{name}": "images.read",
    } {
        operation := document.Paths[path].Get
        if nil == operation || operationId != operation.OperationId {
            t.Fatalf("expected %s under %s, got %+v (paths %v)", operationId, path, operation, keysOf(document.Paths))
        }
    }

    if 0 != len(document.Paths["/files"].Get.Parameters) {
        t.Fatalf("expected the parent path without the catch-all parameter, got %+v", document.Paths["/files"].Get.Parameters)
    }

    if _, exists := document.Paths["/images"]; true == exists {
        t.Fatalf("expected no parent for a catch-all whose requirement refuses an empty rest")
    }
}

func TestGenerate_PublishesTheConfiguredServersTagsAndSecurity(t *testing.T) {
    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "thing.read", pattern: "/thing/", methods: []string{"GET"}},
    }

    document, generateErr := Generate(GenerateOptions{
        Info:             Info{Title: "Example", Version: "1.0.0"},
        RouteDefinitions: routes,
        Servers:          []Server{{Url: "https://api.example.test"}},
        Tags:             []Tag{{Name: "things"}},
        Security:         []SecurityRequirement{{"session": {}}},
    })
    if nil != generateErr {
        t.Fatalf("unexpected refusal: %v", generateErr)
    }

    if 1 != len(document.Servers) || "https://api.example.test" != document.Servers[0].Url {
        t.Fatalf("expected the configured server published, got %+v", document.Servers)
    }
    if 1 != len(document.Tags) || "things" != document.Tags[0].Name {
        t.Fatalf("expected the configured tag published, got %+v", document.Tags)
    }
    if 1 != len(document.Security) {
        t.Fatalf("expected the configured security published, got %+v", document.Security)
    }
}

func TestGenerate_AnswersARefusalAsAnErrorAndNoDocument(t *testing.T) {
    registry := NewRegistry()
    registry.Describe("nowhere.read", Descriptor{Summary: "a route that does not exist"})

    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "thing.read", pattern: "/thing/", methods: []string{"GET"}},
    }

    var document *Document
    var generateErr error
    func() {
        defer func() {
            if recovered := recover(); nil != recovered {
                t.Fatalf("expected the refusal answered, not panicked: %v", recovered)
            }
        }()

        document, generateErr = Generate(GenerateOptions{Info: Info{Title: "Example", Version: "1.0.0"}, RouteDefinitions: routes, Registry: registry})
    }()

    if nil == generateErr || nil != document {
        t.Fatalf("expected a refusal and no document, got %v and %v", generateErr, document)
    }
    if verifyErr := VerifyDescriptors(routes, registry); nil == verifyErr || verifyErr.Error() != generateErr.Error() {
        t.Fatalf("expected the refusal VerifyDescriptors answers, got %v and %v", verifyErr, generateErr)
    }
}
