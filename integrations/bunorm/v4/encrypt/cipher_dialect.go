package encrypt

import (
    "database/sql/driver"
    "maps"
    "reflect"
    "sync/atomic"

    "github.com/precision-soft/melody/v4/exception"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect"
    "github.com/uptrace/bun/migrate/sqlschema"
    "github.com/uptrace/bun/schema"
)

/* cipherSource is where a column finds its cipher and binding: the process-wide tables, or those of the module whose dialect the query runs over */
type cipherSource interface {
    cipherByName(name string) (Cipher, error)
    sealBindingOf(marker reflect.Type) (sealBinding, bool)
}

type processCipherSource struct{}

func (instance processCipherSource) cipherByName(name string) (Cipher, error) {
    return cipherByName(name)
}

func (instance processCipherSource) sealBindingOf(marker reflect.Type) (sealBinding, bool) {
    return sealBindingOf(marker)
}

type moduleCipherTables struct {
    ciphers  map[string]Cipher
    bindings map[reflect.Type]sealBinding
}

/* moduleCipherSource answers one module's own tables; a table is never written after it is stored */
type moduleCipherSource struct {
    tables atomic.Pointer[moduleCipherTables]
}

func (instance *moduleCipherSource) install(ciphers map[string]Cipher, bindings map[reflect.Type]sealBinding) {
    instance.tables.Store(&moduleCipherTables{ciphers: maps.Clone(ciphers), bindings: maps.Clone(bindings)})
}

func (instance *moduleCipherSource) installDefault(cipherInstance Cipher) {
    current := instance.tables.Load()
    ciphers := maps.Clone(current.ciphers)
    ciphers[defaultCipherName] = cipherInstance

    instance.install(ciphers, current.bindings)
}

func (instance *moduleCipherSource) withdraw() {
    instance.tables.Store(nil)
}

func (instance *moduleCipherSource) cipherByName(name string) (Cipher, error) {
    if tables := instance.tables.Load(); nil != tables {
        if cipherInstance, exists := tables.ciphers[name]; true == exists && nil != cipherInstance {
            return cipherInstance, nil
        }
    }

    return nil, exception.NewError(
        "the encrypt module this database's dialect is bound to holds no cipher under this name; register the module in the application and configure the cipher",
        map[string]any{"cipherName": name},
        nil,
    )
}

func (instance *moduleCipherSource) sealBindingOf(marker reflect.Type) (sealBinding, bool) {
    tables := instance.tables.Load()
    if nil == tables {
        return sealBinding{}, false
    }

    binding, declared := tables.bindings[marker]

    return binding, declared
}

type sealingColumn interface {
    sealUnder(source cipherSource) (driver.Value, error)
}

type scanningColumn interface {
    scanUnder(source cipherSource, value any) error
}

var sealingColumnType = reflect.TypeOf((*sealingColumn)(nil)).Elem()

type cipherSourceCarrier interface {
    columnCipherSource() cipherSource
}

func columnCipherSourceOf(gen schema.QueryGen) cipherSource {
    if carrier, carries := gen.Dialect().(cipherSourceCarrier); true == carries {
        return carrier.columnCipherSource()
    }

    return processCipherSource{}
}

/* appendColumn writes what bun writes for the column's Value, under the cipher of the dialect the query runs over */
func appendColumn(gen schema.QueryGen, buffer []byte, column sealingColumn) ([]byte, error) {
    sealed, sealErr := column.sealUnder(columnCipherSourceOf(gen))
    if nil != sealErr {
        return nil, sealErr
    }

    return gen.Append(buffer, sealed), nil
}

/* cipherDialect is a bun dialect whose encrypted columns read one module's tables; it owns its model tables, since bun hands Scan no dialect and the scanner is chosen per table */
type cipherDialect struct {
    schema.Dialect

    source cipherSource
    tables *schema.Tables

    /* bound holds the tables whose columns are set, so none is written again once a query may read it; bun calls OnTable under the tables' mutex */
    bound map[*schema.Table]struct{}
}

func (instance *cipherDialect) columnCipherSource() cipherSource {
    return instance.source
}

func (instance *cipherDialect) Tables() *schema.Tables {
    return instance.tables
}

func (instance *cipherDialect) OnTable(table *schema.Table) {
    instance.Dialect.OnTable(table)
    instance.bindTable(table)
}

/* bindTable reaches the structs the table nests too: bun reads a column named alias__column through their tables, which it hands no OnTable */
func (instance *cipherDialect) bindTable(table *schema.Table) {
    if _, isBound := instance.bound[table]; true == isBound {
        return
    }
    instance.bound[table] = struct{}{}

    for _, field := range table.FieldMap {
        instance.bindField(field)
    }

    for _, nested := range table.StructMap {
        instance.bindTable(nested.Table)
    }
}

func (instance *cipherDialect) bindField(field *schema.Field) {
    columnType := field.StructField.Type
    scan := schema.ScannerFunc(instance.scanColumnField)
    for reflect.Pointer == columnType.Kind() {
        columnType = columnType.Elem()
        scan = schema.PtrScanner(scan)
    }

    if false == columnType.Implements(sealingColumnType) {
        return
    }

    if true == field.Tag.HasOption("msgpack") {
        field.Append = refuseMsgpackAppend
        field.Scan = refuseMsgpackScan

        return
    }

    field.Append = appendColumnField
    field.Scan = scan
}

/* bun's msgpack option encodes the plaintext itself, asking the column for no seal */
func msgpackRefusal() *exception.Error {
    return exception.NewError("an encrypted column does not take bun's msgpack option, which would write its plaintext", nil, nil)
}

func refuseMsgpackAppend(gen schema.QueryGen, buffer []byte, value reflect.Value) []byte {
    return dialect.AppendError(buffer, msgpackRefusal())
}

func refuseMsgpackScan(destination reflect.Value, value any) error {
    return msgpackRefusal()
}

func appendColumnField(gen schema.QueryGen, buffer []byte, value reflect.Value) []byte {
    for reflect.Pointer == value.Kind() {
        if true == value.IsNil() {
            return gen.Append(buffer, nil)
        }

        value = value.Elem()
    }

    return schema.AppendQueryAppender(gen, buffer, value.Interface().(schema.QueryAppender))
}

func (instance *cipherDialect) scanColumnField(destination reflect.Value, value any) error {
    if false == destination.CanAddr() {
        return exception.NewError("encrypted column scan received a destination that is not addressable", nil, nil)
    }

    return destination.Addr().Interface().(scanningColumn).scanUnder(instance.source, value)
}

type schemaMigratingDialect interface {
    sqlschema.InspectorDialect
    sqlschema.MigratorDialect
}

/* cipherMigratingDialect keeps the doors bun's auto migrator asks a dialect for */
type cipherMigratingDialect struct {
    *cipherDialect

    migrating schemaMigratingDialect
}

func (instance *cipherMigratingDialect) NewInspector(database *bun.DB, options ...sqlschema.InspectorOption) sqlschema.Inspector {
    return instance.migrating.NewInspector(database, options...)
}

func (instance *cipherMigratingDialect) CompareType(first sqlschema.Column, second sqlschema.Column) bool {
    return instance.migrating.CompareType(first, second)
}

func (instance *cipherMigratingDialect) NewMigrator(database *bun.DB, schemaName string) sqlschema.Migrator {
    return instance.migrating.NewMigrator(database, schemaName)
}

/* BindDialect answers the dialect to open a database over so that its encrypted columns, in models and in query arguments, use this module's ciphers and seal bindings rather than the process-wide tables. It reads the module when a query runs, so the database may be opened before the application registers the module. A value scanned outside a model, Scan(ctx, &column), and database/sql without bun carry no dialect and read the process-wide tables. */
func (instance *Module) BindDialect(dialect schema.Dialect) schema.Dialect {
    if true == exception.IsNil(dialect) {
        exception.Panic(exception.NewError("encrypt module was handed no dialect to bind", nil, nil))
    }

    if _, bound := dialect.(cipherSourceCarrier); true == bound {
        exception.Panic(exception.NewError("the dialect is already bound to an encrypt module", nil, nil))
    }

    bound := &cipherDialect{Dialect: dialect, source: &instance.columnCiphers, bound: map[*schema.Table]struct{}{}}

    if migrating, migrates := dialect.(schemaMigratingDialect); true == migrates {
        boundMigrating := &cipherMigratingDialect{cipherDialect: bound, migrating: migrating}
        bound.tables = schema.NewTables(boundMigrating)

        return boundMigrating
    }

    bound.tables = schema.NewTables(bound)

    return bound
}

var _ schema.QueryAppender = EncryptedString("")
var _ schema.QueryAppender = EncryptedDeterministicString("")
var _ schema.QueryAppender = EncryptedStringFor[DefaultCipherReference]("")
var _ schema.QueryAppender = EncryptedDeterministicStringFor[DefaultCipherReference]("")
