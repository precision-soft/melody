package outbox

import (
    "bytes"
    "context"
    "database/sql"
    "database/sql/driver"
    "errors"
    "io"
    "strings"
    "sync"
    "testing"

    melodycli "github.com/precision-soft/melody/v4/cli"
    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/config"
    configcontract "github.com/precision-soft/melody/v4/config/contract"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    lockcontract "github.com/precision-soft/melody/v4/lock/contract"
    bun "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect/mysqldialect"
    "github.com/uptrace/bun/dialect/pgdialect"
    "github.com/uptrace/bun/schema"
)

func expectErrorNamingField(t *testing.T, err error, field string) {
    t.Helper()

    if nil == err {
        t.Fatalf("expected a refusal naming %s, got none", field)
    }

    if field != exception.LogContext(err, exception.LogContextOptions{})["field"] {
        t.Fatalf("expected the refusal to name %s, got %v: %v", field, exception.LogContext(err, exception.LogContextOptions{}), err)
    }
}

func expectPanicNamingField(t *testing.T, field string, callback func()) {
    t.Helper()

    defer func() {
        t.Helper()

        recoveredErr, isError := recover().(error)
        if false == isError {
            t.Fatalf("expected a refusal naming %s, got no error panic", field)
        }

        expectErrorNamingField(t, recoveredErr, field)
    }()

    callback()
}

func mustCreateLock(lock lockcontract.Lock, createErr error) lockcontract.Lock {
    if nil != createErr {
        panic(createErr)
    }

    return lock
}

func outboxTestRuntime(ctx context.Context) containercontract.Runtime {
    return runtime.NewRun(ctx, container.NewContainer(container.ContainerConfig{}).NewScope())
}

type namespaceEnvironmentSource struct {
    namespace string
}

func (instance *namespaceEnvironmentSource) Load(ctx context.Context) (map[string]string, error) {
    return map[string]string{config.NamespaceKey: instance.namespace}, nil
}

func runtimeWithNamespace(t *testing.T, namespace string) containercontract.Runtime {
    t.Helper()

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    serviceContainer.MustRegister(
        config.ServiceConfig,
        func(resolver containercontract.Resolver) (configcontract.Configuration, error) {
            environment, environmentErr := config.NewEnvironment(context.Background(), &namespaceEnvironmentSource{namespace: namespace})
            if nil != environmentErr {
                return nil, environmentErr
            }

            return config.NewConfiguration(environment, t.TempDir(), config.ConfigurationConfig{})
        },
        container.RegisterOptions{},
    )

    return runtime.NewRun(context.Background(), serviceContainer.NewScope())
}

type recordingConnector struct {
    mutex             sync.Mutex
    statements        []string
    claimIndexMissing bool
    claimIndexStale   bool
    /* createIndexFails fails every CREATE INDEX; concurrentCreation then has another instance's index in place */
    createIndexFails   bool
    concurrentCreation bool
}

func (instance *recordingConnector) Connect(context.Context) (driver.Conn, error) {
    return &recordingConnection{connector: instance}, nil
}

func (instance *recordingConnector) Driver() driver.Driver {
    return recordingDriver{}
}

func (instance *recordingConnector) executed() []string {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return append([]string(nil), instance.statements...)
}

type recordingDriver struct{}

func (instance recordingDriver) Open(string) (driver.Conn, error) {
    return nil, driver.ErrSkip
}

type recordingConnection struct {
    connector *recordingConnector
}

func (instance *recordingConnection) Prepare(string) (driver.Stmt, error) {
    return nil, driver.ErrSkip
}

func (instance *recordingConnection) Close() error {
    return nil
}

func (instance *recordingConnection) Begin() (driver.Tx, error) {
    return nil, driver.ErrSkip
}

func (instance *recordingConnection) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
    instance.connector.mutex.Lock()
    defer instance.connector.mutex.Unlock()

    instance.connector.statements = append(instance.connector.statements, query)

    if true == instance.connector.createIndexFails && true == strings.Contains(query, "CREATE INDEX") {
        instance.connector.claimIndexMissing = false == instance.connector.concurrentCreation

        return nil, errors.New("the claim index already exists")
    }

    if true == strings.Contains(query, "CREATE INDEX") {
        instance.connector.claimIndexMissing = false
    }

    return driver.RowsAffected(0), nil
}

func (instance *recordingConnection) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
    instance.connector.mutex.Lock()
    defer instance.connector.mutex.Unlock()

    if true == strings.Contains(query, "information_schema.STATISTICS") || true == strings.Contains(query, "pg_indexes") {
        columns := claimIndexColumnList
        if true == instance.connector.claimIndexMissing {
            columns = ""
        } else if true == instance.connector.claimIndexStale {
            columns = "transport, status, available_at"
        }

        return &versionRows{value: columns}, nil
    }

    return &versionRows{value: "8.0.36"}, nil
}

type versionRows struct {
    value string
    read  bool
}

func (instance *versionRows) Columns() []string {
    return []string{"value"}
}

func (instance *versionRows) Close() error {
    return nil
}

func (instance *versionRows) Next(destination []driver.Value) error {
    if true == instance.read {
        return io.EOF
    }

    instance.read = true
    destination[0] = instance.value

    return nil
}

func recordingDatabase(t *testing.T, dialectName string) (*bun.DB, *recordingConnector) {
    t.Helper()

    connector := &recordingConnector{}
    sqldb := sql.OpenDB(connector)
    t.Cleanup(func() {
        sqldb.Close()
    })

    var databaseDialect schema.Dialect = pgdialect.New()
    if "mysql" == dialectName {
        databaseDialect = mysqldialect.New()
    }

    return bun.NewDB(sqldb, databaseDialect), connector
}

type maintenanceRepositoryDouble struct {
    fakeRepository
    mutex        sync.Mutex
    requeueCalls []RequeueDeadOptions
    requeued     int
    pruneCalls   []PruneSentOptions
    pruned       int
    during       func()
}

func (instance *maintenanceRepositoryDouble) RequeueDead(runtimeInstance containercontract.Runtime, options RequeueDeadOptions) (int, error) {
    instance.mutex.Lock()
    instance.requeueCalls = append(instance.requeueCalls, options)
    instance.mutex.Unlock()

    return instance.answer(runtimeInstance, instance.requeued)
}

func (instance *maintenanceRepositoryDouble) PruneSent(runtimeInstance containercontract.Runtime, options PruneSentOptions) (int, error) {
    instance.mutex.Lock()
    instance.pruneCalls = append(instance.pruneCalls, options)
    instance.mutex.Unlock()

    return instance.answer(runtimeInstance, instance.pruned)
}

func (instance *maintenanceRepositoryDouble) answer(runtimeInstance containercontract.Runtime, count int) (int, error) {
    if nil != instance.during {
        instance.during()
    }

    if contextErr := runtimeInstance.Context().Err(); nil != contextErr {
        return count, exception.NewError("outbox maintenance pass interrupted", nil, contextErr)
    }

    return count, nil
}

type failingMaintenanceRepository struct {
    maintenanceRepositoryDouble
}

func (instance *failingMaintenanceRepository) RequeueDead(runtimeInstance containercontract.Runtime, options RequeueDeadOptions) (int, error) {
    requeued, _ := instance.maintenanceRepositoryDouble.RequeueDead(runtimeInstance, options)

    return requeued, errors.New("the store is down")
}

func (instance *failingMaintenanceRepository) PruneSent(runtimeInstance containercontract.Runtime, options PruneSentOptions) (int, error) {
    pruned, _ := instance.maintenanceRepositoryDouble.PruneSent(runtimeInstance, options)

    return pruned, errors.New("the store is down")
}

func runMaintenanceCommand(t *testing.T, runtimeInstance containercontract.Runtime, repository Repository, command clicontract.Command, arguments []string) (string, error) {
    t.Helper()

    if nil != repository {
        runtimeInstance.Scope().MustOverrideProtectedInstance(ServiceStore, repository, containercontract.OverrideOptions{})
    }

    output := &bytes.Buffer{}
    dispatchErr := melodycli.DispatchCommand(context.Background(), command, runtimeInstance, append([]string{command.Name()}, arguments...), output, melodycli.DispatchOptions{})

    return output.String(), dispatchErr
}

