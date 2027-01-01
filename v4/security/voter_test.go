package security

import (
    "testing"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

func TestRoleVoter_AbstainsWhenAttributeEmpty(t *testing.T) {
    voter := NewRoleVoter(RoleVoterConfig{})

    result, _ := voter.Vote(nil, NewAuthenticatedToken("u1", []string{"ROLE_A"}, nil), "", nil)
    if securitycontract.VoteAbstain != result {
        t.Fatalf("expected abstain")
    }
}

func TestRoleVoter_DeniesWhenTokenNil(t *testing.T) {
    voter := NewRoleVoter(RoleVoterConfig{})

    result, _ := voter.Vote(nil, nil, "ROLE_A", nil)
    if securitycontract.VoteDenied != result {
        t.Fatalf("expected denied")
    }
}

func TestRoleVoter_GrantsWhenRolePresent(t *testing.T) {
    voter := NewRoleVoter(RoleVoterConfig{})

    result, _ := voter.Vote(nil, NewAuthenticatedToken("u1", []string{"ROLE_A"}, nil), "ROLE_A", nil)
    if securitycontract.VoteGranted != result {
        t.Fatalf("expected granted")
    }
}

func TestRoleVoter_DeniesWhenTokenNotAuthenticated(t *testing.T) {
    voter := NewRoleVoter(RoleVoterConfig{})

    result, _ := voter.Vote(nil, &unauthenticatedRoledToken{roles: []string{"ROLE_ADMIN"}}, "ROLE_ADMIN", nil)

    if securitycontract.VoteDenied != result {
        t.Fatalf("expected an unauthenticated token carrying the role to be denied, got %v", result)
    }
}

func TestRoleVoter_DeniesATypedNilToken(t *testing.T) {
    voter := NewRoleVoter(RoleVoterConfig{})

    var unassignedToken *AuthenticatedToken

    result, _ := voter.Vote(nil, unassignedToken, "ROLE_A", nil)
    if securitycontract.VoteDenied != result {
        t.Fatalf("expected a typed nil token to be denied, got %v", result)
    }
}

func TestRoleVoter_JudgesOnlyItsPrefixUnlessEveryAttributeIsSupported(t *testing.T) {
    token := NewAuthenticatedToken("u1", []string{"ROLE_ADMIN", "APP_EDITOR", "admin"}, nil)

    for _, testCase := range []struct {
        name      string
        config    RoleVoterConfig
        attribute string
        supported bool
        vote      securitycontract.VoteResult
    }{
        {"the default prefix, a held role", RoleVoterConfig{}, "ROLE_ADMIN", true, securitycontract.VoteGranted},
        {"the default prefix, a missing role", RoleVoterConfig{}, "ROLE_OWNER", true, securitycontract.VoteDenied},
        {"the default prefix, a custom attribute", RoleVoterConfig{}, "EDIT_POST", false, securitycontract.VoteAbstain},
        {"the default prefix, an unprefixed role the token holds", RoleVoterConfig{}, "admin", false, securitycontract.VoteAbstain},
        {"a prefix of its own", RoleVoterConfig{RolePrefix: "APP_"}, "APP_EDITOR", true, securitycontract.VoteGranted},
        {"a prefix of its own, the default one", RoleVoterConfig{RolePrefix: "APP_"}, "ROLE_ADMIN", false, securitycontract.VoteAbstain},
        {"every attribute, an unprefixed role", RoleVoterConfig{EveryAttributeSupported: true}, "admin", true, securitycontract.VoteGranted},
        {"every attribute, a custom attribute", RoleVoterConfig{EveryAttributeSupported: true}, "EDIT_POST", true, securitycontract.VoteDenied},
    } {
        voter := NewRoleVoter(testCase.config)
        if supported := voter.Supports(testCase.attribute, nil); testCase.supported != supported {
            t.Fatalf("%s: expected Supports %v, got %v", testCase.name, testCase.supported, supported)
        }

        vote, voteErr := voter.Vote(nil, token, testCase.attribute, nil)
        if nil != voteErr || testCase.vote != vote {
            t.Fatalf("%s: expected the vote %v, got %v %v", testCase.name, testCase.vote, vote, voteErr)
        }
    }

    if "ROLE_" != DefaultRolePrefix {
        t.Fatalf("expected the default prefix ROLE_, got %q", DefaultRolePrefix)
    }
}

func TestRoleVoter_ACustomAttributeIsLeftToItsVoterUnderUnanimous(t *testing.T) {
    manager := NewAccessDecisionManager(
        securitycontract.DecisionStrategyUnanimous,
        []securitycontract.Voter{NewRoleVoter(RoleVoterConfig{}), &grantingAttributeVoter{attribute: "EDIT_POST"}},
        AccessDecisionManagerConfig{},
    )

    if decideErr := manager.DecideAll(testRuntime(), NewAuthenticatedToken("u1", []string{"ROLE_USER"}, nil), []string{"EDIT_POST"}, nil); nil != decideErr {
        t.Fatalf("expected the custom voter's grant to stand, got %v", decideErr)
    }

    everyAttribute := NewAccessDecisionManager(
        securitycontract.DecisionStrategyUnanimous,
        []securitycontract.Voter{NewRoleVoter(RoleVoterConfig{EveryAttributeSupported: true}), &grantingAttributeVoter{attribute: "EDIT_POST"}},
        AccessDecisionManagerConfig{},
    )

    if decideErr := everyAttribute.DecideAll(testRuntime(), NewAuthenticatedToken("u1", []string{"ROLE_USER"}, nil), []string{"EDIT_POST"}, nil); nil == decideErr {
        t.Fatalf("expected the role voter judging every attribute to veto the custom one")
    }
}

type grantingAttributeVoter struct {
    attribute string
}

func (instance *grantingAttributeVoter) Supports(attribute string, subject any) bool {
    return instance.attribute == attribute
}

func (instance *grantingAttributeVoter) Vote(runtimeInstance containercontract.Runtime, token securitycontract.Token, attribute string, subject any) (securitycontract.VoteResult, error) {
    return securitycontract.VoteGranted, nil
}

func TestRoleVoter_RefusesAPrefixBesideEveryAttributeAndABlankPrefix(t *testing.T) {
    for _, config := range []RoleVoterConfig{{RolePrefix: "APP_", EveryAttributeSupported: true}, {RolePrefix: "  "}} {
        expectPanicNamingField(t, "RoleVoterConfig.RolePrefix", func() { NewRoleVoter(config) })
    }

    if true == NewRoleVoter(RoleVoterConfig{}).Supports("NOT_ROLE_X", nil) {
        t.Fatalf("expected an attribute holding the prefix past its start left to the other voters")
    }
}

func TestRoleHierarchyVoter_AbstainsOnAnAttributeItsVoterDoesNotJudge(t *testing.T) {
    voter := NewRoleHierarchyVoter(NewRoleHierarchy(map[string][]string{"ROLE_ADMIN": {"ROLE_USER"}}), NewRoleVoter(RoleVoterConfig{}))

    for _, token := range []securitycontract.Token{nil, NewAnonymousToken(), NewAuthenticatedToken("u1", []string{"ROLE_ADMIN"}, nil)} {
        if vote, voteErr := voter.Vote(nil, token, "EDIT_POST", nil); nil != voteErr || securitycontract.VoteAbstain != vote {
            t.Fatalf("expected abstain, got %v %v", vote, voteErr)
        }
    }

    if vote, _ := voter.Vote(nil, NewAuthenticatedToken("u1", []string{"ROLE_ADMIN"}, nil), "ROLE_USER", nil); securitycontract.VoteGranted != vote {
        t.Fatalf("expected an inherited role granted, got %v", vote)
    }
}

func TestRoleHierarchy_NamesEveryRoleItMentions(t *testing.T) {
    names := NewRoleHierarchy(map[string][]string{"ROLE_ADMIN": {"ROLE_USER", "editor"}, "ROLE_USER": {}}).Names()
    if 3 != len(names) || "ROLE_ADMIN" != names[0] || "ROLE_USER" != names[1] || "editor" != names[2] {
        t.Fatalf("expected the three roles sorted, got %v", names)
    }
}
