package security

import (
    "context"
    "os"
    "strconv"
    "testing"
    "time"

    melodyrueidis "github.com/precision-soft/melody/integrations/rueidis/v4"
    "github.com/precision-soft/melody/v4/bound"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
    "github.com/redis/rueidis"
)

func tokenNamespaceRedisClient(t *testing.T) rueidis.Client {
    t.Helper()

    address := os.Getenv("REDIS_ADDRESS")
    if "" == address {
        t.Skip("REDIS_ADDRESS not set; skipping the token namespace live test")
    }

    client, clientErr := rueidis.NewClient(rueidis.ClientOption{InitAddress: []string{address}})
    if nil != clientErr {
        t.Fatalf("could not connect to redis: %v", clientErr)
    }
    t.Cleanup(client.Close)

    return client
}

func tokenNamespaceTestPrefix(t *testing.T) string {
    return "melody-example-v4-test:" + t.Name() + ":" + strconv.FormatInt(time.Now().UnixNano(), 10) + ":token"
}

func TestTokenNamespaceFromResolver_AnswersNilWhenTheStoreIsAProcesssOwnMemory(t *testing.T) {
    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    t.Cleanup(func() {
        _ = containerInstance.CloseWithContext(context.Background())
    })

    if namespace := TokenNamespaceFromResolver(context.Background(), containerInstance.NewScope()); nil != namespace {
        t.Fatalf("expected no namespace without a registration, got %+v", namespace)
    }
}

func TestTokenNamespaceFromResolver_AnswersTheRegisteredNamespace(t *testing.T) {
    registered := NewTokenNamespace(nil, "melody-example-v4:token")

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    t.Cleanup(func() {
        _ = containerInstance.CloseWithContext(context.Background())
    })
    melodycontainer.MustRegister(containerInstance, ServiceTokenNamespace, func(resolver melodycontainercontract.Resolver) (*TokenNamespace, error) {
        return registered, nil
    }, melodycontainer.RegisterOptions{})

    if namespace := TokenNamespaceFromResolver(context.Background(), containerInstance.NewScope()); registered != namespace {
        t.Fatalf("expected the registered namespace, got %+v", namespace)
    }
}

func TestTokenNamespace_ClearDeletesEveryKeyOfTheNamespaceAcrossScanPagesAndNoNeighbour(t *testing.T) {
    client := tokenNamespaceRedisClient(t)
    prefix := tokenNamespaceTestPrefix(t)

    keyCount := 1203
    seeded := make([]string, 0, keyCount)
    commands := make(rueidis.Commands, 0, keyCount+2)
    for index := 0; index < keyCount; index++ {
        key := "{" + prefix + "}:entry:" + strconv.Itoa(index)
        seeded = append(seeded, key)
        commands = append(commands, client.B().Set().Key(key).Value("1").Ex(time.Minute).Build())
    }

    neighbours := []string{"{" + prefix + "-other}:entry", prefix + ":entry"}
    for _, neighbour := range neighbours {
        commands = append(commands, client.B().Set().Key(neighbour).Value("1").Ex(time.Minute).Build())
    }
    t.Cleanup(func() {
        _ = client.Do(context.Background(), client.B().Del().Key(neighbours...).Build()).Error()
    })

    for _, result := range client.DoMulti(context.Background(), commands...) {
        if writeErr := result.Error(); nil != writeErr {
            t.Fatalf("seed the namespace: %v", writeErr)
        }
    }

    runtimeInstance := melodyruntime.NewRun(context.Background(), melodycontainer.NewContainer(melodycontainer.ContainerConfig{}).NewScope())

    removed, clearErr := NewTokenNamespace(melodyrueidis.NewConnection(client, "melody-example-v4-test", melodyrueidis.ConnectionConfig{}), prefix).Clear(runtimeInstance)
    if nil != clearErr || keyCount != removed {
        t.Fatalf("expected %d keys removed, got %d err=%v", keyCount, removed, clearErr)
    }

    if exists, existsErr := client.Do(context.Background(), client.B().Exists().Key(seeded...).Build()).AsInt64(); nil != existsErr || 0 != exists {
        t.Fatalf("expected the namespace empty, %d keys remain (err=%v)", exists, existsErr)
    }

    if exists, existsErr := client.Do(context.Background(), client.B().Exists().Key(neighbours...).Build()).AsInt64(); nil != existsErr || int64(len(neighbours)) != exists {
        t.Fatalf("expected the neighbouring keys kept, %d of %d exist (err=%v)", exists, len(neighbours), existsErr)
    }
}

func TestTokenNamespace_ClearForgetsTheRedisTokenStoresTokensAndStartsANewIncarnation(t *testing.T) {
    client := tokenNamespaceRedisClient(t)
    prefix := tokenNamespaceTestPrefix(t)
    connection := melodyrueidis.NewConnection(client, "melody-example-v4-test", melodyrueidis.ConnectionConfig{})
    store := melodyrueidis.NewTokenStore(connection, melodyrueidis.TokenStoreConfig{KeyPrefix: prefix})
    runtimeInstance := melodyruntime.NewRun(context.Background(), melodycontainer.NewContainer(melodycontainer.ContainerConfig{}).NewScope())
    namespace := NewTokenNamespace(connection, prefix)
    t.Cleanup(func() {
        _, _ = namespace.Clear(runtimeInstance)
    })

    before, revokeErr := store.RevokeAll(runtimeInstance, "user-1", melodysecuritycontract.RevocationOptions{})
    if nil != revokeErr {
        t.Fatalf("revoke: %v", revokeErr)
    }

    if putErr := store.Put(runtimeInstance, "opaque-1", melodysecuritycontract.Claims{UserIdentifier: "user-1", DeviceIdentifier: "phone"}, bound.Of(time.Hour)); nil != putErr {
        t.Fatalf("put: %v", putErr)
    }

    if _, found, lookupErr := store.Lookup(runtimeInstance, "opaque-1"); nil != lookupErr || false == found {
        t.Fatalf("expected the token held before the clear, got found=%v err=%v", found, lookupErr)
    }

    removed, clearErr := namespace.Clear(runtimeInstance)
    if nil != clearErr || 0 == removed {
        t.Fatalf("expected the store's keys removed, got %d err=%v", removed, clearErr)
    }

    if _, found, lookupErr := store.Lookup(runtimeInstance, "opaque-1"); nil != lookupErr || true == found {
        t.Fatalf("expected the token gone after the clear, got found=%v err=%v", found, lookupErr)
    }

    after, generationErr := store.RevocationGeneration(runtimeInstance, "user-1", melodysecuritycontract.RevocationOptions{})
    if nil != generationErr || before.Incarnation == after.Incarnation || false == before.RevokedBy(after) {
        t.Fatalf("expected a new incarnation that revokes the generation stamped before the clear, got %+v after %+v err=%v", after, before, generationErr)
    }
}

func TestIsReplica_AMasterIsScanned(t *testing.T) {
    client := tokenNamespaceRedisClient(t)

    for address, node := range client.Nodes() {
        replica, roleErr := isReplica(context.Background(), node)
        if nil != roleErr || true == replica {
            t.Fatalf("expected the master %s scanned, got replica=%t (%v)", address, replica, roleErr)
        }
    }
}
