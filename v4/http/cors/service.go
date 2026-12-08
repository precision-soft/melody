package cors

import (
    nethttp "net/http"
    "net/url"
    "strconv"
    "strings"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
)

type Service struct {
    allowOrigins     []string
    allowMethods     []string
    allowHeaders     []string
    exposeHeaders    []string
    allowCredentials bool
    maxAge           int
    allowOrigin      func(request httpcontract.Request, origin string) bool

    allowMethodsString  string
    allowHeadersString  string
    exposeHeadersString string
    maxAgeString        string
}

/* Config is what a cors service grants; the zero value grants no origin, and an origin list grants its entries the default methods and headers, without credentials, with a one-day preflight cache. */
type Config struct {
    /* AllowOrigins grants the origins it lists; nil or empty grants none, and every origin is granted by AllowOriginAll written out. */
    AllowOrigins     []string
    AllowMethods     []string
    AllowHeaders     []string
    ExposeHeaders    []string
    AllowCredentials bool

    /* MaxAge is the seconds a browser may cache a preflight answer, written as Access-Control-Max-Age: 86400 by default, at least 0, which tells the browser to cache nothing, unlimited refused. */
    MaxAge bound.Count

    /* AllowOrigin decides each origin alone, handed the request it came on, whose runtime is the door to the container and the context; a lookup it cannot make answers false, refusing the origin. It runs at each of the request, the middleware and the response doors, the last after the handler, so a lookup reads a store that answers fast or caches per request. */
    AllowOrigin func(request httpcontract.Request, origin string) bool

    /* SchemelessOriginsAdmitted admits an AllowOrigins entry without a scheme, "example.com" or "*.example.com", which matches that host under any scheme, http included; a credentialed service refuses one all the same. */
    SchemelessOriginsAdmitted bool
}

/* AllowOriginAll is the AllowOrigins entry that grants every origin; it stands alone and refuses credentials. */
const AllowOriginAll = "*"

const schemelessOriginRefusedMessage = "cors misconfiguration: an origin without a scheme admits that host under any scheme, http included; write it out, https://example.com or https://*.example.com, or set SchemelessOriginsAdmitted"

var maxAgeRule = bound.Rule[int]{
    Name:    "Config.MaxAge",
    Default: 86400,
    Minimum: 0,
}

/* NewService builds the service the config grants; a max age the rule refuses panics naming the field, and so does an origin without a scheme, which would admit that host under any scheme, http included, unless SchemelessOriginsAdmitted, and always on a credentialed service. A blank origin entry, an origin list beside AllowOrigin, which answers alone, and AllowOriginAll beside other entries, which it leaves dead, are refused too; nil or empty AllowOrigins grants no origin. */
func NewService(config Config) *Service {
    maxAge, maxAgeErr := bound.Resolve(config.MaxAge, maxAgeRule)
    if nil != maxAgeErr {
        exception.Panic(exception.FromError(maxAgeErr))
    }

    for index, origin := range config.AllowOrigins {
        if "" == strings.TrimSpace(origin) {
            exception.Panic(
                exception.NewError(
                    "cors misconfiguration: an allowOrigins entry is blank",
                    exceptioncontract.Context{"field": "Config.AllowOrigins", "index": index},
                    nil,
                ),
            )
        }
    }

    if 0 < len(config.AllowOrigins) && nil != config.AllowOrigin {
        exception.Panic(
            exception.NewError(
                "cors misconfiguration: allowOrigins is never read beside allowOrigin, which answers every origin alone",
                exceptioncontract.Context{"fields": []string{"Config.AllowOrigins", "Config.AllowOrigin"}},
                nil,
            ),
        )
    }

    if 1 < len(config.AllowOrigins) {
        for index, origin := range config.AllowOrigins {
            if AllowOriginAll == strings.TrimSpace(origin) {
                exception.Panic(
                    exception.NewError(
                        "cors misconfiguration: the wildcard '*' admits every origin, so the other allowOrigins entries are dead; write []string{\"*\"} alone",
                        exceptioncontract.Context{"field": "Config.AllowOrigins", "index": index},
                        nil,
                    ),
                )
            }
        }
    }

    for index, origin := range config.AllowOrigins {
        entry := normalizeOrigin(origin)
        if false == strings.Contains(entry, "://") {
            continue
        }

        if reason := unmatchableOriginReason(entry); "" != reason {
            exception.Panic(
                exception.NewError(
                    "cors misconfiguration: an allowOrigins entry matches no origin a browser sends, "+reason+"; write scheme://host, scheme://*.host or scheme://host:port",
                    exceptioncontract.Context{
                        "field": "Config.AllowOrigins",
                        "index": index,
                        "entry": entry,
                    },
                    nil,
                ),
            )
        }
    }

    if false == config.SchemelessOriginsAdmitted && false == config.AllowCredentials {
        for index, origin := range config.AllowOrigins {
            entry := strings.TrimSpace(origin)
            if AllowOriginAll == entry || true == strings.Contains(entry, "://") {
                continue
            }

            exception.Panic(
                exception.NewError(
                    schemelessOriginRefusedMessage,
                    exceptioncontract.Context{
                        "field": "Config.AllowOrigins",
                        "index": index,
                        "entry": entry,
                        "door":  "Config.SchemelessOriginsAdmitted",
                    },
                    nil,
                ),
            )
        }
    }

    allowOrigins := copyStrings(config.AllowOrigins)
    allowMethods := copyStrings(config.AllowMethods)
    allowHeaders := copyStrings(config.AllowHeaders)
    exposeHeaders := copyStrings(config.ExposeHeaders)

    /* a nil list takes the default list, Authorization included; an empty list is an expressed preference and grants none */
    if nil == allowMethods {
        allowMethods = defaultAllowMethodList()
    }

    if nil == allowHeaders {
        allowHeaders = defaultAllowHeaderList()
    }

    if true == config.AllowCredentials && nil == config.AllowOrigin {
        /* credentials with no origin to grant them to is refused at boot */
        if 0 == len(allowOrigins) {
            exception.Panic(
                exception.NewError(
                    "cors misconfiguration: allowCredentials cannot be true when no origin is allowed",
                    nil,
                    nil,
                ),
            )
        }

        for _, origin := range allowOrigins {
            if AllowOriginAll == strings.TrimSpace(origin) {
                exception.Panic(
                    exception.NewError(
                        "cors misconfiguration: allowCredentials cannot be true when allowOrigins contains wildcard '*'",
                        nil,
                        nil,
                    ),
                )
            }
        }

        for _, origin := range allowOrigins {
            entry := strings.TrimSpace(origin)
            if true == strings.Contains(entry, "://") {
                continue
            }

            exception.Panic(
                exception.NewError(
                    "cors misconfiguration: a credentialed service admits an origin without a scheme under any scheme, http included; write it out, https://example.com or https://*.example.com",
                    exceptioncontract.Context{
                        "field": "Config.AllowOrigins",
                        "entry": entry,
                    },
                    nil,
                ),
            )
        }
    }

    return &Service{
        allowOrigins:        allowOrigins,
        allowMethods:        allowMethods,
        allowHeaders:        allowHeaders,
        exposeHeaders:       exposeHeaders,
        allowCredentials:    config.AllowCredentials,
        maxAge:              maxAge.Value,
        allowOrigin:         config.AllowOrigin,
        allowMethodsString:  strings.Join(allowMethods, ", "),
        allowHeadersString:  strings.Join(allowHeaders, ", "),
        exposeHeadersString: strings.Join(exposeHeaders, ", "),
        maxAgeString:        strconv.Itoa(maxAge.Value),
    }
}

func defaultAllowMethodList() []string {
    return []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"}
}

func defaultAllowHeaderList() []string {
    return []string{"Origin", "Content-Type", "Accept", "Authorization"}
}

/* RestrictiveService is the credentialed preset for a known set of origins: GET, POST, PUT and DELETE, Content-Type and Authorization, a one-hour preflight cache. */
func RestrictiveService(allowedOrigins []string) *Service {
    return NewService(Config{
        AllowOrigins:     allowedOrigins,
        AllowMethods:     []string{"GET", "POST", "PUT", "DELETE"},
        AllowHeaders:     []string{"Content-Type", "Authorization"},
        ExposeHeaders:    []string{},
        AllowCredentials: true,
        MaxAge:           bound.Of(3600),
    })
}

func (instance *Service) AllowOrigins() []string      { return copyStrings(instance.allowOrigins) }
func (instance *Service) AllowMethods() []string      { return copyStrings(instance.allowMethods) }
func (instance *Service) AllowHeaders() []string      { return copyStrings(instance.allowHeaders) }
func (instance *Service) ExposeHeaders() []string     { return copyStrings(instance.exposeHeaders) }
func (instance *Service) AllowCredentials() bool      { return instance.allowCredentials }
func (instance *Service) MaxAge() int                 { return instance.maxAge }
func (instance *Service) AllowMethodsString() string  { return instance.allowMethodsString }
func (instance *Service) AllowHeadersString() string  { return instance.allowHeadersString }
func (instance *Service) ExposeHeadersString() string { return instance.exposeHeadersString }

/* OriginAllowed reads a scheme-less entry, "example.com" or "*.example.com", as admitting that host under any scheme, "http://" included; an entry that writes the scheme out has it compared. The frozen majors read entries identically. */
func (instance *Service) OriginAllowed(request httpcontract.Request, origin string) bool {
    if nil != instance.allowOrigin {
        if true == exception.IsNil(request) {
            exception.Panic(exception.NewError("cors.Service.OriginAllowed is handed no request", nil, nil))
        }

        return instance.allowOrigin(request, origin)
    }

    normalizedOrigin := normalizeOrigin(origin)
    originHost := extractOriginHost(normalizedOrigin)
    originScheme := extractOriginScheme(normalizedOrigin)

    for _, allowedOrigin := range instance.allowOrigins {
        normalizedAllowedOrigin := strings.TrimSpace(allowedOrigin)
        if "" == normalizedAllowedOrigin {
            continue
        }

        if AllowOriginAll == normalizedAllowedOrigin {
            return true
        }

        normalizedAllowedOrigin = normalizeOrigin(normalizedAllowedOrigin)

        if true == strings.EqualFold(normalizedOrigin, normalizedAllowedOrigin) {
            return true
        }

        wildcardScheme, wildcardSuffix, isSchemeWildcard := parseSchemeWildcard(normalizedAllowedOrigin)
        if true == isSchemeWildcard {
            if "" == originHost {
                continue
            }

            if false == strings.EqualFold(originScheme, wildcardScheme) {
                continue
            }

            allowedDomain := strings.ToLower(wildcardSuffix)
            if "" == allowedDomain {
                continue
            }

            suffix := "." + allowedDomain
            if true == strings.HasSuffix(originHost, suffix) {
                return true
            }

            continue
        }

        if true == strings.HasPrefix(normalizedAllowedOrigin, "*.") {
            if "" == originHost {
                continue
            }

            allowedDomain := strings.ToLower(strings.TrimPrefix(normalizedAllowedOrigin, "*."))
            if "" == allowedDomain {
                continue
            }

            suffix := "." + allowedDomain
            if true == strings.HasSuffix(originHost, suffix) {
                return true
            }

            continue
        }

        if "" != originHost && strings.ToLower(normalizedAllowedOrigin) == originHost {
            return true
        }
    }

    return false
}

func (instance *Service) ApplyResponseHeaders(origin string, headers nethttp.Header) {
    if nil == headers {
        return
    }

    headers.Set("Access-Control-Allow-Origin", origin)

    if true == instance.allowCredentials {
        headers.Set("Access-Control-Allow-Credentials", "true")
    }

    if "" != instance.exposeHeadersString {
        headers.Set("Access-Control-Expose-Headers", instance.exposeHeadersString)
    }

    addVaryOrigin(headers)
}

func (instance *Service) ApplyPreflightHeaders(origin string, headers nethttp.Header) {
    if nil == headers {
        return
    }

    instance.ApplyResponseHeaders(origin, headers)

    headers.Set("Access-Control-Allow-Methods", instance.allowMethodsString)
    headers.Set("Access-Control-Allow-Headers", instance.allowHeadersString)

    headers.Set("Access-Control-Max-Age", instance.maxAgeString)
}

func (instance *Service) IsPreflight(request httpcontract.Request) bool {
    if true == exception.IsNil(request) || nil == request.HttpRequest() {
        return false
    }

    if nethttp.MethodOptions != request.HttpRequest().Method {
        return false
    }

    return "" != request.HttpRequest().Header.Get("Access-Control-Request-Method")
}

func (instance *Service) RequestOrigin(request httpcontract.Request) string {
    if true == exception.IsNil(request) || nil == request.HttpRequest() {
        return ""
    }

    return request.HttpRequest().Header.Get("Origin")
}

/* requireService refuses a nil service at the door that would serve it, since a nil read as a default would grant every origin nobody configured. */
func requireService(service *Service, door string) {
    if nil == service {
        exception.Panic(
            exception.NewError(
                "the cors service is nil",
                exceptioncontract.Context{
                    "door": door,
                },
                nil,
            ),
        )
    }
}

func copyStrings(values []string) []string {
    if nil == values {
        return nil
    }

    return append([]string{}, values...)
}

/* unmatchableOriginReason answers why an entry naming its scheme never equals an Origin header, which is scheme://host with a port only when it is not the scheme's default; "" for an entry that can match */
func unmatchableOriginReason(entry string) string {
    index := strings.Index(entry, "://")
    scheme := strings.ToLower(entry[:index])
    rest := entry[index+len("://"):]

    if "" == scheme || false == isSchemeToken(scheme) {
        return "its scheme is not a scheme"
    }

    if true == strings.ContainsAny(rest, "/?#@") {
        return "it carries a path, a query, a fragment or user information"
    }

    host := rest
    port := ""
    if true == strings.HasPrefix(rest, "[") {
        closing := strings.Index(rest, "]")
        if -1 == closing {
            return "its host is not a host"
        }

        host = rest[:closing+1]
        if afterHost := rest[closing+1:]; "" != afterHost {
            if false == strings.HasPrefix(afterHost, ":") {
                return "its host is not a host"
            }

            port = afterHost[1:]
        }
    } else if colon := strings.LastIndex(rest, ":"); -1 != colon {
        host = rest[:colon]
        port = rest[colon+1:]
        if "" == port {
            return "its port is empty"
        }
    }

    if "" == strings.TrimPrefix(host, "*.") || true == strings.Contains(strings.TrimPrefix(host, "*."), "*") {
        return "its host is not a host"
    }

    if "" != port {
        if _, portErr := strconv.ParseUint(port, 10, 16); nil != portErr {
            return "its port is not a port"
        }

        if ("https" == scheme && "443" == port) || ("http" == scheme && "80" == port) {
            return "a browser leaves the scheme's default port out"
        }
    }

    return ""
}

func isSchemeToken(scheme string) bool {
    for index := 0; index < len(scheme); index++ {
        character := scheme[index]
        isLetter := 'a' <= character && character <= 'z'
        isOther := ('0' <= character && character <= '9') || '+' == character || '-' == character || '.' == character
        if false == isLetter && (0 == index || false == isOther) {
            return false
        }
    }

    return true
}

func normalizeOrigin(origin string) string {
    value := strings.TrimSpace(origin)
    if "" == value {
        return ""
    }

    return strings.TrimSuffix(value, "/")
}

/* extractOriginHost keeps the port the origin names, so an entry without a port grants only the portless spelling. */
func extractOriginHost(origin string) string {
    if "" == origin {
        return ""
    }

    parsedUrl, parseErr := url.Parse(origin)
    if nil != parseErr {
        return ""
    }

    host := parsedUrl.Host
    if "" == host {
        return ""
    }

    return strings.ToLower(host)
}

func extractOriginScheme(origin string) string {
    if "" == origin {
        return ""
    }

    parsedUrl, parseErr := url.Parse(origin)
    if nil != parseErr {
        return ""
    }

    return strings.ToLower(parsedUrl.Scheme)
}

/* parseSchemeWildcard recognizes a "<scheme>://*.suffix" pattern and answers its scheme and subdomain suffix. A scheme-less pattern is not a scheme wildcard. The port is significant in every suffix. */
func parseSchemeWildcard(pattern string) (string, string, bool) {
    index := strings.Index(pattern, "://")
    if -1 == index {
        return "", "", false
    }

    scheme := pattern[:index]
    if "" == scheme {
        return "", "", false
    }

    rest := pattern[index+len("://"):]
    if false == strings.HasPrefix(rest, "*.") {
        return "", "", false
    }

    return scheme, strings.TrimPrefix(rest, "*."), true
}

func addVaryOrigin(headers nethttp.Header) {
    for _, existing := range headers.Values("Vary") {
        for _, token := range strings.Split(existing, ",") {
            if "origin" == strings.ToLower(strings.TrimSpace(token)) {
                return
            }
        }
    }

    headers.Add("Vary", "Origin")
}
