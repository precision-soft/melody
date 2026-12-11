package lock

import (
    "context"
    "errors"
    "fmt"
    "strings"
    "sync"
    "sync/atomic"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/config"
    configcontract "github.com/precision-soft/melody/v4/config/contract"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    lockcontract "github.com/precision-soft/melody/v4/lock/contract"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

type recordingLogger struct {
    mutex   sync.Mutex
    records []recordedLogEntry
}

type recordedLogEntry struct {
    level   string
    message string
    context loggingcontract.Context
}

func (instance *recordingLogger) record(level string, message string, context loggingcontract.Context) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.records = append(instance.records, recordedLogEntry{level: level, message: message, context: context})
}

func (instance *recordingLogger) Log(level loggingcontract.Level, message string, context loggingcontract.Context) {
    instance.record("log", message, context)
}

func (instance *recordingLogger) Debug(message string, context loggingcontract.Context) {
    instance.record("debug", message, context)
}

func (instance *recordingLogger) Info(message string, context loggingcontract.Context) {
    instance.record("info", message, context)
}

func (instance *recordingLogger) Warning(message string, context loggingcontract.Context) {
    instance.record("warning", message, context)
}

func (instance *recordingLogger) Error(message string, context loggingcontract.Context) {
    instance.record("error", message, context)
}

func (instance *recordingLogger) Emergency(message string, context loggingcontract.Context) {
    instance.record("emergency", message, context)
}

func (instance *recordingLogger) Enabled(level loggingcontract.Level) bool {
    return true
}

func (instance *recordingLogger) CauseChainDepth() int {
    return 8
}

func (instance *recordingLogger) hasMessageContaining(fragment string) bool {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    for _, entry := range instance.records {
        if true == strings.Contains(entry.message, fragment) {
            return true
        }
    }

    return false
}

func runtimeWithRecordingLogger(ctx context.Context) (containercontract.Runtime, *recordingLogger) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    scope := serviceContainer.NewScope()

    logger := &recordingLogger{}
    scope.MustOverrideProtectedInstance(logging.ServiceLogger, logger, container.OverrideOptions{})

    return runtime.NewRun(ctx, scope), logger
}

type sessionStyleLocker struct {
    inner lockcontract.Locker
}

func (instance *sessionStyleLocker) CreateLock(name string, options lockcontract.CreateLockOptions) (lockcontract.Lock, error) {
    return instance.inner.CreateLock(name, lockcontract.CreateLockOptions{})
}

type ttlRecordingLocker struct {
    inner lockcontract.Locker
    mutex sync.Mutex
    ttls  []bound.Duration
}

func (instance *ttlRecordingLocker) CreateLock(name string, options lockcontract.CreateLockOptions) (lockcontract.Lock, error) {
    instance.mutex.Lock()
    instance.ttls = append(instance.ttls, options.Ttl)
    instance.mutex.Unlock()

    return instance.inner.CreateLock(name, options)
}

func (instance *ttlRecordingLocker) firstTtl(t *testing.T) bound.Duration {
    t.Helper()

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if 0 == len(instance.ttls) {
        t.Fatal("expected a lock to be created")
    }

    return instance.ttls[0]
}

func mustCreateLock(lock lockcontract.Lock, createErr error) lockcontract.Lock {
    if nil != createErr {
        panic(createErr)
    }

    return lock
}

type noLockLocker struct{}

func (instance *noLockLocker) CreateLock(name string, options lockcontract.CreateLockOptions) (lockcontract.Lock, error) {
    return nil, nil
}

func namesNoLock(err error) bool {
    return nil != err && true == strings.Contains(fmt.Sprint(exception.LogContext(err, exception.LogContextOptions{})), "the locker answered no lock")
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

type refreshRecordingLocker struct {
    inner lockcontract.Locker
    mutex sync.Mutex
    ttls  []bound.Duration
}

func (instance *refreshRecordingLocker) CreateLock(name string, options lockcontract.CreateLockOptions) (lockcontract.Lock, error) {
    lock, createErr := instance.inner.CreateLock(name, options)
    if nil != createErr {
        return nil, createErr
    }

    return &refreshRecordingLock{Lock: lock, locker: instance}, nil
}

func (instance *refreshRecordingLocker) refreshTtls() []bound.Duration {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return append([]bound.Duration(nil), instance.ttls...)
}

type refreshRecordingLock struct {
    lockcontract.Lock
    locker *refreshRecordingLocker
}

func (instance *refreshRecordingLock) Refresh(runtimeInstance containercontract.Runtime, options lockcontract.RefreshOptions) error {
    instance.locker.mutex.Lock()
    instance.locker.ttls = append(instance.locker.ttls, options.Ttl)
    instance.locker.mutex.Unlock()

    return instance.Lock.Refresh(runtimeInstance, options)
}

type nameRefusingLocker struct{}

func (instance *nameRefusingLocker) CreateLock(name string, options lockcontract.CreateLockOptions) (lockcontract.Lock, error) {
    return nil, exception.NewError("lock name is too long", exceptioncontract.Context{"field": "LockerConfig.MaxNameBytes"}, nil)
}

type recordingCommand struct {
    name   string
    flags  []clicontract.Flag
    calls  int
    result error
}

func (instance *recordingCommand) Name() string {
    return instance.name
}

func (instance *recordingCommand) Description() string {
    return "records invocations"
}

func (instance *recordingCommand) Flags() []clicontract.Flag {
    return instance.flags
}

func (instance *recordingCommand) Run(
    runtimeInstance containercontract.Runtime,
    commandContext *clicontract.CommandContext,
) error {
    instance.calls++
    return instance.result
}

func testRuntime() containercontract.Runtime {
    return testRuntimeUnder(context.Background())
}

func testRuntimeUnder(ctx context.Context) containercontract.Runtime {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    return runtime.NewRun(ctx, serviceContainer.NewScope())
}

type switchableRefreshLocker struct {
    inner lockcontract.Locker
    fail  atomic.Bool
}

func (instance *switchableRefreshLocker) CreateLock(name string, options lockcontract.CreateLockOptions) (lockcontract.Lock, error) {
    return &switchableRefreshLock{
        locker: instance,
        inner:  mustCreateLock(instance.inner.CreateLock(name, options)),
    }, nil
}

type countingRefreshLocker struct {
    inner lockcontract.Locker
    count atomic.Int64
}

func (instance *countingRefreshLocker) refreshes() int64 {
    return instance.count.Load()
}

func (instance *countingRefreshLocker) CreateLock(name string, options lockcontract.CreateLockOptions) (lockcontract.Lock, error) {
    return &countingRefreshLock{
        locker: instance,
        inner:  mustCreateLock(instance.inner.CreateLock(name, options)),
    }, nil
}

type hangingRefreshLocker struct {
    inner lockcontract.Locker
}

func (instance *hangingRefreshLocker) CreateLock(name string, options lockcontract.CreateLockOptions) (lockcontract.Lock, error) {
    return &hangingRefreshLock{inner: mustCreateLock(instance.inner.CreateLock(name, options))}, nil
}

type acquireFailingLocker struct {
    releases         atomic.Int32
    releasesDetached atomic.Int32
}

func (instance *acquireFailingLocker) CreateLock(name string, options lockcontract.CreateLockOptions) (lockcontract.Lock, error) {
    return &acquireFailingLock{locker: instance}, nil
}

type contextCancelledAcquireLocker struct{}

func (instance *contextCancelledAcquireLocker) CreateLock(name string, options lockcontract.CreateLockOptions) (lockcontract.Lock, error) {
    return &contextCancelledAcquireLock{}, nil
}

type panickingRefreshLocker struct{}

func (instance *panickingRefreshLocker) CreateLock(name string, options lockcontract.CreateLockOptions) (lockcontract.Lock, error) {
    return &panickingRefreshLock{}, nil
}

type panickingRefreshLock struct{}

func (instance *panickingRefreshLock) Acquire(runtimeInstance containercontract.Runtime) (bool, error) {
    return true, nil
}

func (instance *panickingRefreshLock) Release(runtimeInstance containercontract.Runtime) error {
    return nil
}

func (instance *panickingRefreshLock) Refresh(runtimeInstance containercontract.Runtime, options lockcontract.RefreshOptions) error {
    panic(errPanickingRefreshBackend)
}

func chainContextValue(err error, fragment string, key string) string {
    if nil == err {
        return ""
    }

    if melodyErr, isMelodyErr := err.(*exception.Error); true == isMelodyErr && true == strings.Contains(melodyErr.Message(), fragment) {
        value, _ := melodyErr.Context()[key].(string)

        return value
    }

    if joined, isJoined := err.(interface{ Unwrap() []error }); true == isJoined {
        for _, branch := range joined.Unwrap() {
            if value := chainContextValue(branch, fragment, key); "" != value {
                return value
            }
        }

        return ""
    }

    return chainContextValue(errors.Unwrap(err), fragment, key)
}

type contextIgnoringRefreshLocker struct {
    inner lockcontract.Locker
    delay time.Duration
}

func (instance *contextIgnoringRefreshLocker) CreateLock(name string, options lockcontract.CreateLockOptions) (lockcontract.Lock, error) {
    return &contextIgnoringRefreshLock{inner: mustCreateLock(instance.inner.CreateLock(name, options)), delay: instance.delay}, nil
}

type releaseDeadlineLocker struct {
    remaining  chan time.Duration
    releaseErr chan error
}

func (instance *releaseDeadlineLocker) CreateLock(name string, options lockcontract.CreateLockOptions) (lockcontract.Lock, error) {
    return &releaseDeadlineLock{remaining: instance.remaining, releaseErr: instance.releaseErr}, nil
}
