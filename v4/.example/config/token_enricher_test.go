package config

import (
    "reflect"
    "testing"

    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
)

func TestScopeRoleEnricher_AddsTheStringRolesOfTheScopeToTheClaimsRolesWithoutTouchingTheOriginal(t *testing.T) {
    original := []string{"ROLE_USER"}
    claims := melodysecuritycontract.Claims{Roles: original, Scope: map[string]any{"roles": []any{"ROLE_EDITOR", 7, "ROLE_ADMIN"}}}

    enriched, enrichErr := newScopeRoleEnricher().Enrich(nil, claims)
    if nil != enrichErr {
        t.Fatalf("enrich: %v", enrichErr)
    }

    if false == reflect.DeepEqual([]string{"ROLE_USER", "ROLE_EDITOR", "ROLE_ADMIN"}, enriched.Roles) {
        t.Fatalf("expected the scope's string roles appended, got %v", enriched.Roles)
    }

    if false == reflect.DeepEqual([]string{"ROLE_USER"}, original) {
        t.Fatalf("expected the caller's role list untouched, got %v", original)
    }
}

func TestScopeRoleEnricher_LeavesTheClaimsAsTheyAreWithoutARoleListInTheScope(t *testing.T) {
    for name, scope := range map[string]map[string]any{
        "no scope":       nil,
        "no roles":       {"other": []any{"ROLE_ADMIN"}},
        "roles not list": {"roles": "ROLE_ADMIN"},
    } {
        enriched, enrichErr := newScopeRoleEnricher().Enrich(nil, melodysecuritycontract.Claims{Roles: []string{"ROLE_USER"}, Scope: scope})
        if nil != enrichErr || false == reflect.DeepEqual([]string{"ROLE_USER"}, enriched.Roles) {
            t.Fatalf("%s: expected the roles unchanged, got %v, %v", name, enriched.Roles, enrichErr)
        }
    }
}
