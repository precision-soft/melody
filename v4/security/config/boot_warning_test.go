package config

import (
    "fmt"
    "testing"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/internal"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"

    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/security"
    "github.com/precision-soft/melody/v4/security/accesscontrol"
)

const undeclaredAccessControlRefusal = "security firewall declares no access control and inherits none, so it would authorize every path it claims for every token; declare FirewallConfig.Override.AccessControl, a PUBLIC_ACCESS rule on \"/\" to keep it open on purpose"

func TestBuilder_RefusesAFirewallNoDeclaredAccessControlReaches(t *testing.T) {
    globalAccessControl := security.NewAccessControl([]security.AccessControlRule{accesscontrol.NewRawPrefixRule("/", accesscontrol.RuleConfig{Attributes: []string{"ROLE_GLOBAL"}})})

    for name, declaration := range map[string]struct {
        global   *security.AccessControl
        override FirewallOverride
    }{
        "notInherited":    {global: globalAccessControl, override: FirewallOverride{GlobalAccessControlDisabled: true}},
        "nothingDeclared": {override: FirewallOverride{}},
        "globalFirst":     {override: FirewallOverride{MergeStrategy: AccessControlMergeGlobalFirst}},
    } {
        builder := NewBuilder()
        builder.SetGlobal(GlobalConfig{AccessControl: declaration.global})
        builder.AddFirewall(name, security.NewPathPrefixMatcher("/one"), &anonymousTokenSource{}, FirewallConfig{Override: declaration.override})

        expectRefusalNamingField(t, undeclaredAccessControlRefusal, "FirewallConfig.Override.AccessControl", func() { builder.MustBuild() })

        if _, compileErr := compileConfiguration(declaredConfiguration{global: GlobalConfig{AccessControl: declaration.global}, firewalls: builder.firewalls}); nil == compileErr {
            t.Fatalf("%s: expected Compile to refuse", name)
        } else if refusal, isRefusal := compileErr.(*exception.Error); false == isRefusal || name != refusal.Context()["firewallName"] {
            t.Fatalf("%s: expected the refusal to name the firewall, got %v", name, compileErr)
        }
    }
}

func TestBuilder_AdmitsAFirewallADeclaredAccessControlReaches(t *testing.T) {
    builder := NewBuilder()
    builder.SetGlobal(GlobalConfig{AccessControl: security.NewAccessControl([]security.AccessControlRule{accesscontrol.NewRawPrefixRule("/", accesscontrol.RuleConfig{Attributes: []string{"ROLE_GLOBAL"}})}), AccessDecisionManager: roleDecisionManager()})

    builder.AddFirewall("openOnPurpose", security.NewPathPrefixMatcher("/three"), &anonymousTokenSource{}, FirewallConfig{Override: FirewallOverride{GlobalAccessControlDisabled: true, AccessControl: openAccessControl()}})
    builder.AddFirewall("disabledAndOpen", security.NewPathPrefixMatcher("/six"), &anonymousTokenSource{}, FirewallConfig{Override: FirewallOverride{GlobalAccessControlDisabled: true, MergeStrategy: AccessControlMergeGlobalFirst, AccessControl: openAccessControl()}})
    builder.AddFirewall("inherits", security.NewPathPrefixMatcher("/four"), &anonymousTokenSource{}, FirewallConfig{})
    builder.AddFirewall("declaresItsOwn", security.NewPathPrefixMatcher("/five"), &anonymousTokenSource{}, FirewallConfig{Override: FirewallOverride{GlobalAccessControlDisabled: true, AccessControl: security.NewAccessControl([]security.AccessControlRule{accesscontrol.NewRawPrefixRule("/five", accesscontrol.RuleConfig{Attributes: []string{"ROLE_LOCAL"}}), accesscontrol.NewRawPrefixRule("", accesscontrol.RuleConfig{Attributes: []string{"ROLE_LOCAL"}})}), AccessDecisionManager: roleDecisionManager()}})

    if compiled := builder.MustBuild(); 4 != len(compiled.Firewalls()) {
        t.Fatalf("expected the four firewalls compiled, got %d", len(compiled.Firewalls()))
    }

    openGlobalBuilder := NewBuilder()
    openGlobalBuilder.SetGlobal(GlobalConfig{AccessControl: openAccessControl()})
    openGlobalBuilder.AddFirewall("inheritsTheOpenGlobal", security.NewPathPrefixMatcher("/y"), &anonymousTokenSource{}, FirewallConfig{})
    openGlobalBuilder.AddFirewall("declaresOnlyItsOwn", security.NewPathPrefixMatcher("/x"), &anonymousTokenSource{}, FirewallConfig{Override: FirewallOverride{AccessControl: openAccessControl()}})

    if compiled := openGlobalBuilder.MustBuild(); 2 != len(compiled.Firewalls()) {
        t.Fatalf("expected the two open firewalls compiled, got %d", len(compiled.Firewalls()))
    }
}

type ownDecisionManager struct{}

func (instance *ownDecisionManager) DecideAll(runtimeInstance containercontract.Runtime, token securitycontract.Token, attributes []string, subject any) error {
    return nil
}

func (instance *ownDecisionManager) DecideAny(runtimeInstance containercontract.Runtime, token securitycontract.Token, attributes []string, subject any) error {
    return nil
}

func TestBuilder_WarnsOfARoleHierarchyNoVoterApplies(t *testing.T) {
    hierarchy := security.NewRoleHierarchy(map[string][]string{"ROLE_ADMIN": {"ROLE_USER"}})
    noRoleVoter := security.NewAccessDecisionManager(securitycontract.DecisionStrategyAffirmative, []securitycontract.Voter{&fixedVoteVoter{attribute: "EDIT_POST", result: securitycontract.VoteGranted}}, security.AccessDecisionManagerConfig{})

    for _, testCase := range []struct {
        name            string
        hierarchy       *security.RoleHierarchy
        decisionManager securitycontract.AccessDecisionManager
        reason          string
    }{
        {"the framework's manager with a role voter", hierarchy, roleDecisionManager(), ""},
        {"no hierarchy", nil, &ownDecisionManager{}, ""},
        {"a decision manager of the application's own", hierarchy, &ownDecisionManager{}, "customDecisionManager"},
        {"the framework's manager without a role voter", hierarchy, noRoleVoter, "noRoleVoter"},
    } {
        builder := NewBuilder()
        builder.SetGlobal(GlobalConfig{AccessControl: openAccessControl(), RoleHierarchy: testCase.hierarchy, AccessDecisionManager: testCase.decisionManager})
        builder.AddFirewall("main", security.NewPathPrefixMatcher("/"), &anonymousTokenSource{}, FirewallConfig{})
        builder.MustBuild()

        reasons := make([]string, 0)
        for _, warning := range builder.BootWarnings() {
            if internal.BootWarningNameRoleHierarchyNotApplied == warning.Name {
                if "main" != warning.Context["firewall"] {
                    t.Fatalf("%s: expected the warning to name the firewall, got %v", testCase.name, warning.Context)
                }

                reasons = append(reasons, fmt.Sprint(warning.Context["reason"]))
            }
        }

        if ("" == testCase.reason && 0 != len(reasons)) || ("" != testCase.reason && (1 != len(reasons) || testCase.reason != reasons[0])) {
            t.Fatalf("%s: expected the reason %q, got %v", testCase.name, testCase.reason, reasons)
        }
    }
}

/* subjectVoter supports its attribute only for a subject, as a voter judging a resource does */
type subjectVoter struct {
    attribute string
}

func (instance *subjectVoter) Supports(attribute string, subject any) bool {
    return instance.attribute == attribute && nil != subject
}

func (instance *subjectVoter) Vote(runtimeInstance containercontract.Runtime, token securitycontract.Token, attribute string, subject any) (securitycontract.VoteResult, error) {
    return securitycontract.VoteGranted, nil
}

func TestBuilder_JudgesARuleAttributeNoRoleVoterSupports(t *testing.T) {
    hierarchy := security.NewRoleHierarchy(map[string][]string{"ROLE_ADMIN": {"editor"}})
    editPost := &fixedVoteVoter{attribute: "EDIT_POST", result: securitycontract.VoteGranted}
    rules := func(attribute string) *security.AccessControl {
        return security.NewAccessControl([]security.AccessControlRule{
            accesscontrol.NewSegmentPrefixRule("/admin", accesscontrol.RuleConfig{Attributes: []string{attribute}}),
            accesscontrol.NewSegmentPrefixRule("/", accesscontrol.RuleConfig{Attributes: []string{securitycontract.AttributePublicAccess}}),
        })
    }
    managerWith := func(voters ...securitycontract.Voter) securitycontract.AccessDecisionManager {
        return security.NewAccessDecisionManager(securitycontract.DecisionStrategyAffirmative, voters, security.AccessDecisionManagerConfig{})
    }

    for _, testCase := range []struct {
        name      string
        attribute string
        hierarchy *security.RoleHierarchy
        manager   securitycontract.AccessDecisionManager
        override  bool
        decidedBy string
        refused   bool
    }{
        {"a prefixed role", "ROLE_ADMIN", nil, managerWith(security.NewRoleVoter(security.RoleVoterConfig{})), false, "", false},
        {"an attribute another voter decides", "EDIT_POST", nil, managerWith(security.NewRoleVoter(security.RoleVoterConfig{}), editPost), false, "decidedByOtherVoters", false},
        {"an attribute no voter grants", "admin", nil, managerWith(security.NewRoleVoter(security.RoleVoterConfig{})), false, "neverGranted", false},
        {"a firewall's own manager", "admin", nil, managerWith(security.NewRoleVoter(security.RoleVoterConfig{})), true, "neverGranted", false},
        {"a role voter judging every attribute", "admin", nil, managerWith(security.NewRoleVoter(security.RoleVoterConfig{EveryAttributeSupported: true})), false, "", false},
        {"a manager of the application's own", "admin", nil, &ownDecisionManager{}, false, "", false},
        {"an unprefixed role of the hierarchy", "editor", hierarchy, managerWith(security.NewRoleVoter(security.RoleVoterConfig{}), editPost), false, "", true},
        {"a prefixed role of the hierarchy", "ROLE_ADMIN", hierarchy, managerWith(security.NewRoleVoter(security.RoleVoterConfig{}), editPost), false, "", false},
        {"an attribute only a voter reading the subject may decide", "admin", nil, managerWith(security.NewRoleVoter(security.RoleVoterConfig{}), &subjectVoter{attribute: "admin"}), false, "unsupportedWithoutSubject", false},
        {"an attribute outside the hierarchy beside it", "EDIT_POST", hierarchy, managerWith(security.NewRoleVoter(security.RoleVoterConfig{}), editPost), false, "decidedByOtherVoters", false},
    } {
        builder := NewBuilder()
        firewallConfig := FirewallConfig{}
        if true == testCase.override {
            builder.SetGlobal(GlobalConfig{AccessControl: openAccessControl(), RoleHierarchy: testCase.hierarchy, AccessDecisionManager: roleDecisionManager()})
            firewallConfig.Override = FirewallOverride{GlobalAccessControlDisabled: true, AccessControl: rules(testCase.attribute), AccessDecisionManager: testCase.manager}
        } else {
            builder.SetGlobal(GlobalConfig{AccessControl: rules(testCase.attribute), RoleHierarchy: testCase.hierarchy, AccessDecisionManager: testCase.manager})
        }
        builder.AddFirewall("main", security.NewPathPrefixMatcher("/"), &anonymousTokenSource{}, firewallConfig)

        if true == testCase.refused {
            if _, compileErr := compileConfiguration(declaredConfiguration{global: builder.global, firewalls: builder.firewalls}); nil == compileErr {
                t.Fatalf("%s: expected the compile refused", testCase.name)
            } else if refusal, isRefusal := compileErr.(*exception.Error); false == isRefusal || testCase.attribute != refusal.Context()["attribute"] || "main" != refusal.Context()["firewallName"] {
                t.Fatalf("%s: expected the refusal to name the attribute and the firewall, got %v", testCase.name, compileErr)
            }

            continue
        }

        builder.MustBuild()

        decidedBy := ""
        for _, warning := range builder.BootWarnings() {
            if internal.BootWarningNameAttributeOutsideRolePrefix == warning.Name {
                if "" != decidedBy || "main" != warning.Context["firewall"] || testCase.attribute != warning.Context["attribute"] || 0 != warning.Context["ruleIndex"] {
                    t.Fatalf("%s: expected one warning naming the firewall, the attribute and the rule, got %v", testCase.name, builder.BootWarnings())
                }

                decidedBy = fmt.Sprint(warning.Context["decidedBy"])
            }
        }

        if testCase.decidedBy != decidedBy {
            t.Fatalf("%s: expected %q, got %q", testCase.name, testCase.decidedBy, decidedBy)
        }
    }
}
