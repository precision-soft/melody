package session

import (
    "sort"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    sessioncontract "github.com/precision-soft/melody/v4/session/contract"
)

/* accountAdmission keeps admittedAt in unix nanoseconds */
type accountAdmission struct {
    account    string
    admittedAt int64
}

/* accountIndex takes no lock: the storage that owns it holds its lock around every call */
type accountIndex struct {
    idsByAccount   map[string]map[string]struct{}
    lastAdmittedAt int64
}

func newAccountIndex() *accountIndex {
    return &accountIndex{idsByAccount: make(map[string]map[string]struct{})}
}

/* record answers a later instant than any earlier admission, so the order of admissions survives a clock that does not move */
func (instance *accountIndex) record(sessionId string, account string, previous accountAdmission, now int64) accountAdmission {
    instance.forget(sessionId, previous.account)

    admittedAt := now
    if admittedAt <= instance.lastAdmittedAt {
        admittedAt = instance.lastAdmittedAt + 1
    }

    admission := accountAdmission{account: account, admittedAt: admittedAt}
    instance.restore(sessionId, admission)

    return admission
}

func (instance *accountIndex) restore(sessionId string, admission accountAdmission) {
    if "" == admission.account {
        return
    }

    ids, exists := instance.idsByAccount[admission.account]
    if false == exists {
        ids = make(map[string]struct{})
        instance.idsByAccount[admission.account] = ids
    }

    ids[sessionId] = struct{}{}

    if admission.admittedAt > instance.lastAdmittedAt {
        instance.lastAdmittedAt = admission.admittedAt
    }
}

func (instance *accountIndex) forget(sessionId string, account string) {
    if "" == account {
        return
    }

    ids, exists := instance.idsByAccount[account]
    if false == exists {
        return
    }

    delete(ids, sessionId)

    if 0 == len(ids) {
        delete(instance.idsByAccount, account)
    }
}

type heldAdmission struct {
    sessionId  string
    admittedAt int64
}

/* pastLimit never answers the id being admitted; keep 0 is no limit */
func (instance *accountIndex) pastLimit(account string, admittedId string, keep int, held func(sessionId string) (accountAdmission, bool)) []string {
    ids := instance.idsByAccount[account]

    live := make([]heldAdmission, 0, len(ids))
    for sessionId := range ids {
        admission, isHeld := held(sessionId)
        if false == isHeld || account != admission.account {
            instance.forget(sessionId, account)

            continue
        }

        live = append(live, heldAdmission{sessionId: sessionId, admittedAt: admission.admittedAt})
    }

    return oldestPastLimit(live, admittedId, keep)
}

/* oldestPastLimit never answers the id being admitted; keep 0 is no limit */
func oldestPastLimit(live []heldAdmission, admittedId string, keep int) []string {
    if 0 == keep || len(live) <= keep {
        return nil
    }

    sort.Slice(live, func(left int, right int) bool {
        if live[left].admittedAt == live[right].admittedAt {
            return live[left].sessionId < live[right].sessionId
        }

        return live[left].admittedAt < live[right].admittedAt
    })

    excess := len(live) - keep
    evictedIds := make([]string, 0, excess)

    for _, candidate := range live {
        if excess == len(evictedIds) {
            break
        }

        if admittedId == candidate.sessionId {
            continue
        }

        evictedIds = append(evictedIds, candidate.sessionId)
    }

    return evictedIds
}

/* refuseAdmission answers the entries an account keeps, 0 for no bound */
func refuseAdmission(sessionId string, account string, limit bound.Count) (int, error) {
    if "" == sessionId {
        return 0, exception.NewError("session id is required in admit session", nil, ErrSessionIdRequired)
    }

    if "" == account {
        return 0, exception.NewError("the account is required in admit session", exceptioncontract.Context{"argument": "account"}, nil)
    }

    return sessioncontract.ResolveAdmissionLimit(limit)
}

func errSessionNotStoredForAdmission(sessionId string) error {
    return exception.NewError(
        "the session admitted is not stored",
        exceptioncontract.Context{"sessionReference": sessionIdLogReference(sessionId)},
        ErrAdmittedSessionNotStored,
    )
}

func evictedResult(evictedIds []string) sessioncontract.AdmitResult {
    return sessioncontract.AdmitResult{EvictedCount: len(evictedIds), EvictedIds: evictedIds}
}
