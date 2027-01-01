package http

import (
    "net/textproto"
    "regexp"
    "slices"
    "sort"
    "strings"
    "sync/atomic"
    "unicode"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal"
)

func NewRouter() *Router {
    return NewRouterWithRouteRegistry(NewRouteRegistry())
}

func NewRouterWithRouteRegistry(routeRegistry *RouteRegistry) *Router {
    return &Router{
        routeRegistry: routeRegistry,
        routeTreeRoot: nil,
    }
}

/* Router holds the route tree and the registry it matches against. It is written at boot and read on the request path with no lock; the kernel raises serving when it builds its handler, and a registration after that is refused. */
type Router struct {
    routeRegistry *RouteRegistry
    routeTreeRoot *routeTreeNode
    /* raised by the kernel when it builds its handler; the registration doors read it and refuse. */
    serving atomic.Bool
}

func (instance *Router) RouteRegistry() httpcontract.RouteRegistry {
    return instance.routeRegistry
}

func (instance *Router) Handle(pattern string, handler httpcontract.Handler, options httpcontract.RouteOptions) {
    instance.addRoute(pattern, handler, options)
}

func (instance *Router) addRoute(pattern string, handler httpcontract.Handler, options httpcontract.RouteOptions) {
    instance.refuseRegistrationWhileServing(pattern)

    if nil == handler {
        exception.Panic(
            exception.NewError(
                "handler may not be nil",
                map[string]any{
                    "pattern": pattern,
                },
                nil,
            ),
        )
    }

    routeValue := buildRouteValue(pattern, handler, options)

    routeStored := instance.routeRegistry.registerRoute(routeValue)

    /* a route the registry declined is not put in the matching tree, whose entries must name their own stored route */
    if false == routeStored {
        return
    }

    routeIndex := len(instance.routeRegistry.routesInternal()) - 1

    if nil == instance.routeTreeRoot {
        instance.routeTreeRoot = &routeTreeNode{segment: ""}
    }

    patternSegments := routeValue.parts
    if 1 <= len(patternSegments) {
        patternSegments = patternSegments[1:]
    }

    instance.registerRouteInTree(instance.routeTreeRoot, patternSegments, routeIndex)
}

/* DeclareRouteDefinition publishes a named definition no handler answers; see .documentation/package/HTTP.md. */
func (instance *Router) DeclareRouteDefinition(pattern string, options httpcontract.RouteOptions) {
    instance.refuseRegistrationWhileServing(pattern)

    routeValue := buildRouteValue(pattern, nil, options)

    if false == instance.routeRegistry.registerRoute(routeValue) {
        return
    }

    instance.routeRegistry.registerDefinitionOnly(routeValue)
}

/* RoutesClaimingPath answers the routes a request on this path could reach, literal, parametrized or catch-all, whatever its method, host or scheme; a definition no handler answers is not one of them. */
func (instance *Router) RoutesClaimingPath(path string) []httpcontract.RouteDefinition {
    pathParts := splitRequestPath(path)

    pathSegments := pathParts
    if 1 <= len(pathSegments) {
        pathSegments = pathSegments[1:]
    }

    definitions := make([]httpcontract.RouteDefinition, 0)

    for _, index := range instance.findRouteCandidates(pathSegments) {
        routes := instance.routeRegistry.routesInternal()
        if 0 > index || len(routes) <= index {
            continue
        }

        routeValue := routes[index]

        parameters, matched := matchPath(routeValue, pathParts)
        if false == matched {
            continue
        }

        for key, defaultValue := range routeValue.defaults {
            if _, exists := parameters[key]; false == exists {
                parameters[key] = defaultValue
            }
        }

        if false == matchesLocale(routeValue.locales, parameters) {
            continue
        }

        definitions = append(definitions, mapRouteToDefinition(routeValue))
    }

    return definitions
}

/* buildRouteValue validates a declaration and renders the route the registry stores. */
func buildRouteValue(pattern string, handler httpcontract.Handler, options httpcontract.RouteOptions) route {
    /* an empty pattern, which joinPaths produces under a root group, splits as "/" does and registers the root route */
    parts := splitPath(pattern)
    normalizedPattern := strings.Join(parts, "/")

    requirements := make(map[string]*regexp.Regexp)
    requirementSources := map[string]string{}
    parameterNames := routeParameterNames(parts)
    for key, value := range options.Requirements {
        rejectUnusableRequirement(key, value, parameterNames, normalizedPattern)

        /* compiled alone first: an unbalanced parenthesis is an error here, while inside the group below it would escape the anchors */
        _, compileErr := regexp.Compile(value)

        /* the requirement must match the whole value, so it is wrapped in a non-capturing group before it is anchored: alternation binds looser than the anchors */
        patternValue := "^(?:" + value + ")$"

        var requiredRegex *regexp.Regexp
        if nil == compileErr {
            requiredRegex, compileErr = regexp.Compile(patternValue)
        }

        if nil != compileErr {
            exception.Panic(
                exception.NewError(
                    "route requirement regex is invalid",
                    map[string]any{
                        "pattern":       normalizedPattern,
                        "parameterName": key,
                        "regex":         value,
                    },
                    compileErr,
                ),
            )
        }

        requirements[key] = requiredRegex
        requirementSources[key] = value
    }

    defaults := map[string]string{}
    for key, value := range options.Defaults {
        if "" == key {
            rejectEmptyRouteKey("route default key may not be empty", normalizedPattern)
        }

        defaults[key] = value
    }

    rejectNonTrailingOptionalParameter(parts, normalizedPattern, defaults)
    rejectNonTrailingCatchAll(parts, normalizedPattern)
    rejectMalformedMethodsAndSchemes(options.Methods, options.Schemes, normalizedPattern)
    rejectUnreachableHost(options.Host, normalizedPattern)
    rejectDuplicateParameterName(parts, normalizedPattern)
    rejectForeignParameterSyntax(parts, normalizedPattern)
    rejectPercentEscapedStaticSegment(parts, normalizedPattern)
    rejectNonCanonicalSegment(parts, normalizedPattern)
    rejectIncoherentLocaleDeclaration(parts, normalizedPattern, options.Locales, defaults)
    rejectMalformedExposureAttributes(options.Attributes, options.Name, normalizedPattern)
    rejectReservedAttributes(options.Attributes, normalizedPattern)
    rejectRetiredAttributes(options.Attributes, normalizedPattern)
    rejectCsrfDisabledOnSafeOnlyRoute(options.Protection, options.Methods, normalizedPattern)
    rejectUnknownHmacCheckOrder(options.Protection.HmacCheckOrder, normalizedPattern)
    protection := options.Protection
    protection.SecurityHeadersDisabled = canonicalSecurityHeadersDisabled(options.Protection.SecurityHeadersDisabled, normalizedPattern)
    rejectMalformedRouteMaxBodyBytes(protection.MaxBodyBytes, normalizedPattern)

    attributes := map[string]any{}
    for key, value := range options.Attributes {
        if "" == key {
            rejectEmptyRouteKey("route attribute key may not be empty", normalizedPattern)
        }

        attributes[key] = value
    }

    if "" != options.Name {
        attributes[RouteAttributeName] = options.Name
    }
    attributes[RouteAttributePattern] = normalizedPattern
    methods := normalizeRouteMethods(options.Methods)
    if 0 < len(methods) {
        attributes[RouteAttributeMethods] = append([]string{}, methods...)
    }
    host := strings.ToLower(strings.TrimSpace(options.Host))
    if "" != host {
        attributes[RouteAttributeHost] = host
    }
    schemes := normalizeRouteSchemes(options.Schemes)
    if 0 < len(schemes) {
        attributes[RouteAttributeSchemes] = append([]string{}, schemes...)
    }
    if 0 < len(options.Locales) {
        attributes[RouteAttributeLocales] = append([]string{}, options.Locales...)
    }
    if false == routeProtectionTurnsNothingOff(protection) {
        attributes[RouteAttributeProtection] = protection
    }

    return route{
        name:               options.Name,
        pattern:            normalizedPattern,
        parts:              parts,
        handler:            handler,
        methods:            methods,
        host:               host,
        schemes:            schemes,
        requirements:       requirements,
        requirementSources: requirementSources,
        defaults:           defaults,
        locales:            append([]string{}, options.Locales...),
        priority:           options.Priority,
        attributes:         attributes,
        requestType:        options.RequestType,
    }
}

/* normalizeRouteSchemes answers the declared schemes trimmed and lowered, so the duplicate check compares them as the matcher does. */
func normalizeRouteSchemes(declaredSchemes []string) []string {
    if 0 == len(declaredSchemes) {
        return []string{}
    }

    schemes := make([]string, 0, len(declaredSchemes))
    for _, declaredScheme := range declaredSchemes {
        schemes = append(schemes, strings.ToLower(strings.TrimSpace(declaredScheme)))
    }

    return schemes
}

/* normalizeRouteMethods answers the declared methods in the upper case the kernel's HEAD fallback, its Allow header and the duplicate check compare them in. */
func normalizeRouteMethods(declaredMethods []string) []string {
    methods := make([]string, 0, len(declaredMethods))

    for _, declaredMethod := range declaredMethods {
        methods = append(methods, strings.ToUpper(strings.TrimSpace(declaredMethod)))
    }

    return methods
}

/* rejectDuplicateParameterName refuses a pattern that names one parameter twice, since the handler could read only one of the two values, and a parameter with no name, which would bind nothing. */
func rejectDuplicateParameterName(parts []string, normalizedPattern string) {
    seenParameterNames := map[string]struct{}{}

    for _, part := range parts {
        parameterName := ""

        if true == strings.HasPrefix(part, ":") {
            parameterName = strings.TrimSuffix(strings.TrimPrefix(part, ":"), "?")
        } else if true == strings.HasPrefix(part, "*") {
            parameterName = strings.TrimSuffix(strings.TrimPrefix(part, "*"), "...")
        } else {
            continue
        }

        if "" == parameterName {
            if true == strings.HasPrefix(part, "*") {
                /* an unnamed catch-all is the deliberate spelling of "swallow the rest and bind nothing" */
                continue
            }

            exception.Panic(
                exception.NewError(
                    "route parameter must be named",
                    map[string]any{
                        "pattern": normalizedPattern,
                        "segment": part,
                    },
                    nil,
                ),
            )
        }

        if _, exists := seenParameterNames[parameterName]; true == exists {
            exception.Panic(
                exception.NewError(
                    "route parameter name is declared twice in one pattern",
                    map[string]any{
                        "pattern":       normalizedPattern,
                        "parameterName": parameterName,
                    },
                    nil,
                ),
            )
        }

        seenParameterNames[parameterName] = struct{}{}
    }
}

/* rejectForeignParameterSyntax refuses a segment in a parameter syntax this router does not speak, such as "/users/{id}": the router binds ":name" and "*name...", and such a segment would be a literal that no real request matches. */
func rejectForeignParameterSyntax(parts []string, normalizedPattern string) {
    for _, part := range parts {
        if false == strings.HasPrefix(part, "{") {
            continue
        }

        if false == strings.HasSuffix(part, "}") {
            continue
        }

        exception.Panic(
            exception.NewError(
                "route parameter must be written as :name, not {name}",
                map[string]any{
                    "pattern": normalizedPattern,
                    "segment": part,
                },
                nil,
            ),
        )
    }
}

/* rejectPercentEscapedStaticSegment refuses a static segment carrying a %XX escape: statics are matched against the decoded segment, so "/a%20b" would be served only as "/a%2520b" */
func rejectPercentEscapedStaticSegment(parts []string, normalizedPattern string) {
    for _, part := range parts {
        if true == strings.HasPrefix(part, ":") || true == strings.HasPrefix(part, "*") {
            continue
        }

        for index := 0; index+2 < len(part); index++ {
            if '%' != part[index] || false == isHexDigit(part[index+1]) || false == isHexDigit(part[index+2]) {
                continue
            }

            exception.Panic(
                exception.NewError(
                    "route static segment must be written decoded, not percent-escaped",
                    map[string]any{
                        "pattern": normalizedPattern,
                        "segment": part,
                    },
                    nil,
                ),
            )
        }
    }
}

/* the kernel answers a request path with such a segment 400 before any route is matched, so the route would be served to nobody */
func rejectNonCanonicalSegment(parts []string, normalizedPattern string) {
    /* the first part is what stands before the leading slash; "/" alone is the root */
    segments := parts[1:]
    if 1 == len(segments) && "" == segments[0] {
        return
    }

    for _, segment := range segments {
        if "" != segment && "." != segment && ".." != segment {
            continue
        }

        exception.Panic(
            exception.NewError(
                "route pattern holds an empty, \".\" or \"..\" segment, which no served request path carries",
                map[string]any{"pattern": normalizedPattern, "segment": segment},
                nil,
            ),
        )
    }
}

func isHexDigit(character byte) bool {
    return ('0' <= character && '9' >= character) || ('a' <= character && 'f' >= character) || ('A' <= character && 'F' >= character)
}

func rejectIncoherentLocaleDeclaration(
    parts []string,
    normalizedPattern string,
    locales []string,
    defaults map[string]string,
) {
    _, patternCarriesLocale := routeParameterNames(parts)[RouteAttributeLocale]
    _, defaultCarriesLocale := defaults[RouteAttributeLocale]

    if 0 < len(locales) && false == patternCarriesLocale && false == defaultCarriesLocale {
        exception.Panic(
            exception.NewError(
                "route declares locales but neither its pattern nor its defaults supply "+RouteAttributeLocale,
                map[string]any{
                    "pattern": normalizedPattern,
                    "locales": append([]string{}, locales...),
                },
                nil,
            ),
        )
    }

    /* the default stands in for an omitted locale and is matched against the list as a client's would be */
    if 0 < len(locales) && true == defaultCarriesLocale && false == slices.Contains(locales, defaults[RouteAttributeLocale]) {
        exception.Panic(
            exception.NewError(
                "route default "+RouteAttributeLocale+" is not one of its locales, so it never matches",
                map[string]any{
                    "pattern": normalizedPattern,
                    "default": defaults[RouteAttributeLocale],
                    "locales": append([]string{}, locales...),
                },
                nil,
            ),
        )
    }

    if 0 < len(locales) && false == defaultCarriesLocale && true == slices.Contains(parts, ":"+RouteAttributeLocale+"?") {
        exception.Panic(
            exception.NewError(
                "route pattern makes "+RouteAttributeLocale+" optional without a default, so the omitted form never matches",
                map[string]any{
                    "pattern": normalizedPattern,
                    "locales": append([]string{}, locales...),
                },
                nil,
            ),
        )
    }

    if 0 == len(locales) && true == patternCarriesLocale {
        exception.Panic(
            exception.NewError(
                "route pattern carries "+RouteAttributeLocale+" but declares no locales to validate it against",
                map[string]any{
                    "pattern": normalizedPattern,
                },
                nil,
            ),
        )
    }
}

/* rejectReservedAttributes refuses the "_" prefix the framework's route and request attributes live under, so a route cannot publish a spoofed name or lose a value the kernel writes over it. */
func rejectReservedAttributes(attributes map[string]any, normalizedPattern string) {
    for key := range attributes {
        if true == strings.HasPrefix(key, "_") {
            exception.Panic(
                exception.NewError(
                    "route attribute key is reserved by the framework",
                    map[string]any{
                        "field":   "RouteOptions.Attributes",
                        "key":     key,
                        "pattern": normalizedPattern,
                    },
                    nil,
                ),
            )
        }
    }
}

/* a retired name is refused rather than ignored, since ignoring it would flip a route's check order without a word */
var retiredRouteAttributeSuccessors = map[string]string{
    "security.hmac.verifyBodyBeforeNonce": "RouteOptions.Protection.HmacCheckOrder",
}

func rejectRetiredAttributes(attributes map[string]any, normalizedPattern string) {
    for key := range attributes {
        successor, retired := retiredRouteAttributeSuccessors[key]
        if false == retired {
            continue
        }

        exception.Panic(
            exception.NewError(
                "route attribute is retired: declare "+successor,
                map[string]any{
                    "attribute": key,
                    "pattern":   normalizedPattern,
                },
                nil,
            ),
        )
    }
}

func rejectUnknownHmacCheckOrder(hmacCheckOrder httpcontract.HmacCheckOrder, normalizedPattern string) {
    switch hmacCheckOrder {
    case httpcontract.HmacCheckOrderInherited, httpcontract.HmacCheckOrderNonceFirst, httpcontract.HmacCheckOrderBodyFirst:
        return
    }

    exception.Panic(
        exception.NewError(
            "unknown route hmac check order",
            map[string]any{
                "field":   "RouteOptions.Protection.HmacCheckOrder",
                "value":   internal.BoundDiagnosticText(string(hmacCheckOrder)),
                "pattern": normalizedPattern,
            },
            nil,
        ),
    )
}

/* rejectCsrfDisabledOnSafeOnlyRoute refuses a switch that turns off a check the route's methods never meet. */
func rejectCsrfDisabledOnSafeOnlyRoute(protection httpcontract.RouteProtectionConfig, declaredMethods []string, normalizedPattern string) {
    if false == protection.CsrfDisabled || 0 == len(declaredMethods) {
        return
    }

    methods := normalizeRouteMethods(declaredMethods)
    for _, method := range methods {
        if false == IsSafeMethod(method) {
            return
        }
    }

    exception.Panic(
        exception.NewError(
            "route turns the csrf check off but serves only safe methods",
            map[string]any{
                "field":   "RouteOptions.Protection.CsrfDisabled",
                "pattern": normalizedPattern,
                "methods": methods,
            },
            nil,
        ),
    )
}

var routeMaxBodyBytesRule = bound.Rule[int]{Name: "RouteOptions.Protection.MaxBodyBytes", Minimum: 1}

/* rejectMalformedRouteMaxBodyBytes refuses an unlimited cap, since the large value is the door, and one below a byte. */
func rejectMalformedRouteMaxBodyBytes(maxBodyBytes bound.Count, normalizedPattern string) {
    if true == maxBodyBytes.IsAbsent() {
        return
    }

    _, resolveErr := bound.Resolve(maxBodyBytes, routeMaxBodyBytesRule)
    if nil == resolveErr {
        return
    }

    /* bound.Resolve refuses with an exception error */
    refusal := resolveErr.(*exception.Error)
    refusal.SetContextValue("pattern", normalizedPattern)

    exception.Panic(refusal)
}

/* canonicalSecurityHeadersDisabled answers the route's own copy of the header names in their canonical spelling, refusing a name the framework does not send and a name given twice, since either turns nothing off. */
func canonicalSecurityHeadersDisabled(declaredNames []string, normalizedPattern string) []string {
    if 0 == len(declaredNames) {
        return nil
    }

    securityHeaderNames := SecurityHeaderNames()
    canonicalNames := make([]string, 0, len(declaredNames))

    for _, declaredName := range declaredNames {
        canonicalName := textproto.CanonicalMIMEHeaderKey(strings.TrimSpace(declaredName))

        message := ""
        if false == slices.Contains(securityHeaderNames, canonicalName) {
            message = "route turns off a header the framework does not send"
        } else if true == slices.Contains(canonicalNames, canonicalName) {
            message = "route names a security header twice"
        }

        if "" != message {
            exception.Panic(
                exception.NewError(
                    message,
                    map[string]any{
                        "field":   "RouteOptions.Protection.SecurityHeadersDisabled",
                        "pattern": normalizedPattern,
                        "value":   internal.BoundDiagnosticText(declaredName),
                    },
                    nil,
                ),
            )
        }

        canonicalNames = append(canonicalNames, canonicalName)
    }

    return canonicalNames
}

/* rejectMalformedExposureAttributes refuses an exposure attribute that is not a bool, a zone that is not a string and an exposed route with no name, each of which would drop the route from the manifest it opted into. */
func rejectMalformedExposureAttributes(attributes map[string]any, routeName string, normalizedPattern string) {
    exposeValue, hasExpose := attributes[RouteAttributeExpose]
    if false == hasExpose {
        return
    }

    exposed, isBool := exposeValue.(bool)
    if false == isBool {
        exception.Panic(
            exception.NewError(
                "route expose attribute must be a bool",
                map[string]any{
                    "pattern": normalizedPattern,
                },
                nil,
            ),
        )
    }

    if false == exposed {
        return
    }

    if "" == routeName {
        exception.Panic(
            exception.NewError(
                "an exposed route must be named, since the manifest references it by name",
                map[string]any{
                    "pattern": normalizedPattern,
                },
                nil,
            ),
        )
    }

    zoneValue, hasZone := attributes[RouteAttributeZone]
    if false == hasZone {
        return
    }

    zone, isString := zoneValue.(string)
    if false == isString {
        exception.Panic(
            exception.NewError(
                "route zone attribute must be a string",
                map[string]any{
                    "pattern": normalizedPattern,
                },
                nil,
            ),
        )
    }

    if "" != zone && false == IsRouteZone(zone) {
        exception.Panic(
            exception.NewError(
                "route zone is not one of the declared zones",
                map[string]any{
                    "pattern":       normalizedPattern,
                    "zone":          zone,
                    "declaredZones": RouteZones(),
                },
                nil,
            ),
        )
    }
}

/* only a trailing optional parameter is allowed: an omitted optional elsewhere would let the url generator mint a path this router answers with 404 */
func rejectNonTrailingOptionalParameter(parts []string, normalizedPattern string, defaults map[string]string) {
    for index, part := range parts {
        if false == strings.HasPrefix(part, ":") {
            continue
        }

        if false == strings.HasSuffix(part, "?") {
            continue
        }

        if index == len(parts)-1 {
            continue
        }

        parameterName := strings.TrimSuffix(strings.TrimPrefix(part, ":"), "?")

        /* a non-empty default keeps the segment in every path the generator mints; an empty default leaves nothing to emit */
        if "" != defaults[parameterName] {
            continue
        }

        exception.Panic(
            exception.NewError(
                "optional route parameter must be the last pattern segment unless it has a default",
                map[string]any{
                    "pattern":       normalizedPattern,
                    "parameterName": parameterName,
                },
                nil,
            ),
        )
    }
}

/* rejectNonTrailingCatchAll refuses a catch-all before the last segment: it swallows the rest, so the segments after it never match */
func rejectNonTrailingCatchAll(parts []string, normalizedPattern string) {
    for index, part := range parts {
        if index == len(parts)-1 || false == strings.HasPrefix(part, "*") || false == strings.HasSuffix(part, "...") {
            continue
        }

        exception.Panic(
            exception.NewError(
                "catch-all route parameter must be the last pattern segment",
                map[string]any{
                    "pattern": normalizedPattern,
                    "segment": part,
                },
                nil,
            ),
        )
    }
}

func routeParameterNames(parts []string) map[string]struct{} {
    parameterNames := map[string]struct{}{}

    for _, part := range parts {
        if true == strings.HasPrefix(part, ":") {
            parameterNames[strings.TrimSuffix(strings.TrimPrefix(part, ":"), "?")] = struct{}{}
        } else if true == strings.HasPrefix(part, "*") {
            parameterNames[strings.TrimSuffix(strings.TrimPrefix(part, "*"), "...")] = struct{}{}
        }
    }

    delete(parameterNames, "")

    return parameterNames
}

func rejectEmptyRouteKey(message string, normalizedPattern string) {
    exception.Panic(
        exception.NewError(
            message,
            map[string]any{
                "pattern": normalizedPattern,
            },
            nil,
        ),
    )
}

/* rejectUnusableRequirement refuses what NewRequirements refuses, and a requirement on a parameter the pattern does not carry, which would constrain nothing */
func rejectUnusableRequirement(parameterName string, requirementPattern string, parameterNames map[string]struct{}, normalizedPattern string) {
    message := ""
    if "" == parameterName {
        message = "route requirement parameter name may not be empty"
    } else if "" == requirementPattern {
        message = "route requirement pattern may not be empty"
    } else if _, carried := parameterNames[parameterName]; false == carried {
        message = "route requirement names a parameter the pattern does not carry"
    }

    if "" == message {
        return
    }

    exception.Panic(
        exception.NewError(
            message,
            map[string]any{
                "pattern":       normalizedPattern,
                "parameterName": parameterName,
            },
            nil,
        ),
    )
}

/* rejectUnreachableHost refuses a host no request names, a url, a wildcard or a placeholder, which leaves the route unreachable */
func rejectUnreachableHost(declaredHost string, normalizedPattern string) {
    host := strings.TrimSpace(declaredHost)
    if false == strings.ContainsAny(host, "/\\*?#@{}") && false == strings.ContainsFunc(host, func(character rune) bool {
        return true == unicode.IsSpace(character) || true == unicode.IsControl(character)
    }) {
        return
    }

    exception.Panic(
        exception.NewError(
            "route host must be a host name, with a port or without",
            map[string]any{
                "pattern": normalizedPattern,
                "host":    internal.BoundDiagnosticText(declaredHost),
            },
            nil,
        ),
    )
}

/* rejectMalformedMethodsAndSchemes refuses a method that is not one token and a scheme the server never answers, either of which leaves the route unreachable */
func rejectMalformedMethodsAndSchemes(declaredMethods []string, declaredSchemes []string, normalizedPattern string) {
    for _, declaredMethod := range declaredMethods {
        if true == internal.IsMethodToken(strings.TrimSpace(declaredMethod)) {
            continue
        }

        exception.Panic(
            exception.NewError(
                "route method must be one http method token",
                map[string]any{
                    "pattern": normalizedPattern,
                    "method":  internal.BoundDiagnosticText(declaredMethod),
                },
                nil,
            ),
        )
    }

    for _, declaredScheme := range declaredSchemes {
        normalizedScheme := strings.ToLower(strings.TrimSpace(declaredScheme))
        if "http" == normalizedScheme || "https" == normalizedScheme {
            continue
        }

        exception.Panic(
            exception.NewError(
                "route scheme must be http or https",
                map[string]any{
                    "pattern": normalizedPattern,
                    "scheme":  internal.BoundDiagnosticText(declaredScheme),
                },
                nil,
            ),
        )
    }
}

func (instance *Router) registerRouteInTree(root *routeTreeNode, patternSegments []string, routeIndex int) {
    currentNode := root

    for segmentIndex, segment := range patternSegments {
        isLast := segmentIndex == len(patternSegments)-1

        if true == strings.HasPrefix(segment, ":") {
            parameterName := strings.TrimPrefix(segment, ":")
            isOptional := false
            if true == strings.HasSuffix(parameterName, "?") {
                isOptional = true
                parameterName = strings.TrimSuffix(parameterName, "?")
            }

            if true == isOptional {
                if true == instance.routeMayEndHere(patternSegments[segmentIndex:]) {
                    currentNode.routeIndices = append(currentNode.routeIndices, routeIndex)
                }
            }

            if nil == currentNode.parameterChild {
                currentNode.parameterChild = &routeTreeNode{segment: ":" + parameterName}
            }
            currentNode = currentNode.parameterChild

            if true == isLast {
                currentNode.routeIndices = append(currentNode.routeIndices, routeIndex)
            }

            continue
        }

        if true == strings.HasPrefix(segment, "*") {
            wildcardName := strings.TrimPrefix(segment, "*")
            isCatchAll := false
            if true == strings.HasSuffix(wildcardName, "...") {
                isCatchAll = true
                wildcardName = strings.TrimSuffix(wildcardName, "...")
            }
            if true == isLast {
                isCatchAll = true
            }

            if true == isCatchAll {
                if nil == currentNode.wildcardCatchAllChild {
                    currentNode.wildcardCatchAllChild = &routeTreeNode{segment: "*" + wildcardName + "..."}
                }
                currentNode.wildcardCatchAllChild.routeIndices = append(currentNode.wildcardCatchAllChild.routeIndices, routeIndex)
                return
            }

            if nil == currentNode.wildcardSegmentChild {
                currentNode.wildcardSegmentChild = &routeTreeNode{segment: "*" + wildcardName}
            }
            currentNode = currentNode.wildcardSegmentChild

            if true == isLast {
                currentNode.routeIndices = append(currentNode.routeIndices, routeIndex)
            }

            continue
        }

        if nil == currentNode.staticChildren {
            currentNode.staticChildren = make(map[string]*routeTreeNode)
        }

        childNode, exists := currentNode.staticChildren[segment]
        if false == exists {
            childNode = &routeTreeNode{segment: segment}
            currentNode.staticChildren[segment] = childNode
        }

        currentNode = childNode

        if true == isLast {
            currentNode.routeIndices = append(currentNode.routeIndices, routeIndex)
        }
    }
}

func (instance *Router) routeMayEndHere(remainingSegments []string) bool {
    if 0 == len(remainingSegments) {
        return true
    }

    for index, segment := range remainingSegments {
        if true == strings.HasPrefix(segment, ":") {
            parameterName := strings.TrimPrefix(segment, ":")
            if true == strings.HasSuffix(parameterName, "?") {
                continue
            }

            return false
        }

        if true == strings.HasPrefix(segment, "*") {
            wildcardName := strings.TrimPrefix(segment, "*")
            if true == strings.HasSuffix(wildcardName, "...") {
                return true
            }

            if index == len(remainingSegments)-1 {
                return true
            }

            return false
        }

        return false
    }

    return true
}

func (instance *Router) match(method string, path string, host string, scheme string) (httpcontract.Handler, map[string]string, map[string]any) {
    if false == requestPathIsRoutable(path) {
        return nil, nil, map[string]any{}
    }

    pathParts := splitRequestPath(path)

    pathSegments := pathParts
    if 1 <= len(pathSegments) {
        pathSegments = pathSegments[1:]
    }

    candidates := instance.findRouteCandidates(pathSegments)
    if 0 == len(candidates) {
        return nil, nil, map[string]any{}
    }

    bestHandler := httpcontract.Handler(nil)
    var bestParameters map[string]string
    var bestAttributes map[string]any

    allowedMethodsSet := make(map[string]struct{})
    bestPriority := 0
    bestIndex := -1
    hasBest := false

    for _, index := range candidates {
        if 0 > index {
            continue
        }
        if len(instance.routeRegistry.routesInternal()) <= index {
            continue
        }

        routeDefinition := instance.routeRegistry.routesInternal()[index]

        if false == matchesHost(routeDefinition.host, host) {
            continue
        }

        if false == matchesScheme(routeDefinition.schemes, scheme) {
            continue
        }

        parameters, matched := matchPath(routeDefinition, pathParts)
        if false == matched {
            continue
        }

        /* the defaults are merged before the locale gate reads them, since a default is how a route supplies a locale its url does not carry; the kernel reads the same merged map */
        for key, defaultValue := range routeDefinition.defaults {
            if _, exists := parameters[key]; false == exists {
                parameters[key] = defaultValue
            }
        }

        if false == matchesLocale(routeDefinition.locales, parameters) {
            continue
        }

        if false == matchesMethod(routeDefinition.methods, method) {
            for _, allowedMethod := range routeDefinition.methods {
                /* an empty method never matches and is not a valid Allow token */
                if "" == allowedMethod {
                    continue
                }

                allowedMethodsSet[allowedMethod] = struct{}{}
            }
            continue
        }

        /* priority first, then registration order; specificity is deliberately not a factor, as the RouteHandler contract states */
        if false == hasBest ||
            routeDefinition.priority > bestPriority ||
            (routeDefinition.priority == bestPriority && (0 > bestIndex || index < bestIndex)) {
            bestHandler = routeDefinition.handler
            bestParameters = parameters
            bestAttributes = routeDefinition.attributes
            bestPriority = routeDefinition.priority
            bestIndex = index
            hasBest = true
        }
    }

    if false == hasBest {
        if 0 < len(allowedMethodsSet) {
            allowedMethods := make([]string, 0)
            for methodName := range allowedMethodsSet {
                allowedMethods = append(allowedMethods, methodName)
            }
            sort.Strings(allowedMethods)

            attributes := make(map[string]any)
            attributes[RouteAttributeMethods] = allowedMethods

            return nil, nil, attributes
        }

        return nil, nil, map[string]any{}
    }

    /* the attributes are deep-copied, since the registry's map lives for the process; a pointer or a struct of the application's own inside stays shared */
    return bestHandler, bestParameters, copyRouteAttributes(bestAttributes)
}

func (instance *Router) findRouteCandidates(pathSegments []string) []int {
    result := make([]int, 0)

    if nil == instance.routeTreeRoot {
        return result
    }

    instance.routeTreeRoot.collectCandidates(pathSegments, 0, &result)

    return result
}

func (instance *routeTreeNode) collectCandidates(
    pathSegments []string,
    segmentIndex int,
    result *[]int,
) {
    if len(pathSegments) == segmentIndex {
        if 0 != len(instance.routeIndices) {
            *result = append(*result, instance.routeIndices...)
        }

        if nil != instance.wildcardCatchAllChild {
            if 0 != len(instance.wildcardCatchAllChild.routeIndices) {
                *result = append(*result, instance.wildcardCatchAllChild.routeIndices...)
            }
        }

        return
    }

    segment := pathSegments[segmentIndex]

    if nil != instance.staticChildren {
        child, exists := instance.staticChildren[segment]
        if true == exists {
            child.collectCandidates(pathSegments, segmentIndex+1, result)
        }
    }

    if nil != instance.parameterChild {
        instance.parameterChild.collectCandidates(pathSegments, segmentIndex+1, result)
    }

    if nil != instance.wildcardSegmentChild {
        instance.wildcardSegmentChild.collectCandidates(pathSegments, segmentIndex+1, result)
    }

    if nil != instance.wildcardCatchAllChild {
        if 0 != len(instance.wildcardCatchAllChild.routeIndices) {
            *result = append(*result, instance.wildcardCatchAllChild.routeIndices...)
        }
    }
}

var _ httpcontract.Router = (*Router)(nil)

/* freezeRouterForServing closes a router's registration doors once the kernel built its handler, through an unexported method, so only a router of this package can be frozen. */
func freezeRouterForServing(router httpcontract.Router) {
    freezable, isFreezable := router.(interface{ freezeForServing() })
    if false == isFreezable {
        return
    }

    freezable.freezeForServing()
}

func (instance *Router) freezeForServing() {
    instance.serving.Store(true)
}

/* refuseRegistrationWhileServing refuses a route registered after the kernel started serving, since a concurrent write to the route tree's maps is a fatal error. Routes are declared at boot. */
func (instance *Router) refuseRegistrationWhileServing(pattern string) {
    if false == instance.serving.Load() {
        return
    }

    exception.Panic(
        exception.NewError(
            "may not register a route after the http kernel started serving",
            map[string]any{
                "pattern": pattern,
            },
            nil,
        ),
    )
}
