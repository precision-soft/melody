package rueidis

import (
    "bytes"
    "context"
    "crypto/rand"
    "crypto/tls"
    "encoding/hex"
    "errors"
    "fmt"
    "math"
    "net"
    "os"
    "slices"
    "strconv"
    "strings"
    "sync"
    "sync/atomic"
    "testing"
    "time"

    redisclient "github.com/redis/rueidis"

    applicationcontract "github.com/precision-soft/melody/v4/application/contract"
    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/clock"
    melodyconfig "github.com/precision-soft/melody/v4/config"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
    "github.com/precision-soft/melody/v4/session"
    sessioncontract "github.com/precision-soft/melody/v4/session/contract"
    "github.com/precision-soft/melody/v4/session/storagetest"

    "github.com/precision-soft/melody/integrations/rueidis/v4/internal/redisglob"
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
    return NewSessionStorage(NewConnection(fakeClient{}, "melody", ConnectionConfig{}), config)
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

    keys, keysErr := client.Do(context.Background(), client.B().Keys().Pattern(redisglob.Escape(prefix)+"*").Build()).AsStrSlice()
    if nil != keysErr {
        t.Fatalf("could not list the keys: %v", keysErr)
    }

    return keys
}

func liveSessionStorage(t *testing.T, client redisclient.Client, prefix string) *SessionStorage {
    t.Helper()

    return NewSessionStorage(NewConnection(client, "melody", ConnectionConfig{}), SessionStorageConfig{KeyPrefix: prefix})
}

/* one script, so every key ages from the same frozen instant */
var ageSessionKeysScript = redisclient.NewLuaScript(`
for _, key in ipairs(KEYS) do
    if key == ARGV[2] then
        local entries = redis.call("zrange", key, 0, -1, "WITHSCORES")
        for index = 1, #entries, 2 do
            if entries[index + 1] ~= "inf" then
                redis.call("zadd", key, tonumber(entries[index + 1]) - tonumber(ARGV[1]), entries[index])
            end
        end
    end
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

    if ageErr := ageSessionKeysScript.Exec(context.Background(), client, keys, []string{fmt.Sprint(elapsed.Milliseconds()), prefix + sessionStorageLiveSegment}).Error(); nil != ageErr {
        t.Fatalf("could not age the keys: %v", ageErr)
    }
}

func mustSaveSession(t *testing.T, storage sessioncontract.Storage, sessionId string, ttl bound.Duration) {
    t.Helper()

    if saveErr := storage.Save(sessionStorageRuntime(), sessionId, map[string]any{"id": sessionId}, ttl, sessioncontract.SaveOptions{}); nil != saveErr {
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
        loadResult, loadErr := storage.Load(sessionStorageRuntime(), sessionId, sessioncontract.LoadOptions{})
        exists := loadResult.Found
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

    _, loadErr := storage.Load(cancelled, sessionStorageTestId, sessioncontract.LoadOptions{})
    saveErr := storage.Save(cancelled, sessionStorageTestId, map[string]any{"a": 1}, bound.Of(time.Hour), sessioncontract.SaveOptions{})
    deleteErr := storage.Delete(cancelled, sessionStorageTestId, sessioncontract.DeleteOptions{})
    _, touchErr := storage.Touch(cancelled, sessionStorageTestId, bound.Of(time.Hour), sessioncontract.TouchOptions{Interval: bound.Of(time.Minute)})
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
        if _, loadErr := storage.Load(refused, "", sessioncontract.LoadOptions{}); nil == loadErr {
            t.Fatal("expected an absent runtime refused first")
        }
    }

    requireSessionError(t, storage.Save(cancelled, "", map[string]any{}, bound.Duration{}, sessioncontract.SaveOptions{}), "session id is required in save session")
    requireSessionError(t, storage.Save(cancelled, sessionStorageTestId, map[string]any{}, bound.Duration{}, sessioncontract.SaveOptions{}), "the session ttl is required")
    requireSessionError(t, storage.Delete(cancelled, "", sessioncontract.DeleteOptions{}), "session id is required in delete session")

    if _, admitErr := storage.Admit(cancelled, sessionStorageTestId, "", sessioncontract.AdmitOptions{Limit: bound.Of(1)}); nil == admitErr || true == errors.Is(admitErr, context.Canceled) {
        t.Fatalf("expected an empty account refused before the context, got %v", admitErr)
    }

    if _, touchErr := storage.Touch(cancelled, sessionStorageTestId, bound.Of(time.Hour), sessioncontract.TouchOptions{Interval: bound.Of(-time.Second)}); nil == touchErr || true == errors.Is(touchErr, context.Canceled) {
        t.Fatalf("expected a negative interval refused before the context, got %v", touchErr)
    }

    if deleteErr := storage.Delete(cancelled, sessionStorageTestId, sessioncontract.DeleteOptions{Retention: bound.UnlimitedDuration()}); nil == deleteErr || true == errors.Is(deleteErr, context.Canceled) {
        t.Fatalf("expected an unlimited retention refused before the context, got %v", deleteErr)
    }

    if closeErr := storage.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    requireSessionError(t, storage.Save(cancelled, "", map[string]any{}, bound.Duration{}, sessioncontract.SaveOptions{}), "session storage is closed")
}

func requireSessionError(t *testing.T, err error, expected string) {
    t.Helper()

    if nil == err || expected != err.Error() {
        t.Fatalf("expected %q, got %v", expected, err)
    }
}

func TestSessionStorage_AValuePastMaxValueBytesIsRefusedNamingTheField(t *testing.T) {
    storage := offlineSessionStorage(SessionStorageConfig{MaxValueBytes: bound.Of(1024)})

    saveErr := storage.Save(sessionStorageRuntime(), sessionStorageTestId, map[string]any{"blob": strings.Repeat("x", 1024)}, bound.Of(time.Hour), sessioncontract.SaveOptions{})
    expectErrorNamingField(t, saveErr, "SessionStorageConfig.MaxValueBytes")

    if false == exception.ChainIs(saveErr, session.ErrSessionValueTooLarge) {
        t.Fatalf("expected the refusal to carry session.ErrSessionValueTooLarge, got %v", saveErr)
    }
}

func TestSessionStorage_TouchHasNothingToMoveUnderAnUnlimitedTtlWithoutARoundTrip(t *testing.T) {
    touched, touchErr := offlineSessionStorage(SessionStorageConfig{}).Touch(sessionStorageRuntime(), sessionStorageTestId, bound.UnlimitedDuration(), sessioncontract.TouchOptions{})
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

    storage := NewSessionStorage(NewConnection(closedClient, "melody", ConnectionConfig{}), SessionStorageConfig{})

    _, loadErr := storage.Load(sessionStorageRuntime(), sessionStorageTestId, sessioncontract.LoadOptions{})
    saveErr := storage.Save(sessionStorageRuntime(), sessionStorageTestId, map[string]any{"a": 1}, bound.Of(time.Hour), sessioncontract.SaveOptions{})
    deleteErr := storage.Delete(sessionStorageRuntime(), sessionStorageTestId, sessioncontract.DeleteOptions{})
    _, touchErr := storage.Touch(sessionStorageRuntime(), sessionStorageTestId, bound.Of(time.Hour), sessioncontract.TouchOptions{Interval: bound.Of(time.Minute)})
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

    _, wrongTypeErr := storage.Load(sessionStorageRuntime(), sessionStorageTestId, sessioncontract.LoadOptions{})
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

    _, unreachableErr := NewSessionStorage(connection, SessionStorageConfig{}).Load(sessionStorageRuntime(), sessionStorageTestId, sessioncontract.LoadOptions{})
    if false == exception.IsInfrastructureFailure(unreachableErr) {
        t.Fatalf("expected an unreachable store marked, got %v", unreachableErr)
    }
}

func TestSessionStorage_ACallPastItsCallTimeoutNamesTheField(t *testing.T) {
    client, shared := dialGated(t)
    storage := NewSessionStorage(NewConnection(client, "melody", ConnectionConfig{}), SessionStorageConfig{KeyPrefix: liveSessionPrefix(t, liveSessionClient(t)), CallTimeout: bound.Of(50 * time.Millisecond)})

    shared.Wedge()

    _, loadErr := storage.Load(sessionStorageRuntime(), sessionStorageTestId, sessioncontract.LoadOptions{})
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

    if saveErr := storage.Save(sessionStorageRuntime(), "read", map[string]any{"user": "u1", "count": 3}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    loadResult, loadErr := storage.Load(sessionStorageRuntime(), "read", sessioncontract.LoadOptions{})
    exists := loadResult.Found
    values := loadResult.Values
    if nil != loadErr || false == exists || "u1" != values["user"] || float64(3) != values["count"] {
        t.Fatalf("expected the saved values, got %v %t %v", values, exists, loadErr)
    }

    if loadResult, missingErr := storage.Load(sessionStorageRuntime(), "missing", sessioncontract.LoadOptions{}); true == loadResult.Found || nil != missingErr {
        t.Fatalf("expected a missing id answered absent, got %t %v", loadResult.Found, missingErr)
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
        "unmarked":                    `{"values":{"id":"broken"}}`,
        "not json":                    `not json`,
        "marked without values":       `{"_melody":4}`,
        "a marker that is no integer": `{"_melody":"five","values":{}}`,
        "a marker below the current":  `{"_melody":3,"values":{}}`,
    } {
        t.Run(name, func(t *testing.T) {
            client := liveSessionClient(t)
            logger := &capturingLogger{}
            storage := NewSessionStorage(NewConnection(client, "melody", ConnectionConfig{}), SessionStorageConfig{KeyPrefix: liveSessionPrefix(t, client), Logger: logger})

            mustSaveSession(t, storage, "broken", bound.Of(time.Hour))
            mustAdmitSession(t, storage, "broken", "account", bound.Of(2))

            client.Do(context.Background(), client.B().Hset().Key(storage.sessionKey("broken")).FieldValue().FieldValue(sessionStorageFieldValues, stored).Build())

            for range 2 {
                loadResult, loadErr := storage.Load(sessionStorageRuntime(), "broken", sessioncontract.LoadOptions{})
                exists := loadResult.Found
                values := loadResult.Values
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
    storage := NewSessionStorage(NewConnection(client, "melody", ConnectionConfig{}), SessionStorageConfig{KeyPrefix: liveSessionPrefix(t, client), Logger: logger})

    mustSaveSession(t, storage, "later", bound.Of(time.Hour))
    mustAdmitSession(t, storage, "later", "account", bound.Of(2))

    stored := `{"_melody":5,"values":{"id":"later"}}`
    client.Do(context.Background(), client.B().Hset().Key(storage.sessionKey("later")).FieldValue().FieldValue(sessionStorageFieldValues, stored).Build())

    for range 2 {
        loadResult, loadErr := storage.Load(sessionStorageRuntime(), "later", sessioncontract.LoadOptions{})
        exists := loadResult.Found
        values := loadResult.Values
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
    storage := NewSessionStorage(NewConnection(client, "melody", ConnectionConfig{}), SessionStorageConfig{KeyPrefix: liveSessionPrefix(t, client), Logger: logger})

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
        if saveErr := storage.Save(sessionStorageRuntime(), sessionId, map[string]any{session.SessionKeyAccount: "account", session.SessionKeyAdmissionPending: true}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
            t.Fatalf("unexpected save error: %v", saveErr)
        }

        if _, admitErr := storage.Admit(sessionStorageRuntime(), sessionId, "account", sessioncontract.AdmitOptions{Limit: bound.Of(2), Retention: bound.Of(time.Minute)}); nil != admitErr {
            t.Fatalf("unexpected admit error: %v", admitErr)
        }
    }

    if saveErr := storage.Save(sessionStorageRuntime(), sessionIds[1], map[string]any{session.SessionKeyAccount: "account"}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    if _, touchErr := storage.Touch(sessionStorageRuntime(), sessionIds[1], bound.Of(2*time.Hour), sessioncontract.TouchOptions{Interval: bound.Of(time.Second)}); nil != touchErr {
        t.Fatalf("unexpected touch error: %v", touchErr)
    }

    if _, loadErr := storage.Load(sessionStorageRuntime(), sessionIds[1], sessioncontract.LoadOptions{}); nil != loadErr {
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
    if 5 != len(keys) {
        t.Fatalf("expected an entry, an index, two fences and the live set, got %v", keys)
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
    if 4 != len(keys) {
        t.Fatalf("expected an entry, an index, a tombstone and the live set, got %v", keys)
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

    deletedErr := first.Save(sessionStorageRuntime(), "deleted", map[string]any{"a": 1}, bound.Of(time.Hour), sessioncontract.SaveOptions{})
    if false == errors.Is(deletedErr, session.ErrSessionDeleted) || true == errors.Is(deletedErr, session.ErrSessionRotated) || true == exception.IsInfrastructureFailure(deletedErr) {
        t.Fatalf("expected the write-back refused as deleted, got %v", deletedErr)
    }

    rotatedErr := first.Save(sessionStorageRuntime(), "rotated", map[string]any{"a": 1}, bound.Of(time.Hour), sessioncontract.SaveOptions{})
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

    if saveErr := storage.Save(sessionStorageRuntime(), "fenced", map[string]any{"a": 1}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); false == errors.Is(saveErr, session.ErrSessionDeleted) {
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

    saveErr := holding.Save(sessionStorageRuntime(), "oldest", map[string]any{"a": 1}, bound.Of(time.Hour), sessioncontract.SaveOptions{})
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
        loadResult, loadErr := storages[0].Load(sessionStorageRuntime(), fmt.Sprintf("session-%02d", index), sessioncontract.LoadOptions{})
        exists := loadResult.Found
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

func landSaveAfterTheRead(t *testing.T, storage *SessionStorage, sessionId string, data map[string]any, ttl bound.Duration) {
    t.Helper()

    previous := sessionValuesReadObserved
    t.Cleanup(func() {
        sessionValuesReadObserved = previous
    })

    sessionValuesReadObserved = func() {
        sessionValuesReadObserved = previous

        if saveErr := storage.Save(sessionStorageRuntime(), sessionId, data, ttl, sessioncontract.SaveOptions{}); nil != saveErr {
            t.Errorf("the save landing after the read: %v", saveErr)
        }
    }
}

func requireStoredMarker(t *testing.T, storage *SessionStorage, sessionId string, expected string, step string) map[string]any {
    t.Helper()

    loadResult, loadErr := storage.Load(sessionStorageRuntime(), sessionId, sessioncontract.LoadOptions{})
    found := loadResult.Found
    loaded := loadResult.Values
    if nil != loadErr || false == found {
        t.Fatalf("%s: expected the entry kept, got %v, %v", step, found, loadErr)
    }

    if expected != loaded["marker"] {
        t.Fatalf("%s: expected the values of the save that landed after the read kept, got %v", step, loaded)
    }

    return loaded
}

func TestSessionStorage_AShortenOverAStaleReadKeepsTheValuesOfTheSaveThatLandedAndStillMovesTheExpiry(t *testing.T) {
    client := liveSessionClient(t)
    storage := liveSessionStorage(t, client, liveSessionPrefix(t, client))

    if saveErr := storage.Save(sessionStorageRuntime(), "stale-shorten", map[string]any{"marker": "first"}, bound.Of(2*time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("save: %v", saveErr)
    }

    landSaveAfterTheRead(t, storage, "stale-shorten", map[string]any{"marker": "second"}, bound.Of(2*time.Hour))

    if _, shortenErr := storage.Shorten(sessionStorageRuntime(), "stale-shorten", bound.Of(time.Hour), sessioncontract.ShortenOptions{RecordedTtl: bound.Of(time.Hour)}); nil != shortenErr {
        t.Fatalf("shorten: %v", shortenErr)
    }

    loaded := requireStoredMarker(t, storage, "stale-shorten", "second", "shorten")
    if _, recorded := loaded[session.SessionKeyTtl]; true == recorded {
        t.Fatalf("expected the ttl the shorten computed over the stale read never written, got %v", loaded)
    }

    requireSessionKeyExpiry(t, client, storage, "stale-shorten", 59*time.Minute, time.Hour, "the shorten over a stale read")
}

func TestSessionStorage_ATouchWhoseRecordedValuesPassMaxValueBytesStillRecordsThemAsTheFileStorageDoes(t *testing.T) {
    client := liveSessionClient(t)
    prefix := liveSessionPrefix(t, client)
    storage := NewSessionStorage(NewConnection(client, "melody", ConnectionConfig{}), SessionStorageConfig{KeyPrefix: prefix, MaxValueBytes: bound.Of(1024)})

    writtenAt := time.Date(2026, time.March, 1, 12, 40, 0, 0, time.UTC)
    values := map[string]any{"marker": "at-cap"}
    for padding := 0; padding < 1024; padding++ {
        values["padding"] = strings.Repeat("x", padding)
        encoded, _ := session.EncodeValues(values)
        touchedValues, _ := session.TouchedValues(values, bound.Of(time.Hour), sessioncontract.TouchOptions{WrittenAt: writtenAt})
        touchedEncoded, _ := session.EncodeValues(touchedValues)
        if 1024 >= len(encoded) && 1024 < len(touchedEncoded) {
            break
        }
    }

    if saveErr := storage.Save(sessionStorageRuntime(), "touch-at-cap", values, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("save: %v", saveErr)
    }

    ageSessionKeys(t, client, prefix, 40*time.Minute)

    touched, touchErr := storage.Touch(sessionStorageRuntime(), "touch-at-cap", bound.Of(time.Hour), sessioncontract.TouchOptions{WrittenAt: writtenAt, Interval: bound.Of(10 * time.Minute)})
    if nil != touchErr || false == touched {
        t.Fatalf("expected the touch written, got %t %v", touched, touchErr)
    }

    loaded := requireStoredMarker(t, storage, "touch-at-cap", "at-cap", "touch")
    if _, recorded := loaded[session.SessionKeyWrittenAt]; false == recorded {
        t.Fatalf("expected the moved expiry recorded at %s, got %v", session.SessionKeyWrittenAt, loaded)
    }

    requireSessionKeyExpiry(t, client, storage, "touch-at-cap", 59*time.Minute, time.Hour, "the touch at the value bound")
}

func TestSessionStorage_ATouchOverAStaleReadKeepsTheValuesOfTheSaveThatLandedAndWritesNothing(t *testing.T) {
    client := liveSessionClient(t)
    prefix := liveSessionPrefix(t, client)
    storage := liveSessionStorage(t, client, prefix)

    if saveErr := storage.Save(sessionStorageRuntime(), "stale-touch", map[string]any{"marker": "first"}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("save: %v", saveErr)
    }

    ageSessionKeys(t, client, prefix, 40*time.Minute)
    landSaveAfterTheRead(t, storage, "stale-touch", map[string]any{"marker": "second"}, bound.Of(30*time.Minute))

    touched, touchErr := storage.Touch(sessionStorageRuntime(), "stale-touch", bound.Of(time.Hour), sessioncontract.TouchOptions{WrittenAt: time.Date(2026, time.March, 1, 12, 40, 0, 0, time.UTC), Interval: bound.Of(10 * time.Minute)})
    if nil != touchErr || true == touched {
        t.Fatalf("expected the touch over a stale read to write nothing, got %t %v", touched, touchErr)
    }

    loaded := requireStoredMarker(t, storage, "stale-touch", "second", "touch")
    if _, recorded := loaded[session.SessionKeyWrittenAt]; true == recorded {
        t.Fatalf("expected the instant the touch computed over the stale read never written, got %v", loaded)
    }

    requireSessionKeyExpiry(t, client, storage, "stale-touch", 29*time.Minute, 30*time.Minute, "the touch over a stale read")
}

func TestSessionStorage_AnAdmitOverAStaleReadKeepsTheValuesOfTheSaveThatLandedAndStillMovesTheAccount(t *testing.T) {
    client := liveSessionClient(t)
    storage := liveSessionStorage(t, client, liveSessionPrefix(t, client))

    if saveErr := storage.Save(sessionStorageRuntime(), "stale-admit", map[string]any{"marker": "first", session.SessionKeyAdmissionPending: true}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("save: %v", saveErr)
    }

    landSaveAfterTheRead(t, storage, "stale-admit", map[string]any{"marker": "second", session.SessionKeyAdmissionPending: true}, bound.Of(time.Hour))

    mustAdmitSession(t, storage, "stale-admit", "stale-account", bound.Of(1))

    loaded := requireStoredMarker(t, storage, "stale-admit", "second", "admit")
    if _, pending := loaded[session.SessionKeyAdmissionPending]; false == pending {
        t.Fatalf("expected the admission computed over the stale read never written, got %v", loaded)
    }

    account, accountErr := client.Do(context.Background(), client.B().Hget().Key(storage.sessionKey("stale-admit")).Field("account").Build()).ToString()
    if nil != accountErr || sessionKeyDigest("stale-account") != account {
        t.Fatalf("expected the entry admitted under its account, got %q, %v", account, accountErr)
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

        if touched, touchErr := storage.Touch(sessionStorageRuntime(), "read", bound.Of(time.Hour), sessioncontract.TouchOptions{Interval: bound.Of(time.Minute)}); nil != touchErr || false == touched {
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

func TestSessionStorage_Admit_AnUnlimitedCapDropsTheGoneMembersAmongTheIndexsOldest(t *testing.T) {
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

    if held := members(); 2 != len(held) || true == slices.Contains(held, sessionKeyDigest("lapsing")) || false == slices.Contains(held, sessionKeyDigest("kept")) || false == slices.Contains(held, sessionKeyDigest("newest")) {
        t.Fatalf("expected an unlimited admission to drop the lapsed member and keep the live ones, got %v", held)
    }

    for index := 0; index < 3; index++ {
        sessionId := "repeated-" + strconv.Itoa(index)
        mustSaveSession(t, storage, sessionId, bound.Of(time.Minute))
        mustAdmitSession(t, storage, sessionId, "account", bound.UnlimitedCount())
    }

    ageSessionKeys(t, client, prefix, 2*time.Minute)

    mustSaveSession(t, storage, "last", bound.Of(time.Hour))
    mustAdmitSession(t, storage, "last", "account", bound.UnlimitedCount())

    if held := members(); 3 != len(held) {
        t.Fatalf("expected repeated sign-ins to leave an index the size of the live sessions, got %v", held)
    }
}

func TestSessionStorage_Admit_ScoresPastTheNewestMemberWhenTheServerClockIsBehindIt(t *testing.T) {
    client := liveSessionClient(t)
    storage := liveSessionStorage(t, client, liveSessionPrefix(t, client))

    mustSaveSession(t, storage, "ahead", bound.Of(time.Hour))
    mustSaveSession(t, storage, "behind", bound.Of(time.Hour))
    mustAdmitSession(t, storage, "ahead", "account", bound.Of(2))

    indexKey := storage.accountKeyPrefix() + sessionKeyDigest("account")
    farAhead := float64(time.Now().Add(24 * time.Hour).UnixMicro())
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

    if saveErr := storage.Save(sessionStorageRuntime(), "first", map[string]any{session.SessionKeyAccount: "account"}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    requireIndexExpiry(t, client, storage, "account", 59*time.Minute, time.Hour, "the entry saved again")

    if saveErr := storage.Save(sessionStorageRuntime(), "first", map[string]any{session.SessionKeyAccount: "account"}, bound.Of(2*time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }
    requireIndexExpiry(t, client, storage, "account", 119*time.Minute, 2*time.Hour, "the re-indexed entry saved longer")

    mustSaveSession(t, storage, "second", bound.Of(time.Hour))

    if evicted := mustAdmitSession(t, storage, "second", "account", bound.Of(1)); 1 != evicted {
        t.Fatalf("expected the entry saved again after its lapse counted under its account, got %d evicted", evicted)
    }

    requireSessionsHeld(t, storage, map[string]bool{"first": false, "second": true})
}

type clusterModeClient struct {
    redisclient.Client
}

func (instance clusterModeClient) Mode() redisclient.ClientMode {
    return redisclient.ClientModeCluster
}

func TestSessionStorage_ACustomPrefixWithoutAHashTagIsRefusedOnACluster(t *testing.T) {
    storage := NewSessionStorage(NewConnection(clusterModeClient{}, "melody", ConnectionConfig{}), SessionStorageConfig{KeyPrefix: "app:session:"})

    _, loadErr := storage.Load(sessionStorageRuntime(), sessionStorageTestId, sessioncontract.LoadOptions{})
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

    if saveErr := storage.Save(sessionStorageRuntime(), sessionId, map[string]any{session.SessionKeyAccount: account, session.SessionKeyAdmissionPending: true}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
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

    if saveErr := storage.Save(sessionStorageRuntime(), "returning", map[string]any{session.SessionKeyAccount: "first"}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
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

    if saveErr := storage.Save(sessionStorageRuntime(), "moved", map[string]any{session.SessionKeyAccount: "second"}, bound.Of(2*time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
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

func TestSessionStorage_PassesTheStorageConformanceTable(t *testing.T) {
    client := liveSessionClient(t)

    storagetest.Run(
        t,
        func(t *testing.T, options storagetest.FactoryOptions) storagetest.Harness {
            prefix := liveSessionPrefix(t, client)
            storage := NewSessionStorage(NewConnection(client, "melody", ConnectionConfig{}), SessionStorageConfig{KeyPrefix: prefix, MaxSessions: options.MaxSessions, MaxValueBytes: options.MaxValueBytes})
            t.Cleanup(func() { _ = storage.CloseWithContext(context.Background()) })

            return storagetest.Harness{
                Storage: storage,
                Advance: func(elapsed time.Duration) { ageSessionKeys(t, client, prefix, elapsed) },
            }
        },
        storagetest.Config{EvictedIdsUnnamed: true, WritesFenced: true},
    )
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

func TestSessionStorage_ARotationIsRefusedForASessionAnotherInstanceEnded(t *testing.T) {
    prefixClient := liveSessionClient(t)
    prefix := liveSessionPrefix(t, prefixClient)

    managerConfig := session.ManagerConfig{Ttl: bound.Of(time.Hour)}
    instanceA := session.NewManager(liveSessionStorage(t, liveSessionClient(t), prefix), managerConfig)
    instanceB := session.NewManager(liveSessionStorage(t, liveSessionClient(t), prefix), managerConfig)

    for _, rotatedOnA := range []bool{false, true} {
        signedIn, newErr := instanceA.NewSession(sessionStorageRuntime())
        if nil != newErr {
            t.Fatalf("unexpected new session error: %v", newErr)
        }

        signedIn.Set("user", "u1")
        if saveErr := instanceA.SaveSession(sessionStorageRuntime(), signedIn); nil != saveErr {
            t.Fatalf("unexpected save error: %v", saveErr)
        }

        inFlightOnB, readErr := instanceB.Session(sessionStorageRuntime(), signedIn.Id())
        if nil != readErr || nil == inFlightOnB {
            t.Fatalf("expected instance B to load the session, got %v %v", inFlightOnB, readErr)
        }

        if true == rotatedOnA {
            if _, rotateErr := instanceA.RegenerateSession(sessionStorageRuntime(), signedIn); nil != rotateErr {
                t.Fatalf("unexpected rotation error: %v", rotateErr)
            }
        } else if deleteErr := instanceA.DeleteSession(sessionStorageRuntime(), signedIn.Id()); nil != deleteErr {
            t.Fatalf("unexpected sign-out error: %v", deleteErr)
        }

        rotated, rotateErr := instanceB.RegenerateSession(sessionStorageRuntime(), inFlightOnB)
        if nil != rotated || false == errors.Is(rotateErr, session.ErrSessionDeleted) || rotatedOnA != errors.Is(rotateErr, session.ErrSessionRotated) {
            t.Fatalf("rotated on A %v: expected the rotation on B refused with the cause of A, got %v %v", rotatedOnA, rotated, rotateErr)
        }

        inFlightOnB.Set("cart", "written after the refusal")

        saveErr := instanceB.SaveSession(sessionStorageRuntime(), inFlightOnB)
        if false == errors.Is(saveErr, session.ErrSessionDeleted) || rotatedOnA != errors.Is(saveErr, session.ErrSessionRotated) {
            t.Fatalf("rotated on A %v: expected the write on B refused with the cause of A, got %v", rotatedOnA, saveErr)
        }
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

            loadResult, _ := storage.Load(sessionStorageRuntime(), minted.Id(), sessioncontract.LoadOptions{})
            exists := loadResult.Found
            values := loadResult.Values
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

    rotatedErr := second.Save(sessionStorageRuntime(), "rotated", map[string]any{"a": 1}, bound.Of(time.Hour), sessioncontract.SaveOptions{})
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

func cappedSessionStorage(t *testing.T, client redisclient.Client, prefix string, maxSessions bound.Count) *SessionStorage {
    t.Helper()

    return NewSessionStorage(NewConnection(client, "melody", ConnectionConfig{}), SessionStorageConfig{KeyPrefix: prefix, MaxSessions: maxSessions})
}

func liveSetCount(t *testing.T, client redisclient.Client, prefix string) int64 {
    t.Helper()

    count, countErr := client.Do(context.Background(), client.B().Zcard().Key(prefix+sessionStorageLiveSegment).Build()).AsInt64()
    if nil != countErr {
        t.Fatalf("could not count the live set: %v", countErr)
    }

    return count
}

func requireStorageFull(t *testing.T, storage sessioncontract.Storage, sessionId string) {
    t.Helper()

    saveErr := storage.Save(sessionStorageRuntime(), sessionId, map[string]any{"id": sessionId}, bound.Of(time.Hour), sessioncontract.SaveOptions{})
    if false == exception.ChainIs(saveErr, session.ErrStorageFull) || false == exception.IsInfrastructureFailure(saveErr) {
        t.Fatalf("expected %s refused with session.ErrStorageFull marked, got %v", sessionId, saveErr)
    }

    if "SessionStorageConfig.MaxSessions" != exception.LogContext(saveErr, exception.LogContextOptions{})["field"] {
        t.Fatalf("expected the refusal to name SessionStorageConfig.MaxSessions, got %v", exception.LogContext(saveErr, exception.LogContextOptions{}))
    }
}

func deleteSessionKey(t *testing.T, client redisclient.Client, prefix string, sessionId string) {
    t.Helper()

    if deleteErr := client.Do(context.Background(), client.B().Del().Key(prefix+sessionKeyDigest(sessionId)).Build()).Error(); nil != deleteErr {
        t.Fatalf("could not delete the key of %s: %v", sessionId, deleteErr)
    }
}

func TestSessionStorage_AtMaxSessionsTwoInstancesNeverHoldOneMoreThanTheCap(t *testing.T) {
    prefixClient := liveSessionClient(t)
    prefix := liveSessionPrefix(t, prefixClient)

    instances := []*SessionStorage{
        cappedSessionStorage(t, liveSessionClient(t), prefix, bound.Of(50)),
        cappedSessionStorage(t, liveSessionClient(t), prefix, bound.Of(50)),
    }

    var stored atomic.Int64
    var refused atomic.Int64
    var unexpected atomic.Int64
    var waitGroup sync.WaitGroup

    for index := range 200 {
        waitGroup.Add(1)

        go func() {
            defer waitGroup.Done()

            sessionId := fmt.Sprintf("concurrent-%03d", index)
            saveErr := instances[index%2].Save(sessionStorageRuntime(), sessionId, map[string]any{"id": sessionId}, bound.Of(time.Hour), sessioncontract.SaveOptions{})

            switch {
            case nil == saveErr:
                stored.Add(1)
            case true == exception.ChainIs(saveErr, session.ErrStorageFull):
                refused.Add(1)
            default:
                unexpected.Add(1)
            }
        }()
    }

    waitGroup.Wait()

    if 50 != stored.Load() || 150 != refused.Load() || 0 != unexpected.Load() {
        t.Fatalf("expected 50 stored and 150 refused, got %d stored, %d refused and %d other errors", stored.Load(), refused.Load(), unexpected.Load())
    }

    if 50 != liveSetCount(t, prefixClient, prefix) {
        t.Fatalf("expected the live set to hold 50, got %d", liveSetCount(t, prefixClient, prefix))
    }

    entries := 0
    for _, key := range sessionKeysUnder(t, prefixClient, prefix) {
        if 64 == len(strings.TrimPrefix(key, prefix)) {
            entries++
        }
    }

    if 50 != entries {
        t.Fatalf("expected 50 entries stored, got %d", entries)
    }
}

func TestSessionStorage_AFullStoreStillSavesTouchesAndShortensAStoredSession(t *testing.T) {
    client := liveSessionClient(t)
    prefix := liveSessionPrefix(t, client)
    storage := cappedSessionStorage(t, client, prefix, bound.Of(1))

    mustSaveSession(t, storage, "held", bound.Of(time.Hour))
    requireStorageFull(t, storage, "new")

    if saveErr := storage.Save(sessionStorageRuntime(), "held", map[string]any{"id": "held", "saved": "again"}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("expected a stored session to save at the cap, got %v", saveErr)
    }

    if touched, touchErr := storage.Touch(sessionStorageRuntime(), "held", bound.Of(2*time.Hour), sessioncontract.TouchOptions{}); nil != touchErr || false == touched {
        t.Fatalf("expected a stored session touched at the cap, got %t %v", touched, touchErr)
    }

    if shortened, shortenErr := storage.Shorten(sessionStorageRuntime(), "held", bound.Of(30*time.Minute), sessioncontract.ShortenOptions{}); nil != shortenErr || false == shortened {
        t.Fatalf("expected a stored session shortened at the cap, got %t %v", shortened, shortenErr)
    }

    requireStorageFull(t, storage, "new")
    requireSessionsHeld(t, storage, map[string]bool{"held": true, "new": false})

    if 1 != liveSetCount(t, client, prefix) {
        t.Fatalf("expected the live set to hold the one stored session, got %d", liveSetCount(t, client, prefix))
    }
}

func TestSessionStorage_AFencedIdAtTheCapAnswersDeletedNotFull(t *testing.T) {
    client := liveSessionClient(t)
    prefix := liveSessionPrefix(t, client)
    storage := cappedSessionStorage(t, client, prefix, bound.Of(1))

    mustSaveSession(t, storage, "fenced", bound.Of(time.Hour))

    if deleteErr := storage.Delete(sessionStorageRuntime(), "fenced", sessioncontract.DeleteOptions{Retention: bound.Of(time.Minute)}); nil != deleteErr {
        t.Fatalf("unexpected delete error: %v", deleteErr)
    }

    mustSaveSession(t, storage, "holder", bound.Of(time.Hour))

    saveErr := storage.Save(sessionStorageRuntime(), "fenced", map[string]any{"id": "fenced"}, bound.Of(time.Hour), sessioncontract.SaveOptions{})
    if false == errors.Is(saveErr, session.ErrSessionDeleted) || true == exception.ChainIs(saveErr, session.ErrStorageFull) {
        t.Fatalf("expected the fenced id answered as deleted, not full, got %v", saveErr)
    }
}

func TestSessionStorage_ARotationAtTheCapIsNotRefused(t *testing.T) {
    client := liveSessionClient(t)
    prefix := liveSessionPrefix(t, client)
    manager := session.NewManager(cappedSessionStorage(t, client, prefix, bound.Of(1)), session.ManagerConfig{Ttl: bound.Of(time.Hour)})

    signedOut, newErr := manager.NewSession(sessionStorageRuntime())
    if nil != newErr {
        t.Fatalf("unexpected new session error: %v", newErr)
    }

    signedOut.Set("cart", "kept")

    if saveErr := manager.SaveSession(sessionStorageRuntime(), signedOut); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    rotated, rotateErr := manager.RegenerateSession(sessionStorageRuntime(), mustLoadSession(t, manager, signedOut.Id()))
    if nil != rotateErr {
        t.Fatalf("unexpected regenerate error: %v", rotateErr)
    }

    if saveErr := manager.SaveSession(sessionStorageRuntime(), rotated); nil != saveErr {
        t.Fatalf("expected the rotated session saved at the cap, got %v", saveErr)
    }

    if "kept" != mustLoadSession(t, manager, rotated.Id()).Get("cart") {
        t.Fatal("expected the rotated session to carry the values")
    }

    another, _ := manager.NewSession(sessionStorageRuntime())
    another.Set("cart", "new")

    if saveErr := manager.SaveSession(sessionStorageRuntime(), another); false == exception.ChainIs(saveErr, session.ErrStorageFull) {
        t.Fatalf("expected another new session refused at the cap, got %v", saveErr)
    }
}

func TestSessionStorage_ARotationKeepsItsPlaceFromAnotherVisitorsFirstSave(t *testing.T) {
    client := liveSessionClient(t)
    prefix := liveSessionPrefix(t, client)
    manager := session.NewManager(cappedSessionStorage(t, client, prefix, bound.Of(1)), session.ManagerConfig{Ttl: bound.Of(time.Hour)})

    signedOut, _ := manager.NewSession(sessionStorageRuntime())
    signedOut.Set("cart", "kept")

    if saveErr := manager.SaveSession(sessionStorageRuntime(), signedOut); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    rotated, rotateErr := manager.RegenerateSession(sessionStorageRuntime(), mustLoadSession(t, manager, signedOut.Id()))
    if nil != rotateErr {
        t.Fatalf("unexpected regenerate error: %v", rotateErr)
    }

    visitor, _ := manager.NewSession(sessionStorageRuntime())
    visitor.Set("cart", "visitor")

    if saveErr := manager.SaveSession(sessionStorageRuntime(), visitor); false == exception.ChainIs(saveErr, session.ErrStorageFull) {
        t.Fatalf("expected the visitor refused while the rotation holds the place, got %v", saveErr)
    }

    if saveErr := manager.SaveSession(sessionStorageRuntime(), rotated); nil != saveErr {
        t.Fatalf("expected the rotated session saved in the place it kept, got %v", saveErr)
    }

    if "kept" != mustLoadSession(t, manager, rotated.Id()).Get("cart") {
        t.Fatal("expected the rotated session to carry the values")
    }

    if 1 != liveSetCount(t, client, prefix) {
        t.Fatalf("expected the reservation replaced by the rotated session, got %d members", liveSetCount(t, client, prefix))
    }
}

func TestSessionStorage_ARotationIsNeverRefusedUnderWritersOfNewIds(t *testing.T) {
    client := liveSessionClient(t)

    refused := 0
    for trial := range 20 {
        prefix := liveSessionPrefix(t, client)
        storage := cappedSessionStorage(t, client, prefix, bound.Of(20))
        manager := session.NewManager(storage, session.ManagerConfig{Ttl: bound.Of(time.Hour)})

        for index := range 19 {
            mustSaveSession(t, storage, fmt.Sprintf("filler-%d-%d", trial, index), bound.Of(time.Hour))
        }

        signedOut, _ := manager.NewSession(sessionStorageRuntime())
        signedOut.Set("cart", "kept")
        if saveErr := manager.SaveSession(sessionStorageRuntime(), signedOut); nil != saveErr {
            t.Fatalf("unexpected save error: %v", saveErr)
        }

        stop := make(chan struct{})
        var writers sync.WaitGroup
        var unexpected atomic.Value
        for writer := range 4 {
            writers.Add(1)
            go func() {
                defer writers.Done()
                for index := 0; ; index++ {
                    select {
                    case <-stop:
                        return
                    case <-time.After(2 * time.Millisecond):
                    }

                    saveErr := storage.Save(sessionStorageRuntime(), fmt.Sprintf("arrival-%d-%d-%d", trial, writer, index), map[string]any{"a": "b"}, bound.Of(time.Hour), sessioncontract.SaveOptions{})
                    if nil != saveErr && false == exception.ChainIs(saveErr, session.ErrStorageFull) {
                        unexpected.Store(saveErr)
                    }
                }
            }()
        }

        rotated, rotateErr := manager.RegenerateSession(sessionStorageRuntime(), mustLoadSession(t, manager, signedOut.Id()))
        time.Sleep(5 * time.Millisecond)
        saveErr := manager.SaveSession(sessionStorageRuntime(), rotated)

        close(stop)
        writers.Wait()

        if nil != rotateErr {
            t.Fatalf("unexpected regenerate error: %v", rotateErr)
        }

        if nil != unexpected.Load() {
            t.Fatalf("unexpected arrival error: %v", unexpected.Load())
        }

        if nil != saveErr {
            refused++
        }

        if 20 != liveSetCount(t, client, prefix) {
            t.Fatalf("expected the cap held at 20, got %d", liveSetCount(t, client, prefix))
        }
    }

    if 0 != refused {
        t.Fatalf("expected no rotation refused, got %d of 20", refused)
    }
}

func TestSessionStorage_AnUnlimitedCapKeepsNoLiveSet(t *testing.T) {
    client := liveSessionClient(t)
    prefix := liveSessionPrefix(t, client)
    storage := cappedSessionStorage(t, client, prefix, bound.UnlimitedCount())

    for index := range 3 {
        mustSaveSession(t, storage, fmt.Sprintf("held-%d", index), bound.Of(time.Hour))
        mustAdmitSession(t, storage, fmt.Sprintf("held-%d", index), "account", bound.Of(2))
    }

    if touched, touchErr := storage.Touch(sessionStorageRuntime(), "held-1", bound.Of(2*time.Hour), sessioncontract.TouchOptions{}); nil != touchErr || false == touched {
        t.Fatalf("unexpected touch answer: %t %v", touched, touchErr)
    }

    if shortened, shortenErr := storage.Shorten(sessionStorageRuntime(), "held-1", bound.Of(time.Minute), sessioncontract.ShortenOptions{}); nil != shortenErr || false == shortened {
        t.Fatalf("unexpected shorten answer: %t %v", shortened, shortenErr)
    }

    if deleteErr := storage.Delete(sessionStorageRuntime(), "held-2", sessioncontract.DeleteOptions{}); nil != deleteErr {
        t.Fatalf("unexpected delete error: %v", deleteErr)
    }

    for _, key := range []string{prefix + sessionStorageLiveSegment, prefix + sessionStorageLiveCursorSegment} {
        if exists, _ := client.Do(context.Background(), client.B().Exists().Key(key).Build()).AsInt64(); 0 != exists {
            t.Fatalf("expected no %s under an unlimited cap", key)
        }
    }
}

func TestSessionStorage_AKeyRemovedBehindTheStoragesBackIsAuditedOutBeforeARefusal(t *testing.T) {
    client := liveSessionClient(t)

    t.Run("a member scored with no expiry", func(t *testing.T) {
        prefix := liveSessionPrefix(t, client)
        storage := cappedSessionStorage(t, client, prefix, bound.Of(3))

        for _, sessionId := range []string{"first", "second", "third"} {
            mustSaveSession(t, storage, sessionId, bound.UnlimitedDuration())
        }

        deleteSessionKey(t, client, prefix, "second")

        mustSaveSession(t, storage, "fourth", bound.UnlimitedDuration())

        if 3 != liveSetCount(t, client, prefix) {
            t.Fatalf("expected the dead member audited out and the new one counted, got %d", liveSetCount(t, client, prefix))
        }
    })

    t.Run("the audit reads past live members to the dead ranked last", func(t *testing.T) {
        prefix := liveSessionPrefix(t, client)
        storage := cappedSessionStorage(t, client, prefix, bound.Of(300))

        for index := range 295 {
            mustSaveSession(t, storage, fmt.Sprintf("live-%03d", index), bound.Of(time.Hour))
        }

        for index := range 5 {
            sessionId := fmt.Sprintf("dead-%03d", index)
            mustSaveSession(t, storage, sessionId, bound.Of(2*time.Hour))
            deleteSessionKey(t, client, prefix, sessionId)
        }

        mustSaveSession(t, storage, "admitted-at-the-first-save", bound.Of(time.Hour))

        if 296 != liveSetCount(t, client, prefix) {
            t.Fatalf("expected the five dead members audited out and the new one counted, got %d", liveSetCount(t, client, prefix))
        }
    })

    t.Run("a refusal after a clean pass reads one batch from where the last one stopped", func(t *testing.T) {
        prefix := liveSessionPrefix(t, client)
        storage := cappedSessionStorage(t, client, prefix, bound.Of(400))

        for index := range 400 {
            mustSaveSession(t, storage, fmt.Sprintf("live-%03d", index), bound.Of(time.Hour))
        }

        setLiveCursor(t, client, prefix, "0:9999999999999:0")
        deleteLiveRanks(t, client, prefix, 0, 9)

        mustSaveSession(t, storage, "admitted-by-the-first-batch", bound.Of(time.Hour))

        for index := range 9 {
            mustSaveSession(t, storage, fmt.Sprintf("refill-%d", index), bound.Of(time.Hour))
        }

        deleteLiveRanks(t, client, prefix, 118, 127)

        mustSaveSession(t, storage, "admitted-by-the-batch-after-it", bound.Of(time.Hour))
    })
}

func setLiveCursor(t *testing.T, client redisclient.Client, prefix string, state string) {
    t.Helper()

    if setErr := client.Do(context.Background(), client.B().Set().Key(prefix+sessionStorageLiveCursorSegment).Value(state).Build()).Error(); nil != setErr {
        t.Fatalf("could not set the cursor: %v", setErr)
    }
}

func deleteLiveRanks(t *testing.T, client redisclient.Client, prefix string, start int64, stop int64) {
    t.Helper()

    members, rangeErr := client.Do(context.Background(), client.B().Zrange().Key(prefix+sessionStorageLiveSegment).Min(strconv.FormatInt(start, 10)).Max(strconv.FormatInt(stop, 10)).Build()).AsStrSlice()
    if nil != rangeErr || int(stop-start+1) != len(members) {
        t.Fatalf("could not read ranks %d to %d: %v %v", start, stop, members, rangeErr)
    }

    for _, member := range members {
        if deleteErr := client.Do(context.Background(), client.B().Del().Key(prefix+member).Build()).Error(); nil != deleteErr {
            t.Fatalf("could not delete the key of %s: %v", member, deleteErr)
        }
    }
}

func TestSessionStorage_TheRemovalOfAnUndecodableValueLeavesTheLiveSet(t *testing.T) {
    client := liveSessionClient(t)
    prefix := liveSessionPrefix(t, client)
    storage := cappedSessionStorage(t, client, prefix, bound.Of(2))

    mustSaveSession(t, storage, sessionStorageTestId, bound.Of(time.Hour))

    if setErr := client.Do(context.Background(), client.B().Hset().Key(prefix+sessionKeyDigest(sessionStorageTestId)).FieldValue().FieldValue(sessionStorageFieldValues, "not a session value").Build()).Error(); nil != setErr {
        t.Fatalf("could not corrupt the value: %v", setErr)
    }

    if loadResult, loadErr := storage.Load(sessionStorageRuntime(), sessionStorageTestId, sessioncontract.LoadOptions{}); nil != loadErr || true == loadResult.Found {
        t.Fatalf("expected the undecodable value removed, got %t %v", loadResult.Found, loadErr)
    }

    if 0 != liveSetCount(t, client, prefix) {
        t.Fatalf("expected its member removed with it, got %d", liveSetCount(t, client, prefix))
    }
}

func TestSessionStorage_AnUnlimitedStorageRemovesTheLiveSetOfABoundedPrefixAtItsFirstSave(t *testing.T) {
    client := liveSessionClient(t)
    prefix := liveSessionPrefix(t, client)
    bounded := cappedSessionStorage(t, client, prefix, bound.Of(1))

    mustSaveSession(t, bounded, "bounded", bound.Of(time.Hour))
    requireStorageFull(t, bounded, "refused")

    unlimited := cappedSessionStorage(t, client, prefix, bound.UnlimitedCount())

    if deleteErr := unlimited.Delete(sessionStorageRuntime(), "bounded", sessioncontract.DeleteOptions{}); nil != deleteErr {
        t.Fatalf("unexpected delete error: %v", deleteErr)
    }

    mustSaveSession(t, unlimited, "unlimited", bound.Of(time.Hour))

    for _, key := range []string{prefix + sessionStorageLiveSegment, prefix + sessionStorageLiveCursorSegment} {
        if exists, _ := client.Do(context.Background(), client.B().Exists().Key(key).Build()).AsInt64(); 0 != exists {
            t.Fatalf("expected %s removed at the unlimited storage's first save", key)
        }
    }
}

func TestSessionStorage_AnEntryStoredBeforeTheCapEntersTheLiveSetAtItsNextTouchOrSave(t *testing.T) {
    client := liveSessionClient(t)
    prefix := liveSessionPrefix(t, client)
    uncapped := cappedSessionStorage(t, client, prefix, bound.UnlimitedCount())
    capped := cappedSessionStorage(t, client, prefix, bound.Of(3))

    mustSaveSession(t, uncapped, "touched", bound.Of(time.Hour))
    mustSaveSession(t, uncapped, "saved", bound.Of(time.Hour))

    mustSaveSession(t, capped, "first-new", bound.Of(time.Hour))
    mustSaveSession(t, capped, "second-new", bound.Of(time.Hour))

    if 2 != liveSetCount(t, client, prefix) {
        t.Fatalf("expected the entries stored before the cap uncounted, got %d", liveSetCount(t, client, prefix))
    }

    if touched, touchErr := capped.Touch(sessionStorageRuntime(), "touched", bound.Of(2*time.Hour), sessioncontract.TouchOptions{}); nil != touchErr || false == touched {
        t.Fatalf("unexpected touch answer: %t %v", touched, touchErr)
    }

    if 3 != liveSetCount(t, client, prefix) {
        t.Fatalf("expected the touch to count its entry, got %d", liveSetCount(t, client, prefix))
    }

    requireStorageFull(t, capped, "third-new")

    if deleteErr := capped.Delete(sessionStorageRuntime(), "first-new", sessioncontract.DeleteOptions{}); nil != deleteErr {
        t.Fatalf("unexpected delete error: %v", deleteErr)
    }

    mustSaveSession(t, capped, "saved", bound.Of(time.Hour))

    if 3 != liveSetCount(t, client, prefix) {
        t.Fatalf("expected the save of a stored entry to count it, got %d", liveSetCount(t, client, prefix))
    }

    requireStorageFull(t, capped, "third-new")
}

var liveScoreProbeScript = redisclient.NewLuaScript(`
local now = redis.call("time")
local score = redis.call("zscore", KEYS[1], ARGV[1])
return {tostring(tonumber(now[1]) * 1000 + math.floor(tonumber(now[2]) / 1000)), tostring(redis.call("pttl", KEYS[2])), score or ""}
`)

func requireLiveScoreFollowsTheKey(t *testing.T, client redisclient.Client, prefix string, sessionId string, step string) {
    t.Helper()

    answer, probeErr := liveScoreProbeScript.Exec(
        context.Background(),
        client,
        []string{prefix + sessionStorageLiveSegment, prefix + sessionKeyDigest(sessionId)},
        []string{sessionKeyDigest(sessionId)},
    ).AsStrSlice()
    if nil != probeErr || 3 != len(answer) {
        t.Fatalf("%s: could not probe the live score: %v %v", step, answer, probeErr)
    }

    if "-1" == answer[1] {
        if "inf" != answer[2] {
            t.Fatalf("%s: expected an entry with no expiry scored +inf, got %q", step, answer[2])
        }

        return
    }

    now, _ := strconv.ParseFloat(answer[0], 64)
    remaining, _ := strconv.ParseFloat(answer[1], 64)
    score, scoreErr := strconv.ParseFloat(answer[2], 64)
    if nil != scoreErr || 5 < math.Abs(score-(now+remaining)) {
        t.Fatalf("%s: expected the score %v within 5ms of now %v plus the pttl %v", step, answer[2], now, remaining)
    }
}

func TestSessionStorage_TheLiveScoreFollowsSaveTouchAndShorten(t *testing.T) {
    client := liveSessionClient(t)
    prefix := liveSessionPrefix(t, client)
    storage := cappedSessionStorage(t, client, prefix, bound.Of(10))

    mustSaveSession(t, storage, "read", bound.Of(time.Hour))
    requireLiveScoreFollowsTheKey(t, client, prefix, "read", "the save")

    if touched, touchErr := storage.Touch(sessionStorageRuntime(), "read", bound.Of(3*time.Hour), sessioncontract.TouchOptions{}); nil != touchErr || false == touched {
        t.Fatalf("unexpected touch answer: %t %v", touched, touchErr)
    }
    requireLiveScoreFollowsTheKey(t, client, prefix, "read", "the touch")

    if shortened, shortenErr := storage.Shorten(sessionStorageRuntime(), "read", bound.Of(2*time.Hour), sessioncontract.ShortenOptions{}); nil != shortenErr || false == shortened {
        t.Fatalf("unexpected shorten answer: %t %v", shortened, shortenErr)
    }
    requireLiveScoreFollowsTheKey(t, client, prefix, "read", "the shorten")

    mustSaveSession(t, storage, "read", bound.Of(30*time.Minute))
    requireLiveScoreFollowsTheKey(t, client, prefix, "read", "the save again")

    mustSaveSession(t, storage, "unlimited", bound.UnlimitedDuration())
    requireLiveScoreFollowsTheKey(t, client, prefix, "unlimited", "the save with no expiry")
}

func TestSessionStorage_AnEvictionByTheAccountCapLeavesTheLiveSet(t *testing.T) {
    client := liveSessionClient(t)
    prefix := liveSessionPrefix(t, client)
    storage := cappedSessionStorage(t, client, prefix, bound.Of(10))

    mustSaveSession(t, storage, "oldest", bound.Of(time.Hour))
    mustSaveSession(t, storage, "newest", bound.Of(time.Hour))
    mustAdmitSession(t, storage, "oldest", "account", bound.Of(1))

    if evicted := mustAdmitSession(t, storage, "newest", "account", bound.Of(1)); 1 != evicted {
        t.Fatalf("expected the oldest evicted, got %d", evicted)
    }

    if score := client.Do(context.Background(), client.B().Zscore().Key(prefix+sessionStorageLiveSegment).Member(sessionKeyDigest("oldest")).Build()); false == redisclient.IsRedisNil(score.Error()) {
        t.Fatalf("expected the evicted member gone from the live set, got %v", score)
    }

    if 1 != liveSetCount(t, client, prefix) {
        t.Fatalf("expected the live set to hold the kept session, got %d", liveSetCount(t, client, prefix))
    }
}

func TestResolveSessionStorageConfig_MaxSessionsAuditBatchDefaultsTo8192AndRefusesBelow128AndUnlimitedNamingTheField(t *testing.T) {
    defaulted, defaultErr := resolveSessionStorageConfig(SessionStorageConfig{})
    if nil != defaultErr || 8192 != DefaultSessionStorageMaxSessionsAuditBatch || DefaultSessionStorageMaxSessionsAuditBatch != defaulted.maxSessionsAuditBatch {
        t.Fatalf("expected the default audit batch 8192, got %d %v", defaulted.maxSessionsAuditBatch, defaultErr)
    }

    configured, configuredErr := resolveSessionStorageConfig(SessionStorageConfig{MaxSessionsAuditBatch: bound.Of(128)})
    if nil != configuredErr || 128 != configured.maxSessionsAuditBatch {
        t.Fatalf("expected 128 admitted, got %d %v", configured.maxSessionsAuditBatch, configuredErr)
    }

    for _, refused := range []bound.Count{bound.Of(127), bound.UnlimitedCount()} {
        if _, refusedErr := resolveSessionStorageConfig(SessionStorageConfig{MaxSessionsAuditBatch: refused}); nil == refusedErr || "SessionStorageConfig.MaxSessionsAuditBatch" != exception.LogContext(refusedErr, exception.LogContextOptions{})["field"] {
            t.Fatalf("expected %v refused naming the field, got %v", refused, refusedErr)
        }
    }
}

func TestSessionStorage_ARefusalAuditsTheConfiguredBatch(t *testing.T) {
    client := liveSessionClient(t)
    prefix := liveSessionPrefix(t, client)
    storage := NewSessionStorage(NewConnection(client, "melody", ConnectionConfig{}), SessionStorageConfig{KeyPrefix: prefix, MaxSessions: bound.Of(300), MaxSessionsAuditBatch: bound.Of(128)})

    for index := range 295 {
        mustSaveSession(t, storage, fmt.Sprintf("live-%03d", index), bound.Of(time.Hour))
    }

    for index := range 5 {
        sessionId := fmt.Sprintf("dead-%03d", index)
        mustSaveSession(t, storage, sessionId, bound.Of(2*time.Hour))
        deleteSessionKey(t, client, prefix, sessionId)
    }

    requireStorageFull(t, storage, "refused-while-the-first-batch-reads-live-members")
    requireStorageFull(t, storage, "refused-while-the-second-batch-reads-live-members")

    mustSaveSession(t, storage, "admitted-once-the-pass-reaches-the-dead", bound.Of(time.Hour))
}

func TestResolveSessionStorageConfig_MaxSessionsDefaultsToAMillionAdmitsUnlimitedAndRefusesZeroNamingTheField(t *testing.T) {
    if 1_000_000 != DefaultSessionStorageMaxSessions {
        t.Fatalf("expected the default cap 1,000,000, got %d", DefaultSessionStorageMaxSessions)
    }

    defaulted, defaultErr := resolveSessionStorageConfig(SessionStorageConfig{})
    if nil != defaultErr || DefaultSessionStorageMaxSessions != defaulted.maxSessions {
        t.Fatalf("expected the default cap, got %d %v", defaulted.maxSessions, defaultErr)
    }

    if "{melody:session}:live" != offlineSessionStorage(SessionStorageConfig{}).liveKey() {
        t.Fatal("expected the default cap to keep the live set beside the entries")
    }

    unlimited, unlimitedErr := resolveSessionStorageConfig(SessionStorageConfig{MaxSessions: bound.UnlimitedCount()})
    if nil != unlimitedErr || 0 != unlimited.maxSessions || "0" != offlineSessionStorage(SessionStorageConfig{MaxSessions: bound.UnlimitedCount()}).capArgument() {
        t.Fatalf("expected an unlimited cap to keep no count, got %d %v", unlimited.maxSessions, unlimitedErr)
    }

    if _, zeroErr := resolveSessionStorageConfig(SessionStorageConfig{MaxSessions: bound.Of(0)}); nil == zeroErr || "SessionStorageConfig.MaxSessions" != exception.LogContext(zeroErr, exception.LogContextOptions{})["field"] {
        t.Fatalf("expected a cap of zero refused naming the field, got %v", zeroErr)
    }

    expectPanicNamingField(t, "SessionStorageConfig.MaxSessions", func() {
        offlineSessionStorage(SessionStorageConfig{MaxSessions: bound.Of(0)})
    })
}

func TestSessionStorage_TheUnboundedTtlWarningNamesTheCap(t *testing.T) {
    for _, testCase := range []struct {
        maxSessions bound.Count
        expected    any
        fragment    string
    }{
        {maxSessions: bound.Count{}, expected: DefaultSessionStorageMaxSessions, fragment: "SessionStorageConfig.MaxSessions entries every new session is refused"},
        {maxSessions: bound.Of(5), expected: 5, fragment: "SessionStorageConfig.MaxSessions entries every new session is refused"},
        {maxSessions: bound.UnlimitedCount(), expected: nil, fragment: "the store grows until an operator clears it"},
    } {
        _, logger := resolveSessionRoleStorage(t, map[string]string{melodyconfig.HttpSessionTtlKey: "unlimited"}, SessionStorageConfig{MaxSessions: testCase.maxSessions})

        found := false
        for _, record := range logger.records {
            if BootWarningNameSessionUnboundedTtl != record.context[applicationcontract.BootWarningContextKey] {
                continue
            }

            found = true
            if testCase.expected != record.context["maxSessions"] || false == strings.Contains(record.message, testCase.fragment) {
                t.Fatalf("expected the warning to carry %v and %q, got %+v", testCase.expected, testCase.fragment, record)
            }
        }

        if false == found {
            t.Fatalf("expected the unbounded ttl warning for %v", testCase.maxSessions)
        }
    }
}

func TestSessionStorage_EveryLapsedMemberLeavesTheCountBeforeTheAudit(t *testing.T) {
    client := liveSessionClient(t)
    prefix := liveSessionPrefix(t, client)
    filler := cappedSessionStorage(t, client, prefix, bound.Of(1000))

    for index := range 300 {
        mustSaveSession(t, filler, fmt.Sprintf("lapsing-%03d", index), bound.Of(time.Minute))
    }

    for index := range 199 {
        mustSaveSession(t, filler, fmt.Sprintf("live-%03d", index), bound.Of(time.Hour))
    }

    ageSessionKeys(t, client, prefix, 2*time.Minute)

    mustSaveSession(t, cappedSessionStorage(t, client, prefix, bound.Of(200)), "new", bound.Of(time.Hour))

    if 200 != liveSetCount(t, client, prefix) {
        t.Fatalf("expected the 300 lapsed members gone and the new one counted, got %d", liveSetCount(t, client, prefix))
    }
}

func liveCursorState(t *testing.T, client redisclient.Client, prefix string) (string, bool) {
    t.Helper()

    state, getErr := client.Do(context.Background(), client.B().Get().Key(prefix+sessionStorageLiveCursorSegment).Build()).ToString()
    if nil != getErr {
        t.Fatalf("could not read the cursor: %v", getErr)
    }

    fields := strings.Split(state, ":")
    if 3 != len(fields) {
        t.Fatalf("expected the cursor state as cursor:cleanUntil:clean, got %q", state)
    }

    return fields[0], "0" != fields[1]
}

func TestSessionStorage_ARefusalAtAFullStoreStopsAfterOneWholeCleanPass(t *testing.T) {
    client := liveSessionClient(t)
    prefix := liveSessionPrefix(t, client)
    storage := NewSessionStorage(NewConnection(client, "melody", ConnectionConfig{}), SessionStorageConfig{KeyPrefix: prefix, MaxSessions: bound.Of(300)})

    for index := range 300 {
        mustSaveSession(t, storage, fmt.Sprintf("live-%03d", index), bound.Of(time.Hour))
    }

    requireStorageFull(t, storage, "refused-after-one-pass")

    cursor, windowOpen := liveCursorState(t, client, prefix)
    if "0" != cursor || false == windowOpen {
        t.Fatalf("expected the refusal to stop at the end of its one clean pass with the window open, got cursor %s window %t", cursor, windowOpen)
    }
}

func TestSessionStorage_TheCleanWindowOpensOnlyAfterAWholeCleanPass(t *testing.T) {
    client := liveSessionClient(t)
    prefix := liveSessionPrefix(t, client)
    storage := NewSessionStorage(NewConnection(client, "melody", ConnectionConfig{}), SessionStorageConfig{KeyPrefix: prefix, MaxSessions: bound.Of(300), MaxSessionsAuditBatch: bound.Of(128)})

    for index := range 300 {
        mustSaveSession(t, storage, fmt.Sprintf("live-%03d", index), bound.Of(time.Hour))
    }

    requireStorageFull(t, storage, "refused-after-a-third-of-the-pass")

    if _, windowOpen := liveCursorState(t, client, prefix); true == windowOpen {
        t.Fatal("expected no clean window before a whole pass found every member held")
    }

    requireStorageFull(t, storage, "refused-after-two-thirds-of-the-pass")
    requireStorageFull(t, storage, "refused-at-the-end-of-the-pass")

    if _, windowOpen := liveCursorState(t, client, prefix); false == windowOpen {
        t.Fatal("expected the clean window open once a whole pass found every member held")
    }
}

func TestSessionStorage_ASaveReentersAnAccountIndexThatWentMissingSoTheAccountCapHolds(t *testing.T) {
    client := liveSessionClient(t)
    storage := liveSessionStorage(t, client, liveSessionPrefix(t, client))

    for _, sessionId := range []string{"first", "second"} {
        mustSaveSession(t, storage, sessionId, bound.Of(time.Hour))
        mustAdmitSession(t, storage, sessionId, "account", bound.Of(2))
    }

    client.Do(context.Background(), client.B().Del().Key(storage.accountKeyPrefix()+sessionKeyDigest("account")).Build())

    for _, sessionId := range []string{"first", "second", "third"} {
        mustSaveSession(t, storage, sessionId, bound.Of(time.Hour))
    }

    if evicted := mustAdmitSession(t, storage, "third", "account", bound.Of(2)); 1 != evicted {
        t.Fatalf("expected the account's oldest session evicted past the cap, got %d evicted", evicted)
    }
}

func TestSessionStorage_AnUncappedAdmissionDropsLapsedMembersBehindMoreThanABatchOfLiveOnes(t *testing.T) {
    client := liveSessionClient(t)
    storage := liveSessionStorage(t, client, liveSessionPrefix(t, client))
    indexKey := storage.accountKeyPrefix() + sessionKeyDigest("account")

    for index := range sessionLiveAuditBatch + 2 {
        sessionId := fmt.Sprintf("live-%03d", index)
        mustSaveSession(t, storage, sessionId, bound.Of(time.Hour))
        mustAdmitSession(t, storage, sessionId, "account", bound.UnlimitedCount())
    }

    for index := range 5 {
        sessionId := fmt.Sprintf("lapsed-%d", index)
        mustSaveSession(t, storage, sessionId, bound.Of(time.Hour))
        mustAdmitSession(t, storage, sessionId, "account", bound.UnlimitedCount())
        client.Do(context.Background(), client.B().Del().Key(storage.sessionKey(sessionId)).Build())
    }

    for index := range 60 {
        sessionId := fmt.Sprintf("signin-%02d", index)
        mustSaveSession(t, storage, sessionId, bound.Of(time.Hour))
        mustAdmitSession(t, storage, sessionId, "account", bound.UnlimitedCount())
    }

    for index := range 5 {
        member := sessionKeyDigest(fmt.Sprintf("lapsed-%d", index))
        if _, scoreErr := client.Do(context.Background(), client.B().Zscore().Key(indexKey).Member(member).Build()).AsFloat64(); false == redisclient.IsRedisNil(scoreErr) {
            t.Fatalf("expected the lapsed member %d dropped from an index whose oldest batch is live, got %v", index, scoreErr)
        }
    }
}

func TestSessionStorage_Admit_AnAnswerOfAnotherShapeIsUnreadableNotAnOutage(t *testing.T) {
    if nil != admitAnswerShapeRefusal(make([]redisclient.RedisMessage, 2)) {
        t.Fatalf("expected a two-element answer admitted to be read")
    }

    for _, length := range []int{0, 1, 3} {
        shapeErr := admitAnswerShapeRefusal(make([]redisclient.RedisMessage, length))
        if nil == shapeErr || true == exception.IsInfrastructureFailure(shapeErr) || false == strings.Contains(shapeErr.Error(), "admit failed") {
            t.Fatalf("expected an answer of %d elements refused unmarked, got %v", length, shapeErr)
        }
    }
}

func TestSessionStorage_ADeadlineEndingAsTheRedialConnectsIsAnsweredAtOnce(t *testing.T) {
    client, storageGate := dialGatedOnOneWire(t)
    storage := NewSessionStorage(newTestConnection(client), SessionStorageConfig{KeyPrefix: liveSessionPrefix(t, liveSessionClient(t)), CallTimeout: bound.Of(5 * time.Second)})

    requireAnsweredAtTheDeadlineAsTheRedialConnects(t, client, storageGate, func(runtimeInstance containercontract.Runtime) error {
        _, loadErr := storage.Load(runtimeInstance, sessionStorageTestId, sessioncontract.LoadOptions{})

        return loadErr
    })
}
