package openapi

import (
    nethttp "net/http"
    "reflect"
    "regexp"
    "sort"
    "strconv"
    "strings"

    "github.com/precision-soft/melody/v4/exception"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
)

/* pathItemMethods is every verb a path item can carry, in document order. */
var pathItemMethods = []string{
    nethttp.MethodGet,
    nethttp.MethodPost,
    nethttp.MethodPut,
    nethttp.MethodPatch,
    nethttp.MethodDelete,
    nethttp.MethodOptions,
    nethttp.MethodHead,
    nethttp.MethodTrace,
}

/* GenerateOptions is what one Generate call builds its document from; Servers, Tags and Security land at the document's top level as given. */
type GenerateOptions struct {
    Info             Info
    RouteDefinitions []httpcontract.RouteDefinition
    /* Registry describes the routes; nil generates every route undescribed. */
    Registry *Registry
    Servers  []Server
    Tags     []Tag
    Security []SecurityRequirement
}

/* Generate answers the document of the routes, or the refusal VerifyDescriptors answers for them. */
func Generate(options GenerateOptions) (*Document, error) {
    routeDefinitions := options.RouteDefinitions
    registry := options.Registry

    document := &Document{
        OpenApi:  "3.0.3",
        Info:     options.Info,
        Servers:  options.Servers,
        Tags:     options.Tags,
        Security: options.Security,
        Paths:    make(map[string]PathItem),
    }

    components := make(map[string]*Schema)
    componentNames := make(map[reflect.Type]string)

    if refusal := refuseDescriptionsOfNoRoute(routeDefinitions, registry); nil != refusal {
        return nil, refusal
    }

    if refusal := refuseDivergingParameterNames(routeDefinitions); nil != refusal {
        return nil, refusal
    }

    slotOwners := slotOwnersOf(routeDefinitions)

    if refusal := refuseSharedOperationIds(routeDefinitions, slotOwners); nil != refusal {
        return nil, refusal
    }

    for routeIndex, routeDefinition := range routeDefinitions {
        descriptor, hasDescriptor := describedRoute(routeDefinition, registry)

        requestType, refusal := resolveRequestType(routeDefinition, descriptor)
        if nil != refusal {
            return nil, refusal
        }

        methods := routeMethods(routeDefinition)

        for expansionIndex, expansion := range expandOptionalTailSegment(routeDefinition.Pattern(), routeDefinition.Requirements()) {
            path, pathParameters := convertPattern(expansion.pattern)

            pathItem := document.Paths[path]
            for _, method := range methods {
                /* a verb outside the eight the format models has no slot, so the route stays in the document with the verb named instead */
                if false == pathItemCarriesMethod(method) {
                    note := "the route also answers " + strings.ToUpper(method) + ", which an OpenAPI path item cannot describe"
                    if false == strings.Contains(pathItem.Description, note) {
                        if "" != pathItem.Description {
                            pathItem.Description = pathItem.Description + "; "
                        }
                        pathItem.Description = pathItem.Description + note
                    }

                    continue
                }

                owner := slotOwners[path+" "+strings.ToUpper(method)]
                if routeIndex != owner.routeIndex || expansionIndex != owner.expansionIndex {
                    continue
                }

                operationId := expandedOperationIdFor(routeDefinition.Name(), method, len(methods), expansion)

                operation := buildOperation(operationId, method, pathParameters, descriptor, hasDescriptor, requestType, components, componentNames)
                assignOperation(&pathItem, method, operation)
            }

            document.Paths[path] = pathItem
        }
    }

    securitySchemes := registrySecuritySchemes(registry)
    if 0 < len(components) || 0 < len(securitySchemes) {
        document.Components = &Components{}
        if 0 < len(components) {
            document.Components.Schemas = components
        }
        if 0 < len(securitySchemes) {
            document.Components.SecuritySchemes = securitySchemes
        }
    }

    return document, nil
}

/* VerifyDescriptors answers the refusal Generate would answer, so the application refuses a descriptor at boot instead of at the first read of the document. */
func VerifyDescriptors(routeDefinitions []httpcontract.RouteDefinition, registry *Registry) error {
    if refusal := refuseDescriptionsOfNoRoute(routeDefinitions, registry); nil != refusal {
        return refusal
    }

    if refusal := refuseDivergingParameterNames(routeDefinitions); nil != refusal {
        return refusal
    }

    if refusal := refuseSharedOperationIds(routeDefinitions, slotOwnersOf(routeDefinitions)); nil != refusal {
        return refusal
    }

    for _, routeDefinition := range routeDefinitions {
        descriptor, _ := describedRoute(routeDefinition, registry)

        if _, refusal := resolveRequestType(routeDefinition, descriptor); nil != refusal {
            return refusal
        }
    }

    return nil
}

func registrySecuritySchemes(registry *Registry) map[string]*SecurityScheme {
    if nil == registry {
        return nil
    }

    securitySchemes := make(map[string]*SecurityScheme, len(registry.securitySchemes))
    for schemeName, scheme := range registry.securitySchemes {
        copied := scheme
        securitySchemes[schemeName] = &copied
    }

    return securitySchemes
}

func describedRoute(routeDefinition httpcontract.RouteDefinition, registry *Registry) (Descriptor, bool) {
    if nil == registry || "" == routeDefinition.Name() {
        return Descriptor{}, false
    }

    return registry.Get(routeDefinition.Name())
}

func refuseDescriptionsOfNoRoute(routeDefinitions []httpcontract.RouteDefinition, registry *Registry) *exception.Error {
    if nil == registry {
        return nil
    }

    routeNames := make(map[string]struct{}, len(routeDefinitions))
    for _, routeDefinition := range routeDefinitions {
        if "" != routeDefinition.Name() {
            routeNames[routeDefinition.Name()] = struct{}{}
        }
    }

    for _, routeName := range registry.describedRouteNames() {
        if _, exists := routeNames[routeName]; true == exists {
            continue
        }

        message := "an openapi descriptor names a route the router does not carry"
        if "" == routeName {
            message = "an openapi descriptor is filed under an empty route name"
        }

        return exception.NewError(
            message,
            map[string]any{
                "routeName": routeName,
            },
            nil,
        )
    }

    for _, routeName := range registry.describedRouteNames() {
        for _, requirement := range registry.descriptorsByRoute[routeName].Security {
            for _, schemeName := range sortedRequirementSchemeNames(requirement) {
                if _, described := registry.securitySchemes[schemeName]; true == described {
                    continue
                }

                return exception.NewError(
                    "an openapi descriptor names a security scheme the registry does not describe",
                    map[string]any{
                        "routeName":  routeName,
                        "schemeName": schemeName,
                    },
                    nil,
                )
            }
        }
    }

    return nil
}

/* OpenAPI forbids two templated paths of one hierarchy under different parameter names (/items/{id} beside /items/{slug}), which the router serves apart by their requirements */
func refuseDivergingParameterNames(routeDefinitions []httpcontract.RouteDefinition) *exception.Error {
    type pathHolder struct {
        path      string
        routeName string
    }

    holders := make(map[string]pathHolder)

    for _, routeDefinition := range routeDefinitions {
        for _, expansion := range expandOptionalTailSegment(routeDefinition.Pattern(), routeDefinition.Requirements()) {
            path, _ := convertPattern(expansion.pattern)
            hierarchy := templateHierarchyOf(path)

            holder, held := holders[hierarchy]
            if false == held {
                holders[hierarchy] = pathHolder{path: path, routeName: routeDefinition.Name()}

                continue
            }

            if holder.path == path {
                continue
            }

            return exception.NewError(
                "two routes describe one openapi path under different parameter names; name the parameters alike",
                map[string]any{
                    "routeName":      routeDefinition.Name(),
                    "path":           path,
                    "otherRouteName": holder.routeName,
                    "otherPath":      holder.path,
                },
                nil,
            )
        }
    }

    return nil
}

func templateHierarchyOf(path string) string {
    segments := strings.Split(path, "/")
    for index, segment := range segments {
        if true == strings.HasPrefix(segment, "{") && true == strings.HasSuffix(segment, "}") {
            segments[index] = "{}"
        }
    }

    return strings.Join(segments, "/")
}

func sortedRequirementSchemeNames(requirement SecurityRequirement) []string {
    schemeNames := make([]string, 0, len(requirement))
    for schemeName := range requirement {
        schemeNames = append(schemeNames, schemeName)
    }

    sort.Strings(schemeNames)

    return schemeNames
}

/* resolveRequestType refuses a second source for the body: another type than the route declares, or a request body beside a type. */
func resolveRequestType(routeDefinition httpcontract.RouteDefinition, descriptor Descriptor) (reflect.Type, *exception.Error) {
    routeRequestType := routeDefinition.RequestType()

    if nil != descriptor.RequestBody && (nil != descriptor.RequestType || nil != routeRequestType) {
        return nil, exception.NewError(
            "the openapi descriptor describes a request body beside a request type",
            map[string]any{
                "routeName": routeDefinition.Name(),
            },
            nil,
        )
    }

    if nil != descriptor.RequestBody && false == routeTakesABody(routeDefinition) {
        return nil, exception.NewError(
            "the openapi descriptor describes a request body on a route of no method that takes one",
            map[string]any{
                "routeName": routeDefinition.Name(),
                "methods":   routeDefinition.Methods(),
            },
            nil,
        )
    }

    if nil == descriptor.RequestType {
        return routeRequestType, nil
    }

    if nil != routeRequestType && routeRequestType != descriptor.RequestType {
        return nil, exception.NewError(
            "the openapi descriptor names another request type than the route declares",
            map[string]any{
                "routeName": routeDefinition.Name(),
                "described": descriptor.RequestType.String(),
                "declared":  routeRequestType.String(),
            },
            nil,
        )
    }

    return descriptor.RequestType, nil
}

/* slotOwnersOf answers who holds each slot: the route the router would serve on that path, a mirror of an optional tail competing as the route it mirrors; decided before any operation is built, so a displaced route leaves no schema in the components */
func slotOwnersOf(routeDefinitions []httpcontract.RouteDefinition) map[string]slotOwner {
    slotOwners := make(map[string]slotOwner)

    for routeIndex, routeDefinition := range routeDefinitions {
        for expansionIndex, expansion := range expandOptionalTailSegment(routeDefinition.Pattern(), routeDefinition.Requirements()) {
            path, _ := convertPattern(expansion.pattern)

            for _, method := range routeMethods(routeDefinition) {
                if false == pathItemCarriesMethod(method) {
                    continue
                }

                /* two patterns converging on one path: the route the router would serve wins */
                slotKey := path + " " + strings.ToUpper(method)
                candidate := slotOwner{priority: routeDefinition.Priority(), routeIndex: routeIndex, expansionIndex: expansionIndex}
                if holder, held := slotOwners[slotKey]; true == held && false == routeOutranks(candidate, holder) {
                    continue
                }

                slotOwners[slotKey] = candidate
            }
        }
    }

    return slotOwners
}

/* refuseSharedOperationIds refuses two published operations under one operationId, which a method suffix or an optional tail's mirror can spell as another route's name */
func refuseSharedOperationIds(routeDefinitions []httpcontract.RouteDefinition, slotOwners map[string]slotOwner) *exception.Error {
    routeNameByOperationId := make(map[string]string)

    for routeIndex, routeDefinition := range routeDefinitions {
        methods := routeMethods(routeDefinition)

        for expansionIndex, expansion := range expandOptionalTailSegment(routeDefinition.Pattern(), routeDefinition.Requirements()) {
            path, _ := convertPattern(expansion.pattern)

            for _, method := range methods {
                if false == pathItemCarriesMethod(method) {
                    continue
                }

                owner := slotOwners[path+" "+strings.ToUpper(method)]
                if routeIndex != owner.routeIndex || expansionIndex != owner.expansionIndex {
                    continue
                }

                operationId := expandedOperationIdFor(routeDefinition.Name(), method, len(methods), expansion)
                if "" == operationId {
                    continue
                }

                if holder, held := routeNameByOperationId[operationId]; true == held {
                    return exception.NewError(
                        "two openapi operations share one operationId",
                        map[string]any{"operationId": operationId, "routeName": routeDefinition.Name(), "otherRouteName": holder},
                        nil,
                    )
                }

                routeNameByOperationId[operationId] = routeDefinition.Name()
            }
        }
    }

    return nil
}

/* slotOwner is what the generator remembers of the operation holding a slot */
type slotOwner struct {
    priority       int
    routeIndex     int
    expansionIndex int
}

/* routeMethods spells out a route with no method list as every verb a path item carries, since it answers all of them */
func routeMethods(routeDefinition httpcontract.RouteDefinition) []string {
    methods := routeDefinition.Methods()
    if 0 == len(methods) {
        return pathItemMethods
    }

    return methods
}

/* routeOutranks reports whether the router serves the candidate over the holder; registration order is the loop's order, so a later candidate of equal priority never does */
func routeOutranks(candidate slotOwner, holder slotOwner) bool {
    return candidate.priority > holder.priority
}

/* operationIdFor names an operation after its route; an unnamed route carries no operationId, the field being optional and two unnamed routes otherwise sharing one */
func operationIdFor(routeName string, method string, methodCount int) string {
    if "" == routeName {
        return ""
    }

    if methodCount <= 1 {
        return routeName
    }

    return routeName + "." + strings.ToLower(method)
}

/* an optional tail's mirror is the route's operation without its last parameter */
func expandedOperationIdFor(routeName string, method string, methodCount int, expansion patternExpansion) string {
    operationId := operationIdFor(routeName, method, methodCount)
    if false == expansion.omitsParameter || "" == operationId {
        return operationId
    }

    operationId = operationId + ".without"
    if "" != expansion.omittedParameter {
        operationId = operationId + "." + expansion.omittedParameter
    }

    return operationId
}

func routeTakesABody(routeDefinition httpcontract.RouteDefinition) bool {
    for _, method := range routeMethods(routeDefinition) {
        if true == methodAcceptsRequestBody(method) {
            return true
        }
    }

    return false
}

func methodAcceptsRequestBody(method string) bool {
    switch strings.ToUpper(method) {
    case nethttp.MethodGet, nethttp.MethodHead, nethttp.MethodDelete, nethttp.MethodOptions, nethttp.MethodTrace:
        return false
    default:
        return true
    }
}

func copyPathParameters(parameters []Parameter) []Parameter {
    if nil == parameters {
        return nil
    }

    copied := make([]Parameter, len(parameters))
    for index, parameter := range parameters {
        copied[index] = parameter
        if nil != parameter.Schema {
            schema := *parameter.Schema
            copied[index].Schema = &schema
        }
    }

    return copied
}

func buildOperation(
    operationId string,
    method string,
    pathParameters []Parameter,
    descriptor Descriptor,
    hasDescriptor bool,
    requestType reflect.Type,
    components map[string]*Schema,
    names map[reflect.Type]string,
) *Operation {
    /* the path parameters are copied per operation, so a post-processor writing into one method's parameter does not rewrite its sibling's */
    operation := &Operation{
        OperationId: operationId,
        Parameters:  copyPathParameters(pathParameters),
        Responses:   make(map[string]ResponseObject),
    }

    if nil != requestType && true == methodAcceptsRequestBody(method) {
        operation.RequestBody = &RequestBody{
            Required: true,
            Content: map[string]MediaType{
                "application/json": {Schema: schemaFromType(requestType, components, names)},
            },
        }
    }

    if true == hasDescriptor && nil != descriptor.RequestBody && true == methodAcceptsRequestBody(method) {
        /* each operation gets its own content map and schemas, as its own tags */
        operation.RequestBody = copyDescriptor(Descriptor{RequestBody: descriptor.RequestBody}).RequestBody
    }

    if true == hasDescriptor {
        operation.Summary = descriptor.Summary
        operation.Description = descriptor.Description

        if 0 < len(descriptor.Security) {
            operation.Security = copySecurityRequirements(descriptor.Security)
        }

        /* each operation gets its own tag slice, so a post-processor writing a tag into one method does not rewrite its sibling's */
        if 0 < len(descriptor.Tags) {
            operation.Tags = append([]string(nil), descriptor.Tags...)
        }

        /* the statuses are visited in sorted order: the first touch names a colliding component, so the order a descriptor lists its responses in never decides which type takes the bare name */
        responses := append([]ResponseDescription(nil), descriptor.Responses...)
        sort.SliceStable(responses, func(left int, right int) bool {
            return responses[left].Status < responses[right].Status
        })

        for _, response := range responses {
            status := response.Status

            /* the response description is required by the format, and a code outside the table answers an empty status text */
            description := nethttp.StatusText(status)
            if "" == description {
                description = "response"
            }

            operation.Responses[strconv.Itoa(status)] = ResponseObject{
                Description: description,
                Content: map[string]MediaType{
                    "application/json": {Schema: schemaFromType(response.Type, components, names)},
                },
            }
        }
    }

    if 0 == len(operation.Responses) {
        operation.Responses["default"] = ResponseObject{Description: "response"}
    }

    return operation
}

type patternExpansion struct {
    pattern          string
    omitsParameter   bool
    omittedParameter string
}

/* the router ends a route wherever only optional segments remain and "in: path" forbids "required: false", so the pattern is described once per prefix from which only optional segments remain, then whole */
func expandOptionalTailSegment(pattern string, requirements map[string]string) []patternExpansion {
    segments := strings.Split(pattern, "/")

    /* a catch-all ends the path and matches an empty rest unless its requirement refuses one, so it is an optional tail too */
    catchAllName, catchAllIndex := catchAllSegmentOf(segments)
    if 0 <= catchAllIndex {
        segments = segments[:catchAllIndex+1]
    }

    runStart := len(segments)
    parameterNames := make([]string, len(segments))
    for 0 < runStart {
        parameterName, optional := optionalTailParameterName(segments[runStart-1])
        if runStart-1 == catchAllIndex {
            parameterName = catchAllName
            optional = catchAllAdmitsAnEmptyRest(catchAllName, requirements)
        }
        if false == optional {
            break
        }

        runStart = runStart - 1
        parameterNames[runStart] = parameterName
    }

    expansions := make([]patternExpansion, 0, len(segments)-runStart+1)
    for prefixLength := runStart; prefixLength < len(segments); prefixLength = prefixLength + 1 {
        shortened := strings.Join(segments[:prefixLength], "/")
        if "" == shortened {
            shortened = "/"
        }

        expansions = append(expansions, patternExpansion{
            pattern:          shortened,
            omitsParameter:   true,
            omittedParameter: strings.Join(parameterNames[prefixLength:], "."),
        })
    }

    return append(expansions, patternExpansion{pattern: pattern})
}

/* catchAllSegmentOf answers the name convertPattern gives the first catch-all segment and its index, or -1 */
func catchAllSegmentOf(segments []string) (string, int) {
    for index, segment := range segments {
        if false == strings.HasPrefix(segment, "*") {
            continue
        }

        name := segment[1:]
        catchAll := index == len(segments)-1
        if true == strings.HasSuffix(name, "...") {
            name = strings.TrimSuffix(name, "...")
            catchAll = true
        }

        if false == catchAll {
            continue
        }

        if "" == name {
            name = "parameter" + strconv.Itoa(index)
        }

        return name, index
    }

    return "", -1
}

func catchAllAdmitsAnEmptyRest(name string, requirements map[string]string) bool {
    requirement, exists := requirements[name]
    if false == exists {
        return true
    }

    requiredRegex, compileErr := regexp.Compile("^(?:" + requirement + ")$")

    return nil == compileErr && true == requiredRegex.MatchString("")
}

func optionalTailParameterName(segment string) (string, bool) {
    if false == strings.HasPrefix(segment, ":") {
        return "", false
    }

    if false == strings.HasSuffix(segment, "?") {
        return "", false
    }

    return strings.TrimSuffix(segment[1:], "?"), true
}

func convertPattern(pattern string) (string, []Parameter) {
    segments := strings.Split(pattern, "/")

    var parameters []Parameter

    for index, segment := range segments {
        name := ""
        placeholder := false
        catchAll := false

        if true == strings.HasPrefix(segment, ":") {
            placeholder = true
            name = strings.TrimSuffix(segment[1:], "?")
        } else if true == strings.HasPrefix(segment, "*") {
            placeholder = true
            name = segment[1:]

            /* a catch-all ends the path the router matches, so the converted path stops there too */
            if true == strings.HasSuffix(name, "...") {
                name = strings.TrimSuffix(name, "...")
                catchAll = true
            }
            if index == len(segments)-1 {
                catchAll = true
            }
        }

        if false == placeholder {
            continue
        }

        if "" == name {
            name = "parameter" + strconv.Itoa(index)
        }

        segments[index] = "{" + name + "}"
        parameters = append(parameters, Parameter{
            Name:     name,
            In:       "path",
            Required: true,
            Schema:   &Schema{Type: "string"},
        })

        if true == catchAll {
            segments = segments[:index+1]

            break
        }
    }

    return strings.Join(segments, "/"), parameters
}

func pathItemCarriesMethod(method string) bool {
    switch strings.ToUpper(method) {
    case nethttp.MethodGet, nethttp.MethodPost, nethttp.MethodPut, nethttp.MethodPatch,
        nethttp.MethodDelete, nethttp.MethodOptions, nethttp.MethodHead, nethttp.MethodTrace:
        return true
    }

    return false
}

func assignOperation(pathItem *PathItem, method string, operation *Operation) {
    switch strings.ToUpper(method) {
    case nethttp.MethodGet:
        pathItem.Get = operation
    case nethttp.MethodPost:
        pathItem.Post = operation
    case nethttp.MethodPut:
        pathItem.Put = operation
    case nethttp.MethodPatch:
        pathItem.Patch = operation
    case nethttp.MethodDelete:
        pathItem.Delete = operation
    case nethttp.MethodOptions:
        pathItem.Options = operation
    case nethttp.MethodHead:
        pathItem.Head = operation
    case nethttp.MethodTrace:
        pathItem.Trace = operation
    }
}
