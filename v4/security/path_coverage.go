package security

import (
    stdpath "path"
    "strings"

    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/security/accesscontrol"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

/* PathCoverage states at boot whether an access rule decides the path. */
func (instance *CompiledConfiguration) PathCoverage(path string) securitycontract.PathCoverage {
    if false == strings.HasPrefix(path, "/") {
        path = "/" + path
    }

    if nil == instance {
        return securitycontract.PathCoverage{}
    }

    accessControl := instance.globalAccessControl
    firewallName := ""
    firewallPrefix := ""

    for _, firewall := range instance.firewalls {
        /* the registry skips them at every request, so they select no path */
        if nil == firewall || true == exception.IsNil(firewall.Matcher()) {
            continue
        }

        claimer, canClaim := firewall.Matcher().(securitycontract.PathClaimer)
        if false == canClaim {
            return securitycontract.PathCoverage{Verdict: securitycontract.PathCoverageUnknown, Firewall: firewall.Name()}
        }

        if false == claimer.ClaimsPath(path) {
            continue
        }

        firewallName = firewall.Name()
        if nil != firewall.AccessControl() {
            accessControl = firewall.AccessControl()
            firewallPrefix = matcherPrefix(firewall.Matcher())
        }

        break
    }

    coverage := securitycontract.PathCoverage{Firewall: firewallName}
    if nil == accessControl {
        return coverage
    }

    rule, ruleIndex, matched := accessControl.MatchRule(path)
    if false == matched {
        return coverage
    }

    coverage.RuleMatched = true
    coverage.RuleIndex = ruleIndex
    coverage.RulePublicAccess = containsPublicAccessAttribute(rule.Attributes())

    if false == coverage.RulePublicAccess || false == ruleIsFallback(rule, firewallPrefix) {
        coverage.Verdict = securitycontract.PathCovered
    }

    return coverage
}

func matcherPrefix(matcher securitycontract.Matcher) string {
    switch typed := matcher.(type) {
    case *PathPrefixMatcher:
        return typed.prefix
    case *SegmentPrefixMatcher:
        return typed.prefix
    }

    return ""
}

func ruleIsFallback(rule AccessControlRule, firewallPrefix string) bool {
    if true == rule.ClaimsEveryPath() {
        return true
    }

    if "" == firewallPrefix || (accesscontrol.MatchingSegmentPrefix != rule.Matching() && accesscontrol.MatchingRawPrefix != rule.Matching()) {
        return false
    }

    return strings.TrimRight(stdpath.Clean(rule.PathPrefix()), "/") == strings.TrimRight(stdpath.Clean(firewallPrefix), "/")
}
