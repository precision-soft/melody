package config

import (
    "context"
    "database/sql"
    "database/sql/driver"
    "errors"
    nethttp "net/http"
    "net/http/httptest"
    "os"
    "strings"
    "testing"
    "time"

    melodyconfig "github.com/precision-soft/melody/v4/config"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodylockcontract "github.com/precision-soft/melody/v4/lock/contract"
    "github.com/redis/rueidis"
    bun "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect/mysqldialect"
)

func exampleTestRuntime() melodycontainercontract.Runtime {
    return exampleTestRuntimeUnder(context.Background())
}

func exampleTestRuntimeUnder(ctx context.Context) melodycontainercontract.Runtime {
    return melodyruntime.NewRun(ctx, melodycontainer.NewContainer(melodycontainer.ContainerConfig{}).NewScope())
}

const balancerAddress = "172.18.0.9"

func requestForwardedBy(t *testing.T, peer string, forwardedFor string) melodyhttpcontract.Request {
    t.Helper()

    httpRequest := httptest.NewRequest(nethttp.MethodGet, "/products/", nil)
    httpRequest.RemoteAddr = peer + ":41234"
    if "" != forwardedFor {
        httpRequest.Header.Set("X-Forwarded-For", forwardedFor)
    }

    return melodyhttp.NewRequest(httpRequest, nil, melodyhttp.RequestConfig{RequestContext: melodyhttp.NewRequestContext("budget-test", time.Now())})
}

func resolvedBudgetKey(t *testing.T, trustedProxyList []string, peer string, forwardedFor string) string {
    t.Helper()

    resolver := requestBudgetConfig(newTrustedProxyResolver(strings.Join(trustedProxyList, ","), time.Now)).ClientIpResolver
    if nil == resolver {
        t.Fatal("expected the request budget to resolve the client address rather than fall back to the peer")
    }

    return resolver(requestForwardedBy(t, peer, forwardedFor))
}

func moduleWithEnvironment(t *testing.T, values map[string]string) *Module {
    t.Helper()

    /* a deployment outside development sets the framework secret, so the fixture does too unless the test names it */
    withSecret := map[string]string{melodyconfig.SecretKey: "example-test-framework-secret-0123456789"}
    for key, value := range values {
        withSecret[key] = value
    }

    environment, environmentErr := melodyconfig.NewEnvironment(context.Background(), &stubEnvironmentSource{values: withSecret})
    if nil != environmentErr {
        t.Fatalf("new environment: %v", environmentErr)
    }

    configuration, configurationErr := melodyconfig.NewConfiguration(environment, "/tmp/melody", melodyconfig.ConfigurationConfig{EnvironmentKeys: EnvironmentKeys()})
    if nil != configurationErr {
        t.Fatalf("new configuration: %v", configurationErr)
    }

    return &Module{configuration: configuration}
}

type stubEnvironmentSource struct {
    values map[string]string
}

func (instance *stubEnvironmentSource) Load(ctx context.Context) (map[string]string, error) {
    return instance.values, nil
}

type refusingConnector struct{}

func (instance *refusingConnector) Connect(ctx context.Context) (driver.Conn, error) {
    return nil, errors.New("this handle is never dialed")
}

func (instance *refusingConnector) Driver() driver.Driver {
    return nil
}

func newUndialedDatabase() *bun.DB {
    return bun.NewDB(sql.OpenDB(&refusingConnector{}), mysqldialect.New())
}

type containerRegistrar struct {
    melodycontainercontract.Container
}

func (instance containerRegistrar) Environment() string {
    return melodyconfig.EnvironmentDevelopment
}

func (instance containerRegistrar) RegisterService(
    serviceName string,
    provider any,
    options melodycontainercontract.RegisterOptions,
) {
    instance.MustRegister(serviceName, provider, options)
}

func recoveredRefusal(t *testing.T, step func()) (refusal error) {
    t.Helper()

    defer func() {
        recovered := recover()
        if nil == recovered {
            return
        }

        recoveredError, isError := recovered.(error)
        if false == isError {
            t.Fatalf("expected the refusal to be an error, got %v", recovered)
        }

        refusal = recoveredError
    }()

    step()

    return nil
}

func configTestRuntime() melodycontainercontract.Runtime {
    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})

    return melodyruntime.NewRun(context.Background(), containerInstance.NewScope())
}

func allowedBy(limiter melodyhttpcontract.RateLimiter, key string) bool {
    decision, _ := limiter.Allow(configTestRuntime(), key, melodyhttpcontract.AllowOptions{})

    return decision.Allowed
}

func mustCreateLock(lock melodylockcontract.Lock, createErr error) melodylockcontract.Lock {
    if nil != createErr {
        panic(createErr)
    }

    return lock
}

func redisTestClient(t *testing.T) rueidis.Client {
    t.Helper()

    address := os.Getenv("REDIS_ADDRESS")
    if "" == address {
        t.Skip("REDIS_ADDRESS not set; skipping the redis backplane test")
    }

    client, clientErr := rueidis.NewClient(rueidis.ClientOption{InitAddress: []string{address}})
    if nil != clientErr {
        t.Fatalf("could not connect to redis: %v", clientErr)
    }
    t.Cleanup(client.Close)

    return client
}

func subscribeTestTopic(t *testing.T, hub *melodyhttp.ServerSentEventHub, topic string) *melodyhttp.ServerSentEventSubscriber {
    t.Helper()

    subscriber, subscribeErr := hub.Subscribe(topic, melodyhttp.SubscribeOptions{})
    if nil != subscribeErr {
        t.Fatalf("unexpected subscribe error: %v", subscribeErr)
    }

    return subscriber
}

/* go test runs this package and the repository package as parallel processes on one database */
const catalogueLiveTestLockName = "melody_example_v4.catalogue_live_test"

func holdCatalogueLiveTestLock(t *testing.T, database *bun.DB) {
    t.Helper()

    connection, connectionErr := database.DB.Conn(t.Context())
    if nil != connectionErr {
        t.Fatalf("pin a connection for the catalogue live test lock: %v", connectionErr)
    }

    var acquired sql.NullInt64
    if lockErr := connection.QueryRowContext(t.Context(), "SELECT GET_LOCK(?, ?)", catalogueLiveTestLockName, 120).Scan(&acquired); nil != lockErr || false == acquired.Valid || 1 != acquired.Int64 {
        _ = connection.Close()
        t.Fatalf("take the catalogue live test lock: acquired=%v err=%v", acquired, lockErr)
    }

    t.Cleanup(func() {
        _, _ = connection.ExecContext(context.Background(), "DO RELEASE_LOCK(?)", catalogueLiveTestLockName)
        _ = connection.Close()
    })
}
