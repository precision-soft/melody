package config

import (
    "fmt"

    "github.com/precision-soft/melody/v4/bound"
    melodyconfig "github.com/precision-soft/melody/v4/config"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/security"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

/* AccessControlMergeStrategy orders the merged rule list; it does not decide which rule answers a request. The matcher resolves by category first, so list position decides only the ties inside a category, and a rule that must beat a longer or more exact sibling needs a more specific path. */
type AccessControlMergeStrategy string

const (
    AccessControlMergeLocalFirst  AccessControlMergeStrategy = "localFirst"
    AccessControlMergeGlobalFirst AccessControlMergeStrategy = "globalFirst"
)

/* refused by name, so a configuration carrying it learns its replacement */
const retiredAccessControlMergeOverrideOnly AccessControlMergeStrategy = "overrideOnly"

/* GlobalConfig is what every firewall inherits unless its override says otherwise; every field may be nil, a typed nil is refused naming the field. */
type GlobalConfig struct {
    AccessControl         *security.AccessControl
    RoleHierarchy         *security.RoleHierarchy
    AccessDecisionManager securitycontract.AccessDecisionManager
    EntryPoint            securitycontract.EntryPoint
    AccessDeniedHandler   securitycontract.AccessDeniedHandler

    /* UnavailableRetryAfter is the Retry-After of the 503 an unavailable token earns on a protected route: absent is 5s, 1s to 1h in whole seconds, unlimited refused. */
    UnavailableRetryAfter bound.Duration

    /* Csrf is how every firewall checks an unsafe request riding its session for forgery, unless its own Csrf says otherwise; the zero value checks in security.CsrfModeOrigin. */
    Csrf security.CsrfConfig
}

/* FirewallCsrfConfig is how one firewall checks for forgery: Mode, HeaderName and FieldName left empty and TrustedOrigins left nil inherit GlobalConfig.Csrf field by field, an empty non-nil TrustedOrigins trusting none. TokenPath is the literal path the firewall answers its session's csrf token on, to GET, "" serving none; TokenName is its route name, security.<firewall>.csrfToken when left out. The token door spends from the login door's limiter, since it mints a session for a cookie-less client; a TokenPath on a firewall without a login door is refused unless TokenUnmetered declares that a limiter in front of the application meters it, and TokenUnmetered is refused without a TokenPath or next to a login door that declares a Limiter. */
type FirewallCsrfConfig struct {
    Mode           security.CsrfMode
    HeaderName     string
    FieldName      string
    TrustedOrigins []string

    TokenPath      string
    TokenName      string
    TokenUnmetered bool
}

/* FirewallOverride is what one firewall declares against the global configuration; the zero value inherits the global access control, local rules first, and overrides nothing. A typed nil among the dependencies is refused naming the field. */
type FirewallOverride struct {
    /* GlobalAccessControlDisabled cuts this firewall off the global access control; a firewall that then declares no AccessControl is refused, a PUBLIC_ACCESS rule on "/" keeping it open on purpose, NewAccessControlBuilder().AllowAnonymous("/"). */
    GlobalAccessControlDisabled bool

    /* MergeStrategy orders the merged rule list: "" and AccessControlMergeLocalFirst put the firewall's rules before the global ones, AccessControlMergeGlobalFirst after them; anything else is refused naming the field, "overrideOnly" too, whose door is GlobalAccessControlDisabled. */
    MergeStrategy AccessControlMergeStrategy

    AccessControl         *security.AccessControl
    RoleHierarchy         *security.RoleHierarchy
    AccessDecisionManager securitycontract.AccessDecisionManager
    EntryPoint            securitycontract.EntryPoint
    AccessDeniedHandler   securitycontract.AccessDeniedHandler

    /* UnavailableRetryAfter overrides GlobalConfig.UnavailableRetryAfter for this firewall; absent inherits it. */
    UnavailableRetryAfter bound.Duration
}

/* FirewallConfig is what a firewall declares beyond its name, its matcher and its token source: its rules, the sign-in and sign-out doors it serves, and what it overrides of the global configuration. */
type FirewallConfig struct {
    Rules []securitycontract.Rule

    Login  LoginConfig
    Logout LogoutConfig

    Csrf FirewallCsrfConfig

    /* Challenge is the WWW-Authenticate value of the firewall's anonymous 401: absent is security.DefaultChallenge, a control character or a line break is refused. */
    Challenge string

    Override FirewallOverride
}

func isValidAccessControlMergeStrategy(mergeStrategy AccessControlMergeStrategy) bool {
    return "" == mergeStrategy ||
        AccessControlMergeLocalFirst == mergeStrategy ||
        AccessControlMergeGlobalFirst == mergeStrategy
}

type firewallDeclaration struct {
    name        string
    matcher     securitycontract.Matcher
    tokenSource securitycontract.TokenSource
    config      FirewallConfig
}

type Configuration struct {
    global    GlobalConfig
    firewalls []firewallDeclaration
}

type Builder struct {
    globalConfigured bool
    global           GlobalConfig
    firewalls        []firewallDeclaration
    bootWarnings     []BootWarning
}

func NewBuilder() *Builder {
    return &Builder{
        firewalls: make([]firewallDeclaration, 0),
    }
}

/* SetGlobal declares the global configuration once; a second call is refused. */
func (instance *Builder) SetGlobal(config GlobalConfig) *Builder {
    if true == instance.globalConfigured {
        exception.Panic(exception.NewError("security global configuration may only be defined once", nil, nil))
    }

    /* a typed nil means a dependency was declared and holds nothing; the compile step would read it as declared and hand the runtime a nil to dereference */
    refuseTypedNilGlobalDependency("access decision manager", "GlobalConfig.AccessDecisionManager", config.AccessDecisionManager)
    refuseTypedNilGlobalDependency("entry point", "GlobalConfig.EntryPoint", config.EntryPoint)
    refuseTypedNilGlobalDependency("access denied handler", "GlobalConfig.AccessDeniedHandler", config.AccessDeniedHandler)

    if retryAfterErr := validateGlobalUnavailableRetryAfter(config); nil != retryAfterErr {
        exception.Panic(exception.FromError(retryAfterErr))
    }

    if _, csrfErr := security.ResolveCsrfConfig(config.Csrf, "GlobalConfig.Csrf"); nil != csrfErr {
        exception.Panic(exception.FromError(csrfErr))
    }

    config.Csrf.TrustedOrigins = copyNilableStrings(config.Csrf.TrustedOrigins)

    instance.globalConfigured = true
    instance.global = config

    return instance
}

/* AddFirewall declares a firewall under its name, matched by the matcher, authenticating through the token source; an empty name, a nil matcher or token source, a nil rule, a duplicate name, an unknown merge strategy, a typed nil in the override and a partial login configuration are refused at the call, naming the firewall. */
func (instance *Builder) AddFirewall(
    name string,
    matcher securitycontract.Matcher,
    tokenSource securitycontract.TokenSource,
    config FirewallConfig,
) *Builder {
    declaration := firewallDeclaration{
        name:        name,
        matcher:     matcher,
        tokenSource: tokenSource,
        config:      config,
    }
    declaration.config.Rules = append([]securitycontract.Rule{}, config.Rules...)
    declaration.config.Csrf.TrustedOrigins = copyNilableStrings(config.Csrf.TrustedOrigins)

    if identityErr := validateFirewallIdentity(declaration); nil != identityErr {
        exception.Panic(exception.FromError(identityErr))
    }

    for _, firewall := range instance.firewalls {
        if name == firewall.name {
            exception.Panic(
                exception.NewError(
                    "security firewall name is already declared",
                    exceptioncontract.Context{
                        "firewallName": name,
                    },
                    nil,
                ),
            )
        }
    }

    if declarationErr := validateFirewallDeclaration(declaration); nil != declarationErr {
        exception.Panic(exception.FromError(declarationErr))
    }

    refuseTypedNilOverrideDependency(name, "access decision manager", "FirewallConfig.Override.AccessDecisionManager", config.Override.AccessDecisionManager)
    refuseTypedNilOverrideDependency(name, "entry point", "FirewallConfig.Override.EntryPoint", config.Override.EntryPoint)
    refuseTypedNilOverrideDependency(name, "access denied handler", "FirewallConfig.Override.AccessDeniedHandler", config.Override.AccessDeniedHandler)

    if retryAfterErr := validateOverrideUnavailableRetryAfter(declaration); nil != retryAfterErr {
        exception.Panic(exception.FromError(retryAfterErr))
    }

    if csrfErr := validateFirewallCsrf(declaration); nil != csrfErr {
        exception.Panic(exception.FromError(csrfErr))
    }

    instance.firewalls = append(instance.firewalls, declaration)

    return instance
}

func (instance *Builder) BuildAndCompile() *security.CompiledConfiguration {
    compiled, err := Compile(
        Configuration{
            global:    instance.global,
            firewalls: instance.firewalls,
        },
    )
    if nil != err {
        exception.Panic(exception.FromError(err))
    }

    instance.bootWarnings = compileBootWarnings(compiled, instance.global, instance.firewalls)

    return compiled
}

/* BootWarnings answers the hazards the last BuildAndCompile found in the declaration, each one a configuration the framework admits and does not refuse; the application writes them into the configured journal once, at the boot of an http process or a command */
func (instance *Builder) BootWarnings() []BootWarning {
    return append([]BootWarning{}, instance.bootWarnings...)
}

func validateGlobalUnavailableRetryAfter(global GlobalConfig) error {
    _, retryAfterErr := melodyconfig.ResolveUnavailableRetryAfter(global.UnavailableRetryAfter, "GlobalConfig.UnavailableRetryAfter")

    return retryAfterErr
}

func validateOverrideUnavailableRetryAfter(declaration firewallDeclaration) error {
    _, retryAfterErr := melodyconfig.ResolveUnavailableRetryAfter(declaration.config.Override.UnavailableRetryAfter, "FirewallConfig.Override.UnavailableRetryAfter")
    if nil != retryAfterErr {
        refusal := exception.FromError(retryAfterErr)
        refusal.SetContextValue("firewallName", declaration.name)

        return refusal
    }

    return nil
}

func validateFirewallCsrf(declaration firewallDeclaration) error {
    csrf := declaration.config.Csrf

    _, csrfErr := security.ResolveCsrfConfig(
        security.CsrfConfig{Mode: csrf.Mode, HeaderName: csrf.HeaderName, FieldName: csrf.FieldName, TrustedOrigins: csrf.TrustedOrigins},
        "FirewallConfig.Csrf",
    )
    if nil != csrfErr {
        refusal := exception.FromError(csrfErr)
        refusal.SetContextValue("firewallName", declaration.name)

        return refusal
    }

    if "" == csrf.TokenPath {
        if true == csrf.TokenUnmetered {
            return firewallDoorRefusal("a security firewall csrf token door declared unmetered needs a token path", declaration.name, "FirewallConfig.Csrf.TokenUnmetered", "")
        }

        return nil
    }

    if false == firewallDoorPathIsLiteral(csrf.TokenPath) {
        return firewallDoorRefusal(firewallDoorPathNotLiteralMessage, declaration.name, "FirewallConfig.Csrf.TokenPath", csrf.TokenPath)
    }

    tokenPath := security.FirewallDoorPathForm(csrf.TokenPath)
    for _, doorPath := range []string{declaration.config.Login.Path, declaration.config.Logout.Path} {
        if "" != doorPath && security.FirewallDoorPathForm(doorPath) == tokenPath {
            return firewallDoorRefusal("the csrf token path of a firewall may not coincide with a door's", declaration.name, "FirewallConfig.Csrf.TokenPath", csrf.TokenPath)
        }
    }

    if true == csrf.TokenUnmetered && false == exception.IsNil(declaration.config.Login.Limiter) {
        return firewallDoorRefusal("a security firewall csrf token door declared unmetered may not stand next to a login door that declares a limiter, which meters it", declaration.name, "FirewallConfig.Csrf.TokenUnmetered", csrf.TokenPath)
    }

    if false == loginDoorDeclaration(declaration.config.Login).declared && false == csrf.TokenUnmetered {
        return firewallDoorRefusal("a security firewall csrf token door mints a session per cookie-less request, so it spends from the login door's limiter; declare FirewallConfig.Login with its Limiter, or FirewallConfig.Csrf.TokenUnmetered when a limiter in front of the application meters it", declaration.name, "FirewallConfig.Csrf.TokenPath", csrf.TokenPath)
    }

    return nil
}

/* effectiveCsrf inherits the global configuration field by field; a nil TrustedOrigins inherits, an empty one trusts none */
func effectiveCsrf(global GlobalConfig, declaration firewallDeclaration) security.CsrfConfig {
    effective := global.Csrf
    effective.TrustedOrigins = copyNilableStrings(global.Csrf.TrustedOrigins)

    firewallCsrf := declaration.config.Csrf
    if "" != firewallCsrf.Mode {
        effective.Mode = firewallCsrf.Mode
    }

    if "" != firewallCsrf.HeaderName {
        effective.HeaderName = firewallCsrf.HeaderName
    }

    if "" != firewallCsrf.FieldName {
        effective.FieldName = firewallCsrf.FieldName
    }

    if nil != firewallCsrf.TrustedOrigins {
        effective.TrustedOrigins = append([]string{}, firewallCsrf.TrustedOrigins...)
    }

    return effective
}

func effectiveUnavailableRetryAfter(global GlobalConfig, declaration firewallDeclaration) bound.Duration {
    if true == declaration.config.Override.UnavailableRetryAfter.IsAbsent() {
        return global.UnavailableRetryAfter
    }

    return declaration.config.Override.UnavailableRetryAfter
}

func validateFirewallIdentity(declaration firewallDeclaration) error {
    if "" == declaration.name {
        return exception.NewError("security firewall name may not be empty", nil, nil)
    }

    if true == exception.IsNil(declaration.matcher) {
        return exception.NewError(
            "security firewall matcher is nil",
            exceptioncontract.Context{
                "firewallName": declaration.name,
            },
            nil,
        )
    }

    for ruleIndex, rule := range declaration.config.Rules {
        if true == exception.IsNil(rule) {
            return exception.NewError(
                "security firewall rule is nil",
                exceptioncontract.Context{
                    "firewallName": declaration.name,
                    "ruleIndex":    ruleIndex,
                },
                nil,
            )
        }
    }

    return nil
}

func validateFirewallDeclaration(declaration firewallDeclaration) error {
    if true == exception.IsNil(declaration.tokenSource) {
        return exception.NewError(
            "security firewall token source is nil",
            exceptioncontract.Context{
                "firewallName": declaration.name,
            },
            nil,
        )
    }

    if retiredAccessControlMergeOverrideOnly == declaration.config.Override.MergeStrategy {
        return exception.NewError(
            "the security access control merge strategy overrideOnly is retired; set FirewallConfig.Override.GlobalAccessControlDisabled",
            exceptioncontract.Context{
                "firewallName":  declaration.name,
                "field":         "FirewallConfig.Override.MergeStrategy",
                "mergeStrategy": string(declaration.config.Override.MergeStrategy),
                "replacement":   "FirewallConfig.Override.GlobalAccessControlDisabled",
            },
            nil,
        )
    }

    if false == isValidAccessControlMergeStrategy(declaration.config.Override.MergeStrategy) {
        return exception.NewError(
            "unknown security access control merge strategy",
            exceptioncontract.Context{
                "firewallName":  declaration.name,
                "field":         "FirewallConfig.Override.MergeStrategy",
                "mergeStrategy": string(declaration.config.Override.MergeStrategy),
            },
            nil,
        )
    }

    return validateFirewallDoors(declaration)
}

/* refuseTypedNilGlobalDependency refuses a dependency the caller declared that holds a typed nil; a plain nil is the ordinary "not declared". */
func refuseTypedNilGlobalDependency(dependencyName string, field string, dependency any) {
    if nil == dependency {
        return
    }

    if false == exception.IsNil(dependency) {
        return
    }

    exception.Panic(
        exception.NewError(
            "security global "+dependencyName+" is a typed nil",
            exceptioncontract.Context{
                "dependency":     dependencyName,
                "dependencyType": fmt.Sprintf("%T", dependency),
                "field":          field,
            },
            nil,
        ),
    )
}

/* a typed nil reads as declared, and the compile step would skip the global fallback for it */
func refuseTypedNilOverrideDependency(firewallName string, dependencyName string, field string, dependency any) {
    if nil == dependency {
        return
    }

    if false == exception.IsNil(dependency) {
        return
    }

    exception.Panic(
        exception.NewError(
            "security firewall "+dependencyName+" is a typed nil",
            exceptioncontract.Context{
                "firewallName":   firewallName,
                "dependency":     dependencyName,
                "dependencyType": fmt.Sprintf("%T", dependency),
                "field":          field,
                "source":         string(security.SourceFirewall),
            },
            nil,
        ),
    )
}

/* copyNilableStrings keeps nil apart from empty, which inheritance reads differently */
func copyNilableStrings(values []string) []string {
    if nil == values {
        return nil
    }

    return append([]string{}, values...)
}
