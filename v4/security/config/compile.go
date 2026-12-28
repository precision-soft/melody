package config

import (
    "fmt"
    "reflect"
    "strings"

    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/security"
    "github.com/precision-soft/melody/v4/security/accesscontrol"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

/* compileConfiguration turns the declared configuration into the compiled form the runtime reads; see .documentation/package/SECURITY.md. */
func compileConfiguration(configuration declaredConfiguration) (*security.CompiledConfiguration, error) {
    if retryAfterErr := validateGlobalUnavailableRetryAfter(configuration.global); nil != retryAfterErr {
        return nil, retryAfterErr
    }

    if escapeErr := refusePercentEscapedAccessControlPaths("", "GlobalConfig.AccessControl", configuration.global.AccessControl); nil != escapeErr {
        return nil, escapeErr
    }

    if 0 == len(configuration.firewalls) {
        /* a global access control declared without any firewall still enforces: the access control listener falls back to it */
        if nil != configuration.global.AccessControl {
            if fallbackErr := refuseAccessControlWithoutFallback("", "GlobalConfig.AccessControl", configuration.global.AccessControl, nil); nil != fallbackErr {
                return nil, fallbackErr
            }

            return security.NewCompiledConfiguration(nil, configuration.global.AccessControl), nil
        }

        return nil, nil
    }

    compiledFirewalls := make([]*security.CompiledFirewall, 0)
    /* a bind is permanent, so it waits for every other refusal */
    pendingBinds := make([]pendingRoleHierarchyBind, 0)
    declaredFirewallNames := make(map[string]struct{}, len(configuration.firewalls))

    for _, firewall := range configuration.firewalls {
        if identityErr := validateFirewallIdentity(firewall); nil != identityErr {
            return nil, identityErr
        }

        if _, declared := declaredFirewallNames[firewall.name]; true == declared {
            return nil, exception.NewError(
                "security firewall name is already declared",
                exceptioncontract.Context{
                    "firewallName": firewall.name,
                },
                nil,
            )
        }
        declaredFirewallNames[firewall.name] = struct{}{}

        if declarationErr := validateFirewallDeclaration(firewall); nil != declarationErr {
            return nil, declarationErr
        }

        if escapeErr := refusePercentEscapedFirewallPaths(firewall); nil != escapeErr {
            return nil, escapeErr
        }

        if retryAfterErr := validateOverrideUnavailableRetryAfter(firewall); nil != retryAfterErr {
            return nil, retryAfterErr
        }

        effectiveRoleHierarchy := firewall.config.Override.RoleHierarchy
        roleHierarchySource := security.SourceFirewall
        if nil == effectiveRoleHierarchy {
            effectiveRoleHierarchy = configuration.global.RoleHierarchy
            if nil != effectiveRoleHierarchy {
                roleHierarchySource = security.SourceGlobal
            } else {
                roleHierarchySource = security.SourceNone
            }
        }

        if binder, isBinder := firewall.tokenSource.(securitycontract.RoleHierarchyBinder); true == isBinder {
            /* a nil *RoleHierarchy inside the interface would read as a declared hierarchy */
            var boundRoleHierarchy securitycontract.RoleHierarchy
            if nil != effectiveRoleHierarchy {
                boundRoleHierarchy = effectiveRoleHierarchy
            }

            pendingBinds = append(pendingBinds, pendingRoleHierarchyBind{binder: binder, firewallName: firewall.name, hierarchy: boundRoleHierarchy})
        }

        effectiveDecisionManager := firewall.config.Override.AccessDecisionManager
        decisionManagerSource := security.SourceFirewall
        if nil == effectiveDecisionManager {
            effectiveDecisionManager = configuration.global.AccessDecisionManager
            if nil != effectiveDecisionManager {
                decisionManagerSource = security.SourceGlobal
            } else {
                decisionManagerSource = security.SourceNone
            }
        }

        if typedNilErr := refuseTypedNilDependency(firewall.name, "access decision manager", decisionManagerSource, effectiveDecisionManager); nil != typedNilErr {
            return nil, typedNilErr
        }

        if nil != effectiveRoleHierarchy && false == exception.IsNil(effectiveDecisionManager) {
            if decisionManager, ok := effectiveDecisionManager.(*security.AccessDecisionManager); true == ok {
                upgradedVoters := make([]securitycontract.Voter, 0, len(decisionManager.Voters()))
                upgraded := false

                for _, voter := range decisionManager.Voters() {
                    if roleVoter, isRoleVoter := voter.(*security.RoleVoter); true == isRoleVoter {
                        upgradedVoters = append(upgradedVoters, security.NewRoleHierarchyVoter(effectiveRoleHierarchy, roleVoter))
                        upgraded = true
                    } else {
                        upgradedVoters = append(upgradedVoters, voter)
                    }
                }

                if true == upgraded {
                    effectiveDecisionManager = decisionManager.WithVoters(upgradedVoters)
                }
            }
        }

        effectiveEntryPoint := firewall.config.Override.EntryPoint
        entryPointSource := security.SourceFirewall
        if nil == effectiveEntryPoint {
            effectiveEntryPoint = configuration.global.EntryPoint
            if nil != effectiveEntryPoint {
                entryPointSource = security.SourceGlobal
            } else {
                entryPointSource = security.SourceNone
            }
        }

        if typedNilErr := refuseTypedNilDependency(firewall.name, "entry point", entryPointSource, effectiveEntryPoint); nil != typedNilErr {
            return nil, typedNilErr
        }

        effectiveDeniedHandler := firewall.config.Override.AccessDeniedHandler
        deniedHandlerSource := security.SourceFirewall
        if nil == effectiveDeniedHandler {
            effectiveDeniedHandler = configuration.global.AccessDeniedHandler
            if nil != effectiveDeniedHandler {
                deniedHandlerSource = security.SourceGlobal
            } else {
                deniedHandlerSource = security.SourceNone
            }
        }

        if typedNilErr := refuseTypedNilDependency(firewall.name, "access denied handler", deniedHandlerSource, effectiveDeniedHandler); nil != typedNilErr {
            return nil, typedNilErr
        }

        globalAccessControl := configuration.global.AccessControl
        localAccessControl := firewall.config.Override.AccessControl

        var effectiveAccessControl *security.AccessControl
        accessControlSource := security.SourceFirewall

        if true == firewall.config.Override.GlobalAccessControlDisabled {
            if nil == localAccessControl {
                return nil, refuseUndeclaredAccessControl(firewall)
            }

            effectiveAccessControl = localAccessControl
        } else {
            if nil == globalAccessControl && nil == localAccessControl {
                return nil, refuseUndeclaredAccessControl(firewall)
            }

            mergedAccessControl, mergeErr := mergeAccessControls(firewall.name, globalAccessControl, localAccessControl, firewall.config.Override.MergeStrategy)
            if nil != mergeErr {
                return nil, mergeErr
            }

            effectiveAccessControl = mergedAccessControl
            accessControlSource = security.SourceMerged
        }

        if managerErr := refuseProtectedRuleWithoutDecisionManager(firewall.name, effectiveAccessControl, effectiveDecisionManager); nil != managerErr {
            return nil, managerErr
        }

        if roleErr := refuseHierarchyRoleOutsideRolePrefix(firewall.name, effectiveAccessControl, effectiveDecisionManager, effectiveRoleHierarchy); nil != roleErr {
            return nil, roleErr
        }

        if fallbackErr := refuseAccessControlWithoutFallback(firewall.name, "FirewallConfig.Override.AccessControl", effectiveAccessControl, firewall.matcher); nil != fallbackErr {
            return nil, fallbackErr
        }

        if tokenPathErr := refuseCsrfTokenPathWithoutCheck(firewall, effectiveCsrf(configuration.global, firewall)); nil != tokenPathErr {
            return nil, tokenPathErr
        }

        matcherDescription := ""
        if describer, ok := firewall.matcher.(interface{ String() string }); true == ok {
            matcherDescription = describer.String()
        }

        compiledFirewalls = append(
            compiledFirewalls,
            security.NewCompiledFirewall(
                security.CompiledFirewallConfig{
                    Name:                        firewall.name,
                    Matcher:                     firewall.matcher,
                    MatcherDescription:          matcherDescription,
                    Rules:                       append([]securitycontract.Rule{}, firewall.config.Rules...),
                    TokenSource:                 firewall.tokenSource,
                    AccessControl:               effectiveAccessControl,
                    AccessDecisionManager:       effectiveDecisionManager,
                    RoleHierarchy:               effectiveRoleHierarchy,
                    EntryPoint:                  effectiveEntryPoint,
                    AccessDeniedHandler:         effectiveDeniedHandler,
                    LoginPath:                   firewall.config.Login.Path,
                    LogoutPath:                  firewall.config.Logout.Path,
                    LoginHandler:                firewall.config.Login.Handler,
                    LogoutHandler:               firewall.config.Logout.Handler,
                    LoginName:                   firewallDoorName(firewall.config.Login.Name, firewall.config.Login.Path, firewall.name, "login"),
                    LoginAttributes:             firewall.config.Login.Attributes,
                    LoginAuthenticator:          firewall.config.Login.Authenticator,
                    LoginMethods:                normalizeFirewallDoorMethods(firewall.config.Login.Methods),
                    LoginTargetPath:             firewall.config.Login.TargetPath,
                    LoginCsrfDisabled:           firewall.config.Login.CsrfDisabled,
                    LoginRateLimit:              firewallDoorRateLimit(firewall.config.Login),
                    LogoutName:                  firewallDoorName(firewall.config.Logout.Name, firewall.config.Logout.Path, firewall.name, "logout"),
                    LogoutAttributes:            firewall.config.Logout.Attributes,
                    LogoutMethods:               normalizeFirewallDoorMethods(firewall.config.Logout.Methods),
                    LogoutTargetPath:            firewall.config.Logout.TargetPath,
                    LogoutCsrfDisabled:          firewall.config.Logout.CsrfDisabled,
                    Csrf:                        effectiveCsrf(configuration.global, firewall),
                    CsrfTokenPath:               firewall.config.Csrf.TokenPath,
                    CsrfTokenName:               firewallDoorName(firewall.config.Csrf.TokenName, firewall.config.Csrf.TokenPath, firewall.name, "csrfToken"),
                    RoleHierarchySource:         roleHierarchySource,
                    AccessDecisionManagerSource: decisionManagerSource,
                    AccessControlSource:         accessControlSource,
                    EntryPointSource:            entryPointSource,
                    AccessDeniedHandlerSource:   deniedHandlerSource,
                    UnavailableRetryAfter:       effectiveUnavailableRetryAfter(configuration.global, firewall),
                    Challenge:                   firewall.config.Challenge,
                },
            ),
        )
    }

    if shadowErr := refuseShadowedFirewalls(compiledFirewalls); nil != shadowErr {
        return nil, shadowErr
    }

    if reachErr := refuseUnreachableFirewallDoors(compiledFirewalls); nil != reachErr {
        return nil, reachErr
    }

    /* the global control answers every path outside the firewalls */
    if fallbackErr := refuseAccessControlWithoutFallback("", "GlobalConfig.AccessControl", configuration.global.AccessControl, nil); nil != fallbackErr {
        return nil, fallbackErr
    }

    for _, group := range groupRoleHierarchyBinds(pendingBinds) {
        if verifyErr := group.binder.VerifyRoleHierarchies(group.bindings); nil != verifyErr {
            return nil, verifyErr
        }
    }

    for _, pendingBind := range pendingBinds {
        if bindErr := pendingBind.binder.BindRoleHierarchy(pendingBind.firewallName, pendingBind.hierarchy); nil != bindErr {
            return nil, bindErr
        }
    }

    return security.NewCompiledConfiguration(
        compiledFirewalls,
        configuration.global.AccessControl,
    ), nil
}

type pendingRoleHierarchyBind struct {
    binder       securitycontract.RoleHierarchyBinder
    firewallName string
    hierarchy    securitycontract.RoleHierarchy
}

type pendingRoleHierarchyGroup struct {
    binder   securitycontract.RoleHierarchyBinder
    bindings []securitycontract.RoleHierarchyBinding
}

/* == on an incomparable source would panic, so it stands alone */
func groupRoleHierarchyBinds(pendingBinds []pendingRoleHierarchyBind) []*pendingRoleHierarchyGroup {
    groups := make([]*pendingRoleHierarchyGroup, 0, len(pendingBinds))

    for _, pendingBind := range pendingBinds {
        binding := securitycontract.RoleHierarchyBinding{FirewallName: pendingBind.firewallName, Hierarchy: pendingBind.hierarchy}

        var holder *pendingRoleHierarchyGroup
        if true == reflect.ValueOf(pendingBind.binder).Comparable() {
            for _, group := range groups {
                if true == reflect.ValueOf(group.binder).Comparable() && group.binder == pendingBind.binder {
                    holder = group

                    break
                }
            }
        }

        if nil == holder {
            holder = &pendingRoleHierarchyGroup{binder: pendingBind.binder}
            groups = append(groups, holder)
        }

        holder.bindings = append(holder.bindings, binding)
    }

    return groups
}

func refuseUndeclaredAccessControl(firewall firewallDeclaration) error {
    context := exceptioncontract.Context{
        "firewallName":  firewall.name,
        "field":         "FirewallConfig.Override.AccessControl",
        "mergeStrategy": string(firewall.config.Override.MergeStrategy),
    }
    if true == firewall.config.Override.GlobalAccessControlDisabled {
        context["globalAccessControlDisabled"] = true
    }

    return exception.NewError(
        "security firewall declares no access control and inherits none, so it would authorize every path it claims for every token; declare FirewallConfig.Override.AccessControl, a PUBLIC_ACCESS rule on \"/\" to keep it open on purpose",
        context,
        nil,
    )
}

/* a path no rule claims reaches its handler undecided */
func refuseAccessControlWithoutFallback(firewallName string, field string, accessControl *security.AccessControl, matcher securitycontract.Matcher) error {
    if nil == accessControl {
        return nil
    }

    matcherPrefix, isMatcherSegment, isPrefixMatcher := firewallPrefix(matcher)

    for _, rule := range accessControl.Rules() {
        if true == rule.ClaimsEveryPath() {
            return nil
        }

        if true == isPrefixMatcher && "" != rule.PathPrefix() && (accesscontrol.MatchingSegmentPrefix == rule.Matching() || accesscontrol.MatchingRawPrefix == rule.Matching()) && true == prefixClaimsWhole(rule.PathPrefix(), accesscontrol.MatchingSegmentPrefix == rule.Matching(), matcherPrefix, isMatcherSegment) {
            return nil
        }
    }

    /* the firewall is named in the message too, since a terminal prints no context and the reader would look at the global rules */
    message := accessControlWithoutFallbackMessage
    context := exceptioncontract.Context{"field": field}
    if "" != firewallName {
        message = fmt.Sprintf("%s; the firewall is %q", message, firewallName)
        context["firewallName"] = firewallName
    }

    return exception.NewError(
        message,
        context,
        nil,
    )
}

const accessControlWithoutFallbackMessage = "security access control holds no rule claiming every path, so a path no rule names would reach its handler undecided; declare the fallback, a segment prefix rule on \"/\" (PUBLIC_ACCESS to keep the rest open, a role to refuse it), the empty raw prefix, a last \"^/\" regex rule or, in a firewall, a prefix rule claiming the firewall's whole prefix"

/* the fallback to the global one would be skipped and the first request would dereference it */
func refuseTypedNilDependency(firewallName string, dependencyName string, source security.Source, dependency any) error {
    if nil == dependency {
        return nil
    }

    if false == exception.IsNil(dependency) {
        return nil
    }

    return exception.NewError(
        "security firewall "+dependencyName+" is a typed nil",
        exceptioncontract.Context{
            "firewallName":   firewallName,
            "dependency":     dependencyName,
            "dependencyType": fmt.Sprintf("%T", dependency),
            "source":         string(source),
        },
        nil,
    )
}

/* a rule that is not PUBLIC_ACCESS with no manager would answer every request it matches with the runtime refusal, a 500 */
func refuseProtectedRuleWithoutDecisionManager(firewallName string, accessControl *security.AccessControl, decisionManager securitycontract.AccessDecisionManager) error {
    if false == exception.IsNil(decisionManager) || nil == accessControl {
        return nil
    }

    for ruleIndex, rule := range accessControl.Rules() {
        for _, attribute := range rule.Attributes() {
            if securitycontract.AttributePublicAccess == attribute {
                continue
            }

            return exception.NewError(
                "security firewall access control holds a rule that is not PUBLIC_ACCESS and no access decision manager reaches the firewall, so every request the rule matches would be refused without a decision; declare GlobalConfig.AccessDecisionManager or FirewallConfig.Override.AccessDecisionManager",
                exceptioncontract.Context{
                    "firewallName": firewallName,
                    "ruleIndex":    ruleIndex,
                    "rule":         ruleDeclaration(rule),
                    "attribute":    attribute,
                    "fields":       []string{"GlobalConfig.AccessDecisionManager", "FirewallConfig.Override.AccessDecisionManager"},
                },
                nil,
            )
        }
    }

    return nil
}

func ruleDeclaration(rule security.AccessControlRule) string {
    if "" != rule.Pattern() {
        return rule.Pattern()
    }

    return rule.PathPrefix()
}

/* the first matching firewall wins, so a later prefix an earlier one claims whole never runs its access control */
func refuseShadowedFirewalls(firewalls []*security.CompiledFirewall) error {
    for laterIndex, laterFirewall := range firewalls {
        laterPrefix, isLaterSegment, isLaterPrefix := firewallPrefix(laterFirewall.Matcher())
        if false == isLaterPrefix {
            continue
        }

        for _, earlierFirewall := range firewalls[:laterIndex] {
            earlierPrefix, isEarlierSegment, isEarlierPrefix := firewallPrefix(earlierFirewall.Matcher())
            if false == isEarlierPrefix {
                continue
            }

            if false == prefixClaimsWhole(earlierPrefix, isEarlierSegment, laterPrefix, isLaterSegment) {
                continue
            }

            return exception.NewError(
                "security firewall is never selected: an earlier firewall's prefix claims every path of its own and the first matching firewall wins; declare it first, or bound the earlier prefix at a segment boundary with security.NewSegmentPrefixMatcher",
                exceptioncontract.Context{
                    "firewallName":     laterFirewall.Name(),
                    "entry":            laterPrefix,
                    "shadowedBy":       earlierFirewall.Name(),
                    "shadowedByPrefix": earlierPrefix,
                },
                nil,
            )
        }
    }

    return nil
}

func firewallPrefix(matcher securitycontract.Matcher) (string, bool, bool) {
    switch typedMatcher := matcher.(type) {
    case *security.PathPrefixMatcher:
        if nil == typedMatcher {
            return "", false, false
        }

        return typedMatcher.Prefix(), false, true
    case *security.SegmentPrefixMatcher:
        if nil == typedMatcher {
            return "", false, false
        }

        return typedMatcher.Prefix(), true, true
    }

    return "", false, false
}

func prefixClaimsWhole(earlierPrefix string, isEarlierSegment bool, laterPrefix string, isLaterSegment bool) bool {
    if false == isEarlierSegment {
        if "" == earlierPrefix || "/" == earlierPrefix {
            return true
        }

        if true == isLaterSegment {
            /* "+/" also covers a raw earlier prefix written as the later spelling with its slash */
            return true == strings.HasPrefix(laterPrefix+"/", earlierPrefix)
        }

        return true == strings.HasPrefix(laterPrefix, earlierPrefix)
    }

    if "/" == earlierPrefix {
        return true
    }

    if true == isLaterSegment {
        return laterPrefix == earlierPrefix || true == strings.HasPrefix(laterPrefix, earlierPrefix+"/")
    }

    /* a raw later prefix stays inside the earlier tree only beneath its slash */
    return true == strings.HasPrefix(laterPrefix, earlierPrefix+"/")
}

func refusePercentEscapedFirewallPaths(firewall firewallDeclaration) error {
    if prefix, _, isPrefix := firewallPrefix(firewall.matcher); true == isPrefix {
        if escapeErr := refusePercentEscapedPath(firewall.name, "matcher", prefix); nil != escapeErr {
            return escapeErr
        }
    }

    return refusePercentEscapedAccessControlPaths(firewall.name, "FirewallConfig.Override.AccessControl", firewall.config.Override.AccessControl)
}

/* a regex rule carries its declaration as a pattern, so it is not read */
func refusePercentEscapedAccessControlPaths(firewallName string, field string, accessControl *security.AccessControl) error {
    if nil == accessControl {
        return nil
    }

    for _, rule := range accessControl.Rules() {
        if escapeErr := refusePercentEscapedPath(firewallName, field, rule.PathPrefix()); nil != escapeErr {
            return escapeErr
        }
    }

    return nil
}

/* a request path is matched decoded, so such a path claims only a resource whose name holds the percent sign */
func refusePercentEscapedPath(firewallName string, field string, declaredPath string) error {
    if false == internal.CarriesPercentEscapeOtherThanSeparator(declaredPath) {
        return nil
    }

    context := exceptioncontract.Context{
        "field": field,
        "entry": declaredPath,
    }
    if "" != firewallName {
        context["firewallName"] = firewallName
    }

    return exception.NewError(
        "security declared path carries a percent escape: request paths are matched decoded, with %2F for a separator inside a segment, so the path claims only a resource whose name holds the percent sign literally; write it decoded",
        context,
        nil,
    )
}

/* NewAccessControl's panic is answered as Compile's error naming the firewall */
func mergeAccessControls(
    firewallName string,
    globalAccessControl *security.AccessControl,
    localAccessControl *security.AccessControl,
    strategy AccessControlMergeStrategy,
) (mergedAccessControl *security.AccessControl, mergeErr error) {
    defer func() {
        recoveredValue := recover()
        if nil == recoveredValue {
            return
        }

        refusal, isRefusal := recoveredValue.(*exception.Error)
        if false == isRefusal {
            panic(recoveredValue)
        }

        refusal.SetContextValue("firewallName", firewallName)
        refusal.SetContextValue("field", "FirewallConfig.Override.MergeStrategy")

        mergedAccessControl = nil
        mergeErr = refusal
    }()

    globalRules := make([]security.AccessControlRule, 0)
    localRules := make([]security.AccessControlRule, 0)

    if nil != globalAccessControl {
        globalRules = append(globalRules, globalAccessControl.Rules()...)
    }

    if nil != localAccessControl {
        localRules = append(localRules, localAccessControl.Rules()...)
    }

    if shadowErr := refuseFirewallRuleShadowedByGlobal(firewallName, globalRules, localRules, strategy); nil != shadowErr {
        return nil, shadowErr
    }

    mergedRules := make([]security.AccessControlRule, 0)

    if AccessControlMergeGlobalFirst == strategy {
        mergedRules = append(mergedRules, globalRules...)
        mergedRules = append(mergedRules, localRules...)
    } else {
        mergedRules = append(mergedRules, localRules...)
        mergedRules = append(mergedRules, globalRules...)
    }

    return security.NewAccessControl(mergedRules), nil
}

/* the prefix and regex passes run before the empty-prefix fallback, and the first matching regex wins, so a global rule claiming every path would decide every request the firewall's own rule was declared for */
func refuseFirewallRuleShadowedByGlobal(
    firewallName string,
    globalRules []security.AccessControlRule,
    localRules []security.AccessControlRule,
    strategy AccessControlMergeStrategy,
) error {
    for localIndex, localRule := range localRules {
        isFallback := accesscontrol.MatchingRawPrefix == localRule.Matching() && "" == localRule.PathPrefix()
        isRegex := accesscontrol.MatchingRegex == localRule.Matching()

        if false == isFallback && false == isRegex {
            continue
        }

        for globalIndex, globalRule := range globalRules {
            if false == globalRule.ClaimsEveryPath() {
                continue
            }

            globalIsRegex := accesscontrol.MatchingRegex == globalRule.Matching()
            globalIsFallback := accesscontrol.MatchingRawPrefix == globalRule.Matching() && "" == globalRule.PathPrefix()

            shadows := false
            fix := ""
            if true == isFallback && false == globalIsFallback {
                shadows = true
                fix = "declare the firewall's catch-all as a prefix rule claiming the firewall's whole prefix, or set FirewallConfig.Override.GlobalAccessControlDisabled"
            } else if true == isRegex && true == globalIsRegex && AccessControlMergeGlobalFirst == strategy {
                shadows = true
                fix = "merge with AccessControlMergeLocalFirst, or set FirewallConfig.Override.GlobalAccessControlDisabled"
            }

            if false == shadows {
                continue
            }

            return exception.NewError(
                "security firewall access rule never decides: an inherited global rule claiming every path answers each request first; "+fix,
                exceptioncontract.Context{
                    "firewallName":    firewallName,
                    "field":           "FirewallConfig.Override.AccessControl",
                    "ruleIndex":       localIndex,
                    "matching":        localRule.Matching().String(),
                    "path":            localRule.PathPrefix(),
                    "pattern":         localRule.Pattern(),
                    "globalRuleIndex": globalIndex,
                    "globalMatching":  globalRule.Matching().String(),
                    "globalPath":      globalRule.PathPrefix(),
                    "globalPattern":   globalRule.Pattern(),
                    "mergeStrategy":   string(strategy),
                },
                nil,
            )
        }
    }

    return nil
}

/* a role attribute no role voter supports may be granted by the other voters */
func refuseHierarchyRoleOutsideRolePrefix(firewallName string, accessControl *security.AccessControl, decisionManager securitycontract.AccessDecisionManager, roleHierarchy *security.RoleHierarchy) error {
    if nil == accessControl || nil == roleHierarchy {
        return nil
    }

    roleVoters, _ := splitRoleVoters(decisionManager)
    if 0 == len(roleVoters) {
        return nil
    }

    hierarchyRoles := make(map[string]bool)
    for _, role := range roleHierarchy.Names() {
        hierarchyRoles[role] = true
    }

    for ruleIndex, rule := range accessControl.Rules() {
        for _, attribute := range rule.Attributes() {
            if securitycontract.AttributePublicAccess == attribute || false == hierarchyRoles[attribute] || true == anyVoterSupports(roleVoters, attribute) {
                continue
            }

            return exception.NewError(
                "security access rule names a role of the role hierarchy that no role voter judges, since it lacks the voter's role prefix: the other voters alone would decide it; name the role with the prefix, or set the voter's RolePrefix or EveryAttributeSupported",
                exceptioncontract.Context{"firewallName": firewallName, "ruleIndex": ruleIndex, "attribute": attribute},
                nil,
            )
        }
    }

    return nil
}

/* a manager of the application's own answers neither */
func splitRoleVoters(decisionManager securitycontract.AccessDecisionManager) ([]securitycontract.Voter, []securitycontract.Voter) {
    frameworkManager, isFrameworkManager := decisionManager.(*security.AccessDecisionManager)
    if false == isFrameworkManager || nil == frameworkManager {
        return nil, nil
    }

    roleVoters := make([]securitycontract.Voter, 0)
    otherVoters := make([]securitycontract.Voter, 0)

    for _, voter := range frameworkManager.Voters() {
        switch voter.(type) {
        case *security.RoleVoter, *security.RoleHierarchyVoter:
            roleVoters = append(roleVoters, voter)
        default:
            otherVoters = append(otherVoters, voter)
        }
    }

    return roleVoters, otherVoters
}

func anyVoterSupports(voters []securitycontract.Voter, attribute string) bool {
    for _, voter := range voters {
        if true == voter.Supports(attribute, nil) {
            return true
        }
    }

    return false
}

/* refused here under the declared field, ahead of NewCompiledFirewall, which names its own CompiledFirewallConfig field */
func refuseCsrfTokenPathWithoutCheck(firewall firewallDeclaration, csrf security.CsrfConfig) error {
    if "" == firewall.config.Csrf.TokenPath {
        return nil
    }

    cause := ""
    if security.CsrfModeDisabled == csrf.Mode {
        cause = "mode"
    } else if true == firewall.tokenSource.Stateless() {
        cause = "stateless"
    }

    if "" == cause {
        return nil
    }

    return exception.NewError(
        "a security csrf token path is declared on a firewall that checks no request",
        exceptioncontract.Context{
            "firewallName": firewall.name,
            "field":        "FirewallConfig.Csrf.TokenPath",
            "value":        firewall.config.Csrf.TokenPath,
            "cause":        cause,
        },
        nil,
    )
}
