package http

import (
    "slices"
    "sort"
    "strconv"
    "strings"

    "github.com/precision-soft/melody/v4/exception"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal/routeseam"
)

func NewRouteRegistry() *RouteRegistry {
    return &RouteRegistry{
        routes:                  make([]route, 0),
        routeByName:             make(map[string]route),
        routeByDispatchIdentity: make(map[string]struct{}),
        definitionOnlyByPath:    make(map[string][]route),
    }
}

/* the kinds a route collision is recorded under: indistinguishable at dispatch, or claiming the same name */
const (
    BootCollisionKindHttpRoute     = "httpRoute"
    BootCollisionKindHttpRouteName = "httpRouteName"
)

/* RouteRegistry holds the routes in registration order, by name and by dispatch identity. */
type RouteRegistry struct {
    routes      []route
    routeByName map[string]route
    /* keyed by everything the matcher discriminates on, so two routes behind one key could never both be selected */
    routeByDispatchIdentity map[string]struct{}
    /* the definitions no handler answers, keyed by their segments, so an encoded separator cannot alias one */
    definitionOnlyByPath map[string][]route
    /* armed only for the boot window, by the application that owns the aggregated collision report */
    bootCollisionRecorder func(kind string, name string)
}

/* InstallBootCollisionRecorder arms the aggregated collision channel: a dispatch duplicate is recorded, the first registration winning, instead of panicking, so a boot reports every collision at once. A nil recorder restores the immediate refusal. */
func (instance *RouteRegistry) InstallBootCollisionRecorder(token routeseam.Token, recorder func(kind string, name string)) {
    if false == token.Valid() {
        exception.Panic(
            exception.NewError("route registry InstallBootCollisionRecorder is called by the framework only", nil, nil),
        )
    }

    instance.bootCollisionRecorder = recorder
}

func (instance *RouteRegistry) RouteDefinitions() []httpcontract.RouteDefinition {
    definitions := make([]httpcontract.RouteDefinition, 0, len(instance.routes))

    for _, routeValue := range instance.routes {
        definition := mapRouteToDefinition(routeValue)
        definitions = append(definitions, definition)
    }

    return definitions
}

func (instance *RouteRegistry) RouteDefinition(routeName string) (httpcontract.RouteDefinition, bool) {
    routeValue, exists := instance.routeByNameInternal(routeName)
    if false == exists {
        return &RouteDefinition{}, false
    }

    return mapRouteToDefinition(routeValue), true
}

func (instance *RouteRegistry) RouteDefinitionForUrlGeneration(routeName string) (httpcontract.UrlGenerationRouteDefinition, bool) {
    routeValue, exists := instance.routeByNameInternal(routeName)
    if false == exists {
        return nil, false
    }

    return newUrlGenerationRouteDefinition(routeValue), true
}

/* registerRoute answers whether the route was stored, since the caller puts the index of the last stored route in the matching tree. */
func (instance *RouteRegistry) registerRoute(routeValue route) bool {
    /* an exact dispatch duplicate is refused before anything is stored, since the second registration is unreachable */
    dispatchIdentity := routeDispatchIdentity(routeValue)
    if _, exists := instance.routeByDispatchIdentity[dispatchIdentity]; true == exists {
        if nil != instance.bootCollisionRecorder {
            instance.bootCollisionRecorder(BootCollisionKindHttpRoute, routeCollisionName(routeValue))

            return false
        }

        exception.Panic(
            exception.NewError(
                "route already registered with an identical pattern, methods, host, schemes, locales, requirements and priority; the later registration could never be dispatched",
                map[string]any{
                    "pattern":   routeValue.pattern,
                    "methods":   append([]string{}, routeValue.methods...),
                    "routeName": routeValue.name,
                },
                nil,
            ),
        )
    }

    instance.routes = append(instance.routes, routeValue)
    instance.routeByDispatchIdentity[dispatchIdentity] = struct{}{}

    if "" == routeValue.name {
        return true
    }

    if _, exists := instance.routeByName[routeValue.name]; true == exists {
        /* the route stays registered, since it is distinct at dispatch; the name keeps pointing at the first claimant */
        if nil != instance.bootCollisionRecorder {
            instance.bootCollisionRecorder(BootCollisionKindHttpRouteName, routeValue.name)

            return true
        }

        exception.Panic(
            exception.NewError(
                "route name already exists",
                map[string]any{
                    "routeName": routeValue.name,
                },
                nil,
            ),
        )
    }

    instance.routeByName[routeValue.name] = routeValue

    return true
}

/* routeCollisionName renders the route for the report as its methods and pattern. */
func routeCollisionName(routeValue route) string {
    methods := append([]string{}, routeValue.methods...)
    sort.Strings(methods)

    if 0 == len(methods) {
        return routeValue.pattern
    }

    return strings.Join(methods, ",") + " " + routeValue.pattern
}

/* routeDispatchIdentity renders the parts of a route the matcher distinguishes; the name and the defaults do not take part in matching. */
func routeDispatchIdentity(routeValue route) string {
    methods := append([]string{}, routeValue.methods...)
    sort.Strings(methods)

    schemes := append([]string{}, routeValue.schemes...)
    sort.Strings(schemes)

    locales := append([]string{}, routeValue.locales...)
    sort.Strings(locales)

    /* a parameter's name does not take part in matching, so it is read by its position */
    pattern, positionByName := routeDispatchPattern(routeValue.parts)

    requirements := make([]string, 0, len(routeValue.requirements))
    for requirementKey, requirement := range routeValue.requirements {
        if position, isParameter := positionByName[requirementKey]; true == isParameter {
            requirementKey = position
        }

        requirements = append(requirements, requirementKey+"="+requirement.String())
    }
    sort.Strings(requirements)

    identityParts := []string{
        pattern,
        strings.Join(methods, ","),
        routeValue.host,
        strings.Join(schemes, ","),
        strings.Join(locales, ","),
        strings.Join(requirements, ","),
        strconv.Itoa(routeValue.priority),
    }

    return strings.Join(identityParts, "\x00")
}

/* routeDispatchPattern renders the segments with each parameter named by its position, as the matcher reads them: an optional parameter, a wildcard segment and a catch-all, a last wildcard being one, stay apart */
func routeDispatchPattern(parts []string) (string, map[string]string) {
    rendered := make([]string, 0, len(parts))
    positionByName := make(map[string]string)

    for index, part := range parts {
        position := "$" + strconv.Itoa(index)

        if true == strings.HasPrefix(part, ":") {
            parameterName := strings.TrimSuffix(strings.TrimPrefix(part, ":"), "?")
            positionByName[parameterName] = position

            if true == strings.HasSuffix(part, "?") {
                rendered = append(rendered, ":"+position+"?")
            } else {
                rendered = append(rendered, ":"+position)
            }

            continue
        }

        if true == strings.HasPrefix(part, "*") {
            parameterName := strings.TrimSuffix(strings.TrimPrefix(part, "*"), "...")
            if "" != parameterName {
                positionByName[parameterName] = position
            }

            if true == strings.HasSuffix(part, "...") || index == len(parts)-1 {
                rendered = append(rendered, "*"+position+"...")
            } else {
                rendered = append(rendered, "*"+position)
            }

            continue
        }

        rendered = append(rendered, part)
    }

    return strings.Join(rendered, "/"), positionByName
}

func (instance *RouteRegistry) registerDefinitionOnly(routeValue route) {
    pathKey := strings.Join(routeValue.parts, "\x00")

    instance.definitionOnlyByPath[pathKey] = append(instance.definitionOnlyByPath[pathKey], routeValue)
}

/* definitionOnlyFor answers the definition no handler answers declared on these path segments for this method. */
func (instance *RouteRegistry) definitionOnlyFor(method string, pathSegments []string) (route, bool) {
    for _, routeValue := range instance.definitionOnlyByPath[strings.Join(pathSegments, "\x00")] {
        /* the key joins the segments with a byte a request segment can carry, so the segments are compared too */
        if true == slices.Equal(routeValue.parts, pathSegments) && true == matchesMethod(routeValue.methods, method) {
            return routeValue, true
        }
    }

    return route{}, false
}

func (instance *RouteRegistry) routeByNameInternal(routeName string) (route, bool) {
    routeValue, exists := instance.routeByName[routeName]
    return routeValue, exists
}

func (instance *RouteRegistry) routesInternal() []route {
    return instance.routes
}

var _ httpcontract.RouteRegistry = (*RouteRegistry)(nil)
