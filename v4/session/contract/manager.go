package contract

import (
    "context"

    containercontract "github.com/precision-soft/melody/v4/container/contract"

    "github.com/precision-soft/melody/v4/bound"
)

/* Manager is the door to the sessions of one storage: every operation but SlidingExpiry, SetSessionTtl, StorageTimeout and CloseWithContext takes the runtime it runs under first, a nil runtime, a typed nil and one carrying no context refused first, and a done context answers an error carrying it, marked with exception.MarkInfrastructureFailure. */
type Manager interface {
    /* Session answers the stored session, nil when the id names none; a storage error keeps the mark the storage gave it, a store that could not answer marked with exception.MarkInfrastructureFailure and a refusal unmarked. */
    Session(runtimeInstance containercontract.Runtime, sessionId string) (Session, error)

    /* NewSession answers a session under an id the storage does not hold. */
    NewSession(runtimeInstance containercontract.Runtime) (Session, error)

    /* SaveSession stores a modified session and removes a cleared one. */
    SaveSession(runtimeInstance containercontract.Runtime, session Session) error

    DeleteSession(runtimeInstance containercontract.Runtime, sessionId string) error

    /* TouchSession admits a session that owes its admission, sliding expiry on or off, and with sliding on moves the stored expiry, answering whether it moved it; it moves nothing with sliding off, for a minted, modified, cleared or unavailable session, for an id deleted or rotated away, and never past the session's absolute lifetime or the end a lowered maximum gave it at load. */
    TouchSession(runtimeInstance containercontract.Runtime, session Session) (bool, error)

    /* SlidingExpiry answers whether TouchSession moves the stored expiry; the kernel calls TouchSession also for a session that owes its admission, session.AdmissionOwed. */
    SlidingExpiry() bool

    /* AdmitSession stores the session if it is minted or modified, records it under the account, and ends the account's oldest sessions past the manager's cap. */
    AdmitSession(runtimeInstance containercontract.Runtime, session Session, account string) error

    /* RegenerateSession answers the values under a fresh id, marked modified, and removes the previous entry. */
    RegenerateSession(runtimeInstance containercontract.Runtime, session Session) (Session, error)

    /* SetSessionTtl gives the session a lifetime of its own, persisted with it, used by its saves and touches and carried across a rotation; absent goes back to the manager's, a ttl past the manager's maximum is refused. */
    SetSessionTtl(session Session, ttl bound.Duration) error

    /* StorageTimeout bounds every call to the storage the kernel makes, the load, the mint, the rotation, the save and the delete, by the rule of session.ManagerConfig.StorageTimeout; a decorator forwards it. */
    StorageTimeout() bound.Duration

    CloseWithContext(closeContext context.Context) error
}
