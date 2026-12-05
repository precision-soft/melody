package config

import (
    "github.com/precision-soft/melody/v4/exception"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/security"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

/* BootWarning is one hazard the compiled declaration admits; the application writes each into the configured journal once, at the boot */
type BootWarning = internal.BootWarning

func compileBootWarnings(compiled *security.CompiledConfiguration, global GlobalConfig, firewalls []firewallDeclaration) []BootWarning {
    warnings := make([]BootWarning, 0)

    if nil == compiled {
        return warnings
    }

    warnings = append(warnings, firewallDoorReachWarnings(compiled.Firewalls())...)
    warnings = append(warnings, csrfDisabledLoginWarnings(global, firewalls)...)
    warnings = append(warnings, roleHierarchyNotAppliedWarnings(compiled.Firewalls())...)
    warnings = append(warnings, attributeOutsideRolePrefixWarnings(compiled.Firewalls())...)

    return warnings
}

/* csrfDisabledLoginWarnings names every firewall that signs users in and checks none of their requests for forgery */
func csrfDisabledLoginWarnings(global GlobalConfig, firewalls []firewallDeclaration) []BootWarning {
    warnings := make([]BootWarning, 0)

    for _, firewall := range firewalls {
        if "" == firewall.config.Login.Path || security.CsrfModeDisabled != effectiveCsrf(global, firewall).Mode {
            continue
        }

        declaredBy := "global"
        if "" != firewall.config.Csrf.Mode {
            declaredBy = "firewall"
        }

        warnings = append(warnings, BootWarning{
            Name:    internal.BootWarningNameCsrfDisabledOnLoginFirewall,
            Message: "a firewall that signs users in checks no request for cross-site forgery",
            Context: loggingcontract.Context{
                "firewall":   firewall.name,
                "declaredBy": declaredBy,
            },
        })
    }

    return warnings
}

/* roleHierarchyNotAppliedWarnings names every firewall whose role hierarchy reaches no voter: the compiler wraps the role voters of the framework's decision manager, so a decision manager of the application's own, or one without a role voter, decides on the token's roles as they are */
func roleHierarchyNotAppliedWarnings(firewalls []*security.CompiledFirewall) []BootWarning {
    warnings := make([]BootWarning, 0)

    for _, firewall := range firewalls {
        if nil == firewall || nil == firewall.RoleHierarchy() || true == exception.IsNil(firewall.AccessDecisionManager()) {
            continue
        }

        reason := "customDecisionManager"
        if decisionManager, isFrameworkManager := firewall.AccessDecisionManager().(*security.AccessDecisionManager); true == isFrameworkManager {
            if true == holdsRoleHierarchyVoter(decisionManager) {
                continue
            }

            reason = "noRoleVoter"
        }

        warnings = append(warnings, BootWarning{
            Name:    internal.BootWarningNameRoleHierarchyNotApplied,
            Message: "a firewall declares a role hierarchy its access control does not apply: its decision manager is the application's own, or holds no role voter, so access rules decide on the token's roles as they are, while IsGranted and the switch user check still expand them",
            Context: loggingcontract.Context{
                "firewall": firewall.Name(),
                "reason":   reason,
            },
        })
    }

    return warnings
}

func holdsRoleHierarchyVoter(decisionManager *security.AccessDecisionManager) bool {
    for _, voter := range decisionManager.Voters() {
        if _, isHierarchyVoter := voter.(*security.RoleHierarchyVoter); true == isHierarchyVoter {
            return true
        }
    }

    return false
}

/* attributeOutsideRolePrefixWarnings names every rule attribute of a firewall whose role voters judge none of it: a role spelled without the prefix is then decided by the other voters alone, or refused by all */
func attributeOutsideRolePrefixWarnings(firewalls []*security.CompiledFirewall) []BootWarning {
    warnings := make([]BootWarning, 0)

    for _, firewall := range firewalls {
        if nil == firewall || nil == firewall.AccessControl() || true == exception.IsNil(firewall.AccessDecisionManager()) {
            continue
        }

        roleVoters, otherVoters := splitRoleVoters(firewall.AccessDecisionManager())
        if 0 == len(roleVoters) {
            continue
        }

        for ruleIndex, rule := range firewall.AccessControl().Rules() {
            for _, attribute := range rule.Attributes() {
                if securitycontract.AttributePublicAccess == attribute || true == anyVoterSupports(roleVoters, attribute) {
                    continue
                }

                decidedBy := "neverGranted"
                if true == anyVoterSupports(otherVoters, attribute) {
                    decidedBy = "decidedByOtherVoters"
                }

                warnings = append(warnings, BootWarning{
                    Name:    internal.BootWarningNameAttributeOutsideRolePrefix,
                    Message: "an access rule attribute is judged by no role voter, since it lacks the voter's role prefix: if it is a role, the other voters alone decide it, or no voter grants it",
                    Context: loggingcontract.Context{
                        "firewall":  firewall.Name(),
                        "ruleIndex": ruleIndex,
                        "attribute": attribute,
                        "decidedBy": decidedBy,
                    },
                })
            }
        }
    }

    return warnings
}
