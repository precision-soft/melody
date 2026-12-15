package twofactor

import (
    "context"
    "database/sql"
    "database/sql/driver"
    "errors"
    "strings"
    "sync"

    mysqldriver "github.com/go-sql-driver/mysql"

    melodyconfig "github.com/precision-soft/melody/v4/config"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect"
    "github.com/uptrace/bun/dialect/feature"
    "github.com/uptrace/bun/schema"
)

type renderingDialect struct {
    schema.BaseDialect

    tables *schema.Tables
}

func newRenderingDialect() *renderingDialect {
    instance := &renderingDialect{}
    instance.tables = schema.NewTables(instance)

    return instance
}

func (instance *renderingDialect) Init(database *sql.DB) {
}

func (instance *renderingDialect) Name() dialect.Name {
    return dialect.SQLite
}

func (instance *renderingDialect) Features() feature.Feature {
    return feature.InsertOnDuplicateKey
}

func (instance *renderingDialect) Tables() *schema.Tables {
    return instance.tables
}

func (instance *renderingDialect) OnTable(table *schema.Table) {
}

func (instance *renderingDialect) IdentQuote() byte {
    return '`'
}

func (instance *renderingDialect) AppendSequence(payload []byte, table *schema.Table, field *schema.Field) []byte {
    return payload
}

func (instance *renderingDialect) DefaultVarcharLen() int {
    return 0
}

func (instance *renderingDialect) DefaultSchema() string {
    return "main"
}

func newRenderingDatabase() *bun.DB {
    return bun.NewDB(nil, newRenderingDialect())
}

var _ schema.Dialect = (*renderingDialect)(nil)

type moduleRegistrar struct {
    melodycontainercontract.Container
}

func (instance moduleRegistrar) Environment() string {
    return melodyconfig.EnvironmentDevelopment
}

func (instance moduleRegistrar) RegisterService(serviceName string, provider any, options melodycontainercontract.RegisterOptions) {
    instance.MustRegister(serviceName, provider, options)
}

type deadlockOnceConnector struct {
    mutex      sync.Mutex
    statements []string
    refused    bool
}

func (instance *deadlockOnceConnector) Connect(ctx context.Context) (driver.Conn, error) {
    return &deadlockOnceConnection{connector: instance}, nil
}

func (instance *deadlockOnceConnector) Driver() driver.Driver {
    return nil
}

func (instance *deadlockOnceConnector) recorded() []string {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return append([]string{}, instance.statements...)
}

type deadlockOnceConnection struct {
    connector *deadlockOnceConnector
}

func (instance *deadlockOnceConnection) Prepare(query string) (driver.Stmt, error) {
    return nil, errors.New("prepare is not used")
}

func (instance *deadlockOnceConnection) Close() error {
    return nil
}

func (instance *deadlockOnceConnection) Begin() (driver.Tx, error) {
    return deadlockOnceTransaction{}, nil
}

func (instance *deadlockOnceConnection) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
    instance.connector.mutex.Lock()
    defer instance.connector.mutex.Unlock()

    instance.connector.statements = append(instance.connector.statements, query)
    if false == instance.connector.refused && true == strings.HasPrefix(query, "DELETE ") {
        instance.connector.refused = true

        return nil, &mysqldriver.MySQLError{Number: 1213, Message: "Deadlock found when trying to get lock; try restarting transaction"}
    }

    return driver.RowsAffected(1), nil
}

type deadlockOnceTransaction struct{}

func (instance deadlockOnceTransaction) Commit() error {
    return nil
}

func (instance deadlockOnceTransaction) Rollback() error {
    return nil
}
