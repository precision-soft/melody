package encrypt

import (
    "database/sql/driver"
    "fmt"
    "io"
    "os"
    "reflect"
    "strings"
    "sync"

    "github.com/precision-soft/melody/v4/bound"
    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/cli/output"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/logging"
    "github.com/uptrace/bun"
)

const (
    EncryptDatabaseModeFlagName  = "mode"
    EncryptDatabaseModeEncrypt   = "encrypt"
    EncryptDatabaseModeReencrypt = "reencrypt"
    EncryptDatabaseModeDecrypt   = "decrypt"
)

/* the command's other flags, which a deployment names in its scripts */
const (
    EncryptDatabaseTableFlagName         = "table"
    EncryptDatabasePrimaryKeyFlagName    = "primary-key"
    EncryptDatabaseColumnFlagName        = "column"
    EncryptDatabaseTargetKeyFlagName     = "target-key"
    EncryptDatabaseBatchFlagName         = "batch"
    EncryptDatabaseDeterministicFlagName = "deterministic"
    EncryptDatabaseRandomizeFlagName     = "randomize"
    EncryptDatabaseSealBindingFlagName   = "seal-binding"
)

/* EncryptDatabaseCommandConfig declares what the bulk command runs against beside its cipher: exactly one of Database, a prebuilt handle, and DatabaseResolver, run at the first command run whose flags are accepted, under the run's runtime, and memoized on success, a failure or a nil database returned from the run and retried on the next one; both or neither is refused naming the two fields. CommandName names the command, melody:encrypt:database when left out. */
type EncryptDatabaseCommandConfig struct {
    Database         *bun.DB
    DatabaseResolver func(runtimeInstance containercontract.Runtime) (*bun.DB, error)
    CommandName      string

    /* SealBindings are the bound columns of the command's compartment, the module handing each command its own: a --column whose <table>.<column> is a declared label runs bound, and --seal-binding column=label binds a column of a table spelled otherwise to a declared label. A nil Reference and a label declared twice are refused at construction, naming the field and the index. */
    SealBindings []SealBindingConfig

    /* PgdriverWarningSilenced drops the run's warning over bun's pgdriver, for a deployment whose PostgreSQL already keeps the statement text out of pg_stat_activity and its log with the settings the README names; Go only, off by default. */
    PgdriverWarningSilenced bool
}

/* NewEncryptDatabaseCommand builds the bulk encrypt, re-encrypt and decrypt command; a nil or typed-nil cipher, a cipher whose Unwrap chain cycles or runs past eight links, and a config with both or neither database field panic, and so does a Database of neither the MySQL nor the PostgreSQL dialect, at construction. */
func NewEncryptDatabaseCommand(cipher Cipher, config EncryptDatabaseCommandConfig) *EncryptDatabaseCommand {
    if true == exception.IsNil(cipher) {
        exception.Panic(exception.NewError("encrypt database command cipher is nil", map[string]any{"argument": "cipher"}, nil))
    }

    refuseMalformedCipherChain(cipher, map[string]any{"argument": "cipher"})

    if (nil == config.Database) == (nil == config.DatabaseResolver) {
        exception.Panic(
            exception.NewError(
                "encrypt database command needs exactly one of a database and a database resolver",
                map[string]any{"fields": []string{"EncryptDatabaseCommandConfig.Database", "EncryptDatabaseCommandConfig.DatabaseResolver"}},
                nil,
            ),
        )
    }

    sealBindingsByLabel := make(map[string]SealBindingConfig, len(config.SealBindings))
    for position, bindingConfig := range config.SealBindings {
        if true == isNilSealBindingReference(bindingConfig.Reference) {
            exception.Panic(exception.NewError(
                "encrypt database command seal binding has no Reference",
                map[string]any{"field": "EncryptDatabaseCommandConfig.SealBindings", "index": position},
                nil,
            ))
        }

        label := bindingConfig.Reference.SealBinding()
        if _, repeated := sealBindingsByLabel[label]; true == repeated {
            exception.Panic(exception.NewError(
                "encrypt database command seal binding declares a label twice",
                map[string]any{"field": "EncryptDatabaseCommandConfig.SealBindings", "index": position, "sealBinding": label},
                nil,
            ))
        }

        sealBindingsByLabel[label] = bindingConfig
    }

    command := &EncryptDatabaseCommand{
        databaseResolver:        config.DatabaseResolver,
        cipher:                  cipher,
        commandName:             config.CommandName,
        sealBindingsByLabel:     sealBindingsByLabel,
        pgdriverWarningSilenced: config.PgdriverWarningSilenced,
    }

    if nil != config.Database {
        command.migrator = NewMigrator(config.Database, cipher)
    }

    return command
}

type EncryptDatabaseCommand struct {
    migrator                *Migrator
    databaseResolver        func(runtimeInstance containercontract.Runtime) (*bun.DB, error)
    cipher                  Cipher
    commandName             string
    sealBindingsByLabel     map[string]SealBindingConfig
    pgdriverWarningSilenced bool
    resolveMutex            sync.Mutex
}

/* the resolver runs under the lock, so racing runs cannot each open a pool and leak the loser's */
func (instance *EncryptDatabaseCommand) resolveMigrator(runtimeInstance containercontract.Runtime) (*Migrator, error) {
    instance.resolveMutex.Lock()
    defer instance.resolveMutex.Unlock()

    if nil != instance.migrator {
        return instance.migrator, nil
    }

    database, resolveErr := instance.databaseResolver(runtimeInstance)
    if nil != resolveErr {
        return nil, resolveErr
    }

    if nil == database {
        return nil, exception.NewError(
            "encrypt database command resolver returned no database and no error",
            map[string]any{"field": "EncryptDatabaseCommandConfig.DatabaseResolver"},
            nil,
        )
    }

    instance.migrator = NewMigrator(database, instance.cipher)

    return instance.migrator, nil
}

/* EncryptDatabaseCommandName is the bulk command's name when its config names none; a compartment's command is EncryptDatabaseCommandName followed by a colon and the compartment's name. */
const EncryptDatabaseCommandName = "melody:encrypt:database"

func (instance *EncryptDatabaseCommand) Name() string {
    if "" != instance.commandName {
        return instance.commandName
    }

    return EncryptDatabaseCommandName
}

func (instance *EncryptDatabaseCommand) Description() string {
    return "bulk encrypt, re-encrypt (rotate key) or decrypt the given columns of a table"
}

func (instance *EncryptDatabaseCommand) Flags() []clicontract.Flag {
    return []clicontract.Flag{
        &clicontract.StringFlag{Name: EncryptDatabaseTableFlagName, Usage: "table to process"},
        &clicontract.StringFlag{Name: EncryptDatabasePrimaryKeyFlagName, Value: "id", Usage: "orderable primary key column used for pagination"},
        &clicontract.StringSliceFlag{Name: EncryptDatabaseColumnFlagName, Usage: "encrypted column to process (repeatable)"},
        &clicontract.StringFlag{Name: EncryptDatabaseModeFlagName, Value: EncryptDatabaseModeEncrypt, Usage: "encrypt | reencrypt | decrypt"},
        &clicontract.StringFlag{Name: EncryptDatabaseTargetKeyFlagName, Usage: "key id to re-encrypt under (mode=reencrypt)"},
        &clicontract.IntFlag{Name: EncryptDatabaseBatchFlagName, Value: defaultMigrateBatchSize, Usage: "rows per batch", Config: output.DecimalIntegerConfig},
        &clicontract.BoolFlag{Name: EncryptDatabaseDeterministicFlagName, Usage: "seal the columns deterministically (searchable); without it a rotation keeps each stored value's mode and leaves a value already under the target key as it is"},
        &clicontract.BoolFlag{Name: EncryptDatabaseRandomizeFlagName, Usage: "re-seal with a random nonce a deterministic value already under the target key, which leaves the column unsearchable (mode=reencrypt, not with --deterministic)"},
        &clicontract.StringSliceFlag{Name: EncryptDatabaseSealBindingFlagName, Usage: "column=label binding a --column to a declared seal binding whose label is not <table>.<column> (repeatable)"},
    }
}

func (instance *EncryptDatabaseCommand) Run(
    runtimeInstance containercontract.Runtime,
    commandContext *clicontract.CommandContext,
) error {
    specification := TableSpecification{
        Table:         commandContext.String(EncryptDatabaseTableFlagName),
        PrimaryKey:    commandContext.String(EncryptDatabasePrimaryKeyFlagName),
        Columns:       commandContext.StringSlice(EncryptDatabaseColumnFlagName),
        BatchSize:     batchSizeOf(commandContext.Int(EncryptDatabaseBatchFlagName)),
        Deterministic: commandContext.Bool(EncryptDatabaseDeterministicFlagName),
        Randomize:     commandContext.Bool(EncryptDatabaseRandomizeFlagName),
    }

    /* named in the message, since the exit line does not print the cause */
    if _, batchSizeErr := resolveBatchSize(specification); nil != batchSizeErr {
        return exception.NewError(
            "--batch must be at least 1; zero selects the default",
            map[string]any{"batch": commandContext.Int(EncryptDatabaseBatchFlagName), "field": "TableSpecification.BatchSize"},
            batchSizeErr,
        )
    }

    mode := commandContext.String(EncryptDatabaseModeFlagName)
    targetKey := commandContext.String(EncryptDatabaseTargetKeyFlagName)
    ctx := runtimeInstance.Context()

    /* named here, since the exit line does not print the migrator's refusal */
    if "" == specification.Table || "" == specification.PrimaryKey || false == everyColumnNamed(specification.Columns) {
        return exception.NewError("--table, --primary-key and at least one --column are required, none of them empty", map[string]any{"table": specification.Table, "primaryKey": specification.PrimaryKey, "columns": specification.Columns}, nil)
    }

    if EncryptDatabaseModeEncrypt != mode && EncryptDatabaseModeReencrypt != mode && EncryptDatabaseModeDecrypt != mode {
        return exception.NewError("unknown mode", map[string]any{"mode": mode}, nil)
    }

    if EncryptDatabaseModeReencrypt == mode && "" == targetKey {
        return exception.NewError("mode reencrypt requires --target-key", nil, nil)
    }

    if EncryptDatabaseModeReencrypt != mode && "" != targetKey {
        return exception.NewError("--target-key is read by mode reencrypt alone", map[string]any{"mode": mode}, nil)
    }

    if EncryptDatabaseModeDecrypt == mode && true == specification.Deterministic {
        return exception.NewError("--deterministic is not read by mode decrypt", map[string]any{"mode": mode}, nil)
    }

    if true == specification.Randomize && EncryptDatabaseModeReencrypt != mode {
        return exception.NewError("--randomize is read by mode reencrypt alone", map[string]any{"mode": mode}, nil)
    }

    if true == specification.Randomize && true == specification.Deterministic {
        return exception.NewError("--randomize and --deterministic contradict each other; pass one of them", map[string]any{"mode": mode}, nil)
    }

    sealBindings, sealBindingsErr := instance.resolveSealBindings(specification.Table, specification.Columns, commandContext.StringSlice(EncryptDatabaseSealBindingFlagName))
    if nil != sealBindingsErr {
        return sealBindingsErr
    }

    specification.SealBindings = sealBindings

    /* resolved once every flag is judged, so a refused invocation opens no pool and journals no warning */
    migrator, migratorErr := instance.resolveMigrator(runtimeInstance)
    if nil != migratorErr {
        return migratorErr
    }

    if false == instance.pgdriverWarningSilenced && true == runsOverPgdriver(migrator.database) {
        warnPgdriverStatementText(runtimeInstance, commandContext, specification.Table)
    }

    /* a non-strict sql_mode keeps an overflowing ciphertext; decrypting only shortens a value */
    var stats migrateStats
    var runErr error

    switch mode {
    case EncryptDatabaseModeEncrypt:
        stats, runErr = migrator.migrateEncrypt(ctx, specification)
    case EncryptDatabaseModeReencrypt:
        stats, runErr = migrator.migrateReencrypt(ctx, specification, targetKey)
    case EncryptDatabaseModeDecrypt:
        stats, runErr = migrator.migrateDecrypt(ctx, specification)
    default:
        return exception.NewError("unknown mode", map[string]any{"mode": mode}, nil)
    }

    processed := stats.rows

    if nil != runErr {
        /* the exit line does not print the cause; escaped, since a driver refusal echoes its values */
        _, _ = fmt.Fprintln(
            commandErrorWriter(commandContext),
            escapeControlCharacters("encrypt database migration failed: "+readableCauseChain(exception.BuildCauseChain(runErr, exception.DefaultCauseChainDepth)), false),
        )

        return exception.NewError(
            "encrypt database migration failed",
            map[string]any{"table": specification.Table, "mode": mode, "processedRows": processed},
            runErr,
        )
    }

    recorded := stats.specification

    _, _ = fmt.Fprintln(
        commandWriter(commandContext),
        escapeControlCharacters(fmt.Sprintf("encrypt database migration finished: table %s, mode %s, %d rows", recorded.Table, mode, processed), false),
    )

    if logger := logging.LoggerFromRuntime(runtimeInstance); nil != logger {
        logger.Info(
            "encrypt database migration finished",
            map[string]any{
                "table":               recorded.Table,
                "mode":                mode,
                "rows":                processed,
                "boundFromUnbound":    stats.boundFromUnbound,
                "sealedFromPlaintext": stats.sealedFromPlaintext,
                "sealBindings":        boundLabels(recorded.SealBindings),
            },
        )
    }

    return nil
}

func (instance *EncryptDatabaseCommand) resolveSealBindings(table string, columns []string, flagValues []string) (map[string]ColumnSealBinding, error) {
    listed := make(map[string]bool, len(columns))
    for _, column := range columns {
        listed[column] = true
    }

    labelByColumn := make(map[string]string, len(flagValues))
    for _, flagValue := range flagValues {
        column, label, paired := strings.Cut(flagValue, "=")
        if false == paired || "" == column || "" == label {
            return nil, exception.NewError("--seal-binding must be column=label", map[string]any{"sealBinding": flagValue}, nil)
        }

        if false == listed[column] {
            return nil, exception.NewError("--seal-binding names a column that is not one of --column", map[string]any{"sealBinding": flagValue, "column": column}, nil)
        }

        if _, repeated := labelByColumn[column]; true == repeated {
            return nil, exception.NewError("--seal-binding names a column twice", map[string]any{"sealBinding": flagValue, "column": column}, nil)
        }

        if _, declared := instance.sealBindingsByLabel[label]; false == declared {
            return nil, exception.NewError("--seal-binding names a label that is not a declared seal binding of this command", map[string]any{"sealBinding": flagValue, "label": label}, nil)
        }

        if canonical := table + "." + column; canonical != label {
            if _, declared := instance.sealBindingsByLabel[canonical]; true == declared {
                return nil, exception.NewError("--seal-binding names a label other than the column's own declared seal binding", map[string]any{"sealBinding": flagValue, "declared": canonical}, nil)
            }
        }

        for boundColumn, boundLabel := range labelByColumn {
            if label == boundLabel {
                return nil, exception.NewError("--seal-binding names one label for two columns", map[string]any{"sealBinding": flagValue, "label": label, "column": boundColumn}, nil)
            }
        }

        labelByColumn[column] = label
    }

    var bindings map[string]ColumnSealBinding

    for _, column := range columns {
        label, named := labelByColumn[column]
        if false == named {
            label = table + "." + column
        }

        bindingConfig, declared := instance.sealBindingsByLabel[label]
        if false == declared {
            /* MySQL folds the case of a column name, the label does not */
            if foldedLabel := instance.declaredLabelFolding(label); "" != foldedLabel {
                return nil, exception.NewError("--table and --column differ only by case from a declared seal binding; spell them as the label does", map[string]any{"column": column, "sealBinding": foldedLabel}, nil)
            }

            continue
        }

        if nil == bindings {
            bindings = make(map[string]ColumnSealBinding, len(columns))
        }

        bindings[column] = ColumnSealBinding{Label: label, UnboundAdmitted: bindingConfig.UnboundAdmitted}
    }

    return bindings, nil
}

func (instance *EncryptDatabaseCommand) declaredLabelFolding(label string) string {
    for declared := range instance.sealBindingsByLabel {
        if true == strings.EqualFold(declared, label) {
            return declared
        }
    }

    return ""
}

func isNilSealBindingReference(reference SealBindingReference) bool {
    if nil == reference {
        return true
    }

    reflected := reflect.ValueOf(reference)

    return reflect.Pointer == reflected.Kind() && true == reflected.IsNil()
}

func boundLabels(sealBindings map[string]ColumnSealBinding) map[string]string {
    labels := make(map[string]string, len(sealBindings))
    for column, columnBinding := range sealBindings {
        labels[column] = columnBinding.Label
    }

    return labels
}

func batchSizeOf(flagValue int) bound.Count {
    if 0 == flagValue {
        return bound.Count{}
    }

    return bound.Of(flagValue)
}

func commandWriter(commandContext *clicontract.CommandContext) io.Writer {
    if false == exception.IsNil(commandContext.Writer) {
        return commandContext.Writer
    }

    return os.Stdout
}

func commandErrorWriter(commandContext *clicontract.CommandContext) io.Writer {
    if false == exception.IsNil(commandContext.ErrWriter) {
        return commandContext.ErrWriter
    }

    return os.Stderr
}

func readableCauseChain(linkList []string) string {
    partList := make([]string, 0, len(linkList))

    for _, link := range linkList {
        if 0 < len(partList) {
            previous := partList[len(partList)-1]
            if previous == link || true == strings.HasSuffix(previous, ": "+link) {
                continue
            }
        }

        partList = append(partList, link)
    }

    return strings.Join(partList, ": ")
}

var _ clicontract.Command = (*EncryptDatabaseCommand)(nil)

func everyColumnNamed(columnList []string) bool {
    if 0 == len(columnList) {
        return false
    }

    for _, column := range columnList {
        if "" == column {
            return false
        }
    }

    return true
}

/* pgdriverPackagePath is bun's PostgreSQL driver, which writes every argument into the statement text */
const pgdriverPackagePath = "github.com/uptrace/bun/driver/pgdriver"

/* pgdriverStatementTextWarning is the run's warning over bun's pgdriver: the plaintext and the seal of each row travel inside the statement text the server shows and logs */
const pgdriverStatementTextWarning = "warning: the database runs over bun's pgdriver, which writes every value into the statement text, so pg_stat_activity and the server's statement log carry the plaintext and the seal of each row; run the migration on pgx, or with the log settings the encrypt README names"

/* pgdriverUnwrapDepth bounds the walk through the wrappers around a database/sql driver */
const pgdriverUnwrapDepth = 8

var driverInterfaceType = reflect.TypeOf((*driver.Driver)(nil)).Elem()

var connectorInterfaceType = reflect.TypeOf((*driver.Connector)(nil)).Elem()

/* runsOverPgdriver answers whether the handle's database/sql driver is bun's pgdriver, also behind a wrapper (otelsql, a logging or metrics driver) that holds the driver or the connector it decorates in a field, to pgdriverUnwrapDepth wrappers; a wrapper that keeps it out of every field, and pgx's simple protocol, which writes the values into the text too, are not seen behind database/sql */
func runsOverPgdriver(database *bun.DB) bool {
    if nil == database || nil == database.DB {
        return false
    }

    return holdsPgdriver(reflect.ValueOf(database.DB.Driver()), pgdriverUnwrapDepth)
}

/* holdsPgdriver reads the value's own type, then every field whose type is a driver.Driver or a driver.Connector, the shape a decorating wrapper keeps its parent in */
func holdsPgdriver(value reflect.Value, depth int) bool {
    for true == value.IsValid() && (reflect.Pointer == value.Kind() || reflect.Interface == value.Kind()) {
        if true == value.IsNil() {
            return false
        }

        value = value.Elem()
    }

    if false == value.IsValid() {
        return false
    }

    if pgdriverPackagePath == value.Type().PkgPath() {
        return true
    }

    if 0 == depth || reflect.Struct != value.Kind() {
        return false
    }

    for index := 0; index < value.NumField(); index++ {
        if false == isDriverOrConnectorType(value.Type().Field(index).Type) {
            continue
        }

        if true == holdsPgdriver(value.Field(index), depth-1) {
            return true
        }
    }

    return false
}

func isDriverOrConnectorType(fieldType reflect.Type) bool {
    for _, candidate := range []reflect.Type{fieldType, reflect.PointerTo(fieldType)} {
        if true == candidate.Implements(driverInterfaceType) || true == candidate.Implements(connectorInterfaceType) {
            return true
        }
    }

    return false
}

func warnPgdriverStatementText(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext, table string) {
    _, _ = fmt.Fprintln(commandErrorWriter(commandContext), pgdriverStatementTextWarning)

    if logger := logging.LoggerFromRuntime(runtimeInstance); nil != logger {
        logger.Warning(pgdriverStatementTextWarning, map[string]any{"table": table, "driver": pgdriverPackagePath})
    }
}
