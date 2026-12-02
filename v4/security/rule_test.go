package security

import (
    "testing"

    "github.com/precision-soft/melody/v4/http"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal/testhelper"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

/* a real matcher: the constructor checks it first, so nil would answer with the matcher's panic */
func TestNewApiKeyHeaderRule_EmptyExpectedValuePanics(t *testing.T) {
    testhelper.AssertPanicsWithError(t, func() {
        _ = NewApiKeyHeaderRule(&alwaysApplyingMatcher{}, "", ApiKeyHeaderRuleConfig{HeaderName: "X-Api-Key"})
    }, "api key header rule expected value is empty")
}

func TestNewApiKeyHeaderRule_NilMatcherPanics(t *testing.T) {
    testhelper.AssertPanicsWithError(t, func() {
        _ = NewApiKeyHeaderRule(nil, testApiKey, ApiKeyHeaderRuleConfig{HeaderName: "X-Api-Key"})
    }, "api key header rule matcher is nil")
}

func TestNewApiKeyHeaderRule_TypedNilMatcherPanics(t *testing.T) {
    var typedNilMatcher *PathPrefixMatcher

    testhelper.AssertPanicsWithError(t, func() {
        _ = NewApiKeyHeaderRule(typedNilMatcher, testApiKey, ApiKeyHeaderRuleConfig{HeaderName: "X-Api-Key"})
    }, "api key header rule matcher is nil")
}

type alwaysApplyingMatcher struct{}

func (instance *alwaysApplyingMatcher) Matches(request httpcontract.Request) bool {
    return true
}

var _ securitycontract.Matcher = (*alwaysApplyingMatcher)(nil)

func TestApiKeyHeaderRule_Check_ATypedNilRequestIsForbidden(t *testing.T) {
    rule := NewApiKeyHeaderRule(&alwaysApplyingMatcher{}, testApiKey, ApiKeyHeaderRuleConfig{HeaderName: "X-Api-Key"})

    var unassignedRequest *http.Request

    err := rule.Check(nil, unassignedRequest)
    if nil == err {
        t.Fatalf("expected a typed nil request to be refused")
    }
}

func TestNewApiKeyHeaderRule_RefusesAMissingArgumentAndDefaultsTheHeaderName(t *testing.T) {
    matcher := NewPathPrefixMatcher("/api")

    cases := []struct {
        name               string
        matcher            securitycontract.Matcher
        expectedValue      string
        config             ApiKeyHeaderRuleConfig
        expectedArgument   string
        expectedHeaderName string
    }{
        {"a nil matcher", nil, testApiKey, ApiKeyHeaderRuleConfig{}, "matcher", ""},
        {"an empty expected value", matcher, "", ApiKeyHeaderRuleConfig{HeaderName: "X-Api-Key"}, "expectedValue", ""},
        {"an empty header name", matcher, testApiKey, ApiKeyHeaderRuleConfig{}, "", DefaultApiKeyHeaderName},
        {"a declared header name", matcher, testApiKey, ApiKeyHeaderRuleConfig{HeaderName: "X-Service-Key"}, "", "X-Service-Key"},
    }

    for _, testCase := range cases {
        t.Run(testCase.name, func(t *testing.T) {
            if "" != testCase.expectedArgument {
                expectPanicNamingTheArgument(t, testCase.expectedArgument, func() {
                    NewApiKeyHeaderRule(testCase.matcher, testCase.expectedValue, testCase.config)
                })

                return
            }

            if rule := NewApiKeyHeaderRule(testCase.matcher, testCase.expectedValue, testCase.config); testCase.expectedHeaderName != rule.headerName {
                t.Fatalf("expected the header %q, got %q", testCase.expectedHeaderName, rule.headerName)
            }
        })
    }
}
