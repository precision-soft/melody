package encrypt

import (
    "bytes"
    "context"
    "database/sql"
    "database/sql/driver"
    "errors"
    "fmt"
    "encoding/json"
    "io"
    "os"
    "reflect"
    "slices"
    "strings"
    "sync"
    "sync/atomic"
    "testing"

    "github.com/go-sql-driver/mysql"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect/mysqldialect"

    "github.com/precision-soft/melody/v4/bound"
    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

func installCipher(t *testing.T, name string, cipherInstance Cipher) {
    t.Helper()

    cipherRegistryMutex.RLock()
    previous, existed := cipherRegistry[name]
    cipherRegistryMutex.RUnlock()

    storeCipher(name, cipherInstance)

    t.Cleanup(func() {
        if true == existed {
            storeCipher(name, previous)
            return
        }

        uninstallCipher(name)
    })
}

func storeSealBinding(marker reflect.Type, binding sealBinding) {
    sealBindingRegistryMutex.Lock()
    defer sealBindingRegistryMutex.Unlock()

    sealBindingRegistry[marker] = binding
}

func storeCipher(name string, cipherInstance Cipher) {
    if true == exception.IsNil(cipherInstance) {
        exception.Panic(exception.NewError("cipher instance is nil", map[string]any{"cipherName": name}, nil))
    }

    cipherRegistryMutex.Lock()
    defer cipherRegistryMutex.Unlock()

    cipherRegistry[name] = cipherInstance
}

func preserveRegistries(t *testing.T) {
    t.Helper()

    cipherRegistryMutex.RLock()
    sealBindingRegistryMutex.RLock()
    ciphers := make(map[string]Cipher, len(cipherRegistry))
    for name, cipherInstance := range cipherRegistry {
        ciphers[name] = cipherInstance
    }
    bindings := make(map[reflect.Type]sealBinding, len(sealBindingRegistry))
    for marker, binding := range sealBindingRegistry {
        bindings[marker] = binding
    }
    sealBindingRegistryMutex.RUnlock()
    cipherRegistryMutex.RUnlock()

    t.Cleanup(func() {
        cipherRegistryMutex.Lock()
        defer cipherRegistryMutex.Unlock()

        sealBindingRegistryMutex.Lock()
        defer sealBindingRegistryMutex.Unlock()

        cipherRegistry = ciphers
        sealBindingRegistry = bindings
    })
}

type crmIbanBinding struct{}

func (instance crmIbanBinding) CipherName() string {
    return "test:crm"
}

func (instance crmIbanBinding) SealBinding() string {
    return "customer.iban"
}

type crmEmailBinding struct{}

func (instance crmEmailBinding) CipherName() string {
    return "test:crm"
}

func (instance crmEmailBinding) SealBinding() string {
    return "customer.email"
}

type defaultSecretBinding struct {
    DefaultCipherReference
}

func (instance defaultSecretBinding) SealBinding() string {
    return "users.secret"
}

type undeclaredBinding struct{}

func (instance undeclaredBinding) CipherName() string {
    return "test:crm"
}

func (instance undeclaredBinding) SealBinding() string {
    return "customer.undeclared"
}

func installSealBinding(t *testing.T, reference SealBindingReference, refuseUnbound bool) {
    t.Helper()

    marker := reflect.TypeOf(reference)
    previous, existed := sealBindingOf(marker)

    storeSealBinding(marker, sealBinding{label: reference.SealBinding(), refuseUnbound: refuseUnbound})

    t.Cleanup(func() {
        if true == existed {
            storeSealBinding(marker, previous)
            return
        }

        sealBindingRegistryMutex.Lock()
        defer sealBindingRegistryMutex.Unlock()

        delete(sealBindingRegistry, marker)
    })
}

func newCrmCipher(t *testing.T) Cipher {
    t.Helper()

    cipherInstance := NewCipher(NewStaticKeyProvider(KeyRing{CurrentKeyId: "crm-v2", Keys: map[string][]byte{"crm-v1": newKey(11), "crm-v2": newKey(12)}}))
    installCipher(t, crmCipherReference{}.CipherName(), cipherInstance)

    return cipherInstance
}

func recoverRefusalContext(t *testing.T, callback func()) map[string]any {
    t.Helper()

    var refusalContext map[string]any
    func() {
        defer func() {
            recovered := recover()
            refusalErr, isErr := recovered.(error)
            if false == isErr {
                t.Fatalf("expected a panic with an error, got %v", recovered)
            }

            refusalContext = exception.FromError(refusalErr).Context()
        }()

        callback()
    }()

    return refusalContext
}

func uninstallCipher(name string) {
    cipherRegistryMutex.Lock()
    defer cipherRegistryMutex.Unlock()

    delete(cipherRegistry, name)
}

func newKey(filler byte) []byte {
    key := make([]byte, 32)
    for index := range key {
        key[index] = filler
    }
    return key
}

func deterministicCandidateMatches(t *testing.T, cipher Cipher, plaintext string, encrypted string) bool {
    t.Helper()

    candidates, candidatesErr := cipher.CiphertextCandidates(plaintext)
    if nil != candidatesErr {
        t.Fatalf("candidates: %v", candidatesErr)
    }

    for _, candidate := range candidates {
        if true == bytes.Equal(candidate, []byte(encrypted)) {
            return true
        }
    }

    return false
}

type scriptedSqlResponse struct {
    fragment    string
    columns     []string
    columnTypes []string
    rows        [][]driver.Value
    err         error
    nextErr error
}

type recordedScriptedQuery struct {
    query     string
    arguments []driver.Value
}

type scriptedSqlDriver struct {
    mutex          sync.Mutex
    execErr        error
    responses      []scriptedSqlResponse
    queries        []string
    connectionOf   []int
    opened         int
    failFirstPing  bool
    contextBlind   bool
    queryArguments []recordedScriptedQuery
}

func (instance *scriptedSqlDriver) Open(name string) (driver.Conn, error) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.opened++

    if true == instance.contextBlind {
        return &contextBlindScriptedSqlConnection{scriptedSqlConnection: &scriptedSqlConnection{shared: instance, number: instance.opened}}, nil
    }

    return &scriptedSqlConnection{shared: instance, number: instance.opened}, nil
}

func (instance *scriptedSqlDriver) connectionsOf(fragment string) map[int]bool {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    numbers := map[int]bool{}
    for index, query := range instance.queries {
        if true == strings.Contains(query, fragment) {
            numbers[instance.connectionOf[index]] = true
        }
    }

    return numbers
}

func (instance *scriptedSqlDriver) recorded() []string {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return append([]string(nil), instance.queries...)
}

func (instance *scriptedSqlDriver) recordedArguments() []recordedScriptedQuery {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return append([]recordedScriptedQuery(nil), instance.queryArguments...)
}

type scriptedSqlConnection struct {
    shared *scriptedSqlDriver
    number int
}

func (instance *scriptedSqlConnection) Prepare(query string) (driver.Stmt, error) {
    instance.shared.mutex.Lock()
    instance.shared.queries = append(instance.shared.queries, query)
    instance.shared.connectionOf = append(instance.shared.connectionOf, instance.number)
    instance.shared.mutex.Unlock()

    return &scriptedSqlStatement{shared: instance.shared, query: query}, nil
}

func (instance *scriptedSqlConnection) Ping(ctx context.Context) error {
    if true == instance.shared.failFirstPing && 1 == instance.number {
        return driver.ErrBadConn
    }

    return nil
}

func (instance *scriptedSqlConnection) Close() error {
    return nil
}

func (instance *scriptedSqlConnection) Begin() (driver.Tx, error) {
    return nil, errors.New("transactions are not supported by the scripted driver")
}

type scriptedSqlStatement struct {
    shared *scriptedSqlDriver
    query  string
}

func (instance *scriptedSqlStatement) Close() error {
    return nil
}

func (instance *scriptedSqlStatement) NumInput() int {
    return -1
}

func (instance *scriptedSqlStatement) Exec(arguments []driver.Value) (driver.Result, error) {
    instance.shared.mutex.Lock()
    instance.shared.queryArguments = append(instance.shared.queryArguments, recordedScriptedQuery{
        query:     instance.query,
        arguments: append([]driver.Value(nil), arguments...),
    })
    execErr := instance.shared.execErr
    instance.shared.mutex.Unlock()

    if nil != execErr {
        return nil, execErr
    }

    return driver.RowsAffected(1), nil
}

func (instance *scriptedSqlStatement) Query(arguments []driver.Value) (driver.Rows, error) {
    instance.shared.mutex.Lock()
    responses := withSchemaJudgeDefaults(instance.shared.responses)
    instance.shared.queryArguments = append(instance.shared.queryArguments, recordedScriptedQuery{
        query:     instance.query,
        arguments: append([]driver.Value(nil), arguments...),
    })
    instance.shared.mutex.Unlock()

    for _, response := range responses {
        if false == strings.Contains(instance.query, response.fragment) {
            continue
        }

        if nil != response.err {
            return nil, response.err
        }

        return &scriptedSqlRows{columns: response.columns, columnTypes: response.columnTypes, remaining: response.rows, nextErr: response.nextErr}, nil
    }

    return nil, errors.New("the scripted driver has no response for: " + instance.query)
}

type scriptedSqlRows struct {
    columns     []string
    columnTypes []string
    remaining   [][]driver.Value
    nextErr     error
}

func (instance *scriptedSqlRows) Columns() []string {
    return instance.columns
}

func (instance *scriptedSqlRows) ColumnTypeDatabaseTypeName(index int) string {
    if index >= len(instance.columnTypes) {
        return ""
    }

    return instance.columnTypes[index]
}

func (instance *scriptedSqlRows) Close() error {
    return nil
}

func (instance *scriptedSqlRows) Next(destination []driver.Value) error {
    if 0 == len(instance.remaining) {
        if nil != instance.nextErr {
            return instance.nextErr
        }

        return io.EOF
    }

    copy(destination, instance.remaining[0])
    instance.remaining = instance.remaining[1:]

    return nil
}

var scriptedSqlSequence atomic.Uint64

func newScriptedMigrator(t *testing.T, responses []scriptedSqlResponse) (*Migrator, *scriptedSqlDriver) {
    t.Helper()

    answersCharsets := false
    for _, response := range responses {
        if true == strings.Contains(response.fragment, "CHARACTER_SET_NAME") {
            answersCharsets = true
        }
    }

    if false == answersCharsets {
        responses = append([]scriptedSqlResponse{{fragment: "CHARACTER_SET_NAME", columns: []string{"COLUMN_NAME", "CHARACTER_SET_NAME"}}}, responses...)
    }


    stub := &scriptedSqlDriver{responses: responses}
    driverName := fmt.Sprintf("scripted-migrate-%d", scriptedSqlSequence.Add(1))
    sql.Register(driverName, stub)

    sqlDatabase, openErr := sql.Open(driverName, "scripted")
    if nil != openErr {
        t.Fatalf("open scripted database: %v", openErr)
    }

    t.Cleanup(func() { _ = sqlDatabase.Close() })

    provider := NewStaticKeyProvider(KeyRing{CurrentKeyId: "v1", Keys: map[string][]byte{"v1": newKey(1)}})

    return &Migrator{
        database: bun.NewDB(sqlDatabase, mysqldialect.New()),
        cipher:   NewCipher(provider),
    }, stub
}

func withSchemaJudgeDefaults(responses []scriptedSqlResponse) []scriptedSqlResponse {
    answers := func(fragment string) bool {
        for _, response := range responses {
            if true == strings.Contains(response.fragment, fragment) {
                return true
            }
        }

        return false
    }

    columns := []string{"id"}
    for _, response := range responses {
        if "ORDER BY" == response.fragment && 0 < len(response.columns) {
            columns = response.columns
        }
    }

    for _, response := range responses {
        if "CHARACTER_SET_NAME" != response.fragment {
            continue
        }

        for _, row := range response.rows {
            if name, isName := row[0].(string); true == isName && false == slices.Contains(columns, name) {
                columns = append(columns, name)
            }
        }
    }

    defaults := make([]scriptedSqlResponse, 0, 3)
    if false == answers("IS_NULLABLE") {
        rows := make([][]driver.Value, 0, len(columns))
        for _, column := range columns {
            rows = append(rows, []driver.Value{column, "NO"})
        }

        defaults = append(defaults, scriptedSqlResponse{fragment: "IS_NULLABLE", columns: []string{"COLUMN_NAME", "IS_NULLABLE"}, rows: rows})
    }

    if false == answers("STATISTICS") {
        defaults = append(defaults, scriptedSqlResponse{fragment: "STATISTICS", columns: []string{"INDEX_NAME", "COLUMN_NAME", "NON_UNIQUE"}, rows: [][]driver.Value{{"PRIMARY", columns[0], int64(0)}}})
    }

    if false == answers("sql_mode") {
        defaults = append(defaults, scriptedSqlResponse{fragment: "@@SESSION.sql_mode", columns: []string{"@@SESSION.sql_mode"}, rows: [][]driver.Value{{"STRICT_TRANS_TABLES"}}})
    }

    return append(defaults, responses...)
}

func testRuntime() containercontract.Runtime {
    return testRuntimeUnder(context.Background())
}

func testRuntimeUnder(ctx context.Context) containercontract.Runtime {
    return runtime.NewRun(ctx, container.NewContainer(container.ContainerConfig{}).NewScope())
}

type fakeRuntime struct{}

func (instance fakeRuntime) Context() context.Context {
    return context.Background()
}

func (instance fakeRuntime) Scope() containercontract.Scope {
    return nil
}

func (instance fakeRuntime) Kind() containercontract.Kind {
    return containercontract.KindRun
}

func newRampKey() []byte {
    key := make([]byte, 32)
    for index := range key {
        key[index] = byte(index + 1)
    }
    return key
}

type capturingCommand struct {
    clicontract.Command
    runtimeInstance containercontract.Runtime
    capturedErr     error
}

var _ clicontract.Command = (*capturingCommand)(nil)

func (instance *capturingCommand) Run(
    dispatchedRuntime containercontract.Runtime,
    commandContext *clicontract.CommandContext,
) error {
    instance.capturedErr = instance.Command.Run(instance.runtimeInstance, commandContext)

    return nil
}

type wrappedCipher struct {
    Cipher
}

type unwrappingCipher struct {
    inner                     Cipher
    encryptCalls              int
    encryptDeterministicCalls int
    decryptCalls              int
}

func (instance *unwrappingCipher) Encrypt(plaintext string, options EncryptOptions) (string, error) {
    instance.encryptCalls++

    return instance.inner.Encrypt(plaintext, options)
}

func (instance *unwrappingCipher) EncryptDeterministic(plaintext string, options EncryptOptions) (string, error) {
    instance.encryptDeterministicCalls++

    return instance.inner.EncryptDeterministic(plaintext, options)
}

func (instance *unwrappingCipher) CiphertextCandidates(plaintext string) ([][]byte, error) {
    return instance.inner.CiphertextCandidates(plaintext)
}

func (instance *unwrappingCipher) Decrypt(encoded string) (string, error) {
    instance.decryptCalls++

    return instance.inner.Decrypt(encoded)
}

func (instance *unwrappingCipher) Unwrap() Cipher {
    return instance.inner
}

const transformingCipherPrefix = "through-the-decorator:"

type transformingCipher struct {
    inner Cipher
}

func (instance *transformingCipher) Encrypt(plaintext string, options EncryptOptions) (string, error) {
    return instance.inner.Encrypt(transformingCipherPrefix+plaintext, options)
}

func (instance *transformingCipher) EncryptDeterministic(plaintext string, options EncryptOptions) (string, error) {
    return instance.inner.EncryptDeterministic(transformingCipherPrefix+plaintext, options)
}

func (instance *transformingCipher) CiphertextCandidates(plaintext string) ([][]byte, error) {
    return instance.inner.CiphertextCandidates(transformingCipherPrefix + plaintext)
}

func (instance *transformingCipher) Decrypt(encoded string) (string, error) {
    plaintext, decryptErr := instance.inner.Decrypt(encoded)
    if nil != decryptErr {
        return "", decryptErr
    }

    if false == strings.HasPrefix(plaintext, transformingCipherPrefix) {
        return "", fmt.Errorf("value was not written through the decorator: %q", plaintext)
    }

    return strings.TrimPrefix(plaintext, transformingCipherPrefix), nil
}

func (instance *transformingCipher) Unwrap() Cipher {
    return instance.inner
}

func newUnwrappingChain(inner Cipher, links int) *unwrappingCipher {
    decorated := &unwrappingCipher{inner: inner}
    for link := 1; link < links; link++ {
        decorated = &unwrappingCipher{inner: decorated}
    }

    return decorated
}

type accountsNotesBinding struct {
    DefaultCipherReference
}

func (instance accountsNotesBinding) SealBinding() string {
    return "accounts.notes"
}

type accountsBodyBinding struct {
    DefaultCipherReference
}

func (instance accountsBodyBinding) SealBinding() string {
    return "accounts.body"
}

var accountsNotesSealBinding = sealBinding{label: "accounts.notes"}

func scriptedNotesTable(rows [][]driver.Value) []scriptedSqlResponse {
    return []scriptedSqlResponse{
        {
            fragment: "information_schema.COLUMNS",
            columns:  []string{"DATA_TYPE", "CHARACTER_MAXIMUM_LENGTH", "CHARACTER_OCTET_LENGTH"},
            rows:     [][]driver.Value{{"text", int64(65535), int64(65535)}},
        },
        {fragment: "MAX(LENGTH(", columns: []string{"longest"}, rows: [][]driver.Value{{nil}}},
        {fragment: "ORDER BY", columns: []string{"id", "notes"}, rows: rows},
    }
}

func updatedValues(stub *scriptedSqlDriver) map[string]string {
    written := make(map[string]string)

    for _, recorded := range stub.recordedArguments() {
        if false == strings.HasPrefix(recorded.query, "UPDATE ") {
            continue
        }

        written[fmt.Sprint(recorded.arguments[1])] = fmt.Sprint(recorded.arguments[0])
    }

    return written
}

func boundNotesSpec(refuseUnbound bool, deterministic bool) TableSpecification {
    return TableSpecification{
        Table:         "accounts",
        PrimaryKey:    "id",
        Columns:       []string{"notes"},
        Deterministic: deterministic,
        SealBindings:  map[string]ColumnSealBinding{"notes": {Label: "accounts.notes", UnboundAdmitted: false == refuseUnbound}},
    }
}

var migrateModeRuns = map[string]func(migrator *Migrator, specification TableSpecification) (int, error){
    "encrypt": func(migrator *Migrator, specification TableSpecification) (int, error) {
        return migrator.MigrateEncrypt(testRuntime(), specification)
    },
    "reencrypt": func(migrator *Migrator, specification TableSpecification) (int, error) {
        return migrator.MigrateReencrypt(testRuntime(), specification, "v2")
    },
    "decrypt": func(migrator *Migrator, specification TableSpecification) (int, error) {
        return migrator.MigrateDecrypt(testRuntime(), specification)
    },
}

func runQueries(stub *scriptedSqlDriver) []string {
    var queries []string

    for _, recorded := range stub.recorded() {
        if "SELECT version()" != recorded {
            queries = append(queries, recorded)
        }
    }

    return queries
}

type recordingLogger struct {
    mutex   sync.Mutex
    records []recordedLog
}

type recordedLog struct {
    message string
    context loggingcontract.Context
}

func (instance *recordingLogger) Log(level loggingcontract.Level, message string, context loggingcontract.Context) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.records = append(instance.records, recordedLog{message: message, context: context})
}

func (instance *recordingLogger) Debug(message string, context loggingcontract.Context) {
    instance.Log("", message, context)
}

func (instance *recordingLogger) Info(message string, context loggingcontract.Context) {
    instance.Log("", message, context)
}

func (instance *recordingLogger) Warning(message string, context loggingcontract.Context) {
    instance.Log("", message, context)
}

func (instance *recordingLogger) Error(message string, context loggingcontract.Context) {
    instance.Log("", message, context)
}

func (instance *recordingLogger) Emergency(message string, context loggingcontract.Context) {
    instance.Log("", message, context)
}

func (instance *recordingLogger) Enabled(level loggingcontract.Level) bool {
    return true
}

func (instance *recordingLogger) CauseChainDepth() int {
    return 8
}

func runCommandLine(t *testing.T, command *EncryptDatabaseCommand, logger loggingcontract.Logger, arguments ...string) error {
    t.Helper()

    return runCommandLineTo(t, io.Discard, command, logger, arguments...)
}

func runCommandLineTo(t *testing.T, writer io.Writer, command *EncryptDatabaseCommand, logger loggingcontract.Logger, arguments ...string) error {
    t.Helper()

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    if registerErr := serviceContainer.Register(logging.ServiceLogger, func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
        return logger, nil
    }, container.RegisterOptions{}); nil != registerErr {
        t.Fatalf("register: %v", registerErr)
    }

    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())

    var runErr error
    engineCommand := &clicontract.CommandContext{
        Name:      command.Name(),
        Flags:     command.Flags(),
        Writer:    writer,
        ErrWriter: io.Discard,
        ExitErrHandler: func(context.Context, *clicontract.CommandContext, error) {
        },
        Action: func(_ context.Context, actionCommand *clicontract.CommandContext) error {
            runErr = command.Run(runtimeInstance, actionCommand)

            return runErr
        },
    }

    _ = engineCommand.Run(context.Background(), append([]string{command.Name()}, arguments...))

    return runErr
}

func newScriptedNotesCommand(t *testing.T, cipherInstance Cipher, rows [][]driver.Value, sealBindings ...SealBindingConfig) (*EncryptDatabaseCommand, *scriptedSqlDriver) {
    t.Helper()

    migrator, stub := newScriptedMigrator(t, scriptedNotesTable(rows))

    return NewEncryptDatabaseCommand(cipherInstance, EncryptDatabaseCommandConfig{Database: migrator.database, SealBindings: sealBindings}), stub
}

func goldenScriptedMigrator(t *testing.T, responses func(sealed string) []scriptedSqlResponse) (*Migrator, *scriptedSqlDriver) {
    t.Helper()

    migrator, stub := newScriptedMigrator(t, nil)

    sealed, sealErr := migrator.cipher.Encrypt("beta", EncryptOptions{})
    if nil != sealErr {
        t.Fatalf("seal: %v", sealErr)
    }

    stub.responses = responses(sealed)

    return migrator, stub
}

func goldenStatements(t *testing.T, prepare func(migrator *Migrator), responses func(sealed string) []scriptedSqlResponse, run func(t *testing.T, migrator *Migrator, stub *scriptedSqlDriver) error) []string {
    t.Helper()

    migrator, stub := goldenScriptedMigrator(t, responses)
    prepare(migrator)
    if runErr := run(t, migrator, stub); nil != runErr {
        t.Fatalf("run: %v", runErr)
    }

    lines := make([]string, 0)
    for _, recorded := range stub.recordedArguments() {
        if "SELECT version()" == recorded.query {
            continue
        }

        if true == strings.HasPrefix(recorded.query, "UPDATE ") {
            lines = append(lines, recorded.query+" "+goldenWrittenArguments(recorded.arguments))
            continue
        }

        lines = append(lines, fmt.Sprintf("%s %v", recorded.query, recorded.arguments))
    }

    return lines
}

/* a seal is random, so a written argument is rendered by its type and, unless it is a seal, its value */
func goldenWrittenArguments(arguments []driver.Value) string {
    rendered := make([]string, 0, len(arguments))
    for _, argument := range arguments {
        text := fmt.Sprint(argument)
        if raw, isRaw := argument.([]byte); true == isRaw {
            text = string(raw)
        }

        if true == strings.HasPrefix(text, "<ENC>") {
            text = "<sealed>"
        }

        rendered = append(rendered, fmt.Sprintf("%T:%q", argument, text))
    }

    return "{" + strings.Join(rendered, " ") + "}"
}

type goldenServerError struct{}

func (instance goldenServerError) Error() string {
    return "the server quotes alpha"
}

func (instance goldenServerError) Field(field byte) string {
    if 'C' == field {
        return "23514"
    }

    return "the server quotes alpha"
}

func (instance goldenServerError) SQLState() string {
    return "23514"
}

var goldenSpecification = TableSpecification{Table: "accounts", PrimaryKey: "id", Columns: []string{"notes", "email"}}

func goldenRefusal(runErr error, expected string) error {
    if nil == runErr || false == strings.Contains(runErr.Error(), expected) {
        return fmt.Errorf("expected %q, got %v", expected, runErr)
    }

    return nil
}

var goldenRuns = map[string]func(t *testing.T, migrator *Migrator, stub *scriptedSqlDriver) error{
    "capacity": func(t *testing.T, migrator *Migrator, stub *scriptedSqlDriver) error {
        return migrator.EnsureColumnCapacity(testRuntime(), goldenSpecification)
    },
    "capacityForReencrypt": func(t *testing.T, migrator *Migrator, stub *scriptedSqlDriver) error {
        return migrator.EnsureColumnCapacityForReencrypt(testRuntime(), goldenSpecification, "v1")
    },
    "encrypt": func(t *testing.T, migrator *Migrator, stub *scriptedSqlDriver) error {
        _, runErr := migrator.MigrateEncrypt(testRuntime(), goldenSpecification)
        return runErr
    },
    "encryptPaged": func(t *testing.T, migrator *Migrator, stub *scriptedSqlDriver) error {
        specification := goldenSpecification
        specification.BatchSize = bound.Of(2)
        _, runErr := migrator.MigrateEncrypt(testRuntime(), specification)
        return runErr
    },
    "encryptBound": func(t *testing.T, migrator *Migrator, stub *scriptedSqlDriver) error {
        specification := goldenSpecification
        specification.SealBindings = map[string]ColumnSealBinding{"notes": {Label: "accounts.notes", UnboundAdmitted: true}}
        _, runErr := migrator.MigrateEncrypt(testRuntime(), specification)
        return runErr
    },
    "encryptDeterministic": func(t *testing.T, migrator *Migrator, stub *scriptedSqlDriver) error {
        specification := goldenSpecification
        specification.Deterministic = true
        _, runErr := migrator.MigrateEncrypt(testRuntime(), specification)
        return runErr
    },
    "encryptRefusedWrite": func(t *testing.T, migrator *Migrator, stub *scriptedSqlDriver) error {
        stub.execErr = goldenServerError{}
        if "mysql" == migrator.database.Dialect().Name().String() {
            stub.execErr = &mysql.MySQLError{Number: 3819, SQLState: [5]byte{'H', 'Y', '0', '0', '0'}, Message: "the server quotes alpha"}
        }

        _, runErr := migrator.MigrateEncrypt(testRuntime(), goldenSpecification)
        return goldenRefusal(runErr, "migrate update failed")
    },
    "encryptRefusedKey": func(t *testing.T, migrator *Migrator, stub *scriptedSqlDriver) error {
        stub.responses = append([]scriptedSqlResponse{
            {fragment: "STATISTICS", columns: []string{"INDEX_NAME", "COLUMN_NAME", "NON_UNIQUE"}, rows: [][]driver.Value{{"accounts_id", "id", int64(1)}}},
            {fragment: "pg_index", columns: []string{"relname", "attname", "unique", "indisprimary"}, rows: [][]driver.Value{{"accounts_id", "id", false, false}}},
        }, stub.responses...)

        _, runErr := migrator.MigrateEncrypt(testRuntime(), goldenSpecification)
        return goldenRefusal(runErr, "the paging key is not unique")
    },
    "reencrypt": func(t *testing.T, migrator *Migrator, stub *scriptedSqlDriver) error {
        _, runErr := migrator.MigrateReencrypt(testRuntime(), goldenSpecification, "v1")
        return runErr
    },
    "decrypt": func(t *testing.T, migrator *Migrator, stub *scriptedSqlDriver) error {
        _, runErr := migrator.MigrateDecrypt(testRuntime(), goldenSpecification)
        return runErr
    },
}

func assertGoldenStatements(t *testing.T, golden map[string][]string, prepare func(migrator *Migrator), responses func(sealed string) []scriptedSqlResponse) {
    t.Helper()

    for name, run := range goldenRuns {
        statements := goldenStatements(t, prepare, responses, run)
        if "" != os.Getenv("MELODY_GOLDEN_RECORD") {
            t.Logf("GOLDEN %s %s", name, goldenRecord(statements))
            continue
        }

        expected, known := golden[name]
        if false == known {
            t.Errorf("no golden list for %s; recorded:\n%s", name, "GOLDEN "+name+" "+strings.Join(statements, "\nGOLDEN "+name+" "))
            continue
        }

        if strings.Join(expected, "\n") != strings.Join(statements, "\n") {
            t.Errorf("%s statements differ from the golden list:\nexpected:\n%s\ngot:\n%s", name, strings.Join(expected, "\n"), strings.Join(statements, "\n"))
        }
    }
}

func goldenRecord(statements []string) string {
    encoded, _ := json.Marshal(statements)

    return string(encoded)
}

/* contextBlindScriptedSqlConnection runs a query whatever its context, as pgdriver does on a pinned connection */
type contextBlindScriptedSqlConnection struct {
    *scriptedSqlConnection
}

func (instance *contextBlindScriptedSqlConnection) QueryContext(ctx context.Context, query string, arguments []driver.NamedValue) (driver.Rows, error) {
    statement, prepareErr := instance.Prepare(query)
    if nil != prepareErr {
        return nil, prepareErr
    }

    values := make([]driver.Value, 0, len(arguments))
    for _, argument := range arguments {
        values = append(values, argument.Value)
    }

    return statement.Query(values)
}
