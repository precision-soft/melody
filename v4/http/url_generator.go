package http

import (
    "fmt"
    "net/url"
    "slices"
    "strings"

    "github.com/precision-soft/melody/v4/config"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal"
)

/* UrlGeneratorConfig carries the public base GenerateUrl answers behind, empty for none; a base that is not an http or https url with a host name, or that carries user info, a query, a fragment or an empty, "." or ".." path segment, is refused. */
type UrlGeneratorConfig struct {
    PublicUrl string
}

func NewUrlGenerator(routeRegistry httpcontract.RouteRegistry, generatorConfig UrlGeneratorConfig) *UrlGenerator {
    publicUrl, publicUrlRefusal := internal.NormalizePublicUrl(generatorConfig.PublicUrl)
    if "" != publicUrlRefusal {
        exception.Panic(
            exception.NewError(
                "the public url is refused",
                exceptioncontract.Context{"field": "UrlGeneratorConfig.PublicUrl", "key": config.HttpPublicUrlKey, "value": internal.RedactUrlUserInfoForDiagnostics(generatorConfig.PublicUrl), "reason": publicUrlRefusal},
                nil,
            ),
        )
    }

    var publicBase *url.URL
    if "" != publicUrl {
        publicBase, _ = url.Parse(publicUrl)
    }

    return &UrlGenerator{
        routeRegistry: routeRegistry,
        publicBase:    publicBase,
    }
}

type UrlGenerator struct {
    routeRegistry httpcontract.RouteRegistry
    publicBase    *url.URL
}

func (instance *UrlGenerator) GeneratePath(routeName string, pathOptions httpcontract.PathOptions) (string, error) {
    generatedPath, generateErr := instance.generateRoutePath(routeName, pathOptions.Parameters)
    if nil != generateErr {
        return "", generateErr
    }

    return composeReference(url.URL{}, generatedPath, pathOptions), nil
}

func (instance *UrlGenerator) GenerateUrl(routeName string, pathOptions httpcontract.PathOptions) (string, error) {
    if nil == instance.publicBase {
        return "", exception.NewError(
            "an absolute url needs the public url",
            exceptioncontract.Context{"key": config.HttpPublicUrlKey, "routeName": routeName},
            nil,
        )
    }

    generatedPath, generateErr := instance.generateRoutePath(routeName, pathOptions.Parameters)
    if nil != generateErr {
        return "", generateErr
    }

    if definition, exists := instance.routeRegistry.RouteDefinitionForUrlGeneration(routeName); true == exists {
        own, isOwn := definition.(*UrlGenerationRouteDefinition)
        if true == isOwn && false == own.servedBehind(instance.publicBase.Scheme, instance.publicBase.Host) {
            return "", exception.NewError(
                "the route is not served behind the public url: it is bound to another host or scheme",
                exceptioncontract.Context{
                    "key":          config.HttpPublicUrlKey,
                    "routeName":    routeName,
                    "publicScheme": instance.publicBase.Scheme,
                    "publicHost":   instance.publicBase.Host,
                    "routeHost":    own.host,
                    "routeSchemes": own.schemes,
                },
                nil,
            )
        }
    }

    return composeReference(url.URL{Scheme: instance.publicBase.Scheme, Host: instance.publicBase.Host}, instance.publicBase.EscapedPath()+generatedPath, pathOptions), nil
}

/* escapeStaticSegment escapes the bytes a path may not carry raw: one of them left raw makes url.URL drop the whole escaped path, and with it a parameter's encoded slash. A static carries no %XX escape, so its percent signs are literal. */
func escapeStaticSegment(segment string) string {
    var builder strings.Builder

    for index := 0; index < len(segment); index++ {
        character := segment[index]

        if ('a' <= character && 'z' >= character) || ('A' <= character && 'Z' >= character) || ('0' <= character && '9' >= character) ||
            0 <= strings.IndexByte("-._~!$&'()*+,;=:@[]", character) {
            builder.WriteByte(character)

            continue
        }

        _, _ = fmt.Fprintf(&builder, "%%%02X", character)
    }

    return builder.String()
}

/* composeReference writes the escaped path, the query without its empty key and the fragment through url.URL, so each part is escaped where it stands. */
func composeReference(reference url.URL, escapedPath string, pathOptions httpcontract.PathOptions) string {
    reference.Path, _ = url.PathUnescape(escapedPath)
    reference.RawPath = escapedPath

    queryValues := url.Values{}
    for key, values := range pathOptions.Query {
        if "" == key {
            continue
        }

        for _, value := range values {
            queryValues.Add(key, value)
        }
    }

    reference.RawQuery = queryValues.Encode()
    reference.Fragment = pathOptions.Fragment

    return reference.String()
}

func (instance *UrlGenerator) generateRoutePath(routeName string, parameters map[string]string) (string, error) {
    routeDefinition, exists := instance.routeRegistry.RouteDefinitionForUrlGeneration(routeName)
    if false == exists {
        return "", exception.NewError(
            "route not found",
            exceptioncontract.Context{
                "routeName": routeName,
            },
            nil,
        )
    }

    patternParts := splitPath(routeDefinition.Pattern())
    resultParts := make([]string, 0, len(patternParts))

    defaults := routeDefinition.Defaults()
    requirements := routeDefinition.Requirements()

    /* the locale the router's gate will read: the emitted segment, else the route's default */
    generatedLocale, localeGenerated := "", false

    for index, part := range patternParts {
        if 0 == index {
            continue
        }

        if true == strings.HasPrefix(part, ":") {
            parameterName := strings.TrimPrefix(part, ":")
            isOptional := false
            if true == strings.HasSuffix(parameterName, "?") {
                isOptional = true
                parameterName = strings.TrimSuffix(parameterName, "?")
            }

            value, exists := parameters[parameterName]
            if false == exists {
                defaultValue, hasDefault := defaults[parameterName]
                if true == hasDefault {
                    value = defaultValue
                    exists = true
                }
            } else if "" == value {
                /* a non-empty default also fills in for a parameter supplied empty, which is what lets rejectNonTrailingOptionalParameter admit a non-trailing optional */
                defaultValue, hasDefault := defaults[parameterName]
                if true == hasDefault && "" != defaultValue {
                    value = defaultValue
                }
            }

            if false == exists {
                if true == isOptional {
                    continue
                }

                return "", exception.NewError(
                    "route parameter missing",
                    exceptioncontract.Context{
                        "routeName":           routeName,
                        "parameterName":       parameterName,
                        "availableParameters": diagnosticParameterNames(parameters),
                    },
                    nil,
                )
            }

            if "" == value {
                if true == isOptional {
                    continue
                }

                /* matchPath refuses an empty segment for a named parameter */
                return "", exception.NewError(
                    "route parameter may not be empty",
                    exceptioncontract.Context{
                        "routeName":     routeName,
                        "parameterName": parameterName,
                    },
                    nil,
                )
            }

            if true == strings.Contains(value, "/") {
                /* a ":param" spans one path segment, so a slash is refused rather than escaped as "%2F", a spelling a proxy in front may decode into a separator; the single-segment wildcard branch below refuses it the same way */
                return "", exception.NewError(
                    "route parameter value cannot contain slash",
                    exceptioncontract.Context{
                        "routeName":     routeName,
                        "parameterName": parameterName,
                        "value":         internal.BoundDiagnosticText(value),
                    },
                    nil,
                )
            }

            if regex, exists := requirements[parameterName]; true == exists {
                if false == regex.MatchString(value) {
                    return "", exception.NewError(
                        "route parameter requirement failed",
                        exceptioncontract.Context{
                            "routeName":     routeName,
                            "parameterName": parameterName,
                            "value":         internal.BoundDiagnosticText(value),
                        },
                        nil,
                    )
                }
            }

            if RouteAttributeLocale == parameterName {
                generatedLocale, localeGenerated = value, true
            }

            resultParts = append(resultParts, url.PathEscape(value))

            continue
        }

        if true == strings.HasPrefix(part, "*") {
            wildcardName := strings.TrimPrefix(part, "*")
            isCatchAll := false
            if true == strings.HasSuffix(wildcardName, "...") {
                isCatchAll = true
                wildcardName = strings.TrimSuffix(wildcardName, "...")
            }

            if len(patternParts)-1 == index {
                isCatchAll = true
            }

            value := ""
            hasValue := false
            if "" != wildcardName {
                value, hasValue = parameters[wildcardName]
                if false == hasValue {
                    defaultValue, hasDefault := defaults[wildcardName]
                    if true == hasDefault {
                        value = defaultValue
                        hasValue = true
                    }
                } else if "" == value && false == isCatchAll {
                    /* a single-segment wildcard spans one segment as a named parameter does, so a non-empty default fills in for a value supplied empty, as it does there */
                    defaultValue, hasDefault := defaults[wildcardName]
                    if true == hasDefault && "" != defaultValue {
                        value = defaultValue
                    }
                }
            }

            if false == isCatchAll {
                if "" == wildcardName {
                    return "", exception.NewError(
                        "wildcard segment must be named for url generation",
                        exceptioncontract.Context{
                            "routeName": routeName,
                            "pattern":   routeDefinition.Pattern(),
                        },
                        nil,
                    )
                }

                if false == hasValue {
                    return "", exception.NewError(
                        "wildcard parameter missing",
                        exceptioncontract.Context{
                            "routeName":           routeName,
                            "parameterName":       wildcardName,
                            "availableParameters": diagnosticParameterNames(parameters),
                        },
                        nil,
                    )
                }

                if "" == value {
                    /* an empty value would leave an empty segment, a "//" the kernel refuses before it routes, so emitting one would mint a url this router does not serve, as for a named parameter */
                    return "", exception.NewError(
                        "wildcard parameter may not be empty",
                        exceptioncontract.Context{
                            "routeName":     routeName,
                            "parameterName": wildcardName,
                        },
                        nil,
                    )
                }

                if true == strings.Contains(value, "/") {
                    return "", exception.NewError(
                        "wildcard segment value cannot contain slash",
                        exceptioncontract.Context{
                            "routeName":     routeName,
                            "parameterName": wildcardName,
                            "value":         internal.BoundDiagnosticText(value),
                        },
                        nil,
                    )
                }

                if regex, exists := requirements[wildcardName]; true == exists {
                    if false == regex.MatchString(value) {
                        return "", exception.NewError(
                            "wildcard parameter requirement failed",
                            exceptioncontract.Context{
                                "routeName":     routeName,
                                "parameterName": wildcardName,
                                "value":         internal.BoundDiagnosticText(value),
                            },
                            nil,
                        )
                    }
                }

                if RouteAttributeLocale == wildcardName {
                    generatedLocale, localeGenerated = value, true
                }

                resultParts = append(resultParts, url.PathEscape(value))

                continue
            }

            if "" == wildcardName {
                if false == hasValue {
                    value = ""
                    hasValue = true
                }
            }

            catchAllSegments := make([]string, 0)
            if true == hasValue {
                for _, segment := range strings.Split(value, "/") {
                    if "" == segment {
                        continue
                    }

                    catchAllSegments = append(catchAllSegments, segment)
                }
            }

            if regex, exists := requirements[wildcardName]; true == exists {
                /* the requirement is tested on the remainder matchPath receives, the non-empty segments joined by "/", so "a//b" is checked as "a/b" */
                if false == regex.MatchString(strings.Join(catchAllSegments, "/")) {
                    return "", exception.NewError(
                        "catch-all parameter requirement failed",
                        exceptioncontract.Context{
                            "routeName":     routeName,
                            "parameterName": wildcardName,
                            "value":         internal.BoundDiagnosticText(value),
                        },
                        nil,
                    )
                }
            }

            if RouteAttributeLocale == wildcardName && 0 < len(catchAllSegments) {
                generatedLocale, localeGenerated = strings.Join(catchAllSegments, "/"), true
            }

            for _, segment := range catchAllSegments {
                resultParts = append(resultParts, escapeCatchAllSegment(segment))
            }

            /* a catch-all is terminal in registration and matching, so nothing after it is emitted */
            break
        }

        resultParts = append(resultParts, escapeStaticSegment(part))
    }

    if false == localeGenerated {
        generatedLocale = defaults[RouteAttributeLocale]
    }

    if locales := routeDefinition.Locales(); false == matchesLocale(locales, map[string]string{RouteAttributeLocale: generatedLocale}) {
        return "", exception.NewError(
            "route locale is not one the route serves",
            exceptioncontract.Context{
                "routeName": routeName,
                "locale":    internal.BoundDiagnosticText(generatedLocale),
                "locales":   locales,
            },
            nil,
        )
    }

    if 0 == len(resultParts) {
        return "/", nil
    }

    generatedPath := "/" + strings.Join(resultParts, "/")

    /* a "." or ".." segment, or a space at the path's end, is a path the kernel refuses as non-canonical; judged as the kernel judges it, an encoded separator kept inside its segment */
    if _, decodeErr := url.PathUnescape(generatedPath); nil != decodeErr || false == requestPathIsCanonical(RequestPathAsRouted(generatedPath)) {
        return "", exception.NewError(
            "generated path is not one the router serves",
            exceptioncontract.Context{
                "routeName":  routeName,
                "pattern":    internal.BoundDiagnosticText(routeDefinition.Pattern()),
                "parameters": diagnosticParameterNames(parameters),
            },
            nil,
        )
    }

    return generatedPath, nil
}

var _ httpcontract.UrlGenerator = (*UrlGenerator)(nil)

/* diagnosticParameterNames names the supplied parameters without their values, which may carry a secret such as a reset token */
func diagnosticParameterNames(parameters map[string]string) []string {
    names := make([]string, 0, len(parameters))
    for name := range parameters {
        names = append(names, internal.BoundDiagnosticText(name))
    }

    slices.Sort(names)

    return names
}

/* escapeCatchAllSegment reads back the %2F and %25 the matcher writes for a slash and a percent sign decoded inside one segment, any other percent sign kept as written, so a bound catch-all generates the path it was bound from */
func escapeCatchAllSegment(segment string) string {
    decoded := strings.Builder{}
    for index := 0; index < len(segment); index++ {
        if '%' == segment[index] && index+2 < len(segment) {
            switch segment[index+1 : index+3] {
            case "2F":
                decoded.WriteByte('/')
                index = index + 2

                continue
            case "25":
                decoded.WriteByte('%')
                index = index + 2

                continue
            }
        }

        decoded.WriteByte(segment[index])
    }

    return url.PathEscape(decoded.String())
}
