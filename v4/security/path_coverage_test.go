package security

import (
    "testing"

    "github.com/precision-soft/melody/v4/security/accesscontrol"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

func newCoverageTestFirewall(name string, matcher securitycontract.Matcher, accessControl *AccessControl) *CompiledFirewall {
    return NewCompiledFirewall(CompiledFirewallConfig{
        TokenSource:        &doorTokenSource{},
        Name:               name,
        Matcher:            matcher,
        MatcherDescription: name,
        AccessControl:      accessControl,
        LoginPath:          "/" + name + "/login",
        LoginHandler:       &doorLoginHandler{},
        LogoutPath:         "/" + name + "/logout",
        LogoutHandler:      &doorLogoutHandler{},
    })
}

func coverageRules(rules ...AccessControlRule) *AccessControl {
    return NewAccessControl(rules)
}

func coverageAttributes(attribute string) accesscontrol.RuleConfig {
    return accesscontrol.RuleConfig{Attributes: []string{attribute}}
}

func TestCompiledConfiguration_PathCoverage(t *testing.T) {
    public := securitycontract.AttributePublicAccess
    publicCatchAll := accesscontrol.NewSegmentPrefixRule("/", coverageAttributes(public))
    publicMetrics := accesscontrol.NewExactRule("/metrics", coverageAttributes(public))
    scraperMetrics := accesscontrol.NewExactRule("/metrics", coverageAttributes("ROLE_SCRAPER"))
    adminTree := accesscontrol.NewSegmentPrefixRule("/admin", coverageAttributes("ROLE_ADMIN"))
    var typedNilMatcher *registryTestMatcher

    covered := securitycontract.PathCovered
    uncovered := securitycontract.PathUncovered
    unknown := securitycontract.PathCoverageUnknown

    cases := []struct {
        name          string
        path          string
        configuration *CompiledConfiguration
        expected      securitycontract.PathCoverage
    }{
        {"no security declared", "/metrics", nil, securitycontract.PathCoverage{Verdict: uncovered}},
        {"no firewall and no global control", "/metrics", NewCompiledConfiguration(nil, nil), securitycontract.PathCoverage{Verdict: uncovered}},
        {"a global rule naming the path public", "/metrics", NewCompiledConfiguration(nil, coverageRules(adminTree, publicMetrics, publicCatchAll)), securitycontract.PathCoverage{Verdict: covered, RuleMatched: true, RuleIndex: 1, RulePublicAccess: true}},
        {"the global public fallback alone", "/metrics", NewCompiledConfiguration(nil, coverageRules(adminTree, publicCatchAll)), securitycontract.PathCoverage{Verdict: uncovered, RuleMatched: true, RuleIndex: 1, RulePublicAccess: true}},
        {"a public regex fallback", "/metrics", NewCompiledConfiguration(nil, coverageRules(accesscontrol.NewRegexRule("^/", coverageAttributes(public)))), securitycontract.PathCoverage{Verdict: uncovered, RuleMatched: true, RulePublicAccess: true}},
        {"a role fallback", "/metrics", NewCompiledConfiguration(nil, coverageRules(accesscontrol.NewSegmentPrefixRule("/", coverageAttributes("ROLE_USER")))), securitycontract.PathCoverage{Verdict: covered, RuleMatched: true}},
        {"no global rule matching", "/metrics", NewCompiledConfiguration(nil, coverageRules(adminTree)), securitycontract.PathCoverage{Verdict: uncovered}},
        {
            "a claiming firewall's own rule",
            "/metrics",
            NewCompiledConfiguration([]*CompiledFirewall{newCoverageTestFirewall("api", NewSegmentPrefixMatcher("/api"), coverageRules(publicCatchAll)), newCoverageTestFirewall("ops", NewPathPrefixMatcher("/met"), coverageRules(scraperMetrics, publicCatchAll))}, coverageRules(publicMetrics)),
            securitycontract.PathCoverage{Verdict: covered, Firewall: "ops", RuleMatched: true},
        },
        {
            "a claiming firewall's public rule over its whole prefix",
            "/metrics",
            NewCompiledConfiguration([]*CompiledFirewall{newCoverageTestFirewall("ops", NewSegmentPrefixMatcher("/metrics/"), coverageRules(accesscontrol.NewSegmentPrefixRule("/metrics", coverageAttributes(public))))}, coverageRules(publicMetrics)),
            securitycontract.PathCoverage{Verdict: uncovered, Firewall: "ops", RuleMatched: true, RulePublicAccess: true},
        },
        {
            "a claiming firewall without a control falls to the global one",
            "/metrics",
            NewCompiledConfiguration([]*CompiledFirewall{newCoverageTestFirewall("ops", NewSegmentPrefixMatcher("/metrics"), nil)}, coverageRules(publicMetrics)),
            securitycontract.PathCoverage{Verdict: covered, Firewall: "ops", RuleMatched: true, RulePublicAccess: true},
        },
        {
            "a claiming firewall's exact public rule names the path",
            "/metrics",
            NewCompiledConfiguration([]*CompiledFirewall{newCoverageTestFirewall("ops", NewSegmentPrefixMatcher("/metrics"), coverageRules(publicMetrics, accesscontrol.NewSegmentPrefixRule("/metrics", coverageAttributes("ROLE_SCRAPER"))))}, nil),
            securitycontract.PathCoverage{Verdict: covered, Firewall: "ops", RuleMatched: true, RulePublicAccess: true},
        },
        {
            "a global prefix rule under a firewall without a control",
            "/metrics",
            NewCompiledConfiguration([]*CompiledFirewall{newCoverageTestFirewall("ops", NewSegmentPrefixMatcher("/metrics"), nil)}, coverageRules(accesscontrol.NewSegmentPrefixRule("/metrics", coverageAttributes(public)), publicCatchAll)),
            securitycontract.PathCoverage{Verdict: covered, Firewall: "ops", RuleMatched: true, RulePublicAccess: true},
        },
        {
            "the first claiming firewall decides",
            "/metrics",
            NewCompiledConfiguration([]*CompiledFirewall{newCoverageTestFirewall("first", NewSegmentPrefixMatcher("/metrics"), coverageRules(publicCatchAll)), newCoverageTestFirewall("main", NewPathPrefixMatcher("/"), coverageRules(scraperMetrics, publicCatchAll))}, nil),
            securitycontract.PathCoverage{Verdict: uncovered, Firewall: "first", RuleMatched: true, RulePublicAccess: true},
        },
        {
            "a matcher that is no prefix before the claimer",
            "/metrics",
            NewCompiledConfiguration([]*CompiledFirewall{newCoverageTestFirewall("api", NewSegmentPrefixMatcher("/api"), nil), newCoverageTestFirewall("host", &registryTestMatcher{}, nil), newCoverageTestFirewall("main", NewPathPrefixMatcher("/"), coverageRules(scraperMetrics, publicCatchAll))}, nil),
            securitycontract.PathCoverage{Verdict: unknown, Firewall: "host"},
        },
        {
            "a matcher that is no prefix after the claimer",
            "/metrics",
            NewCompiledConfiguration([]*CompiledFirewall{newCoverageTestFirewall("main", NewPathPrefixMatcher("/"), coverageRules(scraperMetrics, publicCatchAll)), newCoverageTestFirewall("host", &registryTestMatcher{}, nil)}, nil),
            securitycontract.PathCoverage{Verdict: covered, Firewall: "main", RuleMatched: true},
        },
        {
            "nil firewalls and nil matchers select nothing",
            "/metrics",
            NewCompiledConfiguration([]*CompiledFirewall{nil, {name: "nilMatcher"}, {name: "typedNil", matcher: typedNilMatcher}}, coverageRules(scraperMetrics)),
            securitycontract.PathCoverage{Verdict: covered, RuleMatched: true},
        },
        {
            "a path without its leading slash",
            "metrics",
            NewCompiledConfiguration([]*CompiledFirewall{newCoverageTestFirewall("ops", NewSegmentPrefixMatcher("/metrics"), coverageRules(scraperMetrics, publicCatchAll))}, nil),
            securitycontract.PathCoverage{Verdict: covered, Firewall: "ops", RuleMatched: true},
        },
    }

    for _, testCase := range cases {
        if coverage := testCase.configuration.PathCoverage(testCase.path); testCase.expected != coverage {
            t.Fatalf("%s: expected %+v, got %+v", testCase.name, testCase.expected, coverage)
        }
    }
}

func TestPrefixMatchers_ClaimTheirPathAsTheyMatchIt(t *testing.T) {
    for _, testCase := range []struct {
        matcher securitycontract.Matcher
        path    string
    }{
        {NewPathPrefixMatcher("/met"), "/metrics"},
        {NewPathPrefixMatcher("/metrics/"), "/metrics"},
        {NewSegmentPrefixMatcher("/metrics"), "/metrics/prod"},
        {NewSegmentPrefixMatcher("/metrics"), "/metricsx"},
        {NewSegmentPrefixMatcher("/api"), "/metrics"},
    } {
        claimer := testCase.matcher.(securitycontract.PathClaimer)
        if claimed, matched := claimer.ClaimsPath(testCase.path), testCase.matcher.Matches(newFirewallTestRequest(testCase.path)); claimed != matched {
            t.Fatalf("%T %s: ClaimsPath answered %v and Matches %v", testCase.matcher, testCase.path, claimed, matched)
        }
    }
}
