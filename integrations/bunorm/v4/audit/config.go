package audit

import (
    "regexp"
    "slices"
    "sort"
    "sync"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/uptrace/bun"
)

var auditTableNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func validateAuditTableName(table string, field string) {
    if false == auditTableNamePattern.MatchString(table) {
        exception.Panic(exception.NewError("audit table name is not a valid identifier", map[string]any{"table": table, "field": field}, nil))
    }
}

type EntityOptions struct {
    Table         string
    IgnoredFields []string

    /* CaptureDeleteBeforeImage makes an audited delete load and lock the row first so the trail carries its field values. It costs a select and a row lock on every delete of this entity and turns deleting an absent row into an error, so it is off unless the entity is one whose deleted contents must be recoverable from the trail. */
    CaptureDeleteBeforeImage bool
}

/* Registry is safe for concurrent use: Register is public and reachable through Recorder.Registry for the life of the process, while every recorded write reads the same map. */
type Registry struct {
    mutex               sync.RWMutex
    defaultTable        string
    transactionTable    string
    globalIgnoredFields []string
    optionsByEntity     map[string]EntityOptions

    encryptedColumnsUnmasked bool
}

/* RegistryConfig declares the registry's defaults: DefaultTable, the audit table an entity writes to unless its options name one, DefaultTable when left out and refused when it is not a plain SQL identifier; TransactionTable, the table EnsureSchema creates and Registry.BeginTransaction writes the transaction rows to, DefaultTransactionTable when left out and refused when it is not a plain SQL identifier; GlobalIgnoredFields, the fields every entity leaves out of its changes. */
type RegistryConfig struct {
    DefaultTable        string
    TransactionTable    string
    GlobalIgnoredFields []string

    /* EncryptedColumnsUnmasked records a field typed as an encrypted column with its plaintext, for every entity of the registry; the zero value masks it to <redacted>, since the trail then holds in clear what the column stores sealed. A field tagged audit:"redact" stays masked either way. */
    EncryptedColumnsUnmasked bool
}

func NewRegistry(config RegistryConfig) *Registry {
    defaultTable := config.DefaultTable
    if "" == defaultTable {
        defaultTable = DefaultTable
    }

    validateAuditTableName(defaultTable, "RegistryConfig.DefaultTable")

    transactionTable := config.TransactionTable
    if "" == transactionTable {
        transactionTable = DefaultTransactionTable
    }

    validateAuditTableName(transactionTable, "RegistryConfig.TransactionTable")

    return &Registry{
        defaultTable:     defaultTable,
        transactionTable: transactionTable,
        /* copied rather than aliased: a caller reusing that slice after boot would mutate what request goroutines read */
        globalIgnoredFields: append([]string{}, config.GlobalIgnoredFields...),
        optionsByEntity:     make(map[string]EntityOptions),

        encryptedColumnsUnmasked: config.EncryptedColumnsUnmasked,
    }
}

func (instance *Registry) Register(entity string, options EntityOptions) *Registry {
    if "" != options.Table {
        validateAuditTableName(options.Table, "EntityOptions.Table")
    }

    /* copied rather than aliased, as NewRegistry copies the global list: a caller appending to its own slice after Register would otherwise change what request goroutines read under the read lock */
    options.IgnoredFields = slices.Clone(options.IgnoredFields)

    instance.mutex.Lock()
    instance.optionsByEntity[entity] = options
    instance.mutex.Unlock()

    return instance
}

/* EnsureSchema creates the transaction table and every entity's audit table when they are absent, under the runtime's context. It is a schema door, called once at boot under the boot runtime, a failure failing the boot, or from a command under its run; an absent runtime is refused before any statement. */
func (instance *Registry) EnsureSchema(runtimeInstance containercontract.Runtime, database *bun.DB) error {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "audit.Registry.EnsureSchema"); nil != nilErr {
        return nilErr
    }

    ctx := runtimeInstance.Context()
    if _, transactionErr := database.NewCreateTable().Model((*Transaction)(nil)).ModelTableExpr("?", bun.Ident(instance.transactionTable)).IfNotExists().Exec(ctx); nil != transactionErr {
        return exception.NewError("could not create the audit transaction table", map[string]any{"table": instance.transactionTable}, transactionErr)
    }

    for _, table := range instance.distinctTables() {
        if _, createErr := database.NewCreateTable().Model((*Entry)(nil)).ModelTableExpr(table).IfNotExists().Exec(ctx); nil != createErr {
            return exception.NewError("could not create an audit table", map[string]any{"table": table}, createErr)
        }
    }

    return nil
}

func (instance *Registry) tableFor(entity string) string {
    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    if options, exists := instance.optionsByEntity[entity]; true == exists && "" != options.Table {
        return options.Table
    }

    return instance.defaultTable
}

func (instance *Registry) capturesDeleteBeforeImageFor(entity string) bool {
    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    options, exists := instance.optionsByEntity[entity]
    if false == exists {
        return false
    }

    return options.CaptureDeleteBeforeImage
}

func (instance *Registry) ignoredFieldsFor(entity string) map[string]struct{} {
    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    ignored := make(map[string]struct{}, len(instance.globalIgnoredFields))
    for _, field := range instance.globalIgnoredFields {
        ignored[field] = struct{}{}
    }

    if options, exists := instance.optionsByEntity[entity]; true == exists {
        for _, field := range options.IgnoredFields {
            ignored[field] = struct{}{}
        }
    }

    return ignored
}

func (instance *Registry) distinctTables() []string {
    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    seen := map[string]struct{}{instance.defaultTable: {}}
    tables := []string{instance.defaultTable}
    extra := make([]string, 0, len(instance.optionsByEntity))

    for _, options := range instance.optionsByEntity {
        if "" == options.Table {
            continue
        }
        if _, exists := seen[options.Table]; true == exists {
            continue
        }
        seen[options.Table] = struct{}{}
        extra = append(extra, options.Table)
    }

    /* sorted so EnsureSchema issues its DDL in one order across runs: the map walk is random, and a failure naming "the third table" would otherwise name a different table on every retry */
    sort.Strings(extra)

    return append(tables, extra...)
}
