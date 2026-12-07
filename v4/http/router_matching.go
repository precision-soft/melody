package http

import (
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
)

func (instance *Router) Match(method string, path string, host string, scheme string) (*httpcontract.MatchResult, bool) {
    handler, parameters, routeAttributes := instance.match(method, path, host, scheme)

    if nil == parameters {
        parameters = map[string]string{}
    }
    if nil == routeAttributes {
        routeAttributes = map[string]any{}
    }

    if nil == handler && 0 == len(routeAttributes) && true == requestPathIsRoutable(path) {
        if definition, declared := instance.routeRegistry.definitionOnlyFor(method, splitRequestPath(path)); true == declared {
            routeAttributes = copyRouteAttributes(definition.attributes)
            /* the kernel reads the methods beside no handler as a 405 */
            delete(routeAttributes, RouteAttributeMethods)
            routeAttributes[RouteAttributeDefinitionOnly] = true
        }
    }

    matchResult := &httpcontract.MatchResult{
        Handler:         handler,
        Parameters:      parameters,
        RouteAttributes: routeAttributes,
    }

    if nil == handler {
        return matchResult, false
    }

    return matchResult, true
}
