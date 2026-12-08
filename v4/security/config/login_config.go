package config

import (
    stdpath "path"
    "strings"
    "unicode"

    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/http"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    httpmiddleware "github.com/precision-soft/melody/v4/http/middleware"
    "github.com/precision-soft/melody/v4/internal"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    "github.com/precision-soft/melody/v4/security"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

/* LoginConfig declares the firewall's sign-in door, which the firewall serves on kernel.request before access control; the zero value declares none. Path and Handler are mandatory together, every other field has a working default. No route may claim the door's path. */
type LoginConfig struct {
    /* Path is the door's literal path, "/" first and canonical. */
    Path string

    Handler securitycontract.LoginHandler

    /* Name is the route name the url generator and the manifest resolve the door by; security.<firewall>.login when left out. */
    Name string

    /* Attributes are the door's route attributes, ExposedRouteAttributes among them, under the rules of a route's. */
    Attributes map[string]any

    /* Authenticator reads the credentials before Handler runs, and the door then rotates the session id; nil hands Handler the token source's token, and Handler rotates. An authenticator, or a Handler, that could not check the credential is answered 503 with the firewall's Retry-After. With an authenticator the door reads the session before it, and a session its storage could not load or rotate is answered 503 with the firewall's Retry-After, reason session_unavailable. */
    Authenticator securitycontract.Authenticator

    /* Methods are what the door serves, POST when left out; a safe method is refused, since a state change on one is forgeable by a link. */
    Methods []string

    /* TargetPath is where an html client is redirected when Handler answers no response, "/" when left out; a path within the application. */
    TargetPath string

    /* CsrfDisabled turns the door's forgery check off, the stated other origin refused without a session cookie included; a trusted origin in FirewallConfig.Csrf.TrustedOrigins is the narrower door. */
    CsrfDisabled bool

    /* Limiter meters the door's own requests before they authenticate, credential guessing bounded per key, and the firewall's csrf token requests under the same key; a door without one is refused unless LimiterDisabled. */
    Limiter httpcontract.RateLimiter

    /* LimiterDisabled declares the door unmetered on purpose, a limiter in front of the application metering it and the firewall's csrf token path; refused beside a Limiter or a LimiterConfig. */
    LimiterDisabled bool

    /* LimiterConfig declares the key and the answer of Limiter, and is refused without it; the csrf token door's GET carries no body, so a key read from the submitted credentials puts every token request on one key. Without a KeyExtractor or a ClientIpResolver the door keys on httpmiddleware.KernelAttestedClientIp, the client the kernel's ForwardedHeadersPolicy attests; pass DefaultClientIp to key on the direct peer. */
    LimiterConfig httpmiddleware.RateLimitConfig
}

/* LogoutConfig declares the firewall's sign-out door, on the terms of LoginConfig; the door reads the request's session before Handler, a session its storage could not load answered 503 with the firewall's Retry-After and Handler not run, and ends it, and any session Handler rotated or published, once Handler returned. */
type LogoutConfig struct {
    Path string

    Handler securitycontract.LogoutHandler

    /* Name is security.<firewall>.logout when left out. */
    Name string

    Attributes map[string]any

    Methods []string

    TargetPath string

    CsrfDisabled bool
}

/* firewallDoorPathClaimer is the part of a matcher that can say at boot which paths it selects. */
type firewallDoorPathClaimer = securitycontract.PathClaimer

type firewallDoorDeclaration struct {
    label             string
    declared          bool
    attributes        map[string]any
    path              string
    handlerAbsent     bool
    methods           []string
    targetPath        string
    authenticatorNil  bool
    limiterAbsent     bool
    limiterConfigured bool
    limiterRequired   bool
    limiterDisabled   bool
}

func loginDoorDeclaration(config LoginConfig) firewallDoorDeclaration {
    limiterConfigured := nil != config.LimiterConfig.KeyExtractor || nil != config.LimiterConfig.OnLimitExceeded || nil != config.LimiterConfig.ClientIpResolver

    return firewallDoorDeclaration{
        label: "Login",
        /* a typed-nil handler counts as declared, so the check names it instead of the door vanishing */
        declared:          "" != config.Path || nil != config.Handler || "" != config.Name || 0 != len(config.Attributes) || nil != config.Authenticator || 0 != len(config.Methods) || "" != config.TargetPath || true == config.CsrfDisabled || nil != config.Limiter || true == limiterConfigured || true == config.LimiterDisabled,
        path:              config.Path,
        attributes:        config.Attributes,
        handlerAbsent:     true == exception.IsNil(config.Handler),
        methods:           config.Methods,
        targetPath:        config.TargetPath,
        authenticatorNil:  nil != config.Authenticator && true == exception.IsNil(config.Authenticator),
        limiterAbsent:     true == exception.IsNil(config.Limiter),
        limiterConfigured: limiterConfigured || (nil != config.Limiter && true == exception.IsNil(config.Limiter)),
        limiterRequired:   true,
        limiterDisabled:   config.LimiterDisabled,
    }
}

func logoutDoorDeclaration(config LogoutConfig) firewallDoorDeclaration {
    return firewallDoorDeclaration{
        label:         "Logout",
        declared:      "" != config.Path || nil != config.Handler || "" != config.Name || 0 != len(config.Attributes) || 0 != len(config.Methods) || "" != config.TargetPath || true == config.CsrfDisabled,
        path:          config.Path,
        attributes:    config.Attributes,
        handlerAbsent: true == exception.IsNil(config.Handler),
        methods:       config.Methods,
        targetPath:    config.TargetPath,
        limiterAbsent: true,
    }
}

func validateFirewallDoors(declaration firewallDeclaration) error {
    login := loginDoorDeclaration(declaration.config.Login)
    logout := logoutDoorDeclaration(declaration.config.Logout)

    for _, door := range []firewallDoorDeclaration{login, logout} {
        if false == door.declared {
            continue
        }

        if doorErr := validateFirewallDoor(declaration.name, door); nil != doorErr {
            return doorErr
        }
    }

    if true == login.declared && true == logout.declared && security.FirewallDoorPathForm(login.path) == security.FirewallDoorPathForm(logout.path) {
        return firewallDoorRefusal("the login and logout paths of a firewall may not coincide", declaration.name, "FirewallConfig.Logout.Path", login.path)
    }

    return nil
}

func validateFirewallDoor(firewallName string, door firewallDoorDeclaration) error {
    field := "FirewallConfig." + door.label + "."

    if "" == door.path {
        return firewallDoorRefusal("a security firewall door declares a path", firewallName, field+"Path", "")
    }

    if false == firewallDoorPathIsLiteral(door.path) {
        return firewallDoorRefusal(firewallDoorPathNotLiteralMessage, firewallName, field+"Path", door.path)
    }

    if true == door.handlerAbsent {
        return firewallDoorRefusal("a security firewall door declares a handler", firewallName, field+"Handler", door.path)
    }

    if true == door.authenticatorNil {
        return firewallDoorRefusal("a security firewall door authenticator is a typed nil", firewallName, field+"Authenticator", door.path)
    }

    if true == door.limiterDisabled && (false == door.limiterAbsent || true == door.limiterConfigured) {
        return firewallDoorRefusal("a security firewall door declared unmetered may not declare a limiter", firewallName, field+"LimiterDisabled", door.path)
    }

    if true == door.limiterConfigured && true == door.limiterAbsent {
        return firewallDoorRefusal("a security firewall door limiter configuration needs a limiter", firewallName, field+"Limiter", door.path)
    }

    if true == door.limiterRequired && true == door.limiterAbsent && false == door.limiterDisabled {
        return firewallDoorRefusal("a security firewall login door declares a limiter, so credential guessing is bounded; declare FirewallConfig.Login.LimiterDisabled when a limiter in front of the application meters it", firewallName, field+"Limiter", door.path)
    }

    for key := range door.attributes {
        if true == strings.HasPrefix(key, "_") {
            return firewallDoorRefusal("a security firewall door attribute may not begin with an underscore, the prefix the framework reserves", firewallName, field+"Attributes", key)
        }
    }

    for _, method := range door.methods {
        normalizedMethod := strings.ToUpper(strings.TrimSpace(method))
        if "" == normalizedMethod || true == http.IsSafeMethod(normalizedMethod) {
            return firewallDoorRefusal("a security firewall door may not serve a safe or empty method: a state change on one is forgeable by a link", firewallName, field+"Methods", method)
        }
    }

    if "" != door.targetPath && (false == strings.HasPrefix(door.targetPath, "/") || true == http.IsExternalRedirectLocation(door.targetPath)) {
        return firewallDoorRefusal("a security firewall door target path must be a path within the application", firewallName, field+"TargetPath", door.targetPath)
    }

    return nil
}

const firewallDoorPathNotLiteralMessage = "a security firewall door path must be literal and canonical: \"/\" first, no empty, . or .. segment, no parameter, whitespace, percent, query, fragment or backslash"

func firewallDoorRefusal(message string, firewallName string, field string, value string) error {
    return exception.NewError(
        message,
        exceptioncontract.Context{
            "firewallName": firewallName,
            "field":        field,
            "value":        value,
        },
        nil,
    )
}

func firewallDoorPathIsLiteral(path string) bool {
    if false == strings.HasPrefix(path, "/") || true == strings.ContainsAny(path, "%?#\\") || true == strings.ContainsFunc(path, unicode.IsSpace) {
        return false
    }

    if "/" == path {
        return true
    }

    declaredPath := strings.TrimSuffix(path, "/")
    if stdpath.Clean(declaredPath) != declaredPath {
        return false
    }

    for _, segment := range strings.Split(declaredPath, "/") {
        /* {name} too: the router refuses that foreign parameter syntax, so the door would never be served */
        if true == strings.HasPrefix(segment, ":") || true == strings.HasPrefix(segment, "*") || (true == strings.HasPrefix(segment, "{") && true == strings.HasSuffix(segment, "}")) {
            return false
        }
    }

    return true
}

func firewallDoorName(declaredName string, path string, firewallName string, door string) string {
    if "" == path || "" != declaredName {
        return declaredName
    }

    return "security." + firewallName + "." + door
}

func normalizeFirewallDoorMethods(methods []string) []string {
    normalized := make([]string, 0, len(methods))
    for _, method := range methods {
        normalized = append(normalized, strings.ToUpper(strings.TrimSpace(method)))
    }

    return normalized
}

func firewallDoorRateLimit(config LoginConfig) *httpmiddleware.RateLimitGate {
    if true == exception.IsNil(config.Limiter) {
        return nil
    }

    limiterConfig := config.LimiterConfig
    if nil == limiterConfig.KeyExtractor && nil == limiterConfig.ClientIpResolver {
        limiterConfig.ClientIpResolver = httpmiddleware.KernelAttestedClientIp
    }

    return httpmiddleware.NewRateLimitGate(config.Limiter, limiterConfig)
}

/* refuseUnreachableFirewallDoors refuses a door no request can reach, as far as the matchers can say at boot: its own firewall's prefix does not claim it, or an earlier firewall's does and the first matching firewall wins. */
func refuseUnreachableFirewallDoors(firewalls []*security.CompiledFirewall) error {
    for firewallIndex, firewall := range firewalls {
        for _, door := range firewall.Doors() {
            doorPath := security.FirewallDoorPathForm(door.Path)

            if claimer, canClaim := firewall.Matcher().(firewallDoorPathClaimer); true == canClaim && false == claimer.ClaimsPath(doorPath) {
                return firewallDoorRefusal("a security firewall door lies outside its firewall's prefix, so no request reaches it", firewall.Name(), door.Name, door.Path)
            }

            for _, earlierFirewall := range firewalls[:firewallIndex] {
                if claimer, canClaim := earlierFirewall.Matcher().(firewallDoorPathClaimer); true == canClaim && true == claimer.ClaimsPath(doorPath) {
                    return exception.NewError(
                        "a security firewall door lies inside an earlier firewall's prefix and the first matching firewall wins, so no request reaches it",
                        exceptioncontract.Context{
                            "firewallName": firewall.Name(),
                            "door":         door.Name,
                            "path":         door.Path,
                            "shadowedBy":   earlierFirewall.Name(),
                        },
                        nil,
                    )
                }
            }
        }
    }

    return nil
}

/* firewallDoorReachWarnings names every door whose reach a matcher cannot state at boot. */
func firewallDoorReachWarnings(firewalls []*security.CompiledFirewall) []BootWarning {
    warnings := make([]BootWarning, 0)

    for firewallIndex, firewall := range firewalls {
        for _, door := range firewall.Doors() {
            unknownMatcher := ""

            for _, candidate := range firewalls[:firewallIndex+1] {
                if _, canClaim := candidate.Matcher().(firewallDoorPathClaimer); false == canClaim {
                    unknownMatcher = candidate.Name()

                    break
                }
            }

            if "" == unknownMatcher {
                continue
            }

            warnings = append(warnings, BootWarning{
                Name:    internal.BootWarningNameFirewallDoorReachUnknown,
                Message: "a firewall door's reach is not known at boot: a matcher that is no prefix may select another firewall for its path, and an unserved request there is a 404",
                Context: loggingcontract.Context{
                    "firewall": firewall.Name(),
                    "entry":    door.Path,
                    "matcher":  unknownMatcher,
                },
            })
        }
    }

    return warnings
}
