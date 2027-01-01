package session

import (
    "errors"
    "reflect"
    "testing"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
)

func TestAccountIndex_RecordAnswersALaterInstantThanAnyEarlierAdmission(t *testing.T) {
    index := newAccountIndex()

    first := index.record("a", "u-1", accountAdmission{}, 100)
    second := index.record("b", "u-1", accountAdmission{}, 100)

    if 100 != first.admittedAt || 101 != second.admittedAt {
        t.Fatalf("expected the second admission under a clock that did not move to come later, got %d and %d", first.admittedAt, second.admittedAt)
    }

    index.record("a", "u-2", first, 200)

    if _, held := index.idsByAccount["u-1"]["a"]; true == held {
        t.Fatalf("expected a re-admission under another account to forget the previous one")
    }

    if _, held := index.idsByAccount["u-2"]["a"]; false == held {
        t.Fatalf("expected the re-admission indexed under its account")
    }
}

func TestAccountIndex_PastLimitForgetsAnIdNoLongerHeldUnderTheAccount(t *testing.T) {
    index := newAccountIndex()
    index.record("gone", "u-1", accountAdmission{}, 100)
    index.record("moved", "u-1", accountAdmission{}, 200)
    index.record("kept", "u-1", accountAdmission{}, 300)

    held := func(sessionId string) (accountAdmission, bool) {
        switch sessionId {
        case "kept":
            return accountAdmission{account: "u-1", admittedAt: 300}, true
        case "moved":
            return accountAdmission{account: "u-2", admittedAt: 200}, true
        }

        return accountAdmission{}, false
    }

    if evicted := index.pastLimit("u-1", "kept", 1, held); 0 != len(evicted) {
        t.Fatalf("expected nothing past the limit once the stale ids are dropped, got %v", evicted)
    }

    if 1 != len(index.idsByAccount["u-1"]) {
        t.Fatalf("expected the stale ids forgotten, got %v", index.idsByAccount["u-1"])
    }
}

func TestOldestPastLimit_EvictsTheOldestAndNeverTheAdmittedId(t *testing.T) {
    live := []heldAdmission{
        {sessionId: "newest", admittedAt: 3},
        {sessionId: "admitted", admittedAt: 1},
        {sessionId: "middle", admittedAt: 2},
        {sessionId: "tie-b", admittedAt: 0},
        {sessionId: "tie-a", admittedAt: 0},
    }

    if evicted := oldestPastLimit(live, "admitted", 2); false == reflect.DeepEqual([]string{"tie-a", "tie-b", "middle"}, evicted) {
        t.Fatalf("expected the oldest three, ties by id, skipping the admitted id, got %v", evicted)
    }

    if evicted := oldestPastLimit(live, "admitted", 0); nil != evicted {
        t.Fatalf("expected keep 0 to evict nothing, got %v", evicted)
    }

    if evicted := oldestPastLimit(live, "admitted", len(live)); nil != evicted {
        t.Fatalf("expected nothing past a limit the live entries fit, got %v", evicted)
    }
}

func TestRefuseAdmission_RefusesAnEmptyIdOrAccountAndResolvesTheLimit(t *testing.T) {
    if _, refusal := refuseAdmission("", "u-1", bound.Of(1)); false == errors.Is(refusal, ErrSessionIdRequired) {
        t.Fatalf("expected an empty id refused with ErrSessionIdRequired, got %v", refusal)
    }

    requireErrorMessage(t, func() error {
        _, refusal := refuseAdmission("a", "", bound.Of(1))

        return refusal
    }(), "the account is required in admit session")

    if keep, refusal := refuseAdmission("a", "u-1", bound.Of(3)); nil != refusal || 3 != keep {
        t.Fatalf("expected the limit resolved to 3, got %d %v", keep, refusal)
    }
}

func TestErrSessionNotStoredForAdmission_CarriesItsSentinelAndNoClearId(t *testing.T) {
    notStored := errSessionNotStoredForAdmission("secret-session-id")

    if false == errors.Is(notStored, ErrAdmittedSessionNotStored) {
        t.Fatalf("expected ErrAdmittedSessionNotStored in the chain, got %v", notStored)
    }

    if sessionIdLogReference("secret-session-id") != exception.FromError(notStored).Context()["sessionReference"] {
        t.Fatalf("expected the session named by its reference, got %v", exception.FromError(notStored).Context())
    }
}

func TestEvictedResult_CountsTheNamedIds(t *testing.T) {
    if result := evictedResult([]string{"a", "b"}); 2 != result.EvictedCount || 2 != len(result.EvictedIds) {
        t.Fatalf("expected two evictions named, got %+v", result)
    }
}
