package http

import (
    "regexp"

    httpcontract "github.com/precision-soft/melody/v4/http/contract"
)

func newUrlGenerationRouteDefinition(routeValue route) *UrlGenerationRouteDefinition {
    return &UrlGenerationRouteDefinition{
        pattern:      routeValue.pattern,
        defaults:     routeValue.defaults,
        requirements: routeValue.requirements,
        locales:      routeValue.locales,
        host:         routeValue.host,
        schemes:      routeValue.schemes,
    }
}

type UrlGenerationRouteDefinition struct {
    pattern      string
    defaults     map[string]string
    requirements map[string]*regexp.Regexp
    locales      []string
    host         string
    schemes      []string
}

/* servedBehind judges a base as the router judges a request's scheme and host */
func (instance *UrlGenerationRouteDefinition) servedBehind(scheme string, host string) bool {
    return true == matchesScheme(instance.schemes, scheme) && true == matchesHost(instance.host, host)
}

func (instance *UrlGenerationRouteDefinition) Pattern() string {
    return instance.pattern
}

func (instance *UrlGenerationRouteDefinition) Defaults() map[string]string {
    copied := make(map[string]string, len(instance.defaults))
    for key, value := range instance.defaults {
        copied[key] = value
    }

    return copied
}

func (instance *UrlGenerationRouteDefinition) Requirements() map[string]*regexp.Regexp {
    copied := make(map[string]*regexp.Regexp, len(instance.requirements))
    for key, value := range instance.requirements {
        copied[key] = value
    }

    return copied
}

func (instance *UrlGenerationRouteDefinition) Locales() []string {
    return append([]string(nil), instance.locales...)
}

var _ httpcontract.UrlGenerationRouteDefinition = (*UrlGenerationRouteDefinition)(nil)
