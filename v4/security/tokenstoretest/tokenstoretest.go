package tokenstoretest

import (
    "context"
    "fmt"
    "strings"
    "sync"
    "sync/atomic"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    container "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    runtime "github.com/precision-soft/melody/v4/container/runtime"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

/* Harness is one fresh, empty store of the implementation under test and the control the table drives it with. */
type Harness struct {
    Store securitycontract.GenerationRevocableTokenStore

    /* ClockLead moves the clock the store stamps its issue instants from ahead of the true time by lead, 0 putting it back, as a node whose clock runs ahead would stamp; the lead the table asks for stays inside the store's default future-issue tolerance. Required. */
    ClockLead func(lead time.Duration)

    /* MaxDeviceGenerations is the device counter bound the store was built with, a small one such as 4 keeping its row short; 0, a store without the bound, leaves that row out. */
    MaxDeviceGenerations int

    /* LoseGenerations drops the user's revocation state from the store's backend behind the store's back, as a flush, an eviction or a reset namespace would; nil, a store that cannot lose its counters short of being built again, leaves that row out. */
    LoseGenerations func(userIdentifier string)
}

/* Factory builds one Harness per row, on the row's own t. */
type Factory func(t *testing.T) Harness

/* Run runs the revocation conformance table, one subtest per row, each on a fresh Harness. A token store of an application's own passes it before it is registered. */
func Run(t *testing.T, factory Factory) {
    t.Helper()

    if nil == factory {
        t.Fatalf("tokenstoretest.Run: the factory is nil")
    }

    for _, row := range conformanceRows() {
        t.Run(row.name, func(t *testing.T) {
            harness := factory(t)
            if nil == harness.Store || nil == harness.ClockLead {
                t.Fatalf("tokenstoretest.Run: the factory answered a harness without a store or a clock lead")
            }

            row.run(t, harness)
        })
    }
}

type conformanceRow struct {
    name string
    run  func(t *testing.T, harness Harness)
}

func conformanceRows() []conformanceRow {
    return []conformanceRow{
        {name: "a token issued right after a revoke-all resolves", run: aTokenIssuedRightAfterARevokeAllResolves},
        {name: "a token issued before a revoke-all resolves no more and stays stored", run: aTokenIssuedBeforeARevokeAllResolvesNoMore},
        {name: "a token an ahead clock stamped before a revoke-all is revoked", run: aTokenAnAheadClockStampedBeforeARevokeAllIsRevoked},
        {name: "a device revoke-all spares another device and a user revoke-all covers every device", run: aDeviceRevokeAllSparesAnotherDevice},
        {name: "revoke-all answers the generation it left current", run: aRevokeAllAnswersTheGenerationItLeftCurrent},
        {name: "concurrent issue and revoke leave no token issued before the last revoke alive", run: concurrentIssueAndRevokeLeaveNoPreRevocationTokenAlive},
        {name: "a device past the device bound folds the oldest device counter into the user's", run: aDevicePastTheBoundFoldsTheOldestDeviceIntoTheUser},
        {name: "a put over a revoked token stamps it with the current generation", run: aPutOverARevokedTokenRestampsIt},
        {name: "the generation read answers an identifier no write accepts", run: theGenerationReadAnswersAnIdentifierNoWriteAccepts},
        {name: "every door refuses a done context", run: everyDoorRefusesADoneContext},
        {name: "the incarnation is answered and stays while the store keeps its counters", run: theIncarnationStaysWhileTheStoreKeepsItsCounters},
        {name: "a generation the store lost comes back under another incarnation", run: aLostGenerationComesBackUnderAnotherIncarnation},
    }
}

/* the counters alone, the incarnation being the store's own draw */
func counters(generation securitycontract.RevocationGeneration) securitycontract.RevocationGeneration {
    return securitycontract.RevocationGeneration{User: generation.User, Device: generation.Device}
}

func liveRuntime() containercontract.Runtime {
    return runtime.NewRun(context.Background(), container.NewContainer(container.ContainerConfig{}).NewScope())
}

func put(t *testing.T, store securitycontract.GenerationRevocableTokenStore, tokenString string, userIdentifier string, deviceIdentifier string) {
    t.Helper()

    claims := securitycontract.Claims{UserIdentifier: userIdentifier, DeviceIdentifier: deviceIdentifier, Roles: []string{"ROLE_USER"}}
    if putErr := store.Put(liveRuntime(), tokenString, claims, bound.Of(time.Hour)); nil != putErr {
        t.Fatalf("Put(%q): %v", tokenString, putErr)
    }
}

func revokeAll(t *testing.T, store securitycontract.GenerationRevocableTokenStore, userIdentifier string, deviceIdentifier string) securitycontract.RevocationGeneration {
    t.Helper()

    generation, revokeErr := store.RevokeAll(liveRuntime(), userIdentifier, securitycontract.RevocationOptions{DeviceIdentifier: deviceIdentifier})
    if nil != revokeErr {
        t.Fatalf("RevokeAll(%q, %q): %v", userIdentifier, deviceIdentifier, revokeErr)
    }

    return generation
}

func requireResolves(t *testing.T, store securitycontract.GenerationRevocableTokenStore, tokenString string, expected bool, what string) {
    t.Helper()

    _, found, lookupErr := store.Lookup(liveRuntime(), tokenString)
    if nil != lookupErr {
        t.Fatalf("Lookup of %s: %v", what, lookupErr)
    }

    if expected != found {
        t.Fatalf("Lookup of %s answered found %v, expected %v", what, found, expected)
    }
}

func aTokenIssuedRightAfterARevokeAllResolves(t *testing.T, harness Harness) {
    revokeAll(t, harness.Store, "user-after", "")
    put(t, harness.Store, "token-after", "user-after", "")

    requireResolves(t, harness.Store, "token-after", true, "a token issued right after the revoke-all")
}

func aTokenIssuedBeforeARevokeAllResolvesNoMore(t *testing.T, harness Harness) {
    put(t, harness.Store, "token-before", "user-before", "phone")
    requireResolves(t, harness.Store, "token-before", true, "the token before the revoke-all")

    revokeAll(t, harness.Store, "user-before", "")

    requireResolves(t, harness.Store, "token-before", false, "the token issued before the revoke-all")

    /* a store may keep the revoked entry until a sweep or drop it at once: DeleteByUser removes at most the one entry */
    removed, deleteErr := harness.Store.DeleteByUser(liveRuntime(), "user-before")
    if nil != deleteErr || 1 < removed {
        t.Fatalf("DeleteByUser after the revoke-all removed %d (%v), expected at most the 1 entry stored", removed, deleteErr)
    }

    requireResolves(t, harness.Store, "token-before", false, "the token issued before the revoke-all, after DeleteByUser")
}

func aTokenAnAheadClockStampedBeforeARevokeAllIsRevoked(t *testing.T, harness Harness) {
    harness.ClockLead(20 * time.Second)
    put(t, harness.Store, "token-ahead", "user-ahead", "")
    harness.ClockLead(0)

    requireResolves(t, harness.Store, "token-ahead", true, "the token an ahead clock stamped, inside the future-issue tolerance")

    revokeAll(t, harness.Store, "user-ahead", "")

    requireResolves(t, harness.Store, "token-ahead", false, "the token an ahead clock stamped before the revoke-all")
}

func aDeviceRevokeAllSparesAnotherDevice(t *testing.T, harness Harness) {
    put(t, harness.Store, "token-phone", "user-devices", "phone")
    put(t, harness.Store, "token-laptop", "user-devices", "laptop")
    put(t, harness.Store, "token-bare", "user-devices", "")

    revokeAll(t, harness.Store, "user-devices", "phone")

    requireResolves(t, harness.Store, "token-phone", false, "the revoked device's token")
    requireResolves(t, harness.Store, "token-laptop", true, "another device's token")
    requireResolves(t, harness.Store, "token-bare", true, "a token with no device")

    put(t, harness.Store, "token-phone-after", "user-devices", "phone")
    requireResolves(t, harness.Store, "token-phone-after", true, "the revoked device's token issued after its revoke-all")

    revokeAll(t, harness.Store, "user-devices", "")

    for _, tokenString := range []string{"token-phone-after", "token-laptop", "token-bare"} {
        requireResolves(t, harness.Store, tokenString, false, tokenString+" after the user's revoke-all")
    }
}

func aRevokeAllAnswersTheGenerationItLeftCurrent(t *testing.T, harness Harness) {
    read := func(deviceIdentifier string) securitycontract.RevocationGeneration {
        generation, readErr := harness.Store.RevocationGeneration(liveRuntime(), "user-counter", securitycontract.RevocationOptions{DeviceIdentifier: deviceIdentifier})
        if nil != readErr {
            t.Fatalf("RevocationGeneration: %v", readErr)
        }

        return generation
    }

    if (securitycontract.RevocationGeneration{}) != counters(read("phone")) {
        t.Fatalf("a user nothing revoked stands at %+v, expected the zero generation", read("phone"))
    }

    expectations := []struct {
        device   string
        answered securitycontract.RevocationGeneration
    }{
        {device: "", answered: securitycontract.RevocationGeneration{User: 1}},
        {device: "phone", answered: securitycontract.RevocationGeneration{User: 1, Device: 1}},
        {device: "phone", answered: securitycontract.RevocationGeneration{User: 1, Device: 2}},
        {device: "", answered: securitycontract.RevocationGeneration{User: 2}},
    }

    for _, expectation := range expectations {
        answered := revokeAll(t, harness.Store, "user-counter", expectation.device)
        if expectation.answered != counters(answered) {
            t.Fatalf("RevokeAll(device %q) answered %+v, expected %+v", expectation.device, answered, expectation.answered)
        }

        if answered != read(expectation.device) {
            t.Fatalf("RevocationGeneration(device %q) reads %+v after RevokeAll answered %+v", expectation.device, read(expectation.device), answered)
        }
    }

    if (securitycontract.RevocationGeneration{User: 2, Device: 2}) != counters(read("phone")) {
        t.Fatalf("the phone stands at %+v, expected the user's 2 beside the device's 2", read("phone"))
    }
}

func concurrentIssueAndRevokeLeaveNoPreRevocationTokenAlive(t *testing.T, harness Harness) {
    const (
        issuers         = 4
        tokensPerIssuer = 40
        revokes         = 30
    )

    type issued struct {
        tokenString string

        /* the revokes started before the Put returned: the generation the token carries is at most this */
        revokesStartedByReturn int64
    }

    revokesStarted := atomic.Int64{}
    issuedCount := atomic.Int64{}
    issuedTokens := make(chan issued, issuers*tokensPerIssuer)
    failures := make(chan error, issuers+1)
    group := sync.WaitGroup{}

    group.Add(1)
    go func() {
        defer group.Done()

        /* the storm starts once a token is issued, so the row always holds tokens issued before the last revoke */
        deadline := time.Now().Add(10 * time.Second)
        for 0 == issuedCount.Load() && true == time.Now().Before(deadline) {
            time.Sleep(time.Millisecond)
        }

        for range revokes {
            revokesStarted.Add(1)
            if _, revokeErr := harness.Store.RevokeAll(liveRuntime(), "user-race", securitycontract.RevocationOptions{}); nil != revokeErr {
                failures <- revokeErr

                return
            }
        }
    }()

    for issuer := range issuers {
        group.Add(1)
        go func() {
            defer group.Done()

            for index := range tokensPerIssuer {
                tokenString := fmt.Sprintf("token-race-%d-%d", issuer, index)
                claims := securitycontract.Claims{UserIdentifier: "user-race", Roles: []string{"ROLE_USER"}}
                if putErr := harness.Store.Put(liveRuntime(), tokenString, claims, bound.Of(time.Hour)); nil != putErr {
                    failures <- putErr

                    return
                }

                issuedTokens <- issued{tokenString: tokenString, revokesStartedByReturn: revokesStarted.Load()}
                issuedCount.Add(1)

                if _, _, lookupErr := harness.Store.Lookup(liveRuntime(), tokenString); nil != lookupErr {
                    failures <- lookupErr

                    return
                }
            }
        }()
    }

    group.Wait()
    close(issuedTokens)
    close(failures)

    for failure := range failures {
        t.Fatalf("a concurrent door failed: %v", failure)
    }

    checked := 0
    for token := range issuedTokens {
        if revokes <= token.revokesStartedByReturn {
            continue
        }

        checked += 1
        requireResolves(t, harness.Store, token.tokenString, false, "a token issued before the last of the concurrent revokes")
    }

    if 0 == checked {
        t.Fatalf("no token was issued before the last revoke, so the row checked nothing")
    }

    revokeAll(t, harness.Store, "user-race", "")
    put(t, harness.Store, "token-race-after", "user-race", "")
    requireResolves(t, harness.Store, "token-race-after", true, "a token issued after the storm and a final revoke-all")
}

func readGeneration(t *testing.T, store securitycontract.GenerationRevocableTokenStore, userIdentifier string, deviceIdentifier string) securitycontract.RevocationGeneration {
    t.Helper()

    generation, readErr := store.RevocationGeneration(liveRuntime(), userIdentifier, securitycontract.RevocationOptions{DeviceIdentifier: deviceIdentifier})
    if nil != readErr {
        t.Fatalf("RevocationGeneration(%q, %q): %v", userIdentifier, deviceIdentifier, readErr)
    }

    return generation
}

func aDevicePastTheBoundFoldsTheOldestDeviceIntoTheUser(t *testing.T, harness Harness) {
    if 0 == harness.MaxDeviceGenerations {
        t.Skip("the store declares no device counter bound")
    }

    const userIdentifier = "user-fold"
    device := func(index int) string {
        return fmt.Sprintf("device-%d", index)
    }

    for index := range harness.MaxDeviceGenerations {
        revokeAll(t, harness.Store, userIdentifier, device(index))
        put(t, harness.Store, "token-"+device(index), userIdentifier, device(index))
    }

    put(t, harness.Store, "token-fold-bare", userIdentifier, "")

    if 0 != readGeneration(t, harness.Store, userIdentifier, "").User {
        t.Fatalf("the user's counter moved before the device bound was passed")
    }

    /* the second device is raised again, so the first is now the oldest */
    if 1 < harness.MaxDeviceGenerations {
        revokeAll(t, harness.Store, userIdentifier, device(1))
        put(t, harness.Store, "token-"+device(1), userIdentifier, device(1))
    }

    answered := revokeAll(t, harness.Store, userIdentifier, device(harness.MaxDeviceGenerations))
    if (securitycontract.RevocationGeneration{User: 1, Device: 1}) != counters(answered) {
        t.Fatalf("the revoke-all past the bound answered %+v, expected the user's counter folded to 1 beside the new device's 1", answered)
    }

    for index := range harness.MaxDeviceGenerations {
        requireResolves(t, harness.Store, "token-"+device(index), false, "a device's token after the fold")
    }

    requireResolves(t, harness.Store, "token-fold-bare", false, "a token with no device after the fold")

    /* the folded device starts again from zero under the raised user counter, so none of its old stamps can match */
    if (securitycontract.RevocationGeneration{User: 1}) != counters(readGeneration(t, harness.Store, userIdentifier, device(0))) {
        t.Fatalf("the folded device reads %+v, expected the raised user counter and a device counter of zero", readGeneration(t, harness.Store, userIdentifier, device(0)))
    }

    put(t, harness.Store, "token-fold-after", userIdentifier, device(0))
    requireResolves(t, harness.Store, "token-fold-after", true, "a token of the folded device issued after the fold")

    /* a device the store still tracks is raised without a fold */
    if 1 < harness.MaxDeviceGenerations {
        revokeAll(t, harness.Store, userIdentifier, device(1))
        if 1 != readGeneration(t, harness.Store, userIdentifier, "").User {
            t.Fatalf("raising a tracked device folded a counter")
        }

        requireResolves(t, harness.Store, "token-fold-after", true, "another device's token after a tracked device's revoke-all")
    }
}

func aPutOverARevokedTokenRestampsIt(t *testing.T, harness Harness) {
    put(t, harness.Store, "token-restamp", "user-restamp", "phone")
    revokeAll(t, harness.Store, "user-restamp", "")
    requireResolves(t, harness.Store, "token-restamp", false, "the token before its re-put")

    put(t, harness.Store, "token-restamp", "user-restamp", "phone")
    requireResolves(t, harness.Store, "token-restamp", true, "the token put again after the revoke-all")
}

func theGenerationReadAnswersAnIdentifierNoWriteAccepts(t *testing.T, harness Harness) {
    revokeAll(t, harness.Store, "user-wide", "")

    wideDevice := strings.Repeat("d", 64*1024)
    if (securitycontract.RevocationGeneration{User: 1}) != counters(readGeneration(t, harness.Store, "user-wide", wideDevice)) {
        t.Fatalf("the read of a device identifier no write accepts answered %+v, expected the user's generation alone", readGeneration(t, harness.Store, "user-wide", wideDevice))
    }

    if (securitycontract.RevocationGeneration{}) != counters(readGeneration(t, harness.Store, strings.Repeat("u", 64*1024), "")) {
        t.Fatalf("the read of a user identifier no write accepts answered a generation other than zero")
    }
}

func everyDoorRefusesADoneContext(t *testing.T, harness Harness) {
    put(t, harness.Store, "token-done", "user-done", "")

    doneContext, cancel := context.WithCancel(context.Background())
    cancel()
    doneRuntime := runtime.NewRun(doneContext, container.NewContainer(container.ContainerConfig{}).NewScope())

    claims := securitycontract.Claims{UserIdentifier: "user-done", Roles: []string{"ROLE_USER"}}
    doors := map[string]func() error{
        "Put": func() error {
            return harness.Store.Put(doneRuntime, "token-done-2", claims, bound.Of(time.Hour))
        },
        "Lookup": func() error {
            _, _, err := harness.Store.Lookup(doneRuntime, "token-done")

            return err
        },
        "Delete": func() error {
            return harness.Store.Delete(doneRuntime, "token-done")
        },
        "DeleteByUser": func() error {
            _, err := harness.Store.DeleteByUser(doneRuntime, "user-done")

            return err
        },
        "RevokeAll": func() error {
            _, err := harness.Store.RevokeAll(doneRuntime, "user-done", securitycontract.RevocationOptions{})

            return err
        },
        "RevocationGeneration": func() error {
            _, err := harness.Store.RevocationGeneration(doneRuntime, "user-done", securitycontract.RevocationOptions{})

            return err
        },
    }

    for door, call := range doors {
        if err := call(); nil == err {
            t.Fatalf("%s answered no error on a done context", door)
        }
    }

    requireResolves(t, harness.Store, "token-done", true, "the token the refused doors left alone")
}

func theIncarnationStaysWhileTheStoreKeepsItsCounters(t *testing.T, harness Harness) {
    first := readGeneration(t, harness.Store, "user-incarnation", "phone")
    if "" == first.Incarnation {
        t.Fatalf("the generation read answered no incarnation")
    }

    put(t, harness.Store, "token-incarnation", "user-incarnation", "phone")
    answered := revokeAll(t, harness.Store, "user-incarnation", "phone")
    if first.Incarnation != answered.Incarnation {
        t.Fatalf("RevokeAll answered the incarnation %q, expected the one read before it, %q", answered.Incarnation, first.Incarnation)
    }

    answered = revokeAll(t, harness.Store, "user-incarnation", "")
    if first.Incarnation != answered.Incarnation || first.Incarnation != readGeneration(t, harness.Store, "user-incarnation", "phone").Incarnation {
        t.Fatalf("the incarnation moved while the store kept its counters")
    }
}

func aLostGenerationComesBackUnderAnotherIncarnation(t *testing.T, harness Harness) {
    if nil == harness.LoseGenerations {
        t.Skip("the store declares no way to lose its counters short of being built again")
    }

    /* the stamp a stateless token carries when it is issued, then revoked */
    stamped := readGeneration(t, harness.Store, "user-lost", "phone")
    put(t, harness.Store, "token-lost", "user-lost", "phone")
    revokeAll(t, harness.Store, "user-lost", "")

    harness.LoseGenerations("user-lost")

    current := readGeneration(t, harness.Store, "user-lost", "phone")
    if false == stamped.RevokedBy(current) {
        t.Fatalf("a stamp taken before the revoke-all reads current again after the store lost its counters: stamped %+v, current %+v", stamped, current)
    }

    if "" == current.Incarnation || stamped.Incarnation == current.Incarnation {
        t.Fatalf("the generation recreated after the loss answered the incarnation %q, expected a new one", current.Incarnation)
    }

    requireResolves(t, harness.Store, "token-lost", false, "a token stored before the loss of its counters")

    put(t, harness.Store, "token-lost-after", "user-lost", "phone")
    requireResolves(t, harness.Store, "token-lost-after", true, "a token stored after the loss")
}
