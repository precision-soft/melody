package security

import (
    "strings"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/internal"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

/* DefaultRolePrefix is the prefix a role attribute carries when RoleVoterConfig.RolePrefix is left out. */
const DefaultRolePrefix = "ROLE_"

/* RoleVoterConfig scopes the voter. RolePrefix is what an attribute begins with for the voter to judge it, DefaultRolePrefix when left out; any other attribute is left to the other voters. EveryAttributeSupported judges every attribute, the third major's voter, which denies an attribute no role names and so vetoes a custom voter's attribute under the unanimous and consensus strategies. */
type RoleVoterConfig struct {
    RolePrefix              string
    EveryAttributeSupported bool
}

/* NewRoleVoter builds the voter that grants an attribute the token holds as a role. */
func NewRoleVoter(config RoleVoterConfig) *RoleVoter {
    if "" != config.RolePrefix && true == config.EveryAttributeSupported {
        exception.Panic(exception.NewError("role voter declares a role prefix and judges every attribute, so the prefix would be ignored; declare one of the two", exceptioncontract.Context{"field": "RoleVoterConfig.RolePrefix"}, nil))
    }

    if "" != config.RolePrefix && "" == strings.TrimSpace(config.RolePrefix) {
        exception.Panic(exception.NewError("role voter prefix is blank, a prefix no attribute carries", exceptioncontract.Context{"field": "RoleVoterConfig.RolePrefix"}, nil))
    }

    rolePrefix := config.RolePrefix
    if "" == rolePrefix {
        rolePrefix = DefaultRolePrefix
    }

    return &RoleVoter{
        rolePrefix:              rolePrefix,
        everyAttributeSupported: config.EveryAttributeSupported,
    }
}

type RoleVoter struct {
    rolePrefix              string
    everyAttributeSupported bool
}

func (instance *RoleVoter) Supports(attribute string, subject any) bool {
    if true == instance.everyAttributeSupported {
        return true
    }

    return true == strings.HasPrefix(attribute, instance.rolePrefix)
}

func (instance *RoleVoter) Vote(runtimeInstance containercontract.Runtime, token securitycontract.Token, attribute string, subject any) (securitycontract.VoteResult, error) {
    if "" == attribute || false == instance.Supports(attribute, subject) {
        return securitycontract.VoteAbstain, nil
    }

    /* IsNilInterface: a typed nil token of the application's type answers IsAuthenticated true without its receiver, and Roles() below would dereference it */
    if true == internal.IsNilInterface(token) {
        return securitycontract.VoteDenied, nil
    }

    if false == token.IsAuthenticated() {
        return securitycontract.VoteDenied, nil
    }

    for _, role := range token.Roles() {
        if role == attribute {
            return securitycontract.VoteGranted, nil
        }
    }

    return securitycontract.VoteDenied, nil
}

var _ securitycontract.Voter = (*RoleVoter)(nil)
