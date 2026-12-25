package storagetest

import (
    "context"
    "crypto/sha256"
    "encoding/hex"
    "errors"
    "fmt"
    "slices"
    "strings"
    "sync"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/clock"
    container "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    runtime "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/session"
    sessioncontract "github.com/precision-soft/melody/v4/session/contract"
)

/* Harness is one fresh, empty storage of the implementation under test and the controls the table drives it with. */
type Harness struct {
    /* Storage is closed by a cleanup the factory registers on its t; a row that closes it too makes that cleanup a second CloseWithContext. */
    Storage sessioncontract.Storage

    /* Advance moves the storage's time forward: a storage that reads a clock advances the clock it was built on, a store that keeps its own expiry ages what it stored. Required. */
    Advance func(elapsed time.Duration)

    /* Sweep removes the lapsed entries now, for a storage that removes them in the background; nil for a store that drops a lapsed entry itself. */
    Sweep func()
}

/* FactoryOptions is what a row asks of the storage it is handed. */
type FactoryOptions struct {
    /* MaxSessions is the cap the row needs; absent is the implementation's default. */
    MaxSessions bound.Count

    /* MaxValueBytes is the size bound of one session's encoded values the row needs; absent is the implementation's default. */
    MaxValueBytes bound.Count
}

/* Factory builds one Harness per row, on the row's own t. */
type Factory func(t *testing.T, options FactoryOptions) Harness

/* Config states what the implementation under test honestly differs in. */
type Config struct {
    /* EvictedIdsUnnamed is set by a storage that keeps a digest of each id: Admit then answers how many entries it removed and names none. */
    EvictedIdsUnnamed bool

    /* MaxSessionsUnsupported leaves out the rows of a full storage, for a storage with no cap. */
    MaxSessionsUnsupported bool

    /* WritesFenced runs the rows of a write-back refused for DeleteOptions.Retention and AdmitOptions.Retention and of a fenced id's rotation refused, for a storage that fences writes across instances; one that leaves the fence to the manager's own memory keeps it unset. */
    WritesFenced bool

    /* MaxValueBytesUnsupported leaves out the row of a session past its size bound. */
    MaxValueBytesUnsupported bool
}

/* Run runs the conformance table of sessioncontract.Storage, one subtest per row, each on a fresh Harness. A storage of an application's own passes it before it is registered under session.ServiceSessionStorage. */
func Run(t *testing.T, factory Factory, config Config) {
    t.Helper()

    if nil == factory {
        t.Fatalf("storagetest.Run: the factory is nil")
    }

    table := &suite{factory: factory, config: config}
    table.fresh(t, FactoryOptions{})

    for _, row := range conformanceRows() {
        if true == row.full && true == config.MaxSessionsUnsupported {
            continue
        }

        if true == row.sized && true == config.MaxValueBytesUnsupported {
            continue
        }

        if true == row.fenced && false == config.WritesFenced {
            continue
        }

        t.Run(row.name, func(t *testing.T) {
            row.run(t, table)
        })
    }
}

type suite struct {
    factory Factory
    config  Config
}

func (instance *suite) fresh(t *testing.T, options FactoryOptions) Harness {
    t.Helper()

    harness := instance.factory(t, options)
    if nil == harness.Storage {
        t.Fatalf("storagetest.Run: the factory answered a Harness with a nil Storage")
    }

    if nil == harness.Advance {
        t.Fatalf("storagetest.Run: the factory answered a Harness with a nil Advance")
    }

    return harness
}

func (instance *suite) sweptAndUnswept(t *testing.T, check func(t *testing.T, harness Harness, sweep func())) {
    t.Run("unswept", func(t *testing.T) {
        check(t, instance.fresh(t, FactoryOptions{}), func() {})
    })

    probe := instance.fresh(t, FactoryOptions{})
    if nil == probe.Sweep {
        return
    }

    t.Run("swept", func(t *testing.T) {
        harness := instance.fresh(t, FactoryOptions{})
        check(t, harness, harness.Sweep)
    })
}

type conformanceRow struct {
    name   string
    full   bool
    sized  bool
    fenced bool
    run    func(t *testing.T, table *suite)
}

const contractSessionId = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

type contextlessRuntime struct {
    containercontract.Runtime
}

func (instance *contextlessRuntime) Context() context.Context {
    return nil
}

func refusedRuntimes() []containercontract.Runtime {
    var typedNil *contextlessRuntime

    return []containercontract.Runtime{nil, typedNil, &contextlessRuntime{}}
}

func runtimeUnder(ctx context.Context) containercontract.Runtime {
    return runtime.NewRun(ctx, container.NewContainer(container.ContainerConfig{}).NewScope())
}

func liveRuntime() containercontract.Runtime {
    return runtimeUnder(context.Background())
}

func cancelledRuntime() containercontract.Runtime {
    ctx, cancel := context.WithCancel(context.Background())
    cancel()

    return runtimeUnder(ctx)
}

/* requireRuntimeRefused checks a refusal of an absent runtime: an unmarked error, answered ahead of the closed storage */
func requireRuntimeRefused(t *testing.T, door string, err error) {
    t.Helper()

    if nil == err || true == errors.Is(err, session.ErrStorageClosed) || true == exception.IsInfrastructureFailure(err) {
        t.Fatalf("expected %s to refuse the absent runtime first, as an unmarked refusal, got %v", door, err)
    }
}

func requireErrorMessage(t *testing.T, err error, expected string) {
    t.Helper()

    if nil == err || expected != err.Error() {
        t.Fatalf("expected %q, got %v", expected, err)
    }
}

/* idOf answers a label's id in the manager's shape, 32 lowercase hex characters; an id already in that shape is answered as it is */
func idOf(label string) string {
    if true == isSessionIdShaped(label) {
        return label
    }

    sum := sha256.Sum256([]byte(label))

    return hex.EncodeToString(sum[:])[:32]
}

func isSessionIdShaped(value string) bool {
    if 32 != len(value) {
        return false
    }

    for index := 0; index < len(value); index++ {
        character := value[index]
        if false == ('a' <= character && 'f' >= character) && false == ('0' <= character && '9' >= character) {
            return false
        }
    }

    return true
}

func store(t *testing.T, storage sessioncontract.Storage, sessionId string, ttl bound.Duration) {
    t.Helper()

    if saveErr := storage.Save(liveRuntime(), idOf(sessionId), map[string]any{"id": sessionId}, ttl, sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected save error for %s: %v", sessionId, saveErr)
    }
}

func storeValues(t *testing.T, storage sessioncontract.Storage, sessionId string, values map[string]any, ttl bound.Duration) {
    t.Helper()

    if saveErr := storage.Save(liveRuntime(), idOf(sessionId), values, ttl, sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected save error for %s: %v", sessionId, saveErr)
    }
}

func remove(t *testing.T, storage sessioncontract.Storage, sessionId string) {
    t.Helper()

    if deleteErr := storage.Delete(liveRuntime(), idOf(sessionId), sessioncontract.DeleteOptions{}); nil != deleteErr {
        t.Fatalf("unexpected delete error for %s: %v", sessionId, deleteErr)
    }
}

func (instance *suite) admit(t *testing.T, storage sessioncontract.Storage, sessionId string, account string, limit bound.Count) sessioncontract.AdmitResult {
    t.Helper()

    admission, admitErr := storage.Admit(liveRuntime(), idOf(sessionId), account, sessioncontract.AdmitOptions{Limit: limit})
    if nil != admitErr {
        t.Fatalf("unexpected admit error for %s: %v", sessionId, admitErr)
    }

    if true == instance.config.EvictedIdsUnnamed && 0 != len(admission.EvictedIds) {
        t.Fatalf("expected a storage that names no evicted id to name none, got %v", admission.EvictedIds)
    }

    if false == instance.config.EvictedIdsUnnamed && len(admission.EvictedIds) != admission.EvictedCount {
        t.Fatalf("expected a storage holding clear ids to name every entry it removed, got %d removed and %v named", admission.EvictedCount, admission.EvictedIds)
    }

    return admission
}

func (instance *suite) requireEvicted(t *testing.T, storage sessioncontract.Storage, admission sessioncontract.AdmitResult, expected ...string) {
    t.Helper()

    if len(expected) != admission.EvictedCount {
        t.Fatalf("expected %v evicted, got %d removed (%v named)", expected, admission.EvictedCount, admission.EvictedIds)
    }

    if false == instance.config.EvictedIdsUnnamed {
        named := slices.Clone(admission.EvictedIds)
        slices.Sort(named)
        wanted := make([]string, 0, len(expected))
        for _, label := range expected {
            wanted = append(wanted, idOf(label))
        }
        slices.Sort(wanted)

        if false == slices.Equal(wanted, named) {
            t.Fatalf("expected %v evicted, got %v", expected, admission.EvictedIds)
        }
    }

    for _, sessionId := range expected {
        requireHeld(t, storage, map[string]bool{sessionId: false})
    }
}

func requireHeld(t *testing.T, storage sessioncontract.Storage, expected map[string]bool) {
    t.Helper()

    for sessionId, held := range expected {
        loadResult, loadErr := storage.Load(liveRuntime(), idOf(sessionId), sessioncontract.LoadOptions{})
        exists := loadResult.Found
        if nil != loadErr || held != exists {
            t.Fatalf("expected %s held %t, got %t (%v)", sessionId, held, exists, loadErr)
        }
    }
}

func requireTouched(t *testing.T, storage sessioncontract.Storage, sessionId string, ttl bound.Duration, interval time.Duration, expected bool, step string) {
    t.Helper()

    touched, touchErr := storage.Touch(liveRuntime(), idOf(sessionId), ttl, sessioncontract.TouchOptions{Interval: bound.Of(interval)})
    if nil != touchErr || expected != touched {
        t.Fatalf("%s: expected touched %t, got %t %v", step, expected, touched, touchErr)
    }
}

func closedStorage(t *testing.T, table *suite) sessioncontract.Storage {
    t.Helper()

    storage := table.fresh(t, FactoryOptions{}).Storage
    if closeErr := storage.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    return storage
}

func conformanceRows() []conformanceRow {
    return []conformanceRow{
        {name: "every door refuses an absent runtime first", run: rowEveryDoorRefusesAnAbsentRuntimeFirst},
        {name: "a closed storage refuses before a bad id", run: rowAClosedStorageRefusesBeforeABadId},
        {name: "a bad id and a refused ttl are judged before a done context", run: rowABadIdAndARefusedTtlAreJudgedBeforeADoneContext},
        {name: "a done context answers its bare error before the store is touched", run: rowADoneContextAnswersItsBareErrorBeforeTheStoreIsTouched},
        {name: "an absent ttl is refused and stores nothing", run: rowAnAbsentTtlIsRefusedAndStoresNothing},
        {name: "a ttl below a second is refused", run: rowATtlBelowASecondIsRefused},
        {name: "an unlimited ttl never lapses", run: rowAnUnlimitedTtlNeverLapses},
        {name: "a saved session is loaded as saved", run: rowASavedSessionIsLoadedAsSaved},
        {name: "a load hands out a copy", run: rowALoadHandsOutACopy},
        {name: "a delete removes the entry and a second delete answers nil", run: rowADeleteRemovesTheEntryAndASecondDeleteAnswersNil},
        {name: "a lapsed entry is absent without a sweep", run: rowALapsedEntryIsAbsentWithoutASweep},
        {name: "touch on a missing or lapsed id answers false and creates nothing", run: rowTouchOnAMissingOrLapsedIdAnswersFalseAndCreatesNothing},
        {name: "touch moves the expiry only past the interval", run: rowTouchMovesTheExpiryOnlyPastTheInterval},
        {name: "touch writes nothing a second inside the interval and writes a second past it", run: rowTouchWritesNothingInsideTheIntervalAndWritesPastIt},
        {name: "touch with no interval moves the expiry at every touch", run: rowTouchWithNoIntervalMovesTheExpiryAtEveryTouch},
        {name: "touch has nothing to move under an unlimited ttl", run: rowTouchHasNothingToMoveUnderAnUnlimitedTtl},
        {name: "shorten brings a later or unlimited expiry in and never lengthens or creates", run: rowShortenBringsALaterOrUnlimitedExpiryIn},
        {name: "shorten stores the recorded ttl in the same write and creates nothing", run: rowShortenStoresTheRecordedTtl},
        {name: "touch stores the instant and the ttl in the write that moves the expiry", run: rowTouchStoresTheInstantAndTheTtlInTheWriteThatMovesTheExpiry},
        {name: "shorten stores the stored ttl and gives the entry no ttl of its own", run: rowShortenStoresTheStoredTtlAndGivesNoTtlOfItsOwn},
        {name: "a manager's save stores the ttl it saved under and its instant", run: rowAManagersSaveStoresTheTtlAndTheInstant},
        {name: "a lowered ttl clamps an entry stored under the longer one at its load", run: rowALoweredTtlClampsAnEntryStoredUnderTheLongerOne},
        {name: "a sliding session touched since its save is not ended early by a lowered maximum", run: rowASlidingSessionIsNotEndedEarlyByALoweredMaximum},
        {name: "admit past the limit removes the account's oldest and answers them", run: rowAdmitPastTheLimitRemovesTheAccountsOldest},
        {name: "admit forgets lapsed and deleted sessions before counting", run: rowAdmitForgetsLapsedAndDeletedSessionsBeforeCounting},
        {name: "admit is idempotent for a pair already recorded", run: rowAdmitIsIdempotentForAPairAlreadyRecorded},
        {name: "admit refuses an empty account an unknown id and an absent limit", run: rowAdmitRefusesAnEmptyAccountAnUnknownIdAndAnAbsentLimit},
        {name: "admit unlimited records and evicts nothing", run: rowAdmitUnlimitedRecordsAndEvictsNothing},
        {name: "admit does not count another account's sessions", run: rowAdmitDoesNotCountAnotherAccountsSessions},
        {name: "admit refuses a lapsed id", run: rowAdmitRefusesALapsedId},
        {name: "a lapsed entry no write removed holds no place", run: rowALapsedEntryNoWriteRemovedHoldsNoPlace},
        {name: "admit keeps the order of admissions under a clock that does not move", run: rowAdmitKeepsTheOrderOfAdmissions},
        {name: "admit never evicts the id being admitted past a lowered limit", run: rowAdmitNeverEvictsTheIdBeingAdmitted},
        {name: "save keeps the account an entry was admitted under", run: rowSaveKeepsTheAccountAnEntryWasAdmittedUnder},
        {name: "the save before an admission leaves the entry out of the index", run: rowTheSaveBeforeAnAdmissionLeavesTheEntryOutOfTheIndex},
        {name: "admit takes the admission marker out of the stored values", run: rowAdmitTakesTheAdmissionMarkerOut},
        {name: "a lapsed entry saved again is counted under the account its values carry", run: rowALapsedEntrySavedAgainIsCountedUnderItsAccount},
        {name: "a lapsed entry saved again is the newest of its account", run: rowALapsedEntrySavedAgainIsTheNewestOfItsAccount},
        {name: "a full storage refuses a new id and frees a place at a delete and a lapse", full: true, run: rowAFullStorageRefusesANewId},
        {name: "a save of a stored id moves its expiry either way", run: rowASaveOfAStoredIdMovesItsExpiry},
        {name: "admit under a second account takes the entry out of the first's count", run: rowAdmitUnderASecondAccountTakesTheEntryOutOfTheFirst},
        {name: "a full storage answers a done context before the refusal", full: true, run: rowAFullStorageAnswersADoneContextFirst},
        {name: "a rotation's delete reserves the place for the id it names", full: true, run: rowARotationReservesThePlaceForTheIdItNames},
        {name: "a second rotation hands the reserved place on to the id it names", full: true, run: rowASecondRotationHandsTheReservedPlaceOn},
        {name: "a delete of a reserved id frees its place", full: true, run: rowADeleteOfAReservedIdFreesItsPlace},
        {name: "a rotation of an entry without expiry reserves for the retention only", full: true, run: rowARotationOfAnEntryWithoutExpiryReservesForTheRetention},
        {name: "a session past its size bound is refused and the stored one kept", sized: true, run: rowASessionPastItsSizeBoundIsRefused},
        {name: "concurrent admissions of one account keep it at its limit", run: rowConcurrentAdmissionsKeepTheAccountAtItsLimit},
        {name: "a rotated-away id is refused its write-back for the retention", fenced: true, run: rowARotatedAwayIdIsRefusedItsWriteBack},
        {name: "a rotation of an id already gone is refused while its fence stands", fenced: true, run: rowARotationOfAFencedIdIsRefused},
        {name: "an id an admission evicted is refused its write-back for the retention", fenced: true, run: rowAnEvictedIdIsRefusedItsWriteBack},
    }
}

func rowEveryDoorRefusesAnAbsentRuntimeFirst(t *testing.T, table *suite) {
    storage := closedStorage(t, table)

    for _, refused := range refusedRuntimes() {
        _, loadErr := storage.Load(refused, "", sessioncontract.LoadOptions{})
        requireRuntimeRefused(t, "Load", loadErr)

        requireRuntimeRefused(t, "Save", storage.Save(refused, "", map[string]any{}, bound.Duration{}, sessioncontract.SaveOptions{}))

        requireRuntimeRefused(t, "Delete", storage.Delete(refused, "", sessioncontract.DeleteOptions{}))

        _, touchErr := storage.Touch(refused, "", bound.Duration{}, sessioncontract.TouchOptions{Interval: bound.Of(-time.Second)})
        requireRuntimeRefused(t, "Touch", touchErr)

        _, shortenErr := storage.Shorten(refused, "", bound.Duration{}, sessioncontract.ShortenOptions{})
        requireRuntimeRefused(t, "Shorten", shortenErr)

        _, admitErr := storage.Admit(refused, "", "", sessioncontract.AdmitOptions{})
        requireRuntimeRefused(t, "Admit", admitErr)
    }
}

func everyDoor(storage sessioncontract.Storage, runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration) map[string]error {
    _, loadErr := storage.Load(runtimeInstance, sessionId, sessioncontract.LoadOptions{})
    _, touchErr := storage.Touch(runtimeInstance, sessionId, ttl, sessioncontract.TouchOptions{})
    _, shortenErr := storage.Shorten(runtimeInstance, sessionId, ttl, sessioncontract.ShortenOptions{})
    _, admitErr := storage.Admit(runtimeInstance, sessionId, "account", sessioncontract.AdmitOptions{Limit: bound.Of(1)})

    return map[string]error{
        "Load":    loadErr,
        "Save":    storage.Save(runtimeInstance, sessionId, map[string]any{}, ttl, sessioncontract.SaveOptions{}),
        "Delete":  storage.Delete(runtimeInstance, sessionId, sessioncontract.DeleteOptions{}),
        "Touch":   touchErr,
        "Shorten": shortenErr,
        "Admit":   admitErr,
    }
}

func requireEveryDoorRefused(t *testing.T, refusals map[string]error, sentinel error) {
    t.Helper()

    for door, refusal := range refusals {
        if false == errors.Is(refusal, sentinel) {
            t.Fatalf("expected %s refused with %v, got %v", door, sentinel, refusal)
        }
    }
}

func requireBareContextError(t *testing.T, door string, err error) {
    t.Helper()

    if false == errors.Is(err, context.Canceled) || true == exception.IsInfrastructureFailure(err) {
        t.Fatalf("expected %s to answer the bare context error, got %v", door, err)
    }
}

func rowAClosedStorageRefusesBeforeABadId(t *testing.T, table *suite) {
    requireEveryDoorRefused(t, everyDoor(closedStorage(t, table), cancelledRuntime(), "", bound.Duration{}), session.ErrStorageClosed)
}

func rowABadIdAndARefusedTtlAreJudgedBeforeADoneContext(t *testing.T, table *suite) {
    storage := table.fresh(t, FactoryOptions{}).Storage

    requireEveryDoorRefused(t, everyDoor(storage, cancelledRuntime(), "", bound.Duration{}), session.ErrSessionIdRequired)

    requireErrorMessage(t, storage.Save(cancelledRuntime(), contractSessionId, map[string]any{}, bound.Duration{}, sessioncontract.SaveOptions{}), "the session ttl is required")

    _, touchErr := storage.Touch(cancelledRuntime(), contractSessionId, bound.Duration{}, sessioncontract.TouchOptions{})
    requireErrorMessage(t, touchErr, "the session ttl is required")

    _, shortenErr := storage.Shorten(cancelledRuntime(), contractSessionId, bound.Duration{}, sessioncontract.ShortenOptions{})
    requireErrorMessage(t, shortenErr, "the session ttl is required")
}

func rowADoneContextAnswersItsBareErrorBeforeTheStoreIsTouched(t *testing.T, table *suite) {
    harness := table.fresh(t, FactoryOptions{})
    storage := harness.Storage

    saveErr := storage.Save(cancelledRuntime(), contractSessionId, map[string]any{"a": "b"}, bound.Of(time.Hour), sessioncontract.SaveOptions{})
    requireBareContextError(t, "Save", saveErr)

    requireHeld(t, storage, map[string]bool{contractSessionId: false})

    storeValues(t, storage, contractSessionId, map[string]any{"a": "b"}, bound.Of(time.Hour))

    requireBareContextError(t, "Delete", storage.Delete(cancelledRuntime(), contractSessionId, sessioncontract.DeleteOptions{}))

    requireHeld(t, storage, map[string]bool{contractSessionId: true})

    loadResult, loadErr := storage.Load(cancelledRuntime(), contractSessionId, sessioncontract.LoadOptions{})
    exists := loadResult.Found
    data := loadResult.Values
    if nil != data || true == exists {
        t.Fatalf("expected nil and false beside the context error, got %v and %v", data, exists)
    }
    requireBareContextError(t, "Load", loadErr)

    deadlineContext, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
    defer cancel()

    if _, deadlineErr := storage.Load(runtimeUnder(deadlineContext), contractSessionId, sessioncontract.LoadOptions{}); false == errors.Is(deadlineErr, context.DeadlineExceeded) {
        t.Fatalf("expected a context past its deadline to answer it, got %v", deadlineErr)
    }

    store(t, storage, "shortened", bound.Of(time.Hour))
    store(t, storage, "admitted", bound.Of(time.Hour))

    _, touchErr := storage.Touch(cancelledRuntime(), contractSessionId, bound.Of(2*time.Hour), sessioncontract.TouchOptions{})
    requireBareContextError(t, "Touch", touchErr)

    _, shortenErr := storage.Shorten(cancelledRuntime(), idOf("shortened"), bound.Of(time.Minute), sessioncontract.ShortenOptions{})
    requireBareContextError(t, "Shorten", shortenErr)

    _, admitErr := storage.Admit(cancelledRuntime(), idOf("admitted"), "account", sessioncontract.AdmitOptions{Limit: bound.Of(1)})
    requireBareContextError(t, "Admit", admitErr)

    table.requireEvicted(t, storage, table.admit(t, storage, "shortened", "account", bound.Of(1)))

    harness.Advance(30 * time.Minute)

    requireHeld(t, storage, map[string]bool{"shortened": true})

    harness.Advance(31 * time.Minute)

    requireHeld(t, storage, map[string]bool{contractSessionId: false})
}

func rowAnAbsentTtlIsRefusedAndStoresNothing(t *testing.T, table *suite) {
    storage := table.fresh(t, FactoryOptions{}).Storage

    requireErrorMessage(t, storage.Save(liveRuntime(), contractSessionId, map[string]any{"a": "b"}, bound.Duration{}, sessioncontract.SaveOptions{}), "the session ttl is required")

    requireHeld(t, storage, map[string]bool{contractSessionId: false})
}

func rowATtlBelowASecondIsRefused(t *testing.T, table *suite) {
    storage := table.fresh(t, FactoryOptions{}).Storage

    saveErr := storage.Save(liveRuntime(), contractSessionId, map[string]any{"a": "b"}, bound.Of(time.Millisecond), sessioncontract.SaveOptions{})
    if nil == saveErr || "ttl" != exception.LogContext(saveErr, exception.LogContextOptions{})["field"] {
        t.Fatalf("expected a ttl under a second to be refused naming the ttl, got %v", saveErr)
    }

    requireHeld(t, storage, map[string]bool{contractSessionId: false})
}

func rowAnUnlimitedTtlNeverLapses(t *testing.T, table *suite) {
    harness := table.fresh(t, FactoryOptions{})

    store(t, harness.Storage, contractSessionId, bound.UnlimitedDuration())

    harness.Advance(100 * 365 * 24 * time.Hour)

    requireHeld(t, harness.Storage, map[string]bool{contractSessionId: true})
}

func rowASavedSessionIsLoadedAsSaved(t *testing.T, table *suite) {
    storage := table.fresh(t, FactoryOptions{}).Storage

    storeValues(t, storage, "saved", map[string]any{"name": "value", "other": "second"}, bound.Of(time.Hour))

    loadResult, loadErr := storage.Load(liveRuntime(), idOf("saved"), sessioncontract.LoadOptions{})
    exists := loadResult.Found
    data := loadResult.Values
    if nil != loadErr || false == exists || 2 != len(data) || "value" != data["name"] || "second" != data["other"] {
        t.Fatalf("expected the values saved, got %v, %t and %v", data, exists, loadErr)
    }

    storeValues(t, storage, "saved", map[string]any{"name": "replaced"}, bound.Of(time.Hour))

    if loadResult, _ := storage.Load(liveRuntime(), idOf("saved"), sessioncontract.LoadOptions{}); 1 != len(loadResult.Values) || "replaced" != loadResult.Values["name"] {
        t.Fatalf("expected a second save to replace the values, got %v", loadResult.Values)
    }
}

func rowALoadHandsOutACopy(t *testing.T, table *suite) {
    storage := table.fresh(t, FactoryOptions{}).Storage

    values := map[string]any{"name": "value"}
    storeValues(t, storage, "copied", values, bound.Of(time.Hour))
    values["name"] = "changed after the save"

    loadResult, _ := storage.Load(liveRuntime(), idOf("copied"), sessioncontract.LoadOptions{})
    data := loadResult.Values
    if "value" != data["name"] {
        t.Fatalf("expected the save to keep its own copy, got %v", data)
    }

    data["name"] = "changed after the load"
    data["added"] = "after the load"

    if loadResult, _ := storage.Load(liveRuntime(), idOf("copied"), sessioncontract.LoadOptions{}); 1 != len(loadResult.Values) || "value" != loadResult.Values["name"] {
        t.Fatalf("expected a change to a loaded map to change nothing stored, got %v", loadResult.Values)
    }
}

func rowADeleteRemovesTheEntryAndASecondDeleteAnswersNil(t *testing.T, table *suite) {
    storage := table.fresh(t, FactoryOptions{}).Storage

    store(t, storage, "deleted", bound.Of(time.Hour))
    store(t, storage, "kept", bound.Of(time.Hour))

    remove(t, storage, "deleted")
    requireHeld(t, storage, map[string]bool{"deleted": false, "kept": true})

    remove(t, storage, "deleted")
    remove(t, storage, "never stored")
}

func rowALapsedEntryIsAbsentWithoutASweep(t *testing.T, table *suite) {
    harness := table.fresh(t, FactoryOptions{})

    store(t, harness.Storage, "lapsing", bound.Of(time.Minute))
    store(t, harness.Storage, "kept", bound.Of(time.Hour))

    harness.Advance(2 * time.Minute)

    requireHeld(t, harness.Storage, map[string]bool{"lapsing": false, "kept": true})
}

func rowTouchOnAMissingOrLapsedIdAnswersFalseAndCreatesNothing(t *testing.T, table *suite) {
    harness := table.fresh(t, FactoryOptions{})

    requireTouched(t, harness.Storage, "missing", bound.Of(time.Hour), time.Minute, false, "a missing id")

    store(t, harness.Storage, "lapsing", bound.Of(time.Minute))
    harness.Advance(time.Minute)

    requireTouched(t, harness.Storage, "lapsing", bound.Of(time.Hour), time.Second, false, "a lapsed id")

    requireHeld(t, harness.Storage, map[string]bool{"missing": false, "lapsing": false})
}

func rowTouchMovesTheExpiryOnlyPastTheInterval(t *testing.T, table *suite) {
    harness := table.fresh(t, FactoryOptions{})

    store(t, harness.Storage, "read", bound.Of(time.Hour))
    harness.Advance(10 * time.Minute)

    requireTouched(t, harness.Storage, "read", bound.Of(time.Hour), 30*time.Minute, false, "within the interval")

    harness.Advance(25 * time.Minute)

    requireTouched(t, harness.Storage, "read", bound.Of(time.Hour), 30*time.Minute, true, "past the interval")

    harness.Advance(50 * time.Minute)
    requireHeld(t, harness.Storage, map[string]bool{"read": true})

    harness.Advance(10 * time.Minute)
    requireHeld(t, harness.Storage, map[string]bool{"read": false})
}

/* a second each side of the interval, since a store keeping its own expiry also ages by the real time a call takes */
func rowTouchWritesNothingInsideTheIntervalAndWritesPastIt(t *testing.T, table *suite) {
    harness := table.fresh(t, FactoryOptions{})

    store(t, harness.Storage, "read", bound.Of(time.Hour))
    harness.Advance(30*time.Minute - time.Second)

    requireTouched(t, harness.Storage, "read", bound.Of(time.Hour), 30*time.Minute, false, "a second inside the interval")

    harness.Advance(2 * time.Second)

    requireTouched(t, harness.Storage, "read", bound.Of(time.Hour), 30*time.Minute, true, "a second past the interval")
}

func rowTouchWithNoIntervalMovesTheExpiryAtEveryTouch(t *testing.T, table *suite) {
    harness := table.fresh(t, FactoryOptions{})

    store(t, harness.Storage, "read", bound.Of(time.Hour))

    for _, step := range []string{"the first touch", "the second touch"} {
        harness.Advance(time.Second)

        touched, touchErr := harness.Storage.Touch(liveRuntime(), idOf("read"), bound.Of(time.Hour), sessioncontract.TouchOptions{})
        if nil != touchErr || false == touched {
            t.Fatalf("%s: expected an absent interval to write, got %t %v", step, touched, touchErr)
        }
    }

    harness.Advance(time.Hour - time.Second)
    requireHeld(t, harness.Storage, map[string]bool{"read": true})

    harness.Advance(2 * time.Second)
    requireHeld(t, harness.Storage, map[string]bool{"read": false})
}

func rowTouchHasNothingToMoveUnderAnUnlimitedTtl(t *testing.T, table *suite) {
    storage := table.fresh(t, FactoryOptions{}).Storage

    store(t, storage, "read", bound.Of(time.Hour))

    requireTouched(t, storage, "read", bound.UnlimitedDuration(), 0, false, "an unlimited ttl")

    if _, touchErr := storage.Touch(liveRuntime(), idOf("read"), bound.Of(time.Hour), sessioncontract.TouchOptions{Interval: bound.Of(-time.Second)}); nil == touchErr {
        t.Fatal("expected a negative interval refused")
    }

    if _, touchErr := storage.Touch(liveRuntime(), idOf("read"), bound.Of(time.Hour), sessioncontract.TouchOptions{Interval: bound.UnlimitedDuration()}); nil == touchErr {
        t.Fatal("expected an unlimited interval refused")
    }
}

func rowShortenBringsALaterOrUnlimitedExpiryIn(t *testing.T, table *suite) {
    harness := table.fresh(t, FactoryOptions{})
    storage := harness.Storage

    store(t, storage, "later", bound.Of(720*time.Hour))
    store(t, storage, "unlimited", bound.UnlimitedDuration())
    store(t, storage, "earlier", bound.Of(time.Hour))
    store(t, storage, "deleted", bound.Of(720*time.Hour))
    remove(t, storage, "deleted")

    for _, sessionId := range []string{"later", "unlimited", "earlier", "deleted", "missing"} {
        expected := "later" == sessionId || "unlimited" == sessionId

        if shortened, shortenErr := storage.Shorten(liveRuntime(), idOf(sessionId), bound.Of(48*time.Hour), sessioncontract.ShortenOptions{}); nil != shortenErr || expected != shortened {
            t.Fatalf("expected %s shortened %t, got %t %v", sessionId, expected, shortened, shortenErr)
        }
    }

    if shortened, shortenErr := storage.Shorten(liveRuntime(), idOf("later"), bound.Of(48*time.Hour), sessioncontract.ShortenOptions{}); nil != shortenErr || true == shortened {
        t.Fatalf("expected a second shorten to the same end to write nothing, got %t %v", shortened, shortenErr)
    }

    if shortened, shortenErr := storage.Shorten(liveRuntime(), idOf("later"), bound.UnlimitedDuration(), sessioncontract.ShortenOptions{}); nil != shortenErr || true == shortened {
        t.Fatalf("expected nothing to shorten under an unlimited ttl, got %t %v", shortened, shortenErr)
    }

    if loadResult, _ := storage.Load(liveRuntime(), idOf("later"), sessioncontract.LoadOptions{}); "later" != loadResult.Values["id"] {
        t.Fatalf("expected the values left as stored, got %v", loadResult.Values)
    }

    harness.Advance(time.Hour + time.Second)

    requireHeld(t, storage, map[string]bool{"later": true, "unlimited": true, "earlier": false, "deleted": false, "missing": false})

    harness.Advance(47 * time.Hour)

    requireHeld(t, storage, map[string]bool{"later": false, "unlimited": false})
}

/* a ttl rewritten only at the next save would make every read under a lowered maximum shorten again */
func rowShortenStoresTheRecordedTtl(t *testing.T, table *suite) {
    harness := table.fresh(t, FactoryOptions{})
    storage := harness.Storage
    recorded := sessioncontract.ShortenOptions{RecordedTtl: bound.Of(48 * time.Hour)}

    for _, sessionId := range []string{"later", "earlier", "deleted"} {
        ttl := bound.Of(720 * time.Hour)
        if "earlier" == sessionId {
            ttl = bound.Of(time.Hour)
        }

        storeValues(t, storage, sessionId, map[string]any{"id": sessionId, session.SessionKeyTtl: "720h0m0s"}, ttl)
    }
    remove(t, storage, "deleted")

    for _, sessionId := range []string{"later", "earlier"} {
        if shortened, shortenErr := storage.Shorten(liveRuntime(), idOf(sessionId), bound.Of(48*time.Hour), recorded); nil != shortenErr || false == shortened {
            t.Fatalf("expected %s written, got %t %v", sessionId, shortened, shortenErr)
        }

        loadResult, loadErr := storage.Load(liveRuntime(), idOf(sessionId), sessioncontract.LoadOptions{})
        exists := loadResult.Found
        data := loadResult.Values
        if nil != loadErr || false == exists || "48h0m0s" != data[session.SessionKeyTtl] || sessionId != data["id"] {
            t.Fatalf("expected %s stored with the recorded ttl and its values, got %v %t %v", sessionId, data, exists, loadErr)
        }
    }

    if shortened, shortenErr := storage.Shorten(liveRuntime(), idOf("later"), bound.Of(48*time.Hour), recorded); nil != shortenErr || true == shortened {
        t.Fatalf("expected a second shorten to the same end and ttl to write nothing, got %t %v", shortened, shortenErr)
    }

    for _, sessionId := range []string{"deleted", "missing"} {
        if shortened, shortenErr := storage.Shorten(liveRuntime(), idOf(sessionId), bound.Of(48*time.Hour), recorded); nil != shortenErr || true == shortened {
            t.Fatalf("expected %s neither written nor created, got %t %v", sessionId, shortened, shortenErr)
        }
    }

    harness.Advance(time.Hour + time.Second)

    requireHeld(t, storage, map[string]bool{"later": true, "earlier": false, "deleted": false, "missing": false})

    if shortened, shortenErr := storage.Shorten(liveRuntime(), idOf("earlier"), bound.Of(48*time.Hour), sessioncontract.ShortenOptions{RecordedTtl: bound.Of(time.Hour)}); nil != shortenErr || true == shortened {
        t.Fatalf("expected a lapsed entry neither written nor revived, got %t %v", shortened, shortenErr)
    }

    requireHeld(t, storage, map[string]bool{"earlier": false})
}

func requireStoredValues(t *testing.T, storage sessioncontract.Storage, sessionId string, expected map[string]any, step string) map[string]any {
    t.Helper()

    loadResult, loadErr := storage.Load(liveRuntime(), sessionId, sessioncontract.LoadOptions{})
    exists := loadResult.Found
    data := loadResult.Values
    if nil != loadErr || false == exists {
        t.Fatalf("%s: expected %s stored, got %t %v", step, sessionId, exists, loadErr)
    }

    for key, value := range expected {
        if nil == value {
            if _, has := data[key]; true == has {
                t.Fatalf("%s: expected no %s stored, got %v", step, key, data)
            }

            continue
        }

        if value != data[key] {
            t.Fatalf("%s: expected %s stored as %v, got %v", step, key, value, data)
        }
    }

    return data
}

func instantText(instant time.Time) string {
    return instant.UTC().Format(time.RFC3339Nano)
}

func rowTouchStoresTheInstantAndTheTtlInTheWriteThatMovesTheExpiry(t *testing.T, table *suite) {
    harness := table.fresh(t, FactoryOptions{})
    storage := harness.Storage
    touchedAt := time.Date(2026, time.March, 1, 12, 40, 0, 0, time.UTC)

    storeValues(t, storage, "read", map[string]any{"id": "read", session.SessionKeyWrittenAt: "2026-03-01T12:00:00Z", session.SessionKeyStoredTtl: "1h0m0s"}, bound.Of(time.Hour))
    harness.Advance(10 * time.Minute)

    if touched, touchErr := storage.Touch(liveRuntime(), idOf("read"), bound.Of(2*time.Hour), sessioncontract.TouchOptions{WrittenAt: touchedAt, Interval: bound.Of(30 * time.Minute)}); nil != touchErr || false == touched {
        t.Fatalf("expected the touch past the interval to write, got %t %v", touched, touchErr)
    }

    requireStoredValues(t, storage, idOf("read"), map[string]any{"id": "read", session.SessionKeyWrittenAt: instantText(touchedAt), session.SessionKeyStoredTtl: "2h0m0s"}, "the touch that moved the expiry")

    if touched, touchErr := storage.Touch(liveRuntime(), idOf("read"), bound.Of(2*time.Hour), sessioncontract.TouchOptions{WrittenAt: touchedAt.Add(time.Minute), Interval: bound.Of(30 * time.Minute)}); nil != touchErr || true == touched {
        t.Fatalf("expected the touch inside the interval to write nothing, got %t %v", touched, touchErr)
    }

    requireStoredValues(t, storage, idOf("read"), map[string]any{session.SessionKeyWrittenAt: instantText(touchedAt), session.SessionKeyStoredTtl: "2h0m0s"}, "the touch inside the interval")

    harness.Advance(31 * time.Minute)

    requireTouched(t, storage, "read", bound.Of(2*time.Hour), 30*time.Minute, true, "a touch with no instant")
    requireStoredValues(t, storage, idOf("read"), map[string]any{session.SessionKeyWrittenAt: instantText(touchedAt), session.SessionKeyStoredTtl: "2h0m0s"}, "a touch with no instant")

    if touched, touchErr := storage.Touch(liveRuntime(), idOf("missing"), bound.Of(2*time.Hour), sessioncontract.TouchOptions{WrittenAt: touchedAt}); nil != touchErr || true == touched {
        t.Fatalf("expected a missing id neither written nor created, got %t %v", touched, touchErr)
    }

    requireHeld(t, storage, map[string]bool{"missing": false})
}

func rowShortenStoresTheStoredTtlAndGivesNoTtlOfItsOwn(t *testing.T, table *suite) {
    storage := table.fresh(t, FactoryOptions{}).Storage
    lowered := sessioncontract.ShortenOptions{StoredTtl: bound.Of(12 * time.Hour)}

    storeValues(t, storage, "plain", map[string]any{"id": "plain", session.SessionKeyStoredTtl: "24h0m0s"}, bound.Of(24*time.Hour))

    if shortened, shortenErr := storage.Shorten(liveRuntime(), idOf("plain"), bound.Of(12*time.Hour), lowered); nil != shortenErr || false == shortened {
        t.Fatalf("expected the shorten to write, got %t %v", shortened, shortenErr)
    }

    requireStoredValues(t, storage, idOf("plain"), map[string]any{"id": "plain", session.SessionKeyStoredTtl: "12h0m0s", session.SessionKeyTtl: nil}, "the shorten")

    if shortened, shortenErr := storage.Shorten(liveRuntime(), idOf("plain"), bound.Of(12*time.Hour), lowered); nil != shortenErr || true == shortened {
        t.Fatalf("expected a second shorten to the same end and ttl to write nothing, got %t %v", shortened, shortenErr)
    }
}

/* the manager's clock is its own, the storage's time is moved through the harness: both move together */
func managerClockAndAdvance(harness Harness) (*clock.FrozenClock, func(elapsed time.Duration)) {
    managerClock := clock.NewFrozenClock(time.Date(2026, time.March, 1, 12, 0, 0, 0, time.UTC))

    return managerClock, func(elapsed time.Duration) {
        managerClock.Advance(elapsed)
        harness.Advance(elapsed)
    }
}

func savedManagerSession(t *testing.T, manager *session.Manager, ttl bound.Duration) sessioncontract.Session {
    t.Helper()

    sessionInstance, newErr := manager.NewSession(liveRuntime())
    if nil != newErr {
        t.Fatalf("unexpected new session error: %v", newErr)
    }

    sessionInstance.Set("user", "alice")

    if false == ttl.IsAbsent() {
        if ttlErr := manager.SetSessionTtl(sessionInstance, ttl); nil != ttlErr {
            t.Fatalf("unexpected ttl error: %v", ttlErr)
        }
    }

    if saveErr := manager.SaveSession(liveRuntime(), sessionInstance); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    return sessionInstance
}

func requireManagerSession(t *testing.T, manager *session.Manager, sessionId string, alive bool, step string) sessioncontract.Session {
    t.Helper()

    sessionInstance, loadErr := manager.Session(liveRuntime(), sessionId)
    if nil != loadErr || alive != (nil != sessionInstance) {
        t.Fatalf("%s: expected the session alive %t, got %v %v", step, alive, sessionInstance, loadErr)
    }

    return sessionInstance
}

func rowAManagersSaveStoresTheTtlAndTheInstant(t *testing.T, table *suite) {
    harness := table.fresh(t, FactoryOptions{})
    managerClock, _ := managerClockAndAdvance(harness)
    manager := session.NewManager(harness.Storage, session.ManagerConfig{Ttl: bound.Of(24 * time.Hour), Clock: managerClock, MaxSessionTtl: bound.Of(720 * time.Hour)})

    plain := savedManagerSession(t, manager, bound.Duration{})
    requireStoredValues(t, harness.Storage, plain.Id(), map[string]any{"user": "alice", session.SessionKeyStoredTtl: "24h0m0s", session.SessionKeyWrittenAt: instantText(managerClock.Now()), session.SessionKeyTtl: nil}, "a save on the manager's ttl")

    remembered := savedManagerSession(t, manager, bound.Of(720*time.Hour))
    requireStoredValues(t, harness.Storage, remembered.Id(), map[string]any{session.SessionKeyStoredTtl: "720h0m0s", session.SessionKeyTtl: "720h0m0s"}, "a save on a ttl of its own")
}

func rowALoweredTtlClampsAnEntryStoredUnderTheLongerOne(t *testing.T, table *suite) {
    harness := table.fresh(t, FactoryOptions{})
    managerClock, advance := managerClockAndAdvance(harness)
    longer := session.NewManager(harness.Storage, session.ManagerConfig{Ttl: bound.Of(24 * time.Hour), Clock: managerClock})
    lowered := session.NewManager(harness.Storage, session.ManagerConfig{Ttl: bound.Of(12 * time.Hour), Clock: managerClock})

    pastTheLoweredTtl := savedManagerSession(t, longer, bound.Duration{})
    advance(2 * time.Hour)
    withinTheLoweredTtl := savedManagerSession(t, longer, bound.Duration{})
    advance(11 * time.Hour)

    requireManagerSession(t, lowered, pastTheLoweredTtl.Id(), false, "an entry saved 13h ago under a 12h ttl")
    requireHeld(t, harness.Storage, map[string]bool{pastTheLoweredTtl.Id(): false})

    requireManagerSession(t, lowered, withinTheLoweredTtl.Id(), true, "an entry saved 11h ago under a 12h ttl")
    requireStoredValues(t, harness.Storage, withinTheLoweredTtl.Id(), map[string]any{"user": "alice", session.SessionKeyStoredTtl: "12h0m0s", session.SessionKeyTtl: nil}, "the shorten at load")

    advance(time.Hour + 2*time.Second)

    requireHeld(t, harness.Storage, map[string]bool{withinTheLoweredTtl.Id(): false})
}

/* a second of slack each side, since a store keeping its own expiry also ages by the real time a call takes */
func rowASlidingSessionIsNotEndedEarlyByALoweredMaximum(t *testing.T, table *suite) {
    harness := table.fresh(t, FactoryOptions{})
    managerClock, advance := managerClockAndAdvance(harness)
    remembering := session.NewManager(harness.Storage, session.ManagerConfig{Ttl: bound.Of(time.Hour), Clock: managerClock, SlidingExpiry: true, MaxSessionTtl: bound.Of(720 * time.Hour)})
    lowered := session.NewManager(harness.Storage, session.ManagerConfig{Ttl: bound.Of(time.Hour), Clock: managerClock, SlidingExpiry: true, MaxSessionTtl: bound.Of(48 * time.Hour)})

    remembered := savedManagerSession(t, remembering, bound.Of(720*time.Hour))
    advance(71 * time.Hour)

    held := requireManagerSession(t, remembering, remembered.Id(), true, "the read before the touch")
    if wrote, touchErr := remembering.TouchSession(liveRuntime(), held); nil != touchErr || false == wrote {
        t.Fatalf("expected the touch to write, got %t %v", wrote, touchErr)
    }

    requireStoredValues(t, harness.Storage, remembered.Id(), map[string]any{session.SessionKeyWrittenAt: instantText(managerClock.Now()), session.SessionKeyStoredTtl: "720h0m0s"}, "the touch")

    advance(time.Hour)

    requireManagerSession(t, lowered, remembered.Id(), true, "an hour after the touch, 72h after the save")
    requireStoredValues(t, harness.Storage, remembered.Id(), map[string]any{session.SessionKeyTtl: "48h0m0s", session.SessionKeyStoredTtl: "48h0m0s"}, "the shorten at load")

    advance(47*time.Hour - 2*time.Second)
    requireManagerSession(t, lowered, remembered.Id(), true, "before 48h after the touch")

    advance(3 * time.Second)
    requireManagerSession(t, lowered, remembered.Id(), false, "48h after the touch")
}

func rowAdmitPastTheLimitRemovesTheAccountsOldest(t *testing.T, table *suite) {
    storage := table.fresh(t, FactoryOptions{}).Storage

    for _, sessionId := range []string{"first", "second", "third"} {
        store(t, storage, sessionId, bound.Of(time.Hour))
    }

    table.requireEvicted(t, storage, table.admit(t, storage, "first", "account", bound.Of(2)))
    table.requireEvicted(t, storage, table.admit(t, storage, "second", "account", bound.Of(2)))
    table.requireEvicted(t, storage, table.admit(t, storage, "third", "account", bound.Of(2)), "first")

    requireHeld(t, storage, map[string]bool{"second": true, "third": true})
}

func rowAdmitForgetsLapsedAndDeletedSessionsBeforeCounting(t *testing.T, table *suite) {
    harness := table.fresh(t, FactoryOptions{})
    storage := harness.Storage

    store(t, storage, "lapsing", bound.Of(time.Minute))
    store(t, storage, "deleted", bound.Of(time.Hour))
    store(t, storage, "kept", bound.Of(time.Hour))

    for _, sessionId := range []string{"lapsing", "deleted", "kept"} {
        table.admit(t, storage, sessionId, "account", bound.Of(3))
    }

    remove(t, storage, "deleted")

    harness.Advance(2 * time.Minute)

    store(t, storage, "newest", bound.Of(time.Hour))

    table.requireEvicted(t, storage, table.admit(t, storage, "newest", "account", bound.Of(2)))

    requireHeld(t, storage, map[string]bool{"kept": true, "newest": true})
}

func rowAdmitIsIdempotentForAPairAlreadyRecorded(t *testing.T, table *suite) {
    storage := table.fresh(t, FactoryOptions{}).Storage

    store(t, storage, "first", bound.Of(time.Hour))
    store(t, storage, "second", bound.Of(time.Hour))
    table.admit(t, storage, "first", "account", bound.Of(2))
    table.admit(t, storage, "second", "account", bound.Of(2))

    table.requireEvicted(t, storage, table.admit(t, storage, "first", "account", bound.Of(2)))

    store(t, storage, "third", bound.Of(time.Hour))

    table.requireEvicted(t, storage, table.admit(t, storage, "third", "account", bound.Of(2)), "first")
}

func rowAdmitRefusesAnEmptyAccountAnUnknownIdAndAnAbsentLimit(t *testing.T, table *suite) {
    storage := table.fresh(t, FactoryOptions{}).Storage

    store(t, storage, "stored", bound.Of(time.Hour))

    if _, admitErr := storage.Admit(liveRuntime(), idOf("stored"), "", sessioncontract.AdmitOptions{Limit: bound.Of(1)}); nil == admitErr {
        t.Fatal("expected an empty account refused")
    }

    if _, admitErr := storage.Admit(liveRuntime(), idOf("unknown"), "account", sessioncontract.AdmitOptions{Limit: bound.Of(1)}); nil == admitErr || false == errors.Is(admitErr, session.ErrAdmittedSessionNotStored) {
        t.Fatalf("expected an unknown id refused, got %v", admitErr)
    }

    if _, admitErr := storage.Admit(liveRuntime(), idOf("stored"), "account", sessioncontract.AdmitOptions{Limit: bound.Count{}}); nil == admitErr {
        t.Fatal("expected an absent limit refused")
    }

    if _, admitErr := storage.Admit(liveRuntime(), idOf("stored"), "account", sessioncontract.AdmitOptions{Limit: bound.Of(0)}); nil == admitErr {
        t.Fatal("expected a limit below one refused")
    }
}

func rowAdmitUnlimitedRecordsAndEvictsNothing(t *testing.T, table *suite) {
    storage := table.fresh(t, FactoryOptions{}).Storage

    for index := range 5 {
        sessionId := fmt.Sprintf("held-%d", index)
        store(t, storage, sessionId, bound.Of(time.Hour))

        table.requireEvicted(t, storage, table.admit(t, storage, sessionId, "account", bound.UnlimitedCount()))
    }

    store(t, storage, "capped", bound.Of(time.Hour))

    table.requireEvicted(t, storage, table.admit(t, storage, "capped", "account", bound.Of(2)), "held-0", "held-1", "held-2", "held-3")

    requireHeld(t, storage, map[string]bool{"held-4": true, "capped": true})
}

func rowAdmitDoesNotCountAnotherAccountsSessions(t *testing.T, table *suite) {
    storage := table.fresh(t, FactoryOptions{}).Storage

    store(t, storage, "other", bound.Of(time.Hour))
    store(t, storage, "mine", bound.Of(time.Hour))
    table.admit(t, storage, "other", "other-account", bound.Of(1))

    table.requireEvicted(t, storage, table.admit(t, storage, "mine", "account", bound.Of(1)))

    requireHeld(t, storage, map[string]bool{"other": true, "mine": true})
}

func rowAdmitRefusesALapsedId(t *testing.T, table *suite) {
    harness := table.fresh(t, FactoryOptions{})

    store(t, harness.Storage, "lapsing", bound.Of(time.Minute))
    harness.Advance(time.Minute)

    if _, admitErr := harness.Storage.Admit(liveRuntime(), idOf("lapsing"), "account", sessioncontract.AdmitOptions{Limit: bound.Of(1)}); nil == admitErr || false == errors.Is(admitErr, session.ErrAdmittedSessionNotStored) {
        t.Fatalf("expected a lapsed id refused, got %v", admitErr)
    }
}

func rowALapsedEntryNoWriteRemovedHoldsNoPlace(t *testing.T, table *suite) {
    harness := table.fresh(t, FactoryOptions{})
    storage := harness.Storage

    store(t, storage, "lapsing", bound.Of(time.Minute))
    store(t, storage, "kept", bound.Of(time.Hour))
    store(t, storage, "newest", bound.Of(time.Hour))
    table.admit(t, storage, "lapsing", "account", bound.Of(3))
    table.admit(t, storage, "kept", "account", bound.Of(3))

    harness.Advance(2 * time.Minute)

    table.requireEvicted(t, storage, table.admit(t, storage, "newest", "account", bound.Of(2)))

    requireHeld(t, storage, map[string]bool{"kept": true, "newest": true})
}

func rowAdmitKeepsTheOrderOfAdmissions(t *testing.T, table *suite) {
    /* both orders over the same ids: a tie broken by id, or by a digest of it, evicts the same id in both and fails one */
    for _, admissionOrder := range [][]string{{"first", "second"}, {"second", "first"}} {
        storage := table.fresh(t, FactoryOptions{}).Storage

        for _, sessionId := range []string{"first", "second", "newest"} {
            store(t, storage, sessionId, bound.Of(time.Hour))
        }

        table.admit(t, storage, admissionOrder[0], "account", bound.Of(2))
        table.admit(t, storage, admissionOrder[1], "account", bound.Of(2))

        table.requireEvicted(t, storage, table.admit(t, storage, "newest", "account", bound.Of(2)), admissionOrder[0])
    }
}

func rowAdmitNeverEvictsTheIdBeingAdmitted(t *testing.T, table *suite) {
    storage := table.fresh(t, FactoryOptions{}).Storage

    for _, sessionId := range []string{"first", "second", "third"} {
        store(t, storage, sessionId, bound.Of(time.Hour))
        table.admit(t, storage, sessionId, "account", bound.Of(3))
    }

    table.requireEvicted(t, storage, table.admit(t, storage, "first", "account", bound.Of(2)), "second")

    requireHeld(t, storage, map[string]bool{"first": true, "third": true})
}

func rowSaveKeepsTheAccountAnEntryWasAdmittedUnder(t *testing.T, table *suite) {
    storage := table.fresh(t, FactoryOptions{}).Storage

    store(t, storage, "first", bound.Of(time.Hour))
    table.admit(t, storage, "first", "account", bound.Of(1))
    store(t, storage, "first", bound.Of(time.Hour))
    store(t, storage, "second", bound.Of(time.Hour))

    table.requireEvicted(t, storage, table.admit(t, storage, "second", "account", bound.Of(1)), "first")
}

func rowTheSaveBeforeAnAdmissionLeavesTheEntryOutOfTheIndex(t *testing.T, table *suite) {
    storage := table.fresh(t, FactoryOptions{}).Storage

    storeValues(t, storage, "pending", map[string]any{session.SessionKeyAccount: "account", session.SessionKeyAdmissionPending: true}, bound.Of(time.Hour))
    store(t, storage, "admitted", bound.Of(time.Hour))

    table.requireEvicted(t, storage, table.admit(t, storage, "admitted", "account", bound.Of(1)))

    table.requireEvicted(t, storage, table.admit(t, storage, "pending", "account", bound.Of(1)), "admitted")
}

/* a marker left in the stored entry makes every later read owe the admission again */
func rowAdmitTakesTheAdmissionMarkerOut(t *testing.T, table *suite) {
    storage := table.fresh(t, FactoryOptions{}).Storage

    storeValues(t, storage, "first", map[string]any{"id": "first", session.SessionKeyAccount: "account", session.SessionKeyAdmissionPending: true}, bound.Of(time.Hour))
    table.admit(t, storage, "first", "account", bound.Of(2))

    storeValues(t, storage, "second", map[string]any{"id": "second", session.SessionKeyAccount: "account"}, bound.Of(time.Hour))
    table.admit(t, storage, "second", "account", bound.Of(2))
    storeValues(t, storage, "second", map[string]any{"id": "second", session.SessionKeyAccount: "account", session.SessionKeyAdmissionPending: true}, bound.Of(time.Hour))
    table.admit(t, storage, "second", "account", bound.Of(2))

    for _, sessionId := range []string{"first", "second"} {
        loadResult, loadErr := storage.Load(liveRuntime(), idOf(sessionId), sessioncontract.LoadOptions{})
        exists := loadResult.Found
        data := loadResult.Values
        if nil != loadErr || false == exists {
            t.Fatalf("expected %s held, got %t %v", sessionId, exists, loadErr)
        }

        if _, carried := data[session.SessionKeyAdmissionPending]; true == carried || "account" != data[session.SessionKeyAccount] || sessionId != data["id"] {
            t.Fatalf("expected %s stored without the admission marker and with its values, got %v", sessionId, data)
        }
    }

    table.requireEvicted(t, storage, table.admit(t, storage, "first", "account", bound.Of(2)))
}

func rowALapsedEntrySavedAgainIsCountedUnderItsAccount(t *testing.T, table *suite) {
    table.sweptAndUnswept(t, func(t *testing.T, harness Harness, sweep func()) {
        storage := harness.Storage

        store(t, storage, "first", bound.Of(time.Minute))
        table.admit(t, storage, "first", "account", bound.Of(1))

        harness.Advance(2 * time.Minute)
        sweep()

        storeValues(t, storage, "first", map[string]any{session.SessionKeyAccount: "account"}, bound.Of(time.Hour))
        store(t, storage, "second", bound.Of(time.Hour))

        table.requireEvicted(t, storage, table.admit(t, storage, "second", "account", bound.Of(1)), "first")
    })
}

func rowALapsedEntrySavedAgainIsTheNewestOfItsAccount(t *testing.T, table *suite) {
    table.sweptAndUnswept(t, func(t *testing.T, harness Harness, sweep func()) {
        storage := harness.Storage

        store(t, storage, "lapsing", bound.Of(time.Minute))
        store(t, storage, "kept", bound.Of(time.Hour))
        table.admit(t, storage, "lapsing", "account", bound.Of(3))
        table.admit(t, storage, "kept", "account", bound.Of(3))

        harness.Advance(2 * time.Minute)
        sweep()

        storeValues(t, storage, "lapsing", map[string]any{session.SessionKeyAccount: "account"}, bound.Of(time.Hour))
        store(t, storage, "newest", bound.Of(time.Hour))

        table.requireEvicted(t, storage, table.admit(t, storage, "newest", "account", bound.Of(2)), "kept")

        requireHeld(t, storage, map[string]bool{"lapsing": true, "newest": true})
    })
}

func requireFull(t *testing.T, storage sessioncontract.Storage, sessionId string) {
    t.Helper()

    saveErr := storage.Save(liveRuntime(), idOf(sessionId), map[string]any{"id": sessionId}, bound.Of(time.Hour), sessioncontract.SaveOptions{})
    if false == exception.ChainIs(saveErr, session.ErrStorageFull) || false == exception.IsInfrastructureFailure(saveErr) {
        t.Fatalf("expected %s refused with session.ErrStorageFull marked an infrastructure failure, got %v", sessionId, saveErr)
    }

    requireHeld(t, storage, map[string]bool{sessionId: false})
}

func rowAFullStorageRefusesANewId(t *testing.T, table *suite) {
    harness := table.fresh(t, FactoryOptions{MaxSessions: bound.Of(2)})
    storage := harness.Storage

    store(t, storage, "first", bound.Of(time.Hour))
    store(t, storage, "lapsing", bound.Of(time.Minute))

    requireFull(t, storage, "third")

    storeValues(t, storage, "first", map[string]any{"id": "first", "saved": "again"}, bound.Of(time.Hour))

    remove(t, storage, "first")
    store(t, storage, "third", bound.Of(time.Hour))

    requireFull(t, storage, "fourth")

    harness.Advance(2 * time.Minute)

    store(t, storage, "fourth", bound.Of(time.Hour))

    requireFull(t, storage, "fifth")
    requireHeld(t, storage, map[string]bool{"third": true, "fourth": true, "lapsing": false})
}

func rowASessionPastItsSizeBoundIsRefused(t *testing.T, table *suite) {
    storage := table.fresh(t, FactoryOptions{MaxValueBytes: bound.Of(1024)}).Storage

    storeValues(t, storage, "sized", map[string]any{"value": strings.Repeat("a", 512)}, bound.Of(time.Hour))

    saveErr := storage.Save(liveRuntime(), idOf("sized"), map[string]any{"value": strings.Repeat("b", 1024)}, bound.Of(time.Hour), sessioncontract.SaveOptions{})
    if false == exception.ChainIs(saveErr, session.ErrSessionValueTooLarge) || true == exception.IsInfrastructureFailure(saveErr) {
        t.Fatalf("expected the save refused with session.ErrSessionValueTooLarge, unmarked, got %v", saveErr)
    }

    newErr := storage.Save(liveRuntime(), idOf("new"), map[string]any{"value": strings.Repeat("c", 1024)}, bound.Of(time.Hour), sessioncontract.SaveOptions{})
    if false == exception.ChainIs(newErr, session.ErrSessionValueTooLarge) {
        t.Fatalf("expected a new id past the bound refused with session.ErrSessionValueTooLarge, got %v", newErr)
    }

    requireHeld(t, storage, map[string]bool{"sized": true, "new": false})

    loadResult, loadErr := storage.Load(liveRuntime(), idOf("sized"), sessioncontract.LoadOptions{})
    values := loadResult.Values
    if nil != loadErr || strings.Repeat("a", 512) != values["value"] {
        t.Fatalf("expected the stored session kept as it was, got %v %v", values, loadErr)
    }
}

func rowASaveOfAStoredIdMovesItsExpiry(t *testing.T, table *suite) {
    harness := table.fresh(t, FactoryOptions{})
    storage := harness.Storage

    store(t, storage, "lengthened", bound.Of(time.Minute))
    store(t, storage, "shortened", bound.Of(time.Hour))

    store(t, storage, "lengthened", bound.Of(time.Hour))
    store(t, storage, "shortened", bound.Of(time.Minute))

    harness.Advance(2 * time.Minute)

    requireHeld(t, storage, map[string]bool{"lengthened": true, "shortened": false})
}

func rowAdmitUnderASecondAccountTakesTheEntryOutOfTheFirst(t *testing.T, table *suite) {
    storage := table.fresh(t, FactoryOptions{}).Storage

    for _, sessionId := range []string{"moved", "first-account", "second-account"} {
        store(t, storage, sessionId, bound.Of(time.Hour))
    }

    table.admit(t, storage, "moved", "first", bound.Of(5))
    table.requireEvicted(t, storage, table.admit(t, storage, "moved", "second", bound.Of(5)))

    table.requireEvicted(t, storage, table.admit(t, storage, "first-account", "first", bound.Of(1)))

    table.requireEvicted(t, storage, table.admit(t, storage, "second-account", "second", bound.Of(1)), "moved")
}

func rowAFullStorageAnswersADoneContextFirst(t *testing.T, table *suite) {
    storage := table.fresh(t, FactoryOptions{MaxSessions: bound.Of(1)}).Storage

    store(t, storage, "held", bound.Of(time.Hour))

    saveErr := storage.Save(cancelledRuntime(), idOf("refused"), map[string]any{"id": "refused"}, bound.Of(time.Hour), sessioncontract.SaveOptions{})
    if true == exception.ChainIs(saveErr, session.ErrStorageFull) {
        t.Fatalf("expected the done context answered before the full refusal, got %v", saveErr)
    }
    requireBareContextError(t, "Save", saveErr)
}

func rowARotationReservesThePlaceForTheIdItNames(t *testing.T, table *suite) {
    harness := table.fresh(t, FactoryOptions{MaxSessions: bound.Of(1)})
    storage := harness.Storage

    store(t, storage, "signed-out", bound.Of(time.Hour))

    rotation := sessioncontract.DeleteOptions{Rotated: true, Retention: bound.Of(time.Minute), ReplacedBy: idOf("rotated")}
    if deleteErr := storage.Delete(liveRuntime(), idOf("signed-out"), rotation); nil != deleteErr {
        t.Fatalf("unexpected delete error: %v", deleteErr)
    }

    requireFull(t, storage, "another")

    store(t, storage, "rotated", bound.Of(time.Hour))

    requireFull(t, storage, "another")
    requireHeld(t, storage, map[string]bool{"signed-out": false, "rotated": true})

    remove(t, storage, "rotated")
    store(t, storage, "lapsing", bound.Of(time.Minute))

    abandoned := sessioncontract.DeleteOptions{Rotated: true, Retention: bound.Of(time.Hour), ReplacedBy: idOf("never saved")}
    if deleteErr := storage.Delete(liveRuntime(), idOf("lapsing"), abandoned); nil != deleteErr {
        t.Fatalf("unexpected delete error: %v", deleteErr)
    }

    requireFull(t, storage, "another")

    harness.Advance(2 * time.Minute)

    store(t, storage, "another", bound.Of(time.Hour))

    requireFull(t, storage, "never saved")
}

func rotate(t *testing.T, storage sessioncontract.Storage, sessionId string, replacedBy string, retention bound.Duration) {
    t.Helper()

    rotation := sessioncontract.DeleteOptions{Rotated: true, Retention: retention, ReplacedBy: idOf(replacedBy)}
    if deleteErr := storage.Delete(liveRuntime(), idOf(sessionId), rotation); nil != deleteErr {
        t.Fatalf("unexpected delete error for %s: %v", sessionId, deleteErr)
    }
}

func rowASecondRotationHandsTheReservedPlaceOn(t *testing.T, table *suite) {
    storage := table.fresh(t, FactoryOptions{MaxSessions: bound.Of(1)}).Storage

    store(t, storage, "signed-out", bound.Of(time.Hour))

    rotate(t, storage, "signed-out", "first rotation", bound.Of(time.Minute))
    rotate(t, storage, "first rotation", "second rotation", bound.Of(time.Minute))

    requireFull(t, storage, "another")

    store(t, storage, "second rotation", bound.Of(time.Hour))

    requireFull(t, storage, "another")
    requireHeld(t, storage, map[string]bool{"signed-out": false, "first rotation": false, "second rotation": true})

    remove(t, storage, "second rotation")

    store(t, storage, "another", bound.Of(time.Hour))
}

func rowADeleteOfAReservedIdFreesItsPlace(t *testing.T, table *suite) {
    storage := table.fresh(t, FactoryOptions{MaxSessions: bound.Of(1)}).Storage

    store(t, storage, "signed-out", bound.Of(time.Hour))

    rotate(t, storage, "signed-out", "abandoned", bound.Of(time.Minute))

    requireFull(t, storage, "visitor")

    remove(t, storage, "abandoned")

    store(t, storage, "visitor", bound.Of(time.Hour))

    requireFull(t, storage, "abandoned")
}

func rowARotationOfAnEntryWithoutExpiryReservesForTheRetention(t *testing.T, table *suite) {
    harness := table.fresh(t, FactoryOptions{MaxSessions: bound.Of(1)})
    storage := harness.Storage

    store(t, storage, "signed-out", bound.UnlimitedDuration())

    rotate(t, storage, "signed-out", "rotated", bound.Of(time.Minute))

    requireFull(t, storage, "another")

    store(t, storage, "rotated", bound.UnlimitedDuration())

    rotate(t, storage, "rotated", "never saved", bound.Of(time.Minute))

    requireFull(t, storage, "another")

    harness.Advance(2 * time.Minute)

    store(t, storage, "another", bound.Of(time.Hour))

    remove(t, storage, "another")
    store(t, storage, "without retention", bound.UnlimitedDuration())

    rotate(t, storage, "without retention", "unreserved", bound.Duration{})

    store(t, storage, "another", bound.Of(time.Hour))

    requireFull(t, storage, "unreserved")
}

func rowConcurrentAdmissionsKeepTheAccountAtItsLimit(t *testing.T, table *suite) {
    const (
        sessions = 24
        limit    = 4
    )

    storage := table.fresh(t, FactoryOptions{}).Storage

    labels := make([]string, 0, sessions)
    for index := range sessions {
        label := fmt.Sprintf("concurrent-%d", index)
        labels = append(labels, label)
        store(t, storage, label, bound.Of(time.Hour))
    }

    start := make(chan struct{})
    results := make(chan sessioncontract.AdmitResult, sessions)
    failures := make(chan error, sessions)
    group := sync.WaitGroup{}

    for _, label := range labels {
        group.Add(1)
        go func() {
            defer group.Done()

            <-start

            admission, admitErr := storage.Admit(liveRuntime(), idOf(label), "account-concurrent", sessioncontract.AdmitOptions{Limit: bound.Of(limit)})
            if nil != admitErr {
                failures <- admitErr

                return
            }

            results <- admission
        }()
    }

    close(start)
    group.Wait()
    close(results)
    close(failures)

    for failure := range failures {
        t.Fatalf("a concurrent admission failed: %v", failure)
    }

    evicted := 0
    for admission := range results {
        evicted = evicted + admission.EvictedCount
    }

    held := 0
    for _, label := range labels {
        if loadResult, loadErr := storage.Load(liveRuntime(), idOf(label), sessioncontract.LoadOptions{}); nil == loadErr && true == loadResult.Found {
            held = held + 1
        }
    }

    if limit != held || sessions-limit != evicted {
        t.Fatalf("expected %d sessions held and %d evicted after %d concurrent admissions, got %d held and %d evicted", limit, sessions-limit, sessions, held, evicted)
    }
}

func rowARotatedAwayIdIsRefusedItsWriteBack(t *testing.T, table *suite) {
    harness := table.fresh(t, FactoryOptions{})
    storage := harness.Storage

    store(t, storage, "fenced-rotated", bound.Of(time.Hour))
    store(t, storage, "fenced-deleted", bound.Of(time.Hour))
    store(t, storage, "unfenced-deleted", bound.Of(time.Hour))

    if deleteErr := storage.Delete(liveRuntime(), idOf("fenced-rotated"), sessioncontract.DeleteOptions{Rotated: true, Retention: bound.Of(time.Minute), ReplacedBy: idOf("fenced-rotated-next")}); nil != deleteErr {
        t.Fatalf("unexpected rotation error: %v", deleteErr)
    }

    if deleteErr := storage.Delete(liveRuntime(), idOf("fenced-deleted"), sessioncontract.DeleteOptions{Retention: bound.Of(time.Minute)}); nil != deleteErr {
        t.Fatalf("unexpected delete error: %v", deleteErr)
    }

    remove(t, storage, "unfenced-deleted")

    rotatedErr := storage.Save(liveRuntime(), idOf("fenced-rotated"), map[string]any{"id": "fenced-rotated"}, bound.Of(time.Hour), sessioncontract.SaveOptions{})
    if false == errors.Is(rotatedErr, session.ErrSessionRotated) {
        t.Fatalf("expected the rotated-away id's write-back refused with ErrSessionRotated, got %v", rotatedErr)
    }

    deletedErr := storage.Save(liveRuntime(), idOf("fenced-deleted"), map[string]any{"id": "fenced-deleted"}, bound.Of(time.Hour), sessioncontract.SaveOptions{})
    if false == errors.Is(deletedErr, session.ErrSessionDeleted) {
        t.Fatalf("expected the deleted id's write-back refused with ErrSessionDeleted, got %v", deletedErr)
    }

    requireHeld(t, storage, map[string]bool{"fenced-rotated": false, "fenced-deleted": false})

    store(t, storage, "unfenced-deleted", bound.Of(time.Hour))

    harness.Advance(time.Minute + time.Second)

    store(t, storage, "fenced-deleted", bound.Of(time.Hour))
    requireHeld(t, storage, map[string]bool{"fenced-deleted": true})
}

func rowARotationOfAFencedIdIsRefused(t *testing.T, table *suite) {
    harness := table.fresh(t, FactoryOptions{})
    storage := harness.Storage

    rotate := func(label string, next string) error {
        return storage.Delete(liveRuntime(), idOf(label), sessioncontract.DeleteOptions{Rotated: true, Retention: bound.Of(time.Minute), ReplacedBy: idOf(next)})
    }

    store(t, storage, "ended-rotated", bound.Of(time.Hour))
    store(t, storage, "ended-deleted", bound.Of(time.Hour))

    if rotateErr := rotate("ended-rotated", "ended-rotated-next"); nil != rotateErr {
        t.Fatalf("unexpected rotation error: %v", rotateErr)
    }

    if deleteErr := storage.Delete(liveRuntime(), idOf("ended-deleted"), sessioncontract.DeleteOptions{Retention: bound.Of(time.Minute)}); nil != deleteErr {
        t.Fatalf("unexpected delete error: %v", deleteErr)
    }

    if rotatedErr := rotate("ended-rotated", "ended-rotated-again"); false == errors.Is(rotatedErr, session.ErrSessionDeleted) || false == errors.Is(rotatedErr, session.ErrSessionRotated) {
        t.Fatalf("expected the second rotation refused with ErrSessionDeleted and ErrSessionRotated, got %v", rotatedErr)
    }

    if deletedErr := rotate("ended-deleted", "ended-deleted-next"); false == errors.Is(deletedErr, session.ErrSessionDeleted) || true == errors.Is(deletedErr, session.ErrSessionRotated) {
        t.Fatalf("expected the rotation of a deleted id refused with ErrSessionDeleted alone, got %v", deletedErr)
    }

    /* the refused rotation leaves the fence's cause as it found it */
    if savedErr := storage.Save(liveRuntime(), idOf("ended-deleted"), map[string]any{"id": "ended-deleted"}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); false == errors.Is(savedErr, session.ErrSessionDeleted) || true == errors.Is(savedErr, session.ErrSessionRotated) {
        t.Fatalf("expected the deleted id's write-back refused as deleted after the refused rotation, got %v", savedErr)
    }

    if deleteErr := storage.Delete(liveRuntime(), idOf("ended-deleted"), sessioncontract.DeleteOptions{Retention: bound.Of(time.Minute)}); nil != deleteErr {
        t.Fatalf("expected a plain delete of an absent id accepted, got %v", deleteErr)
    }

    if rotateErr := rotate("never-stored", "never-stored-next"); nil != rotateErr {
        t.Fatalf("expected the rotation of an id never stored accepted, got %v", rotateErr)
    }

    harness.Advance(time.Minute + time.Second)

    if rotateErr := rotate("ended-deleted", "ended-deleted-later"); nil != rotateErr {
        t.Fatalf("expected the rotation accepted once the fence lapsed, got %v", rotateErr)
    }
}

func rowAnEvictedIdIsRefusedItsWriteBack(t *testing.T, table *suite) {
    harness := table.fresh(t, FactoryOptions{})
    storage := harness.Storage

    store(t, storage, "fenced-oldest", bound.Of(time.Hour))
    store(t, storage, "fenced-newest", bound.Of(time.Hour))

    if _, admitErr := storage.Admit(liveRuntime(), idOf("fenced-oldest"), "account-fenced", sessioncontract.AdmitOptions{Limit: bound.Of(1), Retention: bound.Of(time.Minute)}); nil != admitErr {
        t.Fatalf("unexpected admit error: %v", admitErr)
    }

    harness.Advance(time.Second)

    admission, admitErr := storage.Admit(liveRuntime(), idOf("fenced-newest"), "account-fenced", sessioncontract.AdmitOptions{Limit: bound.Of(1), Retention: bound.Of(time.Minute)})
    if nil != admitErr || 1 != admission.EvictedCount {
        t.Fatalf("expected the oldest evicted, got %+v (%v)", admission, admitErr)
    }

    evictedErr := storage.Save(liveRuntime(), idOf("fenced-oldest"), map[string]any{"id": "fenced-oldest"}, bound.Of(time.Hour), sessioncontract.SaveOptions{})
    if false == errors.Is(evictedErr, session.ErrSessionDeleted) {
        t.Fatalf("expected the evicted id's write-back refused with ErrSessionDeleted, got %v", evictedErr)
    }

    requireHeld(t, storage, map[string]bool{"fenced-oldest": false, "fenced-newest": true})
}
