package legacyv3

import (
    "errors"
    "strings"
    "sync"
    "testing"
    "time"

    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
)

type legacyRecord struct {
    message string
    context loggingcontract.Context
}

type legacyLogger struct {
    mutex   sync.Mutex
    records []legacyRecord
}

func (instance *legacyLogger) Log(level loggingcontract.Level, message string, context loggingcontract.Context) {
}

func (instance *legacyLogger) Debug(message string, context loggingcontract.Context) {}

func (instance *legacyLogger) Info(message string, context loggingcontract.Context) {}

func (instance *legacyLogger) Warning(message string, context loggingcontract.Context) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()
    instance.records = append(instance.records, legacyRecord{message: message, context: context})
}

func (instance *legacyLogger) Error(message string, context loggingcontract.Context) {}

func (instance *legacyLogger) Emergency(message string, context loggingcontract.Context) {}

func (instance *legacyLogger) Enabled(level loggingcontract.Level) bool {
    return true
}

func (instance *legacyLogger) CauseChainDepth() int {
    return 8
}

func (instance *legacyLogger) warnings() []legacyRecord {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return append([]legacyRecord(nil), instance.records...)
}

/* withClock pins the warning clock and forgets every warning written, restoring both when the test ends */
func withClock(t *testing.T, current *time.Time) {
    t.Helper()

    warnedAtMutex.Lock()
    previousWarnedAt := warnedAt
    warnedAt = map[warningKey]time.Time{}
    warnedAtMutex.Unlock()

    previousNow := now
    now = func() time.Time { return *current }

    t.Cleanup(func() {
        now = previousNow
        warnedAtMutex.Lock()
        warnedAt = previousWarnedAt
        warnedAtMutex.Unlock()
    })
}

type legacyActor struct {
    Identifier   string            `json:"identifier"`
    Type         string            `json:"type"`
    Roles        []string          `json:"roles,omitempty"`
    Attributes   map[string]string `json:"attributes,omitempty"`
    Impersonator *legacyActor      `json:"impersonator,omitempty"`
}

type legacyEnvelope struct {
    Application string       `json:"app"`
    Nonce       string       `json:"nonce"`
    Actor       *legacyActor `json:"actor,omitempty"`
}

type legacyServerSentEvent struct {
    Id    string `json:"id"`
    Event string `json:"event"`
    Data  string `json:"data"`
    Retry int    `json:"retry"`
}

type legacyWireEvent struct {
    Origin string                `json:"origin"`
    Topic  string                `json:"topic"`
    Event  legacyServerSentEvent `json:"event"`
}

type legacySessionEntry struct {
    Data      map[string]any `json:"data"`
    ExpiresAt int64          `json:"expiresAt"`
}

type legacySnapshot struct {
    Sessions map[string]legacySessionEntry `json:"sessions"`
}

func TestDecode_AMarkedPayloadIsDecodedByItsExactKeysWithoutAWarning(t *testing.T) {
    current := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
    withClock(t, &current)
    logger := &legacyLogger{}

    var envelope legacyEnvelope
    decodeErr := Decode(
        PayloadKindHmacEnvelope,
        []byte(`{"_melody":4,"app":"billing","App":"intruder","nonce":"n","actor":{"identifier":"u","Identifier":"x"}}`),
        &envelope,
        nil,
        logger,
    )
    if nil != decodeErr {
        t.Fatalf("unexpected decode error: %v", decodeErr)
    }

    if "billing" != envelope.Application || nil == envelope.Actor || "u" != envelope.Actor.Identifier {
        t.Fatalf("expected the exact keys decoded, got %+v %+v", envelope, envelope.Actor)
    }

    if 0 != len(logger.warnings()) {
        t.Fatalf("expected no warning on a marked payload, got %+v", logger.warnings())
    }
}

func TestDecode_AMarkerNamingAnotherVersionIsRefusedWhateverIsSupported(t *testing.T) {
    for _, payload := range []string{`{"_melody":3,"app":"a"}`, `{"_melody":5,"app":"a"}`, `{"_melody":0}`} {
        var envelope legacyEnvelope
        decodeErr := Decode(PayloadKindHmacEnvelope, []byte(payload), &envelope, nil, nil)
        if false == errors.Is(decodeErr, serializercontract.ErrFormatVersionRefused) {
            t.Fatalf("%s: expected the version refused, got %v", payload, decodeErr)
        }
    }

    for _, payload := range []string{`{"_melody":"4"}`, `{"_melody":4.0}`, `{"_melody":null}`, `{"_melody":3,"_melody":4}`, `{"_melody":4,"_melody":4}`} {
        var envelope legacyEnvelope
        if decodeErr := Decode(PayloadKindHmacEnvelope, []byte(payload), &envelope, DefaultSupportedFormatVersions(), nil); false == errors.Is(decodeErr, serializercontract.ErrFormatVersionRefused) {
            t.Fatalf("%s: expected an unreadable marker refused as a refused version, got %v", payload, decodeErr)
        }
    }
}

func TestDecode_AnUnmarkedHmacEnvelopeTranslatesTheActorChainAndWarnsOncePerInterval(t *testing.T) {
    current := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
    withClock(t, &current)
    logger := &legacyLogger{}

    payload := []byte(`{"app":"billing","nonce":"n","actor":{"Identifier":"user-1","Type":"user","Roles":["ROLE_USER"],"Attributes":{"Tenant":"t1"},"Impersonator":{"Identifier":"admin","Type":"user","Impersonator":{"Identifier":"root","Type":"system"}}}}`)

    var envelope legacyEnvelope
    if decodeErr := Decode(PayloadKindHmacEnvelope, payload, &envelope, DefaultSupportedFormatVersions(), logger); nil != decodeErr {
        t.Fatalf("unexpected decode error: %v", decodeErr)
    }

    actor := envelope.Actor
    if nil == actor || "user-1" != actor.Identifier || "user" != actor.Type || 1 != len(actor.Roles) || "t1" != actor.Attributes["Tenant"] {
        t.Fatalf("expected the third major's actor translated, the attribute names kept, got %+v", actor)
    }
    if nil == actor.Impersonator || "admin" != actor.Impersonator.Identifier || nil == actor.Impersonator.Impersonator || "root" != actor.Impersonator.Impersonator.Identifier {
        t.Fatalf("expected the impersonation chain translated at every level, got %+v", actor.Impersonator)
    }

    warnings := logger.warnings()
    if 1 != len(warnings) || serializercontract.LegacyFormatReadWarningMessage != warnings[0].message || string(PayloadKindHmacEnvelope) != warnings[0].context["kind"] || 3 != warnings[0].context["version"] {
        t.Fatalf("expected one warning naming the kind and the version, got %+v", warnings)
    }

    current = current.Add(LegacyReadWarningInterval - time.Nanosecond)
    _ = Decode(PayloadKindHmacEnvelope, payload, &envelope, DefaultSupportedFormatVersions(), logger)
    var snapshot legacySnapshot
    _ = Decode(PayloadKindSessionSnapshot, []byte(`{}`), &snapshot, DefaultSupportedFormatVersions(), logger)
    if 2 != len(logger.warnings()) || string(PayloadKindSessionSnapshot) != logger.warnings()[1].context["kind"] {
        t.Fatalf("expected the second read of the kind quiet inside the interval and another kind warned, got %+v", logger.warnings())
    }

    current = current.Add(time.Nanosecond)
    _ = Decode(PayloadKindHmacEnvelope, payload, &envelope, DefaultSupportedFormatVersions(), logger)
    if 3 != len(logger.warnings()) {
        t.Fatalf("expected the kind warned again once the interval passed, got %+v", logger.warnings())
    }
}

func TestDecode_AnUnmarkedPayloadIsRefusedWhenTheThirdMajorIsNotSupported(t *testing.T) {
    var envelope legacyEnvelope
    decodeErr := Decode(
        PayloadKindHmacEnvelope,
        []byte(`{"app":"billing","nonce":"n"}`),
        &envelope,
        []serializercontract.FormatVersion{serializercontract.FormatVersion4},
        nil,
    )
    if false == errors.Is(decodeErr, serializercontract.ErrFormatVersionRefused) || "" != envelope.Application {
        t.Fatalf("expected the payload refused before it was decoded, got %v %+v", decodeErr, envelope)
    }
}

func TestDecode_AnUnmarkedPayloadOfAKindTheThirdMajorNeverWroteIsRefused(t *testing.T) {
    for _, kind := range []PayloadKind{PayloadKindTokenClaims, PayloadKindSessionJournalHeader, PayloadKindSessionJournalRecord, PayloadKindSessionValues, PayloadKindStorageMetadata} {
        var target map[string]any
        decodeErr := Decode(kind, []byte(`{"userIdentifier":"u"}`), &target, nil, nil)
        if false == errors.Is(decodeErr, serializercontract.ErrFormatVersionRefused) {
            t.Fatalf("%s: expected an unmarked payload refused, got %v", kind, decodeErr)
        }
    }
}

func TestDecode_AThirdMajorSessionSnapshotMovesUnderTheSessionsKey(t *testing.T) {
    var snapshot legacySnapshot
    decodeErr := Decode(
        PayloadKindSessionSnapshot,
        []byte(`{"session-a":{"data":{"Cart":[1]},"expiresAt":1764763200000000000},"session-b":{"data":{},"expiresAt":0}}`),
        &snapshot,
        DefaultSupportedFormatVersions(),
        nil,
    )
    if nil != decodeErr {
        t.Fatalf("unexpected decode error: %v", decodeErr)
    }

    entry, found := snapshot.Sessions["session-a"]
    if 2 != len(snapshot.Sessions) || false == found || 1764763200000000000 != entry.ExpiresAt || nil == entry.Data["Cart"] {
        t.Fatalf("expected every session moved under the sessions key, its data kept, got %+v", snapshot.Sessions)
    }
}

func TestDecode_AThirdMajorServerSentEventTranslatesTheEventKeys(t *testing.T) {
    var wire legacyWireEvent
    decodeErr := Decode(
        PayloadKindServerSentEvent,
        []byte(`{"origin":"o","topic":"t","event":{"Id":"1","Event":"tick","Data":"payload","Retry":1500}}`),
        &wire,
        DefaultSupportedFormatVersions(),
        nil,
    )
    if nil != decodeErr {
        t.Fatalf("unexpected decode error: %v", decodeErr)
    }

    if "o" != wire.Origin || "t" != wire.Topic || (legacyServerSentEvent{Id: "1", Event: "tick", Data: "payload", Retry: 1500}) != wire.Event {
        t.Fatalf("expected the event translated, got %+v", wire)
    }
}

func TestDecode_APayloadThatIsNotAnObjectIsRefused(t *testing.T) {
    var target map[string]any
    if decodeErr := Decode(PayloadKindHmacEnvelope, []byte(`[]`), &target, nil, nil); nil == decodeErr {
        t.Fatalf("expected a payload that is not an object refused")
    }
}

func TestResolveSupportedFormatVersions_DefaultCurrentAlwaysAndRefusals(t *testing.T) {
    for _, testCase := range []struct {
        name     string
        declared []serializercontract.FormatVersion
        expected []serializercontract.FormatVersion
        refused  string
    }{
        {name: "nil is the default", declared: nil, expected: []serializercontract.FormatVersion{4, 3}},
        {name: "the current version alone", declared: []serializercontract.FormatVersion{4}, expected: []serializercontract.FormatVersion{4}},
        {name: "the third major alone keeps the current one", declared: []serializercontract.FormatVersion{3}, expected: []serializercontract.FormatVersion{4, 3}},
        {name: "an empty list is the current version alone", declared: []serializercontract.FormatVersion{}, expected: []serializercontract.FormatVersion{4}},
        {name: "a version without a translator", declared: []serializercontract.FormatVersion{2}, refused: "no translator"},
        {name: "a future version", declared: []serializercontract.FormatVersion{5}, refused: "no translator"},
        {name: "a version declared twice", declared: []serializercontract.FormatVersion{3, 3}, refused: "declared twice"},
    } {
        t.Run(testCase.name, func(t *testing.T) {
            resolved, resolveErr := ResolveSupportedFormatVersions(testCase.declared)
            if "" != testCase.refused {
                if nil == resolveErr || false == strings.Contains(resolveErr.Error(), testCase.refused) {
                    t.Fatalf("expected a refusal with %q, got %v", testCase.refused, resolveErr)
                }

                return
            }

            if nil != resolveErr || len(testCase.expected) != len(resolved) {
                t.Fatalf("expected %v, got %v %v", testCase.expected, resolved, resolveErr)
            }
            for index := range resolved {
                if testCase.expected[index] != resolved[index] {
                    t.Fatalf("expected %v, got %v", testCase.expected, resolved)
                }
            }
        })
    }
}

func TestDecode_ANilSupportedListAdmitsTheCurrentVersionAlone(t *testing.T) {
    var envelope legacyEnvelope
    decodeErr := Decode(PayloadKindHmacEnvelope, []byte(`{"app":"billing","nonce":"n"}`), &envelope, nil, nil)
    if false == errors.Is(decodeErr, serializercontract.ErrFormatVersionRefused) || "" != envelope.Application {
        t.Fatalf("expected an unmarked payload refused under a nil list, got %v %+v", decodeErr, envelope)
    }
}

func TestDecode_ATranslatedPayloadThatFailsToDecodeWritesNoWarning(t *testing.T) {
    current := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
    withClock(t, &current)
    logger := &legacyLogger{}

    var envelope legacyEnvelope
    if decodeErr := Decode(PayloadKindHmacEnvelope, []byte(`{"app":123}`), &envelope, DefaultSupportedFormatVersions(), logger); nil == decodeErr {
        t.Fatalf("expected a payload of the wrong shape refused")
    }

    if 0 != len(logger.warnings()) {
        t.Fatalf("expected no warning for a payload that was not read, got %+v", logger.warnings())
    }
}

func TestDecode_AnUnmarkedSnapshotWhoseEntriesAreNotThirdMajorSessionsIsRefused(t *testing.T) {
    for _, payload := range []string{
        `{"sessions":{"abc":{"data":{},"expiresAt":5}}}`,
        `{"abc":"text"}`,
        `{"abc":{"data":{},"Data":{}}}`,
    } {
        var snapshot legacySnapshot
        if decodeErr := Decode(PayloadKindSessionSnapshot, []byte(payload), &snapshot, DefaultSupportedFormatVersions(), nil); nil == decodeErr {
            t.Fatalf("%s: expected the snapshot refused, got %+v", payload, snapshot)
        }
    }
}

func TestDecode_ARefusedVersionWritesItsWarningOnceAMinutePerKindApartFromTheReadWarning(t *testing.T) {
    current := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
    withClock(t, &current)
    logger := &legacyLogger{}

    refusedWarnings := func() []legacyRecord {
        found := []legacyRecord{}
        for _, record := range logger.warnings() {
            if serializercontract.LegacyFormatRefusedWarningMessage == record.message {
                found = append(found, record)
            }
        }

        return found
    }

    currentOnly := []serializercontract.FormatVersion{serializercontract.FormatVersionCurrent}
    for attempt := 0; attempt < 3; attempt++ {
        var wire legacyWireEvent
        if decodeErr := Decode(PayloadKindServerSentEvent, []byte(`{"origin":"o","topic":"t","event":{"Event":"e"}}`), &wire, currentOnly, logger); false == errors.Is(decodeErr, serializercontract.ErrFormatVersionRefused) {
            t.Fatalf("attempt %d: expected the unmarked payload refused, got %v", attempt, decodeErr)
        }
    }

    var marked legacyWireEvent
    if decodeErr := Decode(PayloadKindServerSentEvent, []byte(`{"_melody":5,"origin":"o"}`), &marked, currentOnly, logger); false == errors.Is(decodeErr, serializercontract.ErrFormatVersionRefused) {
        t.Fatalf("expected a later version refused, got %v", decodeErr)
    }

    if warnings := refusedWarnings(); 1 != len(warnings) || string(PayloadKindServerSentEvent) != warnings[0].context["kind"] || 3 != warnings[0].context["version"] {
        t.Fatalf("expected one refusal warning naming the kind and the version within the interval, got %+v", warnings)
    }

    var translated legacyWireEvent
    if decodeErr := Decode(PayloadKindServerSentEvent, []byte(`{"origin":"o","topic":"t","event":{"Event":"e"}}`), &translated, DefaultSupportedFormatVersions(), logger); nil != decodeErr {
        t.Fatalf("unexpected decode error: %v", decodeErr)
    }

    readWarnings := 0
    for _, record := range logger.warnings() {
        if serializercontract.LegacyFormatReadWarningMessage == record.message {
            readWarnings++
        }
    }

    if 1 != readWarnings {
        t.Fatalf("expected the refusal warning not to quiet the read warning, got %d read warnings", readWarnings)
    }

    current = current.Add(LegacyReadWarningInterval)

    var later legacyWireEvent
    _ = Decode(PayloadKindServerSentEvent, []byte(`{"origin":"o"}`), &later, currentOnly, logger)

    if warnings := refusedWarnings(); 2 != len(warnings) {
        t.Fatalf("expected the refusal warning written again once the interval ran out, got %d", len(warnings))
    }
}

func TestDecodeDeferringWarning_WritesTheReadWarningOnlyWhenTheCallerAsksAndNoneForARefusal(t *testing.T) {
    current := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
    withClock(t, &current)
    logger := &legacyLogger{}

    var envelope legacyEnvelope
    warn, decodeErr := DecodeDeferringWarning(PayloadKindHmacEnvelope, []byte(`{"app":"billing","nonce":"n"}`), &envelope, DefaultSupportedFormatVersions())
    if nil != decodeErr || "billing" != envelope.Application {
        t.Fatalf("expected the third major's payload decoded, got %v %+v", decodeErr, envelope)
    }

    if 0 != len(logger.warnings()) {
        t.Fatalf("expected no warning before the caller asked, got %+v", logger.warnings())
    }

    warn(logger)
    if 1 != len(logger.warnings()) || serializercontract.LegacyFormatReadWarningMessage != logger.warnings()[0].message {
        t.Fatalf("expected the read warning once the caller asked, got %+v", logger.warnings())
    }

    current = current.Add(LegacyReadWarningInterval)
    refusedWarn, refusedErr := DecodeDeferringWarning(PayloadKindHmacEnvelope, []byte(`{"_melody":9}`), &envelope, DefaultSupportedFormatVersions())
    refusedWarn(logger)
    if false == errors.Is(refusedErr, serializercontract.ErrFormatVersionRefused) || 1 != len(logger.warnings()) {
        t.Fatalf("expected the refusal answered and no warning written, got %v %+v", refusedErr, logger.warnings())
    }

    markedWarn, markedErr := DecodeDeferringWarning(PayloadKindHmacEnvelope, []byte(`{"_melody":4,"app":"billing"}`), &envelope, DefaultSupportedFormatVersions())
    markedWarn(logger)
    if nil != markedErr || 1 != len(logger.warnings()) {
        t.Fatalf("expected a marked payload decoded without a warning, got %v %+v", markedErr, logger.warnings())
    }
}
