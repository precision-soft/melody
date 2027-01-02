package openapi

import (
    "reflect"
    "sort"
    "strings"
    "sync/atomic"

    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/internal/openapiseam"
)

func TypeOf[T any]() reflect.Type {
    return reflect.TypeOf((*T)(nil)).Elem()
}

/* ResponseDescription names one response of a described route under its status, built by Response. */
type ResponseDescription struct {
    Status int
    Type   reflect.Type
}

/* Response answers the description of a response of type T under status, for Descriptor.Responses. */
func Response[T any](status int) ResponseDescription {
    return ResponseDescription{
        Status: status,
        Type:   TypeOf[T](),
    }
}

type Descriptor struct {
    Summary     string
    Description string
    Tags        []string
    RequestType reflect.Type

    /* RequestSchemaName names the component of RequestType's request form, where it differs from the response form; empty derives it, the type's component name plus Request beside a response, and a name with no effect is refused at boot. */
    RequestSchemaName string

    /* RequestBody describes a body no Go type derives, a multipart upload's; it is refused beside a request type, so the body keeps one source. */
    RequestBody *RequestBody

    /* Responses holds one entry per status, each built by Response; an entry repeating a status replaces the earlier one. */
    Responses []ResponseDescription

    /* Security lists the requirements the operation admits, any one of them; each names schemes described through DescribeSecurityScheme, a name the registry does not describe refused like a descriptor of no route. */
    Security []SecurityRequirement
}

func NewRegistry() *Registry {
    return &Registry{
        descriptorsByRoute: make(map[string]Descriptor),
        securitySchemes:    make(map[string]SecurityScheme),
    }
}

/* Registry holds the descriptors of every described route. It is written at boot and read on the request path with no lock; MarkServing turns that ordering into a refusal. */
type Registry struct {
    descriptorsByRoute map[string]Descriptor
    securitySchemes    map[string]SecurityScheme
    serving            atomic.Bool
}

/* Describe records the descriptor of a route and belongs to boot, like the route it describes. After MarkServing it is refused; the check is a flag read before the write, not a lock, so a Describe issued concurrently with Run is the caller's ordering to keep. */
func (instance *Registry) Describe(routeName string, descriptor Descriptor) *Registry {
    instance.refuseDescriptionWhileServing(routeName)

    /* the document keys a response by its status, so one outside 100-599 would write a key no OpenAPI reader accepts */
    for _, response := range descriptor.Responses {
        if 100 > response.Status || 599 < response.Status {
            exception.Panic(
                exception.NewError(
                    "an openapi response status is outside 100-599",
                    map[string]any{"routeName": routeName, "status": response.Status},
                    nil,
                ),
            )
        }
    }

    instance.descriptorsByRoute[routeName] = copyDescriptor(descriptor)
    return instance
}

/* copyDescriptor detaches Tags, Responses and the request body's content map with every schema in it, so neither a later write by the caller nor a reader of Get reaches the stored descriptor; a repeated status keeps the place of its first entry and the type of its last. */
func copyDescriptor(descriptor Descriptor) Descriptor {
    copied := descriptor

    if nil != descriptor.Tags {
        copied.Tags = append(make([]string, 0, len(descriptor.Tags)), descriptor.Tags...)
    }

    if nil != descriptor.RequestBody {
        requestBody := *descriptor.RequestBody
        requestBody.Content = make(map[string]MediaType, len(descriptor.RequestBody.Content))
        copies := make(map[*Schema]*Schema)
        for mediaType, content := range descriptor.RequestBody.Content {
            content.Schema = copySchema(content.Schema, copies)
            requestBody.Content[mediaType] = content
        }
        copied.RequestBody = &requestBody
    }

    if nil != descriptor.Security {
        copied.Security = copySecurityRequirements(descriptor.Security)
    }

    if nil != descriptor.Responses {
        copied.Responses = make([]ResponseDescription, 0, len(descriptor.Responses))
        positionByStatus := make(map[int]int, len(descriptor.Responses))
        for _, response := range descriptor.Responses {
            if position, seen := positionByStatus[response.Status]; true == seen {
                copied.Responses[position] = response
                continue
            }

            positionByStatus[response.Status] = len(copied.Responses)
            copied.Responses = append(copied.Responses, response)
        }
    }

    return copied
}

/* copySchema copies a schema and every schema it reaches, each once, so a shared or cyclic node stays shared or cyclic in the copy */
func copySchema(schema *Schema, copies map[*Schema]*Schema) *Schema {
    if nil == schema {
        return nil
    }

    if copied, isCopied := copies[schema]; true == isCopied {
        return copied
    }

    copied := *schema
    copies[schema] = &copied

    if nil != schema.AllOf {
        copied.AllOf = make([]*Schema, len(schema.AllOf))
        for index, member := range schema.AllOf {
            copied.AllOf[index] = copySchema(member, copies)
        }
    }

    if nil != schema.Properties {
        copied.Properties = make(map[string]*Schema, len(schema.Properties))
        for name, property := range schema.Properties {
            copied.Properties[name] = copySchema(property, copies)
        }
    }

    if nil != schema.Required {
        copied.Required = append(make([]string, 0, len(schema.Required)), schema.Required...)
    }

    copied.Items = copySchema(schema.Items, copies)
    copied.AdditionalProperties = copySchema(schema.AdditionalProperties, copies)
    copied.Not = copySchema(schema.Not, copies)
    copied.MinLength = copyPointer(schema.MinLength)
    copied.MaxLength = copyPointer(schema.MaxLength)
    copied.MinItems = copyPointer(schema.MinItems)
    copied.MaxItems = copyPointer(schema.MaxItems)
    copied.MinProperties = copyPointer(schema.MinProperties)
    copied.MaxProperties = copyPointer(schema.MaxProperties)
    copied.Minimum = copyPointer(schema.Minimum)
    copied.Maximum = copyPointer(schema.Maximum)
    copied.ExclusiveMinimum = copyPointer(schema.ExclusiveMinimum)
    copied.ExclusiveMaximum = copyPointer(schema.ExclusiveMaximum)

    if nil != schema.Enum {
        enum := append(make([]any, 0, len(*schema.Enum)), (*schema.Enum)...)
        copied.Enum = &enum
    }

    return &copied
}

func copyPointer[T any](value *T) *T {
    if nil == value {
        return nil
    }

    copied := *value

    return &copied
}

func copySecurityRequirements(requirements []SecurityRequirement) []SecurityRequirement {
    copied := make([]SecurityRequirement, 0, len(requirements))
    for _, requirement := range requirements {
        copiedRequirement := make(SecurityRequirement, len(requirement))
        for schemeName, scopes := range requirement {
            copiedRequirement[schemeName] = append(make([]string, 0, len(scopes)), scopes...)
        }
        copied = append(copied, copiedRequirement)
    }

    return copied
}

/* DescribeSecurityScheme records a scheme the document publishes under components.securitySchemes, for a descriptor's Security to name; it belongs to boot like Describe, and a repeated name replaces the earlier scheme. */
func (instance *Registry) DescribeSecurityScheme(schemeName string, scheme SecurityScheme) *Registry {
    if true == instance.serving.Load() {
        exception.Panic(
            exception.NewError(
                "may not describe a security scheme after the application started serving",
                map[string]any{
                    "schemeName": schemeName,
                },
                nil,
            ),
        )
    }

    if "" == schemeName {
        exception.Panic(
            exception.NewError("an openapi security scheme is described under an empty name", nil, nil),
        )
    }

    if schemeErr := refuseAnIncompleteSecurityScheme(schemeName, scheme); nil != schemeErr {
        exception.Panic(exception.FromError(schemeErr))
    }

    instance.securitySchemes[schemeName] = scheme
    return instance
}

/* refuseAnIncompleteSecurityScheme refuses a scheme the published document could not carry as valid OpenAPI 3.0: SecurityScheme describes an apiKey scheme, which names its Name and its In, and an http scheme, which names its Scheme */
func refuseAnIncompleteSecurityScheme(schemeName string, scheme SecurityScheme) error {
    missing := ""

    switch scheme.Type {
    case SecuritySchemeTypeApiKey:
        if "" == scheme.Name {
            missing = "Name"
        } else if SecuritySchemeInHeader != scheme.In && SecuritySchemeInQuery != scheme.In && SecuritySchemeInCookie != scheme.In {
            missing = "In"
        }

    case SecuritySchemeTypeHttp:
        if "" == strings.TrimSpace(scheme.Scheme) {
            missing = "Scheme"
        }

    default:
        return exception.NewError(
            "an openapi security scheme has a type SecurityScheme cannot describe",
            map[string]any{"schemeName": schemeName, "type": scheme.Type, "admitted": []string{SecuritySchemeTypeApiKey, SecuritySchemeTypeHttp}},
            nil,
        )
    }

    if "" == missing {
        return nil
    }

    return exception.NewError(
        "an openapi security scheme misses a field its type requires",
        map[string]any{"schemeName": schemeName, "type": scheme.Type, "field": "SecurityScheme." + missing},
        nil,
    )
}

/* SecurityScheme answers the scheme described under the name. */
func (instance *Registry) SecurityScheme(schemeName string) (SecurityScheme, bool) {
    scheme, exists := instance.securitySchemes[schemeName]
    return scheme, exists
}

/* MarkServing ends the wiring phase: the application calls it from Run, and from then on Describe is refused. A registry never marked keeps admitting descriptions. */
func (instance *Registry) MarkServing(token openapiseam.Token) {
    if false == token.Valid() {
        exception.Panic(
            exception.NewError("openapi registry MarkServing is called by the framework only", nil, nil),
        )
    }

    instance.serving.Store(true)
}

func (instance *Registry) refuseDescriptionWhileServing(routeName string) {
    if false == instance.serving.Load() {
        return
    }

    exception.Panic(
        exception.NewError(
            "may not describe a route after the application started serving",
            map[string]any{
                "routeName": routeName,
            },
            nil,
        ),
    )
}

/* Get answers a copy of the descriptor, so a reader on the request path cannot write into the registry. */
func (instance *Registry) Get(routeName string) (Descriptor, bool) {
    descriptor, exists := instance.descriptorsByRoute[routeName]
    if false == exists {
        return Descriptor{}, false
    }

    return copyDescriptor(descriptor), true
}

/* describedRouteNames answers the names descriptors are filed under, sorted, so a refusal of the generator names the same route on every run. */
func (instance *Registry) describedRouteNames() []string {
    routeNames := make([]string, 0, len(instance.descriptorsByRoute))
    for routeName := range instance.descriptorsByRoute {
        routeNames = append(routeNames, routeName)
    }

    sort.Strings(routeNames)

    return routeNames
}
