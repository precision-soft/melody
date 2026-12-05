package rueidis

import (
    "bytes"
    "context"
    "crypto/tls"
    "crypto/rand"
    "encoding/hex"
    "errors"
    "fmt"
    "net"
    "os"
    "slices"
    "strings"
    "sync"
    "testing"
    "time"

    redisclient "github.com/redis/rueidis"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/clock"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
    "github.com/precision-soft/melody/v4/session"
    sessioncontract "github.com/precision-soft/melody/v4/session/contract"
)

const sessionStorageTestId = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func sessionStorageRuntime() containercontract.Runtime {
    return sessionStorageRuntimeUnder(context.Background())
}

func sessionStorageRuntimeUnder(ctx context.Context) containercontract.Runtime {
    return runtime.NewRun(ctx, container.NewContainer(container.ContainerConfig{}).NewScope())
}

func cancelledSessionStorageRuntime() containercontract.Runtime {
    ctx, cancel := context.WithCancel(context.Background())
    cancel()

    return sessionStorageRuntimeUnder(ctx)
}

func offlineSessionStorage(config SessionStorageConfig) *SessionStorage {
    return NewSessionStorage(NewConnection(fakeClient{}, "melody"), config)
}

func liveSessionClient(t *testing.T) redisclient.Client {
    t.Helper()

    address := os.Getenv("REDIS_ADDRESS")
    if "" == address {
        t.Skip("REDIS_ADDRESS not set; skipping the live redis session storage suite")
    }

    client, clientErr := redisclient.NewClient(redisclient.ClientOption{InitAddress: []string{address}, DisableCache: true})
    if nil != clientErr {
        t.Fatalf("could not reach redis at %s: %v", address, clientErr)
    }

    t.Cleanup(client.Close)

    return client
}

func liveSessionPrefix(t *testing.T, client redisclient.Client) string {
    t.Helper()

    random := make([]byte, 8)
    _, _ = rand.Read(random)
    prefix := "melody-test:session:" + hex.EncodeToString(random) + ":"

    t.Cleanup(func() {
        for _, key := range sessionKeysUnder(t, client, prefix) {
            client.Do(context.Background(), client.B().Del().Key(key).Build())
        }
    })

    return prefix
}

func sessionKeysUnder(t *testing.T, client redisclient.Client, prefix string) []string {
    t.Helper()

    keys, keysErr := client.Do(context.Background(), client.B().Keys().Pattern(escapeRedisGlobMeta(prefix)+"*").Build()).AsStrSlice()
    if nil != keysErr {
        t.Fatalf("could not list the keys: %v", keysErr)
    }

    return keys
}

func liveSessionStorage(t *testing.T, client redisclient.Client, prefix string) *SessionStorage {
    t.Helper()

    return NewSessionStorage(NewConnection(client, "melody"), SessionStorageConfig{KeyPrefix: prefix})
}

/* one script, so every key ages from the same frozen instant and an index keeps its equality with its longest-lived entry */
var ageSessionKeysScript = redisclient.NewLuaScript(`
for _, key in ipairs(KEYS) do
    local remaining = redis.call("pttl", key)
    if remaining >= 0 then
        local aged = remaining - tonumber(ARGV[1])
        if aged <= 0 then
            redis.call("del", key)
        else
            redis.call("pexpire", key, aged)
        end
    end
end
return 1
`)

func ageSessionKeys(t *testing.T, client redisclient.Client, prefix string, elapsed time.Duration) {
    t.Helper()

    keys := sessionKeysUnder(t, client, prefix)
    if 0 == len(keys) {
        return
    }

    if ageErr := ageSessionKeysScript.Exec(context.Background(), client, keys, []string{fmt.Sprint(elapsed.Milliseconds())}).Error(); nil != ageErr {
        t.Fatalf("could not age the keys: %v", ageErr)
    }
}

func mustSaveSession(t *testing.T, storage sessioncontract.Storage, sessionId string, ttl bound.Duration) {
    t.Helper()

    if saveErr := storage.Save(sessionStorageRuntime(), sessionId, map[string]any{"id": sessionId}, ttl); nil != saveErr {
        t.Fatalf("unexpected save error for %s: %v", sessionId, saveErr)
    }
}

func mustAdmitSession(t *testing.T, storage sessioncontract.Storage, sessionId string, account string, limit bound.Count) int {
    t.Helper()

    admission, admitErr := storage.Admit(sessionStorageRuntime(), sessionId, account, sessioncontract.AdmitOptions{Limit: limit})
    if nil != admitErr {
        t.Fatalf("unexpected admit error for %s: %v", sessionId, admitErr)
    }

    if 0 != len(admission.EvictedIds) {
        t.Fatalf("expected the redis storage to name no evicted id, got %v", admission.EvictedIds)
    }

    return admission.EvictedCount
}

func requireSessionsHeld(t *testing.T, storage sessioncontract.Storage, expected map[string]bool) {
    t.Helper()

    for sessionId, held := range expected {
        _, exists, loadErr := storage.Load(sessionStorageRuntime(), sessionId)
        if nil != loadErr || held != exists {
            t.Fatalf("expected %s held %t, got %t (%v)", sessionId, held, exists, loadErr)
        }
    }
}

func TestNewSessionStorage_RefusesANilConnectionAndAConfigurationOutsideItsRules(t *testing.T) {
    expectPanicNamingField(t, "SessionStorageConfig.MaxValueBytes", func() {
        offlineSessionStorage(SessionStorageConfig{MaxValueBytes: bound.Of(1023)})
    })

    expectPanicNamingField(t, "SessionStorageConfig.CallTimeout", func() {
        offlineSessionStorage(SessionStorageConfig{CallTimeout: bound.UnlimitedDuration()})
    })

    expectPanicNamingField(t, "SessionStorageConfig.Logger", func() {
        var typedNil *capturingLogger
        offlineSessionStorage(SessionStorageConfig{Logger: typedNil})
    })

    expectPanicNamingField(t, "SessionStorageConfig.SupportedFormatVersions", func() {
        offlineSessionStorage(SessionStorageConfig{SupportedFormatVersions: []serializercontract.FormatVersion{serializercontract.FormatVersionCurrent, serializercontract.FormatVersionCurrent}})
    })

    defer func() {
        if nil == recover() {
            t.Fatal("expected a nil connection refused")
        }
    }()

    NewSessionStorage(nil, SessionStorageConfig{})
}

func TestNewSessionStorage_TheKeyPrefixDefaultsToTheConnectionsNamespace(t *testing.T) {
    if "{melody:session}:" != offlineSessionStorage(SessionStorageConfig{}).keyPrefix {
        t.Fatal("expected {<namespace>:session}: as the default prefix")
    }

    if "app:sessions:" != offlineSessionStorage(SessionStorageConfig{KeyPrefix: "app:sessions:"}).keyPrefix {
        t.Fatal("expected a key prefix used verbatim")
    }
}

func TestSessionStorage_ADoneContextRefusesBeforeTheStoreIsTouched(t *testing.T) {
    storage := offlineSessionStorage(SessionStorageConfig{})
    cancelled := cancelledSessionStorageRuntime()

    _, _, loadErr := storage.Load(cancelled, sessionStorageTestId)
    saveErr := storage.Save(cancelled, sessionStorageTestId, map[string]any{"a": 1}, bound.Of(time.Hour))
    deleteErr := storage.Delete(cancelled, sessionStorageTestId, sessioncontract.DeleteOptions{})
    _, touchErr := storage.Touch(cancelled, sessionStorageTestId, bound.Of(time.Hour), time.Minute)
    _, admitErr := storage.Admit(cancelled, sessionStorageTestId, "account", sessioncontract.AdmitOptions{Limit: bound.Of(1)})

    for door, doorErr := range map[string]error{"load": loadErr, "save": saveErr, "delete": deleteErr, "touch": touchErr, "admit": admitErr} {
        if false == errors.Is(doorErr, context.Canceled) || true == exception.IsInfrastructureFailure(doorErr) {
            t.Fatalf("expected %s to answer the bare context error, got %v", door, doorErr)
        }
    }
}

func TestSessionStorage_JudgesItsArgumentsInTheContractsOrder(t *testing.T) {
    storage := offlineSessionStorage(SessionStorageConfig{})
    cancelled := cancelledSessionStorageRuntime()

    for _, refused := range []containercontract.Runtime{nil, &contextOnlyRuntime{}} {
        if _, _, loadErr := storage.Load(refused, ""); nil == loadErr {
            t.Fatal("expected an absent runtime refused first")
        }
    }

    requireSessionError(t, storage.Save(cancelled, "", map[string]any{}, bound.Duration{}), "session id is required in save session")
    requireSessionError(t, storage.Save(cancelled, sessionStorageTestId, map[string]any{}, bound.Duration{}), "the session ttl is required")
    requireSessionError(t, storage.Delete(cancelled, "", sessioncontract.DeleteOptions{}), "session id is required in delete session")

    if _, admitErr := storage.Admit(cancelled, sessionStorageTestId, "", sessioncontract.AdmitOptions{Limit: bound.Of(1)}); nil == admitErr || true == errors.Is(admitErr, context.Canceled) {
        t.Fatalf("expected an empty account refused before the context, got %v", admitErr)
    }

    if _, touchErr := storage.Touch(cancelled, sessionStorageTestId, bound.Of(time.Hour), -time.Second); nil == touchErr || true == errors.Is(touchErr, context.Canceled) {
        t.Fatalf("expected a negative interval refused before the context, got %v", touchErr)
    }

    if deleteErr := storage.Delete(cancelled, sessionStorageTestId, sessioncontract.DeleteOptions{Retention: bound.UnlimitedDuration()}); nil == deleteErr || true == errors.Is(deleteErr, context.Canceled) {
        t.Fatalf("expected an unlimited retention refused before the context, got %v", deleteErr)
    }

    if closeErr := storage.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    requireSessionError(t, storage.Save(cancelled, "", map[string]any{}, bound.Duration{}), "session storage is closed")
}

func requireSessionError(t *testing.T, err error, expected string) {
    t.Helper()

    if nil == err || expected != err.Error() {
        t.Fatalf("expected %q, got %v", expected, err)
    }
}

func TestSessionStorage_AValuePastMaxValueBytesIsRefusedNamingTheField(t *testing.T) {
    storage := offlineSessionStorage(SessionStorageConfig{MaxValueBytes: bound.Of(1024)})

    saveErr := storage.Save(sessionStorageRuntime(), sessionStorageTestId, map[string]any{"blob": strings.Repeat("x", 1024)}, bound.Of(time.Hour))
    expectErrorNamingField(t, saveErr, "SessionStorageConfig.MaxValueBytes")
}

func TestSessionStorage_TouchHasNothingToMoveUnderAnUnlimitedTtlWithoutARoundTrip(t *testing.T) {
    touched, touchErr := offlineSessionStorage(SessionStorageConfig{}).Touch(sessionStorageRuntime(), sessionStorageTestId, bound.UnlimitedDuration(), 0)
    if nil != touchErr || true == touched {
        t.Fatalf("expected nothing moved, got %t %v", touched, touchErr)
    }
}

func TestSessionStorage_AnOutageIsMarkedAnInfrastructureFailureOnEveryDoor(t *testing.T) {
    liveSessionClient(t)

    closedClient, closedErr := redisclient.NewClient(redisclient.ClientOption{InitAddress: []string{os.Getenv("REDIS_ADDRESS")}, DisableCache: true})
    if nil != closedErr {
        t.Fatalf("could not reach redis: %v", closedErr)
    }
    closedClient.Close()

    storage := NewSessionStorage(NewConnection(closedClient, "melody"), SessionStorageConfig{})

    _, _, loadErr := storage.Load(sessionStorageRuntime(), sessionStorageTestId)
    saveErr := storage.Save(sessionStorageRuntime(), sessionStorageTestId, map[string]any{"a": 1}, bound.Of(time.Hour))
    deleteErr := storage.Delete(sessionStorageRuntime(), sessionStorageTestId, sessioncontract.DeleteOptions{})
    _, touchErr := storage.Touch(sessionStorageRuntime(), sessionStorageTestId, bound.Of(time.Hour), time.Minute)
    _, admitErr := storage.Admit(sessionStorageRuntime(), sessionStorageTestId, "account", sessioncontract.AdmitOptions{Limit: bound.Of(1)})

    for door, doorErr := range map[string]error{"load": loadErr, "save": saveErr, "delete": deleteErr, "touch": touchErr, "admit": admitErr} {
        if false == exception.IsInfrastructureFailure(doorErr) {
            t.Fatalf("expected %s marked an infrastructure failure, got %v", door, doorErr)
        }
    }
}

func TestSessionStorage_ADeterministicRefusalIsNoOutageAndAnUnreachableStoreIs(t *testing.T) {
    client := liveSessionClient(t)
    storage := liveSessionStorage(t, client, liveSessionPrefix(t, client))

    if setErr := client.Do(context.Background(), client.B().Set().Key(storage.sessionKey(sessionStorageTestId)).Value("not a hash").Build()).Error(); nil != setErr {
        t.Fatalf("write a string under the session key: %v", setErr)
    }

    _, _, wrongTypeErr := storage.Load(sessionStorageRuntime(), sessionStorageTestId)
    var redisErr *redisclient.RedisError
    if false == errors.As(wrongTypeErr, &redisErr) || false == strings.HasPrefix(redisErr.Error(), "WRONGTYPE") || true == exception.IsInfrastructureFailure(wrongTypeErr) {
        t.Fatalf("expected a WRONGTYPE reply left unmarked, got %v", wrongTypeErr)
    }

    connection, openErr := NewProvider("melody", ProviderConfig{
        Client: ClientConfig{LazyDial: true, DialTimeout: bound.Of(100 * time.Millisecond)},
        Retry:  RetryConfig{MaxAttempts: bound.Of(1)},
        Logger: &capturingLogger{},
    }).Open(openRuntime(t), ConnectionParameters{Address: "127.0.0.1:1"})
    if nil != openErr {
        t.Fatalf("expected the lazy open to answer, got %v", openErr)
    }

    defer connection.CloseWithContext(context.Background())

    _, _, unreachableErr := NewSessionStorage(connection, SessionStorageConfig{}).Load(sessionStorageRuntime(), sessionStorageTestId)
    if false == exception.IsInfrastructureFailure(unreachableErr) {
        t.Fatalf("expected an unreachable store marked, got %v", unreachableErr)
    }
}

func TestSessionStorage_ACallPastItsCallTimeoutNamesTheField(t *testing.T) {
    client, shared := dialGated(t)
    storage := NewSessionStorage(NewConnection(client, "melody"), SessionStorageConfig{KeyPrefix: liveSessionPrefix(t, liveSessionClient(t)), CallTimeout: bound.Of(50 * time.Millisecond)})

    shared.Wedge()

    _, _, loadErr := storage.Load(sessionStorageRuntime(), sessionStorageTestId)
    if false == exception.IsInfrastructureFailure(loadErr) || "SessionStorageConfig.CallTimeout" != exceptionContextOf(loadErr)["bound"] {
        t.Fatalf("expected a timed-out load naming the call timeout, got %v (%v)", loadErr, exceptionContextOf(loadErr))
    }
}

func TestSessionStorage_Save_SetsTheNativeExpiryAndUnlimitedSetsNone(t *testing.T) {
    client := liveSessionClient(t)
    storage := liveSessionStorage(t, client, liveSessionPrefix(t, client))

    mustSaveSession(t, storage, "expiring", bound.Of(time.Hour))
    mustSaveSession(t, storage, "kept", bound.UnlimitedDuration())

    expiring, _ := client.Do(context.Background(), client.B().Pttl().Key(storage.sessionKey("expiring")).Build()).AsInt64()
    if expiring <= 0 || expiring > time.Hour.Milliseconds() {
        t.Fatalf("expected a native expiry of at most an hour, got %d", expiring)
    }

    kept, _ := client.Do(context.Background(), client.B().Pttl().Key(storage.sessionKey("kept")).Build()).AsInt64()
    if -1 != kept {
        t.Fatalf("expected no expiry under an unlimited ttl, got %d", kept)
    }

    mustSaveSession(t, storage, "kept", bound.Of(time.Hour))

    if again, _ := client.Do(context.Background(), client.B().Pttl().Key(storage.sessionKey("kept")).Build()).AsInt64(); again <= 0 {
        t.Fatalf("expected a later save to set the expiry, got %d", again)
    }
}

func TestSessionStorage_ALapsedSessionIsAbsentWithoutASweep(t *testing.T) {
    client := liveSessionClient(t)
    storage := liveSessionStorage(t, client, liveSessionPrefix(t, client))

    mustSaveSession(t, storage, "lapsing", bound.Of(time.Second))

    time.Sleep(1100 * time.Millisecond)

    requireSessionsHeld(t, storage, map[string]bool{"lapsing": false})
}

func TestSessionStorage_LoadAnswersTheValuesSaved(t *testing.T) {
    client := liveSessionClient(t)
    storage := liveSessionStorage(t, client, liveSessionPrefix(t, client))

    if saveErr := storage.Save(sessionStorageRuntime(), "read", map[string]any{"user": "u1", "count": 3}, bound.Of(time.Hour)); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    values, exists, loadErr := storage.Load(sessionStorageRuntime(), "read")
    if nil != loadErr || false == exists || "u1" != values["user"] || float64(3) != values["count"] {
        t.Fatalf("expected the saved values, got %v %t %v", values, exists, loadErr)
    }

    if _, missing, missingErr := storage.Load(sessionStorageRuntime(), "missing"); true == missing || nil != missingErr {
        t.Fatalf("expected a missing id answered absent, got %t %v", missing, missingErr)
    }
}

func TestSessionStorage_TheStoredValueCarriesTheFormatMarker(t *testing.T) {
    client := liveSessionClient(t)
    storage := liveSessionStorage(t, client, liveSessionPrefix(t, client))

    mustSaveSession(t, storage, "marked", bound.Of(time.Hour))

    stored, _ := client.Do(context.Background(), client.B().Hget().Key(storage.sessionKey("marked")).Field(sessionStorageFieldValues).Build()).ToString()
    if false == strings.HasPrefix(stored, `{"_melody":4,`) {
        t.Fatalf("expected the value marked with the current format, got %s", stored)
    }
}

func TestSessionStorage_AStoredValueThatDoesNotDecodeIsRemovedAndJournalledOnce(t *testing.T) {
    for name, stored := range map[string]string{
        "unmarked":                   `{"values":{"id":"broken"}}`,
        "not json":                   `not json`,
        "marked without values":      `{"_melody":4}`,
        "a marker that is no integer": `{"_melody":"five","values":{}}`,
        "a marker below the current": `{"_melody":3,"values":{}}`,
    } {
        t.Run(name, func(t *testing.T) {
            client := liveSessionClient(t)
            logger := &capturingLogger{}
            storage := NewSessionStorage(NewConnection(client, "melody"), SessionStorageConfig{KeyPrefix: liveSessionPrefix(t, client), Logger: logger})

            mustSaveSession(t, storage, "broken", bound.Of(time.Hour))
            mustAdmitSession(t, storage, "broken", "account", bound.Of(2))

            client.Do(context.Background(), client.B().Hset().Key(storage.sessionKey("broken")).FieldValue().FieldValue(sessionStorageFieldValues, stored).Build())

            for range 2 {
                values, exists, loadErr := storage.Load(sessionStorageRuntime(), "broken")
                if nil != loadErr || true == exists || nil != values {
                    t.Fatalf("expected the undecodable entry answered absent, got %v %t %v", values, exists, loadErr)
                }
            }

            if keyCount, _ := client.Do(context.Background(), client.B().Exists().Key(storage.sessionKey("broken")).Build()).AsInt64(); 0 != keyCount {
                t.Fatal("expected the undecodable entry removed")
            }

            if indexed, _ := client.Do(context.Background(), client.B().Exists().Key(storage.accountKeyPrefix()+sessionKeyDigest("account")).Build()).AsInt64(); 0 != indexed {
                t.Fatal("expected the removed entry out of its account's index")
            }

            removals := 0
            for _, record := range logger.records {
                if UndecodableSessionRemovedMessage == record.message {
                    removals++

                    if loggingcontract.LevelWarning != record.level || storage.sessionKey("broken") != record.context["sessionKey"] {
                        t.Fatalf("expected a warning naming the key, got %+v", record)
                    }
                }
            }

            if 1 != removals {
                t.Fatalf("expected the removal journalled once, got %d in %+v", removals, logger.records)
            }

            mustSaveSession(t, storage, "broken", bound.Of(time.Hour))
            requireSessionsHeld(t, storage, map[string]bool{"broken": true})
        })
    }
}

func TestSessionStorage_AValueOfALaterFormatVersionIsAnsweredAbsentAndKept(t *testing.T) {
    client := liveSessionClient(t)
    logger := &capturingLogger{}
    storage := NewSessionStorage(NewConnection(client, "melody"), SessionStorageConfig{KeyPrefix: liveSessionPrefix(t, client), Logger: logger})

    mustSaveSession(t, storage, "later", bound.Of(time.Hour))
    mustAdmitSession(t, storage, "later", "account", bound.Of(2))

    stored := `{"_melody":5,"values":{"id":"later"}}`
    client.Do(context.Background(), client.B().Hset().Key(storage.sessionKey("later")).FieldValue().FieldValue(sessionStorageFieldValues, stored).Build())

    for range 2 {
        values, exists, loadErr := storage.Load(sessionStorageRuntime(), "later")
        if nil != loadErr || true == exists || nil != values {
            t.Fatalf("expected the later version answered absent, got %v %t %v", values, exists, loadErr)
        }
    }

    if kept, _ := client.Do(context.Background(), client.B().Hget().Key(storage.sessionKey("later")).Field(sessionStorageFieldValues).Build()).ToString(); stored != kept {
        t.Fatalf("expected the later version kept as stored, got %q", kept)
    }

    if _, scoreErr := client.Do(context.Background(), client.B().Zscore().Key(storage.accountKeyPrefix()+sessionKeyDigest("account")).Member(sessionKeyDigest("later")).Build()).AsFloat64(); nil != scoreErr {
        t.Fatalf("expected the later version kept in its account's index, got %v", scoreErr)
    }

    for _, record := range logger.records {
        if UndecodableSessionRemovedMessage == record.message {
            t.Fatalf("expected no removal journalled, got %+v", logger.records)
        }
    }
}

func TestSessionStorage_TheRemovalOfAnUndecodableValueKeepsAValueSavedSinceTheRead(t *testing.T) {
    client := liveSessionClient(t)
    logger := &capturingLogger{}
    storage := NewSessionStorage(NewConnection(client, "melody"), SessionStorageConfig{KeyPrefix: liveSessionPrefix(t, client), Logger: logger})

    mustSaveSession(t, storage, "resaved", bound.Of(time.Hour))

    removalErr := storage.removeUndecodable(sessionStorageRuntime(), context.Background(), client, "resaved", []byte("not json"), errors.New("undecodable"))
    if nil != removalErr {
        t.Fatalf("unexpected removal error: %v", removalErr)
    }

    requireSessionsHeld(t, storage, map[string]bool{"resaved": true})

    if 0 != len(logger.records) {
        t.Fatalf("expected nothing journalled for a value kept, got %+v", logger.records)
    }
}

type wireRecordingConn struct {
    net.Conn
    mutex   *sync.Mutex
    written *bytes.Buffer
}

func (instance *wireRecordingConn) Write(payload []byte) (int, error) {
    instance.mutex.Lock()
    instance.written.Write(payload)
    instance.mutex.Unlock()

    return instance.Conn.Write(payload)
}

func newWireRecordingClient(t *testing.T) (redisclient.Client, func() []byte) {
    t.Helper()

    liveSessionClient(t)

    mutex := &sync.Mutex{}
    written := &bytes.Buffer{}
    client, clientErr := redisclient.NewClient(redisclient.ClientOption{
        InitAddress:  []string{os.Getenv("REDIS_ADDRESS")},
        DisableCache: true,
        DialCtxFn: func(ctx context.Context, address string, dialer *net.Dialer, tlsConfig *tls.Config) (net.Conn, error) {
            raw, dialErr := dialer.DialContext(ctx, "tcp", address)
            if nil != dialErr {
                return nil, dialErr
            }

            return &wireRecordingConn{Conn: raw, mutex: mutex, written: written}, nil
        },
    })
    if nil != clientErr {
        t.Fatalf("could not reach redis: %v", clientErr)
    }

    t.Cleanup(client.Close)

    return client, func() []byte {
        mutex.Lock()
        defer mutex.Unlock()

        return bytes.Clone(written.Bytes())
    }
}

func TestSessionStorage_TheStoreNeitherHoldsNorReceivesASessionId(t *testing.T) {
    inspector := liveSessionClient(t)
    prefix := liveSessionPrefix(t, inspector)
    client, written := newWireRecordingClient(t)
    storage := liveSessionStorage(t, client, prefix)

    sessionIds := []string{"bearer-0123456789-first", "bearer-0123456789-second", "bearer-0123456789-third"}
    for _, sessionId := range sessionIds {
        if saveErr := storage.Save(sessionStorageRuntime(), sessionId, map[string]any{session.SessionKeyAccount: "account", session.SessionKeyAdmissionPending: true}, bound.Of(time.Hour)); nil != saveErr {
            t.Fatalf("unexpected save error: %v", saveErr)
        }

        if _, admitErr := storage.Admit(sessionStorageRuntime(), sessionId, "account", sessioncontract.AdmitOptions{Limit: bound.Of(2), Retention: bound.Of(time.Minute)}); nil != admitErr {
            t.Fatalf("unexpected admit error: %v", admitErr)
        }
    }

    if saveErr := storage.Save(sessionStorageRuntime(), sessionIds[1], map[string]any{session.SessionKeyAccount: "account"}, bound.Of(time.Hour)); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    if _, touchErr := storage.Touch(sessionStorageRuntime(), sessionIds[1], bound.Of(2*time.Hour), time.Second); nil != touchErr {
        t.Fatalf("unexpected touch error: %v", touchErr)
    }

    if _, _, loadErr := storage.Load(sessionStorageRuntime(), sessionIds[1]); nil != loadErr {
        t.Fatalf("unexpected load error: %v", loadErr)
    }

    if deleteErr := storage.Delete(sessionStorageRuntime(), sessionIds[2], sessioncontract.DeleteOptions{Rotated: true, Retention: bound.Of(time.Minute)}); nil != deleteErr {
        t.Fatalf("unexpected delete error: %v", deleteErr)
    }

    if false == bytes.Contains(written(), []byte(sessionKeyDigest(sessionIds[1]))) {
        t.Fatal("expected the recording to hold the commands sent")
    }

    if true == bytes.Contains(written(), []byte("bearer-0123456789")) {
        t.Fatalf("expected no session id among the commands and the script arguments sent, got %q", written())
    }

    keys := sessionKeysUnder(t, inspector, prefix)
    if 4 != len(keys) {
        t.Fatalf("expected an entry, an index and two fences, got %v", keys)
    }

    for _, key := range keys {
        keyType, _ := inspector.Do(context.Background(), inspector.B().Type().Key(key).Build()).ToString()

        stored := []string{key}
        switch keyType {
        case "hash":
            fields, _ := inspector.Do(context.Background(), inspector.B().Hgetall().Key(key).Build()).AsStrMap()
            for field, value := range fields {
                stored = append(stored, field, value)
            }
        case "zset":
            members, _ := inspector.Do(context.Background(), inspector.B().Zrange().Key(key).Min("0").Max("-1").Build()).AsStrSlice()
            stored = append(stored, members...)
        case "string":
            value, _ := inspector.Do(context.Background(), inspector.B().Get().Key(key).Build()).ToString()
            stored = append(stored, value)
        }

        for _, held := range stored {
            if true == strings.Contains(held, "bearer-0123456789") {
                t.Fatalf("expected no session id held under %s, got %q", key, held)
            }
        }
    }
}

func TestSessionStorage_TheKeyNeverCarriesTheSessionId(t *testing.T) {
    client := liveSessionClient(t)
    prefix := liveSessionPrefix(t, client)
    storage := liveSessionStorage(t, client, prefix)

    mustSaveSession(t, storage, "bearer-identifier", bound.Of(time.Hour))
    mustAdmitSession(t, storage, "bearer-identifier", "account-name", bound.Of(1))

    if deleteErr := storage.Delete(sessionStorageRuntime(), "bearer-identifier", sessioncontract.DeleteOptions{Retention: bound.Of(time.Minute)}); nil != deleteErr {
        t.Fatalf("unexpected delete error: %v", deleteErr)
    }

    mustSaveSession(t, storage, "second-identifier", bound.Of(time.Hour))
    mustAdmitSession(t, storage, "second-identifier", "account-name", bound.Of(1))

    keys := sessionKeysUnder(t, client, prefix)
    if 3 != len(keys) {
        t.Fatalf("expected an entry, an index and a tombstone, got %v", keys)
    }

    for _, key := range keys {
        if true == strings.Contains(key, "identifier") || true == strings.Contains(key, "account-name") {
            t.Fatalf("expected no id and no account in clear in a key, got %s", key)
        }
    }
}

func TestSessionStorage_ASaveAfterADeleteOnAnotherConnectionIsRefusedAsDeleted(t *testing.T) {
    prefixClient := liveSessionClient(t)
    prefix := liveSessionPrefix(t, prefixClient)
    first := liveSessionStorage(t, liveSessionClient(t), prefix)
    second := liveSessionStorage(t, liveSessionClient(t), prefix)

    mustSaveSession(t, first, "deleted", bound.Of(time.Hour))
    mustSaveSession(t, first, "rotated", bound.Of(time.Hour))

    if deleteErr := second.Delete(sessionStorageRuntime(), "deleted", sessioncontract.DeleteOptions{Retention: bound.Of(time.Minute)}); nil != deleteErr {
        t.Fatalf("unexpected delete error: %v", deleteErr)
    }

    if deleteErr := second.Delete(sessionStorageRuntime(), "rotated", sessioncontract.DeleteOptions{Rotated: true, Retention: bound.Of(time.Minute)}); nil != deleteErr {
        t.Fatalf("unexpected delete error: %v", deleteErr)
    }

    deletedErr := first.Save(sessionStorageRuntime(), "deleted", map[string]any{"a": 1}, bound.Of(time.Hour))
    if false == errors.Is(deletedErr, session.ErrSessionDeleted) || true == errors.Is(deletedErr, session.ErrSessionRotated) || true == exception.IsInfrastructureFailure(deletedErr) {
        t.Fatalf("expected the write-back refused as deleted, got %v", deletedErr)
    }

    rotatedErr := first.Save(sessionStorageRuntime(), "rotated", map[string]any{"a": 1}, bound.Of(time.Hour))
    if false == errors.Is(rotatedErr, session.ErrSessionRotated) || false == errors.Is(rotatedErr, session.ErrSessionDeleted) {
        t.Fatalf("expected the write-back refused as rotated, got %v", rotatedErr)
    }

    requireSessionsHeld(t, first, map[string]bool{"deleted": false, "rotated": false})
}

func TestSessionStorage_TheFenceLapsesAfterItsRetention(t *testing.T) {
    client := liveSessionClient(t)
    storage := liveSessionStorage(t, client, liveSessionPrefix(t, client))

    mustSaveSession(t, storage, "fenced", bound.Of(time.Hour))

    if deleteErr := storage.Delete(sessionStorageRuntime(), "fenced", sessioncontract.DeleteOptions{Retention: bound.Of(100 * time.Millisecond)}); nil != deleteErr {
        t.Fatalf("unexpected delete error: %v", deleteErr)
    }

    if saveErr := storage.Save(sessionStorageRuntime(), "fenced", map[string]any{"a": 1}, bound.Of(time.Hour)); false == errors.Is(saveErr, session.ErrSessionDeleted) {
        t.Fatalf("expected the fence to hold within its retention, got %v", saveErr)
    }

    time.Sleep(200 * time.Millisecond)

    mustSaveSession(t, storage, "fenced", bound.Of(time.Hour))

    if deleteErr := storage.Delete(sessionStorageRuntime(), "fenced", sessioncontract.DeleteOptions{}); nil != deleteErr {
        t.Fatalf("unexpected delete error: %v", deleteErr)
    }

    mustSaveSession(t, storage, "fenced", bound.Of(time.Hour))
}

func TestSessionStorage_Admit_FencesTheIdsItRemovesAgainstASaveFromAnotherConnection(t *testing.T) {
    prefixClient := liveSessionClient(t)
    prefix := liveSessionPrefix(t, prefixClient)
    admitting := liveSessionStorage(t, liveSessionClient(t), prefix)
    holding := liveSessionStorage(t, liveSessionClient(t), prefix)

    mustSaveSession(t, holding, "oldest", bound.Of(time.Hour))
    mustSaveSession(t, admitting, "newest", bound.Of(time.Hour))
    mustAdmitSession(t, holding, "oldest", "account", bound.Of(1))

    admission, admitErr := admitting.Admit(sessionStorageRuntime(), "newest", "account", sessioncontract.AdmitOptions{Limit: bound.Of(1), Retention: bound.Of(time.Minute)})
    if nil != admitErr || 1 != admission.EvictedCount || 0 != len(admission.EvictedIds) {
        t.Fatalf("expected one eviction counted and no id named, got %+v %v", admission, admitErr)
    }

    saveErr := holding.Save(sessionStorageRuntime(), "oldest", map[string]any{"a": 1}, bound.Of(time.Hour))
    if false == errors.Is(saveErr, session.ErrSessionDeleted) || true == errors.Is(saveErr, session.ErrSessionRotated) || true == exception.IsInfrastructureFailure(saveErr) {
        t.Fatalf("expected the evicted id fenced as deleted on the other connection, got %v", saveErr)
    }

    requireSessionsHeld(t, holding, map[string]bool{"oldest": false, "newest": true})
}

func TestSessionStorage_Admit_AbsentRetentionWritesNoFence(t *testing.T) {
    client := liveSessionClient(t)
    storage := liveSessionStorage(t, client, liveSessionPrefix(t, client))

    mustSaveSession(t, storage, "oldest", bound.Of(time.Hour))
    mustSaveSession(t, storage, "newest", bound.Of(time.Hour))
    mustAdmitSession(t, storage, "oldest", "account", bound.Of(1))

    if evicted := mustAdmitSession(t, storage, "newest", "account", bound.Of(1)); 1 != evicted {
        t.Fatalf("expected the oldest evicted, got %d", evicted)
    }

    mustSaveSession(t, storage, "oldest", bound.Of(time.Hour))
}

func TestSessionStorage_Admit_IsAtomicUnderConcurrentSignInsOnTwoConnections(t *testing.T) {
    prefixClient := liveSessionClient(t)
    prefix := liveSessionPrefix(t, prefixClient)
    storages := []*SessionStorage{liveSessionStorage(t, liveSessionClient(t), prefix), liveSessionStorage(t, liveSessionClient(t), prefix)}

    const signIns = 40
    const limit = 3

    for index := range signIns {
        mustSaveSession(t, storages[index%2], fmt.Sprintf("session-%02d", index), bound.Of(time.Hour))
    }

    var waitGroup sync.WaitGroup
    var mutex sync.Mutex
    evictedTotal := 0
    var failures []error

    for index := range signIns {
        waitGroup.Add(1)

        go func() {
            defer waitGroup.Done()

            admission, admitErr := storages[index%2].Admit(sessionStorageRuntime(), fmt.Sprintf("session-%02d", index), "account", sessioncontract.AdmitOptions{Limit: bound.Of(limit)})

            mutex.Lock()
            defer mutex.Unlock()

            if nil != admitErr {
                failures = append(failures, admitErr)
            }

            evictedTotal = evictedTotal + admission.EvictedCount
        }()
    }

    waitGroup.Wait()

    if 0 != len(failures) {
        t.Fatalf("unexpected admit errors: %v", failures)
    }

    if signIns-limit != evictedTotal {
        t.Fatalf("expected %d evictions counted, got %d", signIns-limit, evictedTotal)
    }

    held := 0
    for index := range signIns {
        _, exists, loadErr := storages[0].Load(sessionStorageRuntime(), fmt.Sprintf("session-%02d", index))
        if nil != loadErr {
            t.Fatalf("unexpected load error: %v", loadErr)
        }

        if true == exists {
            held++
        }
    }

    if limit != held {
        t.Fatalf("expected %d sessions held, got %d", limit, held)
    }
}

func TestSessionStorage_Admit_MovesAnIdToItsNewAccount(t *testing.T) {
    client := liveSessionClient(t)
    storage := liveSessionStorage(t, client, liveSessionPrefix(t, client))

    mustSaveSession(t, storage, "moving", bound.Of(time.Hour))
    mustSaveSession(t, storage, "staying", bound.Of(time.Hour))
    mustAdmitSession(t, storage, "moving", "first", bound.Of(1))
    mustAdmitSession(t, storage, "moving", "second", bound.Of(1))

    if evicted := mustAdmitSession(t, storage, "staying", "first", bound.Of(1)); 0 != evicted {
        t.Fatalf("expected the moved id to hold no place in its former account, got %v", evicted)
    }
}

func requireIndexExpiry(t *testing.T, client redisclient.Client, storage *SessionStorage, account string, minimum time.Duration, maximum time.Duration, step string) {
    t.Helper()

    remaining, pttlErr := client.Do(context.Background(), client.B().Pttl().Key(storage.accountKeyPrefix()+sessionKeyDigest(account)).Build()).AsInt64()
    if nil != pttlErr {
        t.Fatalf("%s: could not read the index expiry: %v", step, pttlErr)
    }

    if -1 == minimum {
        if -1 != remaining {
            t.Fatalf("%s: expected the index persisted, got %d", step, remaining)
        }

        return
    }

    if remaining < minimum.Milliseconds() || remaining > maximum.Milliseconds() {
        t.Fatalf("%s: expected the index expiry within [%s, %s], got %dms", step, minimum, maximum, remaining)
    }
}

func TestSessionStorage_TheIndexExpiryFollowsItsLongestLivedEntry(t *testing.T) {
    client := liveSessionClient(t)

    fresh := func(t *testing.T) (*SessionStorage, func(elapsed time.Duration)) {
        prefix := liveSessionPrefix(t, client)

        return liveSessionStorage(t, client, prefix), func(elapsed time.Duration) {
            ageSessionKeys(t, client, prefix, elapsed)
        }
    }

    t.Run("an admission, a save, a delete and a shorter save", func(t *testing.T) {
        storage, _ := fresh(t)

        mustSaveSession(t, storage, "short", bound.Of(time.Minute))
        mustAdmitSession(t, storage, "short", "account", bound.Of(5))
        requireIndexExpiry(t, client, storage, "account", 59*time.Second, time.Minute, "the first admission")

        mustSaveSession(t, storage, "long", bound.Of(time.Hour))
        mustAdmitSession(t, storage, "long", "account", bound.Of(5))
        requireIndexExpiry(t, client, storage, "account", 59*time.Minute, time.Hour, "a longer admission")

        mustSaveSession(t, storage, "long", bound.Of(30*time.Minute))
        requireIndexExpiry(t, client, storage, "account", 29*time.Minute, 30*time.Minute, "the longest saved shorter")

        if deleteErr := storage.Delete(sessionStorageRuntime(), "long", sessioncontract.DeleteOptions{}); nil != deleteErr {
            t.Fatalf("unexpected delete error: %v", deleteErr)
        }
        requireIndexExpiry(t, client, storage, "account", 59*time.Second, time.Minute, "the longest deleted")

        mustSaveSession(t, storage, "short", bound.Of(2*time.Hour))
        requireIndexExpiry(t, client, storage, "account", 119*time.Minute, 2*time.Hour, "a save raising it")
    })

    t.Run("unlimited and back to a ttl", func(t *testing.T) {
        storage, _ := fresh(t)

        mustSaveSession(t, storage, "kept", bound.Of(time.Minute))
        mustAdmitSession(t, storage, "kept", "account", bound.Of(5))
        mustSaveSession(t, storage, "kept", bound.UnlimitedDuration())
        requireIndexExpiry(t, client, storage, "account", -1, -1, "an entry with no expiry")

        mustSaveSession(t, storage, "kept", bound.Of(time.Hour))
        requireIndexExpiry(t, client, storage, "account", 59*time.Minute, time.Hour, "the entry given a ttl again")

        mustSaveSession(t, storage, "other", bound.UnlimitedDuration())
        mustAdmitSession(t, storage, "other", "account", bound.UnlimitedCount())
        requireIndexExpiry(t, client, storage, "account", -1, -1, "an unlimited entry admitted")

        mustSaveSession(t, storage, "kept", bound.Of(2*time.Hour))
        requireIndexExpiry(t, client, storage, "account", -1, -1, "another entry still unlimited")

        if deleteErr := storage.Delete(sessionStorageRuntime(), "other", sessioncontract.DeleteOptions{}); nil != deleteErr {
            t.Fatalf("unexpected delete error: %v", deleteErr)
        }
        requireIndexExpiry(t, client, storage, "account", 119*time.Minute, 2*time.Hour, "the unlimited entry deleted")
    })

    t.Run("a recomputation keeps an unlimited member ahead of a later finite one", func(t *testing.T) {
        storage, _ := fresh(t)

        for _, sessionId := range []string{"unlimited-first", "finite", "unlimited-last"} {
            ttl := bound.UnlimitedDuration()
            if "finite" == sessionId {
                ttl = bound.Of(time.Hour)
            }

            mustSaveSession(t, storage, sessionId, ttl)
            mustAdmitSession(t, storage, sessionId, "account", bound.Of(5))
        }

        if deleteErr := storage.Delete(sessionStorageRuntime(), "unlimited-last", sessioncontract.DeleteOptions{}); nil != deleteErr {
            t.Fatalf("unexpected delete error: %v", deleteErr)
        }
        requireIndexExpiry(t, client, storage, "account", -1, -1, "one unlimited entry left")
    })

    t.Run("a recomputation drops the members whose entry is gone", func(t *testing.T) {
        storage, age := fresh(t)

        mustSaveSession(t, storage, "lapsing", bound.Of(time.Minute))
        mustSaveSession(t, storage, "kept", bound.Of(time.Hour))
        mustSaveSession(t, storage, "longest", bound.Of(2*time.Hour))
        for _, sessionId := range []string{"lapsing", "kept", "longest"} {
            mustAdmitSession(t, storage, sessionId, "account", bound.UnlimitedCount())
        }

        age(2 * time.Minute)

        if deleteErr := storage.Delete(sessionStorageRuntime(), "longest", sessioncontract.DeleteOptions{}); nil != deleteErr {
            t.Fatalf("unexpected delete error: %v", deleteErr)
        }
        requireIndexExpiry(t, client, storage, "account", 57*time.Minute, 58*time.Minute, "the longest deleted")

        members, _ := client.Do(context.Background(), client.B().Zrange().Key(storage.accountKeyPrefix()+sessionKeyDigest("account")).Min("0").Max("-1").Build()).AsStrSlice()
        if 1 != len(members) || sessionKeyDigest("kept") != members[0] {
            t.Fatalf("expected only the live member left, got %v", members)
        }
    })

    t.Run("an admission evicting the longest-lived entry lowers it", func(t *testing.T) {
        storage, _ := fresh(t)

        mustSaveSession(t, storage, "oldest", bound.Of(2*time.Hour))
        mustSaveSession(t, storage, "newest", bound.Of(time.Minute))
        mustAdmitSession(t, storage, "oldest", "account", bound.Of(1))

        if evicted := mustAdmitSession(t, storage, "newest", "account", bound.Of(1)); 1 != evicted {
            t.Fatalf("expected the oldest evicted, got %d", evicted)
        }
        requireIndexExpiry(t, client, storage, "account", 59*time.Second, time.Minute, "the longest evicted")
    })

    t.Run("a touch raises it", func(t *testing.T) {
        storage, age := fresh(t)

        mustSaveSession(t, storage, "read", bound.Of(time.Hour))
        mustAdmitSession(t, storage, "read", "account", bound.Of(5))

        age(40 * time.Minute)
        requireIndexExpiry(t, client, storage, "account", 19*time.Minute, 20*time.Minute, "aged")

        if touched, touchErr := storage.Touch(sessionStorageRuntime(), "read", bound.Of(time.Hour), time.Minute); nil != touchErr || false == touched {
            t.Fatalf("expected the touch to write, got %t %v", touched, touchErr)
        }

        requireIndexExpiry(t, client, storage, "account", 59*time.Minute, time.Hour, "touched")
    })

    t.Run("an id moved to another account leaves its former index to its own longest", func(t *testing.T) {
        storage, _ := fresh(t)

        mustSaveSession(t, storage, "staying", bound.Of(time.Minute))
        mustSaveSession(t, storage, "moving", bound.Of(time.Hour))
        mustAdmitSession(t, storage, "staying", "first", bound.Of(5))
        mustAdmitSession(t, storage, "moving", "first", bound.Of(5))
        requireIndexExpiry(t, client, storage, "first", 59*time.Minute, time.Hour, "both admitted")

        mustAdmitSession(t, storage, "moving", "second", bound.UnlimitedCount())
        requireIndexExpiry(t, client, storage, "first", 59*time.Second, time.Minute, "the longest moved away")
        requireIndexExpiry(t, client, storage, "second", 59*time.Minute, time.Hour, "the new account's index")
    })
}

func TestSessionStorage_Admit_AnUnlimitedCapWalksNoIndex(t *testing.T) {
    client := liveSessionClient(t)
    prefix := liveSessionPrefix(t, client)
    storage := liveSessionStorage(t, client, prefix)

    mustSaveSession(t, storage, "lapsing", bound.Of(time.Minute))
    mustSaveSession(t, storage, "kept", bound.Of(time.Hour))
    mustAdmitSession(t, storage, "lapsing", "account", bound.UnlimitedCount())
    mustAdmitSession(t, storage, "kept", "account", bound.UnlimitedCount())

    ageSessionKeys(t, client, prefix, 2*time.Minute)

    indexKey := storage.accountKeyPrefix() + sessionKeyDigest("account")
    members := func() []string {
        held, _ := client.Do(context.Background(), client.B().Zrange().Key(indexKey).Min("0").Max("-1").Build()).AsStrSlice()

        return held
    }

    mustSaveSession(t, storage, "newest", bound.Of(time.Hour))
    mustAdmitSession(t, storage, "newest", "account", bound.UnlimitedCount())

    if held := members(); 3 != len(held) || false == slices.Contains(held, sessionKeyDigest("lapsing")) {
        t.Fatalf("expected an unlimited admission to leave the lapsed member unvisited, got %v", held)
    }

    mustSaveSession(t, storage, "capped", bound.Of(time.Hour))
    mustAdmitSession(t, storage, "capped", "account", bound.Of(5))

    if held := members(); 3 != len(held) || true == slices.Contains(held, sessionKeyDigest("lapsing")) {
        t.Fatalf("expected a capped admission to drop the lapsed member, got %v", held)
    }
}

func TestSessionStorage_Admit_ScoresPastTheNewestMemberWhenTheServerClockIsBehindIt(t *testing.T) {
    client := liveSessionClient(t)
    storage := liveSessionStorage(t, client, liveSessionPrefix(t, client))

    mustSaveSession(t, storage, "ahead", bound.Of(time.Hour))
    mustSaveSession(t, storage, "behind", bound.Of(time.Hour))
    mustAdmitSession(t, storage, "ahead", "account", bound.Of(2))

    indexKey := storage.accountKeyPrefix() + sessionKeyDigest("account")
    farAhead := float64(time.Now().Add(24*time.Hour).UnixMicro())
    client.Do(context.Background(), client.B().Zadd().Key(indexKey).ScoreMember().ScoreMember(farAhead, sessionKeyDigest("ahead")).Build())

    mustAdmitSession(t, storage, "behind", "account", bound.Of(2))

    behindScore, _ := client.Do(context.Background(), client.B().Zscore().Key(indexKey).Member(sessionKeyDigest("behind")).Build()).AsFloat64()
    if behindScore <= farAhead {
        t.Fatalf("expected the later admission scored past the newest member, got %f against %f", behindScore, farAhead)
    }
}

func TestSessionStorage_Save_ALapsedEntrySavedAgainIsCountedUnderTheAccountItsValuesCarry(t *testing.T) {
    client := liveSessionClient(t)
    prefix := liveSessionPrefix(t, client)
    storage := liveSessionStorage(t, client, prefix)

    mustSaveSession(t, storage, "first", bound.Of(time.Minute))
    mustAdmitSession(t, storage, "first", "account", bound.Of(1))

    ageSessionKeys(t, client, prefix, 2*time.Minute)

    if saveErr := storage.Save(sessionStorageRuntime(), "first", map[string]any{session.SessionKeyAccount: "account"}, bound.Of(time.Hour)); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    requireIndexExpiry(t, client, storage, "account", 59*time.Minute, time.Hour, "the entry saved again")

    if saveErr := storage.Save(sessionStorageRuntime(), "first", map[string]any{session.SessionKeyAccount: "account"}, bound.Of(2*time.Hour)); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }
    requireIndexExpiry(t, client, storage, "account", 119*time.Minute, 2*time.Hour, "the re-indexed entry saved longer")

    mustSaveSession(t, storage, "second", bound.Of(time.Hour))

    if evicted := mustAdmitSession(t, storage, "second", "account", bound.Of(1)); 1 != evicted {
        t.Fatalf("expected the entry saved again after its lapse counted under its account, got %d evicted", evicted)
    }

    requireSessionsHeld(t, storage, map[string]bool{"first": false, "second": true})
}

func TestSessionStorage_Save_ALapsedEntrySavedAgainIsTheNewestOfItsAccount(t *testing.T) {
    client := liveSessionClient(t)
    prefix := liveSessionPrefix(t, client)
    storage := liveSessionStorage(t, client, prefix)

    mustSaveSession(t, storage, "lapsing", bound.Of(time.Minute))
    mustSaveSession(t, storage, "kept", bound.Of(time.Hour))
    mustAdmitSession(t, storage, "lapsing", "account", bound.Of(3))
    mustAdmitSession(t, storage, "kept", "account", bound.Of(3))

    ageSessionKeys(t, client, prefix, 2*time.Minute)

    if saveErr := storage.Save(sessionStorageRuntime(), "lapsing", map[string]any{session.SessionKeyAccount: "account"}, bound.Of(time.Hour)); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    mustSaveSession(t, storage, "newest", bound.Of(time.Hour))

    if evicted := mustAdmitSession(t, storage, "newest", "account", bound.Of(2)); 1 != evicted {
        t.Fatalf("expected one eviction, got %d", evicted)
    }

    requireSessionsHeld(t, storage, map[string]bool{"lapsing": true, "kept": false, "newest": true})
}

func TestSessionStorage_Save_TheSaveBeforeAnAdmissionLeavesTheEntryOutOfTheIndex(t *testing.T) {
    client := liveSessionClient(t)
    storage := liveSessionStorage(t, client, liveSessionPrefix(t, client))

    if saveErr := storage.Save(sessionStorageRuntime(), "pending", map[string]any{session.SessionKeyAccount: "account", session.SessionKeyAdmissionPending: true}, bound.Of(time.Hour)); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    mustSaveSession(t, storage, "admitted", bound.Of(time.Hour))

    if evicted := mustAdmitSession(t, storage, "admitted", "account", bound.Of(1)); 0 != evicted {
        t.Fatalf("expected an entry whose admission is pending to hold no place, got %d evicted", evicted)
    }

    if evicted := mustAdmitSession(t, storage, "pending", "account", bound.Of(1)); 1 != evicted {
        t.Fatalf("expected the pending entry's own admission to count it, got %d evicted", evicted)
    }

    requireSessionsHeld(t, storage, map[string]bool{"pending": true, "admitted": false})
}

type clusterModeClient struct {
    redisclient.Client
}

func (instance clusterModeClient) Mode() redisclient.ClientMode {
    return redisclient.ClientModeCluster
}

func TestSessionStorage_ACustomPrefixWithoutAHashTagIsRefusedOnACluster(t *testing.T) {
    storage := NewSessionStorage(NewConnection(clusterModeClient{}, "melody"), SessionStorageConfig{KeyPrefix: "app:session:"})

    _, _, loadErr := storage.Load(sessionStorageRuntime(), sessionStorageTestId)
    expectErrorNamingField(t, loadErr, "SessionStorageConfig.KeyPrefix")

    if false == hasHashTag(offlineSessionStorage(SessionStorageConfig{}).keyPrefix) {
        t.Fatal("expected the default prefix to carry a hash tag")
    }

    for prefix, tagged := range map[string]bool{"{app}:": true, "app:{session}:": true, "{}:": false, "app:{session:": false, "app}{session:": false, "app:session:": false} {
        if tagged != hasHashTag(prefix) {
            t.Fatalf("expected %q tagged %t", prefix, tagged)
        }
    }
}

func TestSessionStorage_Admit_AGoneEntryNewerThanALiveOneHoldsNoPlace(t *testing.T) {
    client := liveSessionClient(t)
    prefix := liveSessionPrefix(t, client)
    storage := liveSessionStorage(t, client, prefix)

    mustSaveSession(t, storage, "kept", bound.Of(time.Hour))
    mustSaveSession(t, storage, "lapsing", bound.Of(time.Minute))
    mustSaveSession(t, storage, "newest", bound.Of(time.Hour))
    mustAdmitSession(t, storage, "kept", "account", bound.Of(3))
    mustAdmitSession(t, storage, "lapsing", "account", bound.Of(3))

    ageSessionKeys(t, client, prefix, 2*time.Minute)

    if evicted := mustAdmitSession(t, storage, "newest", "account", bound.Of(2)); 0 != evicted {
        t.Fatalf("expected the lapsed entry to hold no place ahead of the older live one, got %v evicted", evicted)
    }

    requireSessionsHeld(t, storage, map[string]bool{"kept": true, "newest": true})
}

func saveSessionPendingAdmission(t *testing.T, storage sessioncontract.Storage, sessionId string, account string) {
    t.Helper()

    if saveErr := storage.Save(sessionStorageRuntime(), sessionId, map[string]any{session.SessionKeyAccount: account, session.SessionKeyAdmissionPending: true}, bound.Of(time.Hour)); nil != saveErr {
        t.Fatalf("unexpected save error for %s: %v", sessionId, saveErr)
    }
}

func TestSessionStorage_Admit_ALapsedIdSignedInAgainOnItsAccountIsTheNewest(t *testing.T) {
    client := liveSessionClient(t)
    prefix := liveSessionPrefix(t, client)
    storage := liveSessionStorage(t, client, prefix)

    mustSaveSession(t, storage, "lapsing", bound.Of(time.Minute))
    mustSaveSession(t, storage, "kept", bound.Of(time.Hour))
    mustAdmitSession(t, storage, "lapsing", "account", bound.Of(3))
    mustAdmitSession(t, storage, "kept", "account", bound.Of(3))

    ageSessionKeys(t, client, prefix, 2*time.Minute)

    saveSessionPendingAdmission(t, storage, "lapsing", "account")
    if evicted := mustAdmitSession(t, storage, "lapsing", "account", bound.Of(3)); 0 != evicted {
        t.Fatalf("expected no eviction under the cap, got %d", evicted)
    }

    mustSaveSession(t, storage, "newest", bound.Of(time.Hour))
    if evicted := mustAdmitSession(t, storage, "newest", "account", bound.Of(2)); 1 != evicted {
        t.Fatalf("expected one eviction, got %d", evicted)
    }

    requireSessionsHeld(t, storage, map[string]bool{"lapsing": true, "kept": false, "newest": true})
}

func TestSessionStorage_Admit_ALapsedIdSignedInUnderAnotherAccountIsNeverCountedByTheFormerOne(t *testing.T) {
    client := liveSessionClient(t)
    prefix := liveSessionPrefix(t, client)
    storage := liveSessionStorage(t, client, prefix)

    mustSaveSession(t, storage, "moved", bound.Of(time.Minute))
    mustSaveSession(t, storage, "kept", bound.Of(time.Hour))
    mustAdmitSession(t, storage, "moved", "first", bound.Of(3))
    mustAdmitSession(t, storage, "kept", "first", bound.Of(3))

    ageSessionKeys(t, client, prefix, 2*time.Minute)

    saveSessionPendingAdmission(t, storage, "moved", "second")
    mustAdmitSession(t, storage, "moved", "second", bound.Of(2))

    mustSaveSession(t, storage, "newest", bound.Of(time.Hour))
    if evicted := mustAdmitSession(t, storage, "newest", "first", bound.Of(2)); 0 != evicted {
        t.Fatalf("expected the id held under another account to hold no place in the former one, got %d evicted", evicted)
    }

    requireSessionsHeld(t, storage, map[string]bool{"moved": true, "kept": true, "newest": true})

    if _, scoreErr := client.Do(context.Background(), client.B().Zscore().Key(storage.accountKeyPrefix()+sessionKeyDigest("first")).Member(sessionKeyDigest("moved")).Build()).AsFloat64(); false == redisclient.IsRedisNil(scoreErr) {
        t.Fatalf("expected the former account's index to drop the moved id, got %v", scoreErr)
    }
}

func TestSessionStorage_Admit_AnIdSignedInBackToAnAccountItLapsedOutOfIsItsNewest(t *testing.T) {
    client := liveSessionClient(t)
    prefix := liveSessionPrefix(t, client)
    storage := liveSessionStorage(t, client, prefix)

    mustSaveSession(t, storage, "returning", bound.Of(time.Minute))
    mustSaveSession(t, storage, "kept", bound.Of(time.Hour))
    mustAdmitSession(t, storage, "returning", "second", bound.Of(3))
    mustAdmitSession(t, storage, "kept", "second", bound.Of(3))

    ageSessionKeys(t, client, prefix, 2*time.Minute)

    if saveErr := storage.Save(sessionStorageRuntime(), "returning", map[string]any{session.SessionKeyAccount: "first"}, bound.Of(time.Hour)); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    mustAdmitSession(t, storage, "returning", "second", bound.Of(3))

    mustSaveSession(t, storage, "newest", bound.Of(time.Hour))
    if evicted := mustAdmitSession(t, storage, "newest", "second", bound.Of(2)); 1 != evicted {
        t.Fatalf("expected one eviction, got %d", evicted)
    }

    requireSessionsHeld(t, storage, map[string]bool{"returning": true, "kept": false, "newest": true})
}

func TestSessionStorage_TheIndexExpiryIgnoresAMemberHeldUnderAnotherAccount(t *testing.T) {
    client := liveSessionClient(t)
    prefix := liveSessionPrefix(t, client)
    storage := liveSessionStorage(t, client, prefix)

    mustSaveSession(t, storage, "moved", bound.Of(time.Minute))
    mustSaveSession(t, storage, "kept", bound.Of(time.Hour))
    mustAdmitSession(t, storage, "moved", "first", bound.Of(3))
    mustAdmitSession(t, storage, "kept", "first", bound.Of(3))

    ageSessionKeys(t, client, prefix, 2*time.Minute)

    if saveErr := storage.Save(sessionStorageRuntime(), "moved", map[string]any{session.SessionKeyAccount: "second"}, bound.Of(2*time.Hour)); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    if deleteErr := storage.Delete(sessionStorageRuntime(), "kept", sessioncontract.DeleteOptions{}); nil != deleteErr {
        t.Fatalf("unexpected delete error: %v", deleteErr)
    }

    if indexed, _ := client.Do(context.Background(), client.B().Exists().Key(storage.accountKeyPrefix()+sessionKeyDigest("first")).Build()).AsInt64(); 0 != indexed {
        t.Fatal("expected the former account's index removed with its last own entry")
    }

    requireIndexExpiry(t, client, storage, "second", 119*time.Minute, 2*time.Hour, "the moved id's own index")
}

func TestSessionStorage_TheSharedStorageConformanceTable(t *testing.T) {
    client := liveSessionClient(t)

    fresh := func(t *testing.T) (*SessionStorage, func(elapsed time.Duration)) {
        prefix := liveSessionPrefix(t, client)

        return liveSessionStorage(t, client, prefix), func(elapsed time.Duration) {
            ageSessionKeys(t, client, prefix, elapsed)
        }
    }

    t.Run("past the limit removes the account's oldest and answers them", func(t *testing.T) {
        storage, _ := fresh(t)

        for _, sessionId := range []string{"first", "second", "third"} {
            mustSaveSession(t, storage, sessionId, bound.Of(time.Hour))
        }

        mustAdmitSession(t, storage, "first", "account", bound.Of(2))
        mustAdmitSession(t, storage, "second", "account", bound.Of(2))

        if evicted := mustAdmitSession(t, storage, "third", "account", bound.Of(2)); 1 != evicted {
            t.Fatalf("expected the oldest evicted, got %v", evicted)
        }

        requireSessionsHeld(t, storage, map[string]bool{"first": false})

        requireSessionsHeld(t, storage, map[string]bool{"first": false, "second": true, "third": true})
    })

    t.Run("forgets lapsed and deleted sessions before counting", func(t *testing.T) {
        storage, age := fresh(t)

        mustSaveSession(t, storage, "lapsing", bound.Of(time.Minute))
        mustSaveSession(t, storage, "deleted", bound.Of(time.Hour))
        mustSaveSession(t, storage, "kept", bound.Of(time.Hour))

        for _, sessionId := range []string{"lapsing", "deleted", "kept"} {
            mustAdmitSession(t, storage, sessionId, "account", bound.Of(3))
        }

        if deleteErr := storage.Delete(sessionStorageRuntime(), "deleted", sessioncontract.DeleteOptions{}); nil != deleteErr {
            t.Fatalf("unexpected delete error: %v", deleteErr)
        }

        age(2 * time.Minute)

        mustSaveSession(t, storage, "newest", bound.Of(time.Hour))

        if evicted := mustAdmitSession(t, storage, "newest", "account", bound.Of(2)); 0 != evicted {
            t.Fatalf("expected the lapsed and the deleted sessions to hold no place, got %v evicted", evicted)
        }

        requireSessionsHeld(t, storage, map[string]bool{"kept": true, "newest": true})
    })

    t.Run("is idempotent for a pair already recorded", func(t *testing.T) {
        storage, _ := fresh(t)

        mustSaveSession(t, storage, "first", bound.Of(time.Hour))
        mustSaveSession(t, storage, "second", bound.Of(time.Hour))
        mustAdmitSession(t, storage, "first", "account", bound.Of(2))
        mustAdmitSession(t, storage, "second", "account", bound.Of(2))

        if evicted := mustAdmitSession(t, storage, "first", "account", bound.Of(2)); 0 != evicted {
            t.Fatalf("expected a second admission of a recorded pair to evict nothing, got %v", evicted)
        }

        mustSaveSession(t, storage, "third", bound.Of(time.Hour))

        if evicted := mustAdmitSession(t, storage, "third", "account", bound.Of(2)); 1 != evicted {
            t.Fatalf("expected the second admission to keep the first's place in the order, got %v", evicted)
        }

        requireSessionsHeld(t, storage, map[string]bool{"first": false})
    })

    t.Run("refuses an empty account an unknown id and an absent limit", func(t *testing.T) {
        storage, _ := fresh(t)

        mustSaveSession(t, storage, "stored", bound.Of(time.Hour))

        if _, admitErr := storage.Admit(sessionStorageRuntime(), "stored", "", sessioncontract.AdmitOptions{Limit: bound.Of(1)}); nil == admitErr {
            t.Fatal("expected an empty account refused")
        }

        if _, admitErr := storage.Admit(sessionStorageRuntime(), "unknown", "account", sessioncontract.AdmitOptions{Limit: bound.Of(1)}); nil == admitErr || "the session admitted is not stored" != admitErr.Error() {
            t.Fatalf("expected an unknown id refused, got %v", admitErr)
        }

        if _, admitErr := storage.Admit(sessionStorageRuntime(), "stored", "account", sessioncontract.AdmitOptions{Limit: bound.Count{}}); nil == admitErr {
            t.Fatal("expected an absent limit refused")
        }

        if _, admitErr := storage.Admit(sessionStorageRuntime(), "stored", "account", sessioncontract.AdmitOptions{Limit: bound.Of(0)}); nil == admitErr {
            t.Fatal("expected a limit below one refused")
        }
    })

    t.Run("unlimited records and evicts nothing", func(t *testing.T) {
        storage, _ := fresh(t)

        for index := range 5 {
            sessionId := fmt.Sprintf("held-%d", index)
            mustSaveSession(t, storage, sessionId, bound.Of(time.Hour))

            if evicted := mustAdmitSession(t, storage, sessionId, "account", bound.UnlimitedCount()); 0 != evicted {
                t.Fatalf("expected no eviction under no limit, got %v", evicted)
            }
        }

        mustSaveSession(t, storage, "capped", bound.Of(time.Hour))

        if evicted := mustAdmitSession(t, storage, "capped", "account", bound.Of(2)); 4 != evicted {
            t.Fatalf("expected the five recorded under no limit to count, got %v evicted", evicted)
        }
    })

    t.Run("save keeps the account an entry was admitted under", func(t *testing.T) {
        storage, _ := fresh(t)

        mustSaveSession(t, storage, "first", bound.Of(time.Hour))
        mustAdmitSession(t, storage, "first", "account", bound.Of(1))
        mustSaveSession(t, storage, "first", bound.Of(time.Hour))
        mustSaveSession(t, storage, "second", bound.Of(time.Hour))

        if evicted := mustAdmitSession(t, storage, "second", "account", bound.Of(1)); 1 != evicted {
            t.Fatalf("expected the saved-again entry to keep its account, got %v evicted", evicted)
        }

        requireSessionsHeld(t, storage, map[string]bool{"first": false})
    })

    t.Run("another account's sessions are not counted", func(t *testing.T) {
        storage, _ := fresh(t)

        mustSaveSession(t, storage, "other", bound.Of(time.Hour))
        mustSaveSession(t, storage, "mine", bound.Of(time.Hour))
        mustAdmitSession(t, storage, "other", "other-account", bound.Of(1))

        if evicted := mustAdmitSession(t, storage, "mine", "account", bound.Of(1)); 0 != evicted {
            t.Fatalf("expected another account's session not counted, got %v", evicted)
        }
    })

    t.Run("touch on a missing or lapsed id answers false and creates nothing", func(t *testing.T) {
        storage, age := fresh(t)

        if touched, touchErr := storage.Touch(sessionStorageRuntime(), "missing", bound.Of(time.Hour), time.Minute); nil != touchErr || true == touched {
            t.Fatalf("expected a missing id answered false, got %t %v", touched, touchErr)
        }

        mustSaveSession(t, storage, "lapsing", bound.Of(time.Minute))
        age(time.Minute)

        if touched, touchErr := storage.Touch(sessionStorageRuntime(), "lapsing", bound.Of(time.Hour), time.Second); nil != touchErr || true == touched {
            t.Fatalf("expected a lapsed id answered false, got %t %v", touched, touchErr)
        }

        requireSessionsHeld(t, storage, map[string]bool{"missing": false, "lapsing": false})
    })

    t.Run("touch moves the expiry only past the interval", func(t *testing.T) {
        storage, age := fresh(t)

        mustSaveSession(t, storage, "read", bound.Of(time.Hour))
        age(10 * time.Minute)

        if touched, touchErr := storage.Touch(sessionStorageRuntime(), "read", bound.Of(time.Hour), 30*time.Minute); nil != touchErr || true == touched {
            t.Fatalf("expected no write within the interval, got %t %v", touched, touchErr)
        }

        age(25 * time.Minute)

        if touched, touchErr := storage.Touch(sessionStorageRuntime(), "read", bound.Of(time.Hour), 30*time.Minute); nil != touchErr || false == touched {
            t.Fatalf("expected a write past the interval, got %t %v", touched, touchErr)
        }

        age(50 * time.Minute)
        requireSessionsHeld(t, storage, map[string]bool{"read": true})

        age(10 * time.Minute)
        requireSessionsHeld(t, storage, map[string]bool{"read": false})
    })

    t.Run("touch has nothing to move under an unlimited ttl", func(t *testing.T) {
        storage, _ := fresh(t)

        mustSaveSession(t, storage, "read", bound.Of(time.Hour))

        if touched, touchErr := storage.Touch(sessionStorageRuntime(), "read", bound.UnlimitedDuration(), 0); nil != touchErr || true == touched {
            t.Fatalf("expected nothing moved under an unlimited ttl, got %t %v", touched, touchErr)
        }

        if _, touchErr := storage.Touch(sessionStorageRuntime(), "read", bound.Of(time.Hour), -time.Second); nil == touchErr {
            t.Fatal("expected a negative interval refused")
        }
    })

    t.Run("admit refuses a lapsed id", func(t *testing.T) {
        storage, age := fresh(t)

        mustSaveSession(t, storage, "lapsing", bound.Of(time.Minute))
        age(time.Minute)

        if _, admitErr := storage.Admit(sessionStorageRuntime(), "lapsing", "account", sessioncontract.AdmitOptions{Limit: bound.Of(1)}); nil == admitErr || "the session admitted is not stored" != admitErr.Error() {
            t.Fatalf("expected a lapsed id refused, got %v", admitErr)
        }
    })

    t.Run("a lapsed entry no write removed holds no place", func(t *testing.T) {
        storage, age := fresh(t)

        mustSaveSession(t, storage, "lapsing", bound.Of(time.Minute))
        mustSaveSession(t, storage, "kept", bound.Of(time.Hour))
        mustSaveSession(t, storage, "newest", bound.Of(time.Hour))
        mustAdmitSession(t, storage, "lapsing", "account", bound.Of(3))
        mustAdmitSession(t, storage, "kept", "account", bound.Of(3))

        age(2 * time.Minute)

        if evicted := mustAdmitSession(t, storage, "newest", "account", bound.Of(2)); 0 != evicted {
            t.Fatalf("expected the lapsed entry to hold no place, got %v evicted", evicted)
        }
    })

    t.Run("keeps the order of admissions under a clock that does not move", func(t *testing.T) {
        storage, _ := fresh(t)

        for _, sessionId := range []string{"c-oldest", "b-middle", "a-newest"} {
            mustSaveSession(t, storage, sessionId, bound.Of(time.Hour))
        }

        mustAdmitSession(t, storage, "c-oldest", "account", bound.Of(2))
        mustAdmitSession(t, storage, "b-middle", "account", bound.Of(2))

        if evicted := mustAdmitSession(t, storage, "a-newest", "account", bound.Of(2)); 1 != evicted {
            t.Fatalf("expected the first admitted evicted, got %v", evicted)
        }

        requireSessionsHeld(t, storage, map[string]bool{"c-oldest": false})
    })

    t.Run("never evicts the id being admitted past a lowered limit", func(t *testing.T) {
        storage, _ := fresh(t)

        for _, sessionId := range []string{"first", "second", "third"} {
            mustSaveSession(t, storage, sessionId, bound.Of(time.Hour))
            mustAdmitSession(t, storage, sessionId, "account", bound.Of(3))
        }

        if evicted := mustAdmitSession(t, storage, "first", "account", bound.Of(2)); 1 != evicted {
            t.Fatalf("expected the oldest other than the admitted id evicted, got %v", evicted)
        }

        requireSessionsHeld(t, storage, map[string]bool{"second": false})

        requireSessionsHeld(t, storage, map[string]bool{"first": true, "second": false, "third": true})
    })

    t.Run("a delete under a done context leaves the entry", func(t *testing.T) {
        storage, _ := fresh(t)

        mustSaveSession(t, storage, sessionStorageTestId, bound.Of(time.Hour))

        if deleteErr := storage.Delete(cancelledSessionStorageRuntime(), sessionStorageTestId, sessioncontract.DeleteOptions{}); false == errors.Is(deleteErr, context.Canceled) {
            t.Fatalf("expected the context error, got %v", deleteErr)
        }

        requireSessionsHeld(t, storage, map[string]bool{sessionStorageTestId: true})
    })

    t.Run("shorten brings a later or unlimited expiry in and never lengthens or creates", func(t *testing.T) {
        storage, age := fresh(t)

        mustSaveSession(t, storage, "later", bound.Of(720*time.Hour))
        mustAdmitSession(t, storage, "later", "account", bound.Of(3))
        mustSaveSession(t, storage, "unlimited", bound.UnlimitedDuration())
        mustSaveSession(t, storage, "earlier", bound.Of(time.Hour))
        mustSaveSession(t, storage, "deleted", bound.Of(720*time.Hour))
        if deleteErr := storage.Delete(sessionStorageRuntime(), "deleted", sessioncontract.DeleteOptions{}); nil != deleteErr {
            t.Fatalf("unexpected delete error: %v", deleteErr)
        }

        for sessionId, expected := range map[string]bool{"later": true, "unlimited": true, "earlier": false, "deleted": false, "missing": false} {
            if shortened, shortenErr := storage.Shorten(sessionStorageRuntime(), sessionId, bound.Of(48*time.Hour)); nil != shortenErr || expected != shortened {
                t.Fatalf("expected %s shortened %t, got %t %v", sessionId, expected, shortened, shortenErr)
            }
        }

        if shortened, shortenErr := storage.Shorten(sessionStorageRuntime(), "later", bound.Of(48*time.Hour)); nil != shortenErr || true == shortened {
            t.Fatalf("expected a second shorten to the same end to write nothing, got %t %v", shortened, shortenErr)
        }

        requireSessionKeyExpiry(t, client, storage, "later", 47*time.Hour, 48*time.Hour, "the shortened key")
        requireIndexExpiry(t, client, storage, "account", 47*time.Hour, 48*time.Hour, "the index of the shortened key")

        if values, exists, loadErr := storage.Load(sessionStorageRuntime(), "later"); nil != loadErr || false == exists || "later" != values["id"] {
            t.Fatalf("expected the values left as stored, got %v %t %v", values, exists, loadErr)
        }

        age(time.Hour + time.Second)

        requireSessionsHeld(t, storage, map[string]bool{"later": true, "unlimited": true, "earlier": false, "deleted": false, "missing": false})

        age(47 * time.Hour)

        requireSessionsHeld(t, storage, map[string]bool{"later": false, "unlimited": false})
    })
}

func TestSessionStorage_TwoInstancesShareTheSessionAndTheSignOutFence(t *testing.T) {
    prefixClient := liveSessionClient(t)
    prefix := liveSessionPrefix(t, prefixClient)

    managerConfig := session.ManagerConfig{Ttl: bound.Of(time.Hour), MaxSessionsPerAccount: bound.Of(5)}
    instanceA := session.NewManager(liveSessionStorage(t, liveSessionClient(t), prefix), managerConfig)
    instanceB := session.NewManager(liveSessionStorage(t, liveSessionClient(t), prefix), managerConfig)

    signedIn, newErr := instanceA.NewSession(sessionStorageRuntime())
    if nil != newErr {
        t.Fatalf("unexpected new session error: %v", newErr)
    }

    signedIn.Set("user", "u1")

    if admitErr := instanceA.AdmitSession(sessionStorageRuntime(), signedIn, "main\x00u1"); nil != admitErr {
        t.Fatalf("unexpected admission error: %v", admitErr)
    }

    readOnB, readErr := instanceB.Session(sessionStorageRuntime(), signedIn.Id())
    if nil != readErr || nil == readOnB || "u1" != readOnB.Get("user") {
        t.Fatalf("expected instance B to read the session signed in on A, got %v %v", readOnB, readErr)
    }

    inFlightOnA, inFlightErr := instanceA.Session(sessionStorageRuntime(), signedIn.Id())
    if nil != inFlightErr || nil == inFlightOnA {
        t.Fatalf("expected instance A to load the session, got %v %v", inFlightOnA, inFlightErr)
    }

    if deleteErr := instanceB.DeleteSession(sessionStorageRuntime(), signedIn.Id()); nil != deleteErr {
        t.Fatalf("unexpected sign-out error: %v", deleteErr)
    }

    inFlightOnA.Set("cart", "written after the sign-out")

    saveErr := instanceA.SaveSession(sessionStorageRuntime(), inFlightOnA)
    if false == errors.Is(saveErr, session.ErrSessionDeleted) || true == errors.Is(saveErr, session.ErrSessionRotated) {
        t.Fatalf("expected the in-flight write of instance A refused as deleted, got %v", saveErr)
    }

    if afterSignOut, afterErr := instanceA.Session(sessionStorageRuntime(), signedIn.Id()); nil != afterErr || nil != afterSignOut {
        t.Fatalf("expected the session gone on instance A, got %v %v", afterSignOut, afterErr)
    }
}

func requireSessionKeyExpiry(t *testing.T, client redisclient.Client, storage *SessionStorage, sessionId string, minimum time.Duration, maximum time.Duration, step string) {
    t.Helper()

    remaining, pttlErr := client.Do(context.Background(), client.B().Pttl().Key(storage.sessionKey(sessionId)).Build()).AsInt64()
    if nil != pttlErr {
        t.Fatalf("%s: could not read the session expiry: %v", step, pttlErr)
    }

    if remaining < minimum.Milliseconds() || remaining > maximum.Milliseconds() {
        t.Fatalf("%s: expected the session expiry within [%s, %s], got %dms", step, minimum, maximum, remaining)
    }
}

func TestSessionStorage_ASessionsOwnTtlRulesTheKeyAndTheIndexAndALoweredMaximumShortensBoth(t *testing.T) {
    client := liveSessionClient(t)
    prefix := liveSessionPrefix(t, client)
    storage := liveSessionStorage(t, client, prefix)

    remembering := session.NewManager(storage, session.ManagerConfig{Ttl: bound.Of(time.Hour), SlidingExpiry: true, MaxSessionTtl: bound.Of(720 * time.Hour)})

    minted, _ := remembering.NewSession(sessionStorageRuntime())
    minted.Set("userId", "u-1")
    if setErr := remembering.SetSessionTtl(minted, bound.Of(720*time.Hour)); nil != setErr {
        t.Fatalf("unexpected set error: %v", setErr)
    }

    if admitErr := remembering.AdmitSession(sessionStorageRuntime(), minted, "account"); nil != admitErr {
        t.Fatalf("unexpected admit error: %v", admitErr)
    }

    requireSessionKeyExpiry(t, client, storage, minted.Id(), 719*time.Hour, 720*time.Hour, "the own ttl")
    requireIndexExpiry(t, client, storage, "account", 719*time.Hour, 720*time.Hour, "the own ttl")

    lowered := session.NewManager(storage, session.ManagerConfig{Ttl: bound.Of(time.Hour), SlidingExpiry: true, MaxSessionTtl: bound.Of(48 * time.Hour)})

    loaded, _ := lowered.Session(sessionStorageRuntime(), minted.Id())
    if nil == loaded {
        t.Fatal("expected the session alive under the lowered maximum")
    }

    if saveErr := lowered.SaveSession(sessionStorageRuntime(), loaded); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    requireSessionKeyExpiry(t, client, storage, minted.Id(), 47*time.Hour, 48*time.Hour, "the write-back under the lowered maximum")
    requireIndexExpiry(t, client, storage, "account", 47*time.Hour, 48*time.Hour, "the write-back under the lowered maximum")

    ageSessionKeys(t, client, prefix, time.Hour)

    touched, touchErr := lowered.TouchSession(sessionStorageRuntime(), mustLoadSession(t, lowered, minted.Id()))
    if nil != touchErr || false == touched {
        t.Fatalf("expected the touch an hour later to move the expiry, got %v, %v", touched, touchErr)
    }

    requireSessionKeyExpiry(t, client, storage, minted.Id(), 47*time.Hour, 48*time.Hour, "a touch under the lowered maximum")
    requireIndexExpiry(t, client, storage, "account", 47*time.Hour, 48*time.Hour, "a touch under the lowered maximum")

    ageSessionKeys(t, client, prefix, 48*time.Hour+time.Second)

    if gone, _ := lowered.Session(sessionStorageRuntime(), minted.Id()); nil != gone {
        t.Fatal("expected the session gone 48h after its last write under the lowered maximum")
    }
}

func TestSessionStorage_ALoweredMaximumNeverLengthensAnEntryNearItsEnd(t *testing.T) {
    client := liveSessionClient(t)
    prefix := liveSessionPrefix(t, client)
    storage := liveSessionStorage(t, client, prefix)

    remembering := session.NewManager(storage, session.ManagerConfig{Ttl: bound.Of(time.Hour), MaxSessionTtl: bound.Of(720 * time.Hour)})
    minted, _ := remembering.NewSession(sessionStorageRuntime())
    minted.Set("userId", "u-1")
    _ = remembering.SetSessionTtl(minted, bound.Of(720*time.Hour))
    if saveErr := remembering.SaveSession(sessionStorageRuntime(), minted); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    ageSessionKeys(t, client, prefix, 719*time.Hour)

    lowered := session.NewManager(storage, session.ManagerConfig{Ttl: bound.Of(time.Hour), MaxSessionTtl: bound.Of(48 * time.Hour)})
    if saveErr := lowered.SaveSession(sessionStorageRuntime(), mustLoadSession(t, lowered, minted.Id())); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    requireSessionKeyExpiry(t, client, storage, minted.Id(), 59*time.Minute, time.Hour, "the end the entry had")
}

func TestSessionStorage_ARequestThatLoadedAClampedSessionAndEndsLastBringsNothingBack(t *testing.T) {
    client := liveSessionClient(t)

    for _, sliding := range []bool{true, false} {
        for _, ending := range []string{"changed", "signed out", "rotated"} {
            prefix := liveSessionPrefix(t, client)
            storage := liveSessionStorage(t, client, prefix)

            remembering := session.NewManager(storage, session.ManagerConfig{Ttl: bound.Of(time.Hour), MaxSessionTtl: bound.Of(720 * time.Hour)})
            minted, _ := remembering.NewSession(sessionStorageRuntime())
            minted.Set("cart", "1")
            _ = remembering.SetSessionTtl(minted, bound.Of(720*time.Hour))
            if saveErr := remembering.SaveSession(sessionStorageRuntime(), minted); nil != saveErr {
                t.Fatalf("unexpected save error: %v", saveErr)
            }

            lowered := session.NewManager(storage, session.ManagerConfig{Ttl: bound.Of(time.Hour), SlidingExpiry: sliding, MaxSessionTtl: bound.Of(48 * time.Hour)})

            stream := mustLoadSession(t, lowered, minted.Id())

            ordinary := mustLoadSession(t, lowered, minted.Id())
            ordinary.Set("cart", "2")
            if saveErr := lowered.SaveSession(sessionStorageRuntime(), ordinary); nil != saveErr {
                t.Fatalf("unexpected save error: %v", saveErr)
            }

            switch ending {
            case "signed out":
                if deleteErr := lowered.DeleteSession(sessionStorageRuntime(), minted.Id()); nil != deleteErr {
                    t.Fatalf("unexpected delete error: %v", deleteErr)
                }
            case "rotated":
                if _, regenerateErr := lowered.RegenerateSession(sessionStorageRuntime(), mustLoadSession(t, lowered, minted.Id())); nil != regenerateErr {
                    t.Fatalf("unexpected regenerate error: %v", regenerateErr)
                }
            }

            ageSessionKeys(t, client, prefix, 6*time.Minute)

            if saveErr := lowered.SaveSession(sessionStorageRuntime(), stream); nil != saveErr {
                t.Fatalf("%s, sliding %v: unexpected save error at the stream's end: %v", ending, sliding, saveErr)
            }

            if _, touchErr := lowered.TouchSession(sessionStorageRuntime(), stream); nil != touchErr {
                t.Fatalf("%s, sliding %v: unexpected touch error at the stream's end: %v", ending, sliding, touchErr)
            }

            values, exists, _ := storage.Load(sessionStorageRuntime(), minted.Id())
            if "changed" == ending && (false == exists || "2" != values["cart"]) {
                t.Fatalf("sliding %v: expected the change kept, got %v", sliding, values)
            }

            if "changed" != ending && true == exists {
                t.Fatalf("%s, sliding %v: expected the old id gone, got %v", ending, sliding, values)
            }
        }
    }
}

func mustLoadSession(t *testing.T, manager *session.Manager, sessionId string) sessioncontract.Session {
    t.Helper()

    loaded, loadErr := manager.Session(sessionStorageRuntime(), sessionId)
    if nil != loadErr || nil == loaded {
        t.Fatalf("expected the session %s held, got %v", sessionId, loadErr)
    }

    return loaded
}

func TestSessionStorage_AWrongTypeThroughTheManagerIsNoOutage(t *testing.T) {
    client := liveSessionClient(t)
    storage := liveSessionStorage(t, client, liveSessionPrefix(t, client))

    if setErr := client.Do(context.Background(), client.B().Set().Key(storage.sessionKey(sessionStorageTestId)).Value("not a hash").Build()).Error(); nil != setErr {
        t.Fatalf("write a string under the session key: %v", setErr)
    }

    _, wrongTypeErr := session.NewManager(storage, session.ManagerConfig{}).Session(sessionStorageRuntime(), sessionStorageTestId)
    if nil == wrongTypeErr || true == exception.IsInfrastructureFailure(wrongTypeErr) {
        t.Fatalf("expected a WRONGTYPE reply handed on unmarked through the manager, got %v", wrongTypeErr)
    }

    connection, openErr := NewProvider("melody", ProviderConfig{
        Client: ClientConfig{LazyDial: true, DialTimeout: bound.Of(100 * time.Millisecond)},
        Retry:  RetryConfig{MaxAttempts: bound.Of(1)},
        Logger: &capturingLogger{},
    }).Open(openRuntime(t), ConnectionParameters{Address: "127.0.0.1:1"})
    if nil != openErr {
        t.Fatalf("expected the lazy open to answer, got %v", openErr)
    }

    defer connection.CloseWithContext(context.Background())

    _, unreachableErr := session.NewManager(NewSessionStorage(connection, SessionStorageConfig{}), session.ManagerConfig{}).Session(sessionStorageRuntime(), sessionStorageTestId)
    if false == exception.IsInfrastructureFailure(unreachableErr) {
        t.Fatalf("expected an unreachable store marked through the manager, got %v", unreachableErr)
    }
}

func TestSessionStorage_ALoweredMaximumCountsFromTheLastSave(t *testing.T) {
    client := liveSessionClient(t)
    prefix := liveSessionPrefix(t, client)
    storage := liveSessionStorage(t, client, prefix)
    frozenClock := clock.NewFrozenClock(time.Now())

    remembering := session.NewManager(storage, session.ManagerConfig{Ttl: bound.Of(time.Hour), Clock: frozenClock, MaxSessionTtl: bound.Of(720 * time.Hour)})

    minted, _ := remembering.NewSession(sessionStorageRuntime())
    minted.Set("userId", "u-1")
    if setErr := remembering.SetSessionTtl(minted, bound.Of(720*time.Hour)); nil != setErr {
        t.Fatalf("unexpected set error: %v", setErr)
    }

    if admitErr := remembering.AdmitSession(sessionStorageRuntime(), minted, "account"); nil != admitErr {
        t.Fatalf("unexpected admit error: %v", admitErr)
    }

    frozenClock.Advance(40 * time.Hour)
    ageSessionKeys(t, client, prefix, 40*time.Hour)

    lowered := session.NewManager(storage, session.ManagerConfig{Ttl: bound.Of(time.Hour), Clock: frozenClock, MaxSessionTtl: bound.Of(48 * time.Hour)})
    mustLoadSession(t, lowered, minted.Id())

    requireSessionKeyExpiry(t, client, storage, minted.Id(), 7*time.Hour+59*time.Minute, 8*time.Hour, "a read 40h after the last save under a 48h maximum")
    requireIndexExpiry(t, client, storage, "account", 7*time.Hour+59*time.Minute, 8*time.Hour, "a read 40h after the last save under a 48h maximum")
}

func TestSessionStorage_TheKeyAndTheAccountIndexEndAtTheAbsoluteLifetime(t *testing.T) {
    client := liveSessionClient(t)
    prefix := liveSessionPrefix(t, client)
    storage := liveSessionStorage(t, client, prefix)
    frozenClock := clock.NewFrozenClock(time.Now())

    manager := session.NewManager(storage, session.ManagerConfig{Ttl: bound.Of(24 * time.Hour), Clock: frozenClock, AbsoluteLifetime: bound.Of(8 * time.Hour)})

    minted, _ := manager.NewSession(sessionStorageRuntime())
    minted.Set("userId", "u-1")
    if admitErr := manager.AdmitSession(sessionStorageRuntime(), minted, "account"); nil != admitErr {
        t.Fatalf("unexpected admit error: %v", admitErr)
    }

    frozenClock.Advance(7 * time.Hour)
    ageSessionKeys(t, client, prefix, 7*time.Hour)

    loaded := mustLoadSession(t, manager, minted.Id())
    loaded.Set("cart", "1")
    if saveErr := manager.SaveSession(sessionStorageRuntime(), loaded); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    requireSessionKeyExpiry(t, client, storage, minted.Id(), 59*time.Minute, time.Hour, "a save 7h into an 8h lifetime")
    requireIndexExpiry(t, client, storage, "account", 59*time.Minute, time.Hour, "a save 7h into an 8h lifetime")
}

func TestSessionStorage_ACrashPendingEntryIsIndexedByAReadOnlyRequest(t *testing.T) {
    client := liveSessionClient(t)
    storage := liveSessionStorage(t, client, liveSessionPrefix(t, client))

    saveSessionPendingAdmission(t, storage, sessionStorageTestId, "account")

    indexKey := storage.accountKeyPrefix() + sessionKeyDigest("account")
    if members, cardErr := client.Do(context.Background(), client.B().Zcard().Key(indexKey).Build()).AsInt64(); nil != cardErr || 0 != members {
        t.Fatalf("expected the pending entry out of the index, got %d (%v)", members, cardErr)
    }

    manager := session.NewManager(storage, session.ManagerConfig{Ttl: bound.Of(time.Hour)})
    if _, touchErr := manager.TouchSession(sessionStorageRuntime(), mustLoadSession(t, manager, sessionStorageTestId)); nil != touchErr {
        t.Fatalf("unexpected touch error: %v", touchErr)
    }

    if members, cardErr := client.Do(context.Background(), client.B().Zcard().Key(indexKey).Build()).AsInt64(); nil != cardErr || 1 != members {
        t.Fatalf("expected the read to index the pending entry, got %d (%v)", members, cardErr)
    }
}

func TestSessionStorage_ADeletionKeepsARotationFence(t *testing.T) {
    prefixClient := liveSessionClient(t)
    prefix := liveSessionPrefix(t, prefixClient)
    first := liveSessionStorage(t, liveSessionClient(t), prefix)
    second := liveSessionStorage(t, liveSessionClient(t), prefix)

    mustSaveSession(t, first, "rotated", bound.Of(time.Hour))

    if deleteErr := second.Delete(sessionStorageRuntime(), "rotated", sessioncontract.DeleteOptions{Rotated: true, Retention: bound.Of(time.Minute)}); nil != deleteErr {
        t.Fatalf("unexpected delete error: %v", deleteErr)
    }

    if deleteErr := first.Delete(sessionStorageRuntime(), "rotated", sessioncontract.DeleteOptions{Retention: bound.Of(time.Minute)}); nil != deleteErr {
        t.Fatalf("unexpected delete error: %v", deleteErr)
    }

    rotatedErr := second.Save(sessionStorageRuntime(), "rotated", map[string]any{"a": 1}, bound.Of(time.Hour))
    if false == errors.Is(rotatedErr, session.ErrSessionRotated) || false == errors.Is(rotatedErr, session.ErrSessionDeleted) {
        t.Fatalf("expected the write-back still refused as rotated, got %v", rotatedErr)
    }
}

func TestSessionStorage_AStaleSavePastTheOldLifetimeKeepsTheRotationFenceForEveryInstance(t *testing.T) {
    client := liveSessionClient(t)
    prefix := liveSessionPrefix(t, client)
    storage := liveSessionStorage(t, client, prefix)

    instanceClock := clock.NewFrozenClock(time.Now())
    laggingClock := clock.NewFrozenClock(instanceClock.Now().Add(-10 * time.Minute))
    config := session.ManagerConfig{Ttl: bound.Of(24 * time.Hour), Clock: instanceClock, AbsoluteLifetime: bound.Of(8 * time.Hour)}
    first := session.NewManager(storage, config)
    reLoginInstance := session.NewManager(storage, config)
    config.Clock = laggingClock
    lagging := session.NewManager(storage, config)

    minted, _ := reLoginInstance.NewSession(sessionStorageRuntime())
    minted.Set("userId", "u-1")
    if admitErr := reLoginInstance.AdmitSession(sessionStorageRuntime(), minted, "account"); nil != admitErr {
        t.Fatalf("unexpected admit error: %v", admitErr)
    }

    instanceClock.Advance(7*time.Hour + 59*time.Minute)
    laggingClock.Advance(7*time.Hour + 59*time.Minute)
    ageSessionKeys(t, client, prefix, 7*time.Hour+59*time.Minute)

    firstCopy := mustLoadSession(t, first, minted.Id())
    laggingCopy := mustLoadSession(t, lagging, minted.Id())

    rotated, regenerateErr := reLoginInstance.RegenerateSession(sessionStorageRuntime(), mustLoadSession(t, reLoginInstance, minted.Id()))
    if nil != regenerateErr {
        t.Fatalf("unexpected regenerate error: %v", regenerateErr)
    }

    if admitErr := reLoginInstance.AdmitSession(sessionStorageRuntime(), rotated, "account"); nil != admitErr {
        t.Fatalf("unexpected admit error: %v", admitErr)
    }

    instanceClock.Advance(2 * time.Minute)
    laggingClock.Advance(2 * time.Minute)

    firstCopy.Set("cart", "1")
    if saveErr := first.SaveSession(sessionStorageRuntime(), firstCopy); false == errors.Is(saveErr, session.ErrSessionAbsoluteLifetimeReached) {
        t.Fatalf("expected the stale copy refused at the absolute lifetime, got %v", saveErr)
    }

    laggingCopy.Set("cart", "1")
    if saveErr := lagging.SaveSession(sessionStorageRuntime(), laggingCopy); false == errors.Is(saveErr, session.ErrSessionRotated) {
        t.Fatalf("expected the store's fence still answering rotated, got %v", saveErr)
    }

    mustLoadSession(t, reLoginInstance, rotated.Id())
}

func TestSessionStorage_ATouchNeverUndoesTheShortenOfALoweredMaximum(t *testing.T) {
    client := liveSessionClient(t)
    prefix := liveSessionPrefix(t, client)
    storage := liveSessionStorage(t, client, prefix)
    frozenClock := clock.NewFrozenClock(time.Now())

    remembering := session.NewManager(storage, session.ManagerConfig{Ttl: bound.Of(time.Hour), Clock: frozenClock, MaxSessionTtl: bound.Of(720 * time.Hour)})
    minted, _ := remembering.NewSession(sessionStorageRuntime())
    minted.Set("userId", "u-1")
    _ = remembering.SetSessionTtl(minted, bound.Of(720*time.Hour))
    if saveErr := remembering.SaveSession(sessionStorageRuntime(), minted); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    frozenClock.Advance(40 * time.Hour)
    ageSessionKeys(t, client, prefix, 40*time.Hour)

    lowered := session.NewManager(storage, session.ManagerConfig{Ttl: bound.Of(time.Hour), Clock: frozenClock, SlidingExpiry: true, MaxSessionTtl: bound.Of(48 * time.Hour)})
    loaded := mustLoadSession(t, lowered, minted.Id())
    if _, touchErr := lowered.TouchSession(sessionStorageRuntime(), loaded); nil != touchErr {
        t.Fatalf("unexpected touch error: %v", touchErr)
    }

    requireSessionKeyExpiry(t, client, storage, minted.Id(), 7*time.Hour+59*time.Minute, 8*time.Hour, "a touch after the shorten")
}
