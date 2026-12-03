package main

import (
    "testing"
)

/* the v3 target answers the names the supervised families spelled as constants before they took a target, so v3's run reads and cleans the same keys, tables and files */
func TestSupervisedExampleV3_AnswersTheNamesTheV3ExampleKeeps(t *testing.T) {
    target := newSupervisedExampleV3("http://127.0.0.1:8080")

    for name, pair := range map[string][2]string{
        "rate limit":       {target.rateLimitPrefix(), "melody-example-v3:rate_limit:"},
        "nonce":            {target.noncePrefix(), "melody-example-v3:nonce:"},
        "token":            {target.tokenStoreKeyPrefix(), "{melody-example-v3:token}:token:"},
        "epoch":            {target.tokenStoreEpochKey(), "{melody-example-v3:token}:epoch:"},
        "two-factor replay": {target.twoFactorReplayKeyPrefix(), "melody-example-v3:2fa"},
        "two-factor budget": {target.twoFactorBudgetKeyPrefix(), "melody-example-v3:second_factor_budget:"},
        "product":          {target.table(exampleProductTableName), "melody_example_v3_product"},
        "user":             {target.table(exampleUserTableName), "melody_example_v3_user"},
        "journal":          {target.table(exampleJournalTableName), "melody_example_v3_catalog_journal"},
        "audit":            {target.table(exampleAuditTableName), "melody_example_v3_audit"},
        "currency":         {target.table(exampleCurrencyTableName), "melody_example_v3_currency"},
        "two-factor":       {target.table(exampleTwoFactorTableName), "melody_example_v3_two_factor"},
        "journal file":     {target.journalPath(), "../../v3/.example/var/log/dev.log"},
        "session file":     {target.sessionPath(), "../../v3/.example/var/session/session.json"},
        "sign-in":          {target.signInRoute(), "/login/"},
        "load balancer":    {target.loadBalancerHost, "example.melody.localhost.precision-soft.com"},
        "prometheus job":   {target.prometheusJob, "melody-example"},
        "sse channel":      {target.serverSentEventChannel(), "melody:sse"},
    } {
        if pair[1] != pair[0] {
            t.Fatalf("%s: got %q, want %q", name, pair[0], pair[1])
        }
    }
}

func TestSupervisedExampleV4_AnswersItsOwnNamesAndTheFirewallDoor(t *testing.T) {
    target := newSupervisedExampleV4("http://dev-v4:8080")

    for name, pair := range map[string][2]string{
        "rate limit":   {target.rateLimitPrefix(), "melody-example-v4:rate_limit:"},
        "two-factor budget": {target.twoFactorBudgetKeyPrefix(), "melody-example-v4:rate_limit:second_factor_budget:"},
        "token":        {target.tokenStoreKeyPrefix(), "{melody-example-v4:token}:token:"},
        "product":      {target.table(exampleProductTableName), "melody_example_v4_product"},
        "journal file": {target.journalPath(), "../../v4/.example/var/log/dev.log"},
        "sign-in":      {target.signInRoute(), "/login/check/"},
        "load balancer": {target.loadBalancerHost, "v4-example.melody.localhost.precision-soft.com"},
        "prometheus job": {target.prometheusJob, "melody-example-v4"},
        "sse channel":    {target.serverSentEventChannel(), "melody-example-v4:sse"},
    } {
        if pair[1] != pair[0] {
            t.Fatalf("%s: got %q, want %q", name, pair[0], pair[1])
        }
    }

    if 4 != target.formatVersion || 0 != newSupervisedExampleV3("http://127.0.0.1:8080").formatVersion {
        t.Fatalf("expected the fourth major's payloads marked with format version 4 and the third major's unmarked, got %d", target.formatVersion)
    }
}

func TestSupervisedExample_AtKeepsTheIdentityAndChangesTheAddress(t *testing.T) {
    target := newSupervisedExampleV3("http://127.0.0.1:8080")
    balanced := target.at("http://load-balancer")

    if "http://load-balancer" != balanced.baseUrl || target.redisNamespace != balanced.redisNamespace || "http://127.0.0.1:8080" != target.baseUrl {
        t.Fatalf("expected the address alone changed on a copy, got %+v from %+v", balanced, target)
    }
}
