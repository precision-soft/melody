package audit

import (
    "context"
    "errors"
    "fmt"
    "hash/fnv"
    "regexp"
    "slices"
    "sort"
    "strings"
    "sync"

    "github.com/go-sql-driver/mysql"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect"
)

var auditTableNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func validateAuditTableName(table string, field string) {
    if false == auditTableNamePattern.MatchString(table) {
        exception.Panic(exception.NewError("audit table name is not a valid identifier", map[string]any{"table": table, "field": field}, nil))
    }
}

/* case-insensitive: an unquoted name folds on PostgreSQL and on MySQL with lower_case_table_names */
func refuseTheTransactionTable(table string, transactionTable string, field string) {
    if true == strings.EqualFold(table, transactionTable) {
        exception.Panic(exception.NewError(
            "audit table is the transaction table",
            map[string]any{"table": table, "transactionTable": transactionTable, "field": field},
            nil,
        ))
    }
}

type EntityOptions struct {
    Table         string
    IgnoredFields []string

    /* CaptureDeleteBeforeImage makes an audited delete load and lock the row first; see the README. */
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
    indexesUnmanaged         bool
    timeIndexed              bool
}

/* RegistryConfig declares the registry's default table, transaction table and globally ignored fields; see the README. */
type RegistryConfig struct {
    DefaultTable        string
    TransactionTable    string
    GlobalIgnoredFields []string

    /* EncryptedColumnsUnmasked records an encrypted column's plaintext in the trail; the zero value masks it. */
    EncryptedColumnsUnmasked bool

    /* IndexesUnmanaged leaves the audit tables' indexes to the application's migrations. */
    IndexesUnmanaged bool

    /* TimeIndexed has EnsureSchema index every audit table on (created_at, id) and the transaction table on created_at, for a trail listed or purged by date; refused beside IndexesUnmanaged. See the README before turning it on over a large trail. */
    TimeIndexed bool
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
    refuseTheTransactionTable(defaultTable, transactionTable, "RegistryConfig.DefaultTable")

    if true == config.TimeIndexed && true == config.IndexesUnmanaged {
        exception.Panic(exception.NewError(
            "audit registry is asked to build the time indexes and to leave every index to the application",
            map[string]any{"fields": []string{"RegistryConfig.TimeIndexed", "RegistryConfig.IndexesUnmanaged"}},
            nil,
        ))
    }

    return &Registry{
        defaultTable:     defaultTable,
        transactionTable: transactionTable,
        /* copied rather than aliased: a caller reusing that slice after boot would mutate what request goroutines read */
        globalIgnoredFields: append([]string{}, config.GlobalIgnoredFields...),
        optionsByEntity:     make(map[string]EntityOptions),

        encryptedColumnsUnmasked: config.EncryptedColumnsUnmasked,
        indexesUnmanaged:         config.IndexesUnmanaged,
        timeIndexed:              config.TimeIndexed,
    }
}

func (instance *Registry) Register(entity string, options EntityOptions) *Registry {
    if "" != options.Table {
        validateAuditTableName(options.Table, "EntityOptions.Table")
        refuseTheTransactionTable(options.Table, instance.transactionTable, "EntityOptions.Table")
    }

    /* copied rather than aliased, as NewRegistry copies the global list: a caller appending to its own slice after Register would otherwise change what request goroutines read under the read lock */
    options.IgnoredFields = slices.Clone(options.IgnoredFields)

    instance.mutex.Lock()
    instance.optionsByEntity[entity] = options
    instance.mutex.Unlock()

    return instance
}

/* EnsureSchema creates and indexes the transaction table and every entity's audit table when absent; see the README. */
func (instance *Registry) EnsureSchema(runtimeInstance containercontract.Runtime, database *bun.DB) error {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "audit.Registry.EnsureSchema"); nil != nilErr {
        return nilErr
    }

    if nil == database {
        return exception.NewError("audit schema database is nil", map[string]any{"argument": "database"}, nil)
    }

    ctx := runtimeInstance.Context()

    if dialect.PG != database.Dialect().Name() {
        return instance.ensureSchemaOn(ctx, database, database.Dialect().Name())
    }

    return database.RunInTx(ctx, nil, func(ctx context.Context, transaction bun.Tx) error {
        if _, lockErr := transaction.NewRaw("SELECT pg_advisory_xact_lock(?)", auditSchemaLockKey).Exec(ctx); nil != lockErr {
            return exception.NewError("could not take the audit schema lock", nil, lockErr)
        }

        return instance.ensureSchemaOn(ctx, transaction, dialect.PG)
    })
}

/* auditSchemaLockKey is the advisory lock every replica's EnsureSchema takes on PostgreSQL, where CREATE ... IF NOT EXISTS races between sessions */
const auditSchemaLockKey = int64(0x6d656c6f61756474)

func (instance *Registry) ensureSchemaOn(ctx context.Context, database bun.IDB, dialectName dialect.Name) error {
    /* named unquoted as the audit tables are, a plain identifier validated at construction, so PostgreSQL folds a mixed-case name alike for both */
    var transactionSchema any = (*Transaction)(nil)
    if dialect.MySQL == dialectName {
        transactionSchema = (*mysqlTransactionSchema)(nil)
    }

    if _, transactionErr := database.NewCreateTable().Model(transactionSchema).ModelTableExpr(instance.transactionTable).IfNotExists().Exec(ctx); nil != transactionErr {
        return exception.NewError("could not create the audit transaction table", map[string]any{"table": instance.transactionTable}, transactionErr)
    }

    if true == instance.timeIndexed {
        indexName := TimeIndexName(instance.transactionTable)
        if indexErr := ensureAuditIndex(ctx, database, dialectName, instance.transactionTable, indexName, "created_at"); nil != indexErr {
            return exception.NewError("could not create an audit index", map[string]any{"table": instance.transactionTable, "index": indexName}, indexErr)
        }
    }

    var entrySchema any = (*Entry)(nil)
    if dialect.MySQL == dialectName {
        entrySchema = (*mysqlEntrySchema)(nil)
    }

    for _, table := range instance.distinctTables() {
        if _, createErr := database.NewCreateTable().Model(entrySchema).ModelTableExpr(table).IfNotExists().Exec(ctx); nil != createErr {
            return exception.NewError("could not create an audit table", map[string]any{"table": table}, createErr)
        }

        if true == instance.indexesUnmanaged {
            continue
        }

        entityIndex, transactionIndex := IndexNames(table)

        /* a trail is read by the row it audits and by the transaction that wrote it */
        indexes := []struct {
            name    string
            columns string
        }{
            {name: entityIndex, columns: "entity, entity_id"},
            {name: transactionIndex, columns: "transaction_id"},
        }

        if true == instance.timeIndexed {
            indexes = append(indexes, struct {
                name    string
                columns string
            }{name: TimeIndexName(table), columns: "created_at, id"})
        }

        for _, index := range indexes {
            if indexErr := ensureAuditIndex(ctx, database, dialectName, table, index.name, index.columns); nil != indexErr {
                return exception.NewError("could not create an audit index", map[string]any{"table": table, "index": index.name}, indexErr)
            }
        }
    }

    return nil
}

/* auditIndexMaximumLength is PostgreSQL's identifier limit, below MySQL's 64 */
const auditIndexMaximumLength = 63

/* IndexNames answers the names EnsureSchema gives an audit table's two indexes. */
func IndexNames(table string) (string, string) {
    return auditIndexName(table, "entity_idx"), auditIndexName(table, "transaction_idx")
}

/* TimeIndexName answers the name EnsureSchema gives the time index of an audit table, or of the transaction table, under RegistryConfig.TimeIndexed. */
func TimeIndexName(table string) string {
    return auditIndexName(table, "created_idx")
}

func auditIndexName(table string, suffix string) string {
    name := table + "_" + suffix
    if auditIndexMaximumLength >= len(name) {
        return name
    }

    hasher := fnv.New32a()
    _, _ = hasher.Write([]byte(name))
    hash := fmt.Sprintf("%08x", hasher.Sum32())

    return table[:auditIndexMaximumLength-len(suffix)-len(hash)-2] + "_" + hash + "_" + suffix
}

/* unquoted, as the create and the inserts name the table, so PostgreSQL folds a mixed-case name alike */
func ensureAuditIndex(ctx context.Context, database bun.IDB, dialectName dialect.Name, table string, indexName string, columns string) error {
    if dialect.MySQL != dialectName {
        _, createErr := database.NewRaw("CREATE INDEX IF NOT EXISTS ? ON ? ("+columns+")", bun.Safe(indexName), bun.Safe(table)).Exec(ctx)

        return createErr
    }

    _, createErr := database.NewRaw("CREATE INDEX ? ON ? ("+columns+")", bun.Safe(indexName), bun.Safe(table)).Exec(ctx)

    var mysqlErr *mysql.MySQLError
    if nil != createErr && true == errors.As(createErr, &mysqlErr) && mysqlDuplicateKeyName == mysqlErr.Number {
        return nil
    }

    return createErr
}

/* mysqlDuplicateKeyName is ER_DUP_KEYNAME */
const mysqlDuplicateKeyName = 1061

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
