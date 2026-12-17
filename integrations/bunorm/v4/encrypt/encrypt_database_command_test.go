package encrypt

import (
    "bytes"
    "context"
    "database/sql"
    "database/sql/driver"
    "errors"
    "fmt"
    "io"
    "os"
    "strings"
    "sync"
    "sync/atomic"
    "testing"
    "time"

    clicontract "github.com/precision-soft/melody/v4/cli/contract"

    "github.com/go-sql-driver/mysql"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect/mysqldialect"

    melodycli "github.com/precision-soft/melody/v4/cli"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/logging"
)

func TestEncryptDatabaseCommand_ConcurrentRunsShareOneResolvedMigrator(t *testing.T) {
    var resolveCount atomic.Int32

    command := NewEncryptDatabaseCommand(
        newFakeCipher(),
        EncryptDatabaseCommandConfig{
            DatabaseFactory: func(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
                resolveCount.Add(1)
                time.Sleep(50 * time.Millisecond)

                return newMysqlDatabase(), nil
            },
        },
    )

    migrators := make(chan *Migrator, 8)

    var waitGroup sync.WaitGroup
    for index := 0; index < 8; index++ {
        waitGroup.Add(1)
        go func() {
            defer waitGroup.Done()

            migrator, resolveErr := command.resolveMigrator(testRuntimeUnder(t.Context()))
            if nil != resolveErr {
                t.Errorf("unexpected resolve error: %v", resolveErr)

                return
            }

            migrators <- migrator
        }()
    }

    waitGroup.Wait()
    close(migrators)

    first := <-migrators
    if nil == first {
        t.Fatal("expected a resolved migrator")
    }

    for migrator := range migrators {
        if first != migrator {
            t.Fatal("expected every concurrent run to share the one memoized migrator")
        }
    }

    if 1 != resolveCount.Load() {
        t.Fatalf("expected the database resolver to run exactly once, ran %d times", resolveCount.Load())
    }
}

func runEncryptDatabaseCommand(t *testing.T, command *EncryptDatabaseCommand, extraArgs []string) error {
    t.Helper()

    return melodycli.DispatchCommand(
        fakeRuntime{},
        command,
        append([]string{command.Name()}, extraArgs...),
        melodycli.DispatchOptions{Writer: io.Discard},
    )
}

func TestEncryptDatabaseCommand_RefusesANegativeBatch(t *testing.T) {
    command := NewEncryptDatabaseCommand(newFakeCipher(), EncryptDatabaseCommandConfig{Database: newMysqlDatabase()})

    runErr := runEncryptDatabaseCommand(t, command, []string{"--table", "accounts", "--column", "iban", "--batch", "-1"})
    if nil == runErr {
        t.Fatalf("expected the negative batch to be refused")
    }

    if false == strings.Contains(runErr.Error(), "--batch must be at least 1") {
        t.Fatalf("expected the refusal to name the flag, got: %v", runErr)
    }

    if "TableSpecification.BatchSize" != exception.LogContext(runErr, exception.LogContextOptions{})["field"] {
        t.Fatalf("expected the refusal to name TableSpecification.BatchSize, got: %v", runErr)
    }
}

func TestEncryptDatabaseCommand_RefusesAMissingTableOrColumnByName(t *testing.T) {
    for _, arguments := range [][]string{
        {},
        {"--table", "accounts"},
        {"--column", "iban"},
        {"--table", "accounts", "--column", ""},
        {"--table", "accounts", "--column", "iban", "--column", ""},
        {"--table", "accounts", "--column", "iban", "--primary-key", ""},
        {"--table", "", "--column", "iban"},
    } {
        command := NewEncryptDatabaseCommand(newFakeCipher(), EncryptDatabaseCommandConfig{Database: newMysqlDatabase()})

        runErr := runEncryptDatabaseCommand(t, command, arguments)
        if nil == runErr {
            t.Fatalf("expected %v to be refused", arguments)
        }

        if false == strings.Contains(runErr.Error(), "--table, --primary-key and at least one --column are required, none of them empty") {
            t.Fatalf("expected the refusal of %v to name the flags, got: %v", arguments, runErr)
        }
    }
}

func TestEncryptDatabaseCommand_CarriesTheProcessedCountOnFailure(t *testing.T) {
    command := NewEncryptDatabaseCommand(newFakeCipher(), EncryptDatabaseCommandConfig{Database: newMysqlDatabase()})

    runErr := runEncryptDatabaseCommand(t, command, []string{"--table", "accounts", "--column", "iban"})
    if nil == runErr {
        t.Fatalf("expected the offline database to fail the run")
    }

    if false == strings.Contains(runErr.Error(), "encrypt database migration failed") {
        t.Fatalf("expected the failure wrap, got: %v", runErr)
    }

    logContext := exception.LogContext(runErr, exception.LogContextOptions{})
    if _, hasProcessed := logContext["processedRows"]; false == hasProcessed {
        t.Fatalf("expected the failure to carry the processed count, got context: %v", logContext)
    }
}

func TestEncryptDatabaseCommand_WritesTheCauseChainOfARefusedRun(t *testing.T) {
    command := NewEncryptDatabaseCommand(
        newFakeCipher(),
        EncryptDatabaseCommandConfig{
            Database: bun.NewDB(sql.OpenDB(refusingConnector{message: "connection refused\r\x1b[2Kforged"}), mysqldialect.New()),
        },
    )
    output := &bytes.Buffer{}
    errorOutput := &bytes.Buffer{}

    var runErr error
    engineCommand := &clicontract.CommandContext{
        Name:      command.Name(),
        Flags:     command.Flags(),
        Writer:    output,
        ErrWriter: errorOutput,
        ExitErrHandler: func(context.Context, *clicontract.CommandContext, error) {
        },
        Action: func(_ context.Context, actionCommand *clicontract.CommandContext) error {
            runErr = command.Run(fakeRuntime{}, actionCommand)

            return runErr
        },
    }
    _ = engineCommand.Run(context.Background(), []string{command.Name(), "--table", "accounts", "--column", "iban"})

    if nil == runErr {
        t.Fatalf("expected the refusing database to fail the run")
    }

    if "encrypt database migration failed" != runErr.Error() {
        t.Fatalf("expected the error to keep its message, got: %v", runErr)
    }

    expected := `encrypt database migration failed: migrate could not take a connection for the run: connection refused\r\x1b[2Kforged` + "\n"
    if expected != errorOutput.String() {
        t.Fatalf("expected the error stream to read %q, got %q", expected, errorOutput.String())
    }

    if 0 != output.Len() {
        t.Fatalf("expected nothing where the command's document goes, got %q", output.String())
    }
}

func TestEncryptDatabaseCommand_ATypedNilErrorWriterFallsBackToStandardError(t *testing.T) {
    var nilBuffer *bytes.Buffer

    for name, errorWriter := range map[string]io.Writer{"untyped nil": nil, "typed nil": nilBuffer} {
        engineCommand := &clicontract.CommandContext{ErrWriter: errorWriter}
        if os.Stderr != commandErrorWriter(engineCommand) {
            t.Fatalf("%s: expected standard error, got %T", name, commandErrorWriter(engineCommand))
        }
    }

    errorOutput := &bytes.Buffer{}
    if errorOutput != commandErrorWriter(&clicontract.CommandContext{ErrWriter: errorOutput}) {
        t.Fatalf("expected the command's own error writer")
    }
}

type refusingConnector struct {
    message string
}

func (instance refusingConnector) Connect(context.Context) (driver.Conn, error) {
    return nil, errors.New(instance.message)
}

func (instance refusingConnector) Driver() driver.Driver {
    return fakeDriver{}
}

func TestEncryptDatabaseCommand_IntegerFlagsParseInBaseTen(t *testing.T) {
    for _, flagName := range []string{"batch"} {
        for spelling, expected := range map[string]int{"010": 10, "08": 8} {
            observed := -1

            engineCommand := &clicontract.CommandContext{
                Name:  "probe",
                Flags: (&EncryptDatabaseCommand{}).Flags(),
                ExitErrHandler: func(context.Context, *clicontract.CommandContext, error) {
                },
                Action: func(_ context.Context, actionCommand *clicontract.CommandContext) error {
                    observed = actionCommand.Int(flagName)

                    return nil
                },
            }

            if runErr := engineCommand.Run(context.Background(), []string{"probe", "--" + flagName + "=" + spelling}); nil != runErr {
                t.Fatalf("expected --%s=%s to parse, got %v", flagName, spelling, runErr)
            }

            if expected != observed {
                t.Fatalf("expected --%s=%s to read as %d, got %d", flagName, spelling, expected, observed)
            }
        }
    }
}

func TestNewEncryptDatabaseCommand_RefusesNeitherOrBothDatabaseFields(t *testing.T) {
    resolver := func(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
        return newMysqlDatabase(), nil
    }

    for name, config := range map[string]EncryptDatabaseCommandConfig{
        "neither": {},
        "both":    {Database: newMysqlDatabase(), DatabaseFactory: resolver},
    } {
        t.Run(name, func(t *testing.T) {
            defer func() {
                recoveredErr, isErr := recover().(error)
                if false == isErr || false == strings.Contains(recoveredErr.Error(), "needs exactly one of a database and a database resolver") {
                    t.Fatalf("expected the exclusive pair refused, got %v", recoveredErr)
                }

                fields := exception.LogContext(recoveredErr, exception.LogContextOptions{})["fields"]
                if "[EncryptDatabaseCommandConfig.Database EncryptDatabaseCommandConfig.DatabaseFactory]" != fmt.Sprintf("%v", fields) {
                    t.Fatalf("expected the two fields named, got %v", fields)
                }
            }()

            NewEncryptDatabaseCommand(newFakeCipher(), config)
        })
    }
}

func TestNewEncryptDatabaseCommand_RefusesANilOrTypedNilCipher(t *testing.T) {
    var typedNil *fakeCipher

    for name, cipher := range map[string]Cipher{"nil": nil, "typed nil": typedNil} {
        t.Run(name, func(t *testing.T) {
            assertPanicsWithMessage(t, "encrypt database command cipher is nil", func() {
                NewEncryptDatabaseCommand(cipher, EncryptDatabaseCommandConfig{Database: newMysqlDatabase()})
            })
        })
    }
}

func TestNewEncryptDatabaseCommand_NamesTheCommand(t *testing.T) {
    defaultNamed := NewEncryptDatabaseCommand(newFakeCipher(), EncryptDatabaseCommandConfig{Database: newMysqlDatabase()})
    if "melody:encrypt:database" != defaultNamed.Name() {
        t.Fatalf("expected the default name, got %q", defaultNamed.Name())
    }

    named := NewEncryptDatabaseCommand(newFakeCipher(), EncryptDatabaseCommandConfig{
        DatabaseFactory: func(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
            return newMysqlDatabase(), nil
        },
        CommandName: "melody:encrypt:database:crm",
    })
    if "melody:encrypt:database:crm" != named.Name() {
        t.Fatalf("expected the given name, got %q", named.Name())
    }
}

func TestNewEncryptDatabaseCommand_BuildsEagerlyFromADatabaseAndLazilyFromAResolver(t *testing.T) {
    eager := NewEncryptDatabaseCommand(newFakeCipher(), EncryptDatabaseCommandConfig{Database: newMysqlDatabase()})
    if nil == eager.migrator {
        t.Fatalf("expected the migrator built at construction from a prebuilt database")
    }

    resolverCalls := 0
    lazy := NewEncryptDatabaseCommand(newFakeCipher(), EncryptDatabaseCommandConfig{
        DatabaseFactory: func(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
            resolverCalls++

            return newMysqlDatabase(), nil
        },
    })
    if nil != lazy.migrator || 0 != resolverCalls {
        t.Fatalf("expected the resolver untouched at construction, got %d calls", resolverCalls)
    }
}

func TestNewEncryptDatabaseCommand_BuildsItsMigratorOverAPostgreSqlDatabase(t *testing.T) {
    command := NewEncryptDatabaseCommand(newFakeCipher(), EncryptDatabaseCommandConfig{Database: newPgSqlDatabase()})
    if nil == command.migrator {
        t.Fatalf("expected the migrator built over a postgresql database")
    }

    if _, isPgSql := command.migrator.migrationDialect().(pgSqlMigrationDialect); false == isPgSql {
        t.Fatalf("expected the postgresql dialect, got %T", command.migrator.migrationDialect())
    }

    assertPanicsWithMessage(t, "migrator requires a mysql or pgsql dialect", func() {
        NewEncryptDatabaseCommand(newFakeCipher(), EncryptDatabaseCommandConfig{Database: newForeignDatabase()})
    })
}

func TestBatchSizeOf_ReadsZeroAsAbsent(t *testing.T) {
    if false == batchSizeOf(0).IsAbsent() {
        t.Fatalf("expected zero to leave the size out")
    }

    if value, isSet := batchSizeOf(7).Value(); true != isSet || 7 != value {
        t.Fatalf("expected a positive flag handed through, got %v %v", value, isSet)
    }
}

func TestEncryptDatabaseCommand_RefusesANegativeBatchBeforeResolvingTheDatabase(t *testing.T) {
    resolverCalls := 0
    command := NewEncryptDatabaseCommand(newFakeCipher(), EncryptDatabaseCommandConfig{
        DatabaseFactory: func(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
            resolverCalls++

            return nil, errors.New("the resolver ran")
        },
    })

    runErr := runEncryptDatabaseCommand(t, command, []string{"--table", "accounts", "--column", "iban", "--batch", "-1"})
    if nil == runErr || false == strings.Contains(runErr.Error(), "--batch must be at least 1") {
        t.Fatalf("expected the flag refusal, got %v", runErr)
    }

    if "TableSpecification.BatchSize" != exception.LogContext(runErr, exception.LogContextOptions{})["field"] {
        t.Fatalf("expected the field named, got %v", runErr)
    }

    if false == strings.Contains(fmt.Sprintf("%v", exception.BuildCauseChain(runErr, 8)), "the limit is below its minimum") {
        t.Fatalf("expected the rule's refusal as the cause, got %v", exception.BuildCauseChain(runErr, 8))
    }

    if 0 != resolverCalls {
        t.Fatalf("expected the resolver untouched, got %d calls", resolverCalls)
    }
}

func TestEncryptDatabaseCommand_BindsADeclaredColumn(t *testing.T) {
    cipherInstance := newRotationCipher(t)
    command, stub := newScriptedNotesCommand(t, cipherInstance, [][]driver.Value{{"1", "plain"}}, SealBindingConfig{Reference: accountsNotesBinding{}, UnboundAdmitted: true})

    if runErr := runCommandLine(t, command, logging.NewNopLogger(), "--table", "accounts", "--column", "notes"); nil != runErr {
        t.Fatalf("unexpected run error: %v", runErr)
    }

    assertBoundSeal(t, cipherInstance, updatedValues(stub)["1"], "plain", "v1", false)
}

func TestEncryptDatabaseCommand_RunsAnUndeclaredColumnUnbound(t *testing.T) {
    cipherInstance := newRotationCipher(t)
    command, stub := newScriptedNotesCommand(t, cipherInstance, [][]driver.Value{{"1", "plain"}}, SealBindingConfig{Reference: defaultSecretBinding{}})

    if runErr := runCommandLine(t, command, logging.NewNopLogger(), "--table", "accounts", "--column", "notes"); nil != runErr {
        t.Fatalf("unexpected run error: %v", runErr)
    }

    if written := updatedValues(stub)["1"]; false == strings.HasPrefix(written, markerPrefix) {
        t.Fatalf("expected an unbound gcm1 seal, got %q", written)
    }
}

func TestEncryptDatabaseCommand_SealBindingFlagNamesTheLabel(t *testing.T) {
    cipherInstance := newRotationCipher(t)
    command, stub := newScriptedNotesCommand(t, cipherInstance, [][]driver.Value{{"1", "plain"}}, SealBindingConfig{Reference: accountsNotesBinding{}})

    if runErr := runCommandLine(t, command, logging.NewNopLogger(), "--table", "accounts_archive", "--column", "notes", "--seal-binding", "notes=accounts.notes"); nil == runErr || false == exception.ChainIs(runErr, ErrUnboundValueRefused) {
        t.Fatalf("expected the flag to carry the declaration's refusal of unbound values onto the plaintext row, got %v", runErr)
    }

    command, stub = newScriptedNotesCommand(t, cipherInstance, [][]driver.Value{{"1", "plain"}}, SealBindingConfig{Reference: accountsNotesBinding{}, UnboundAdmitted: true})

    if runErr := runCommandLine(t, command, logging.NewNopLogger(), "--table", "accounts_archive", "--column", "notes", "--seal-binding", "notes=accounts.notes"); nil != runErr {
        t.Fatalf("unexpected run error: %v", runErr)
    }

    assertBoundSeal(t, cipherInstance, updatedValues(stub)["1"], "plain", "v1", false)
}

func TestEncryptDatabaseCommand_RefusesASealBindingFlagItCannotResolve(t *testing.T) {
    cipherInstance := newRotationCipher(t)

    for name, testCase := range map[string]struct {
        flagValues []string
        message    string
    }{
        "no separator":                        {flagValues: []string{"notes"}, message: "--seal-binding must be column=label"},
        "no column":                           {flagValues: []string{"=accounts.notes"}, message: "--seal-binding must be column=label"},
        "no label":                            {flagValues: []string{"notes="}, message: "--seal-binding must be column=label"},
        "an unlisted column":                  {flagValues: []string{"body=accounts.notes"}, message: "--seal-binding names a column that is not one of --column"},
        "an undeclared label":                 {flagValues: []string{"notes=leads.notes"}, message: "--seal-binding names a label that is not a declared seal binding of this command"},
        "a column twice":                      {flagValues: []string{"notes=accounts.notes", "notes=accounts.notes"}, message: "--seal-binding names a column twice"},
        "another label over the column's own": {flagValues: []string{"notes=accounts.body"}, message: "--seal-binding names a label other than the column's own declared seal binding"},
    } {
        t.Run(name, func(t *testing.T) {
            flagValues := testCase.flagValues
            command, stub := newScriptedNotesCommand(t, cipherInstance, [][]driver.Value{{"1", "plain"}}, SealBindingConfig{Reference: accountsNotesBinding{}}, SealBindingConfig{Reference: accountsBodyBinding{}})

            arguments := []string{"--table", "accounts", "--column", "notes"}
            for _, flagValue := range flagValues {
                arguments = append(arguments, "--seal-binding", flagValue)
            }

            runErr := runCommandLine(t, command, logging.NewNopLogger(), arguments...)
            if nil == runErr || testCase.message != runErr.Error() {
                t.Fatalf("expected %q, got %v", testCase.message, runErr)
            }

            if queries := runQueries(stub); 0 != len(queries) {
                t.Fatalf("expected no query before the refusal, saw %v", queries)
            }
        })
    }
}

func TestEncryptDatabaseCommand_LogsWhatItBound(t *testing.T) {
    cipherInstance := newRotationCipher(t)
    unbound, _ := cipherInstance.Encrypt("unbound", EncryptOptions{})
    command, _ := newScriptedNotesCommand(t, cipherInstance, [][]driver.Value{{"1", "plain"}, {"2", unbound}, {"3", unbound}}, SealBindingConfig{Reference: accountsNotesBinding{}, UnboundAdmitted: true})

    logger := &recordingLogger{}
    if runErr := runCommandLine(t, command, logger, "--table", "accounts", "--column", "notes"); nil != runErr {
        t.Fatalf("unexpected run error: %v", runErr)
    }

    for _, record := range logger.records {
        if "encrypt database migration finished" != record.message {
            continue
        }

        if 3 != record.context["rows"] || 2 != record.context["boundFromUnbound"] || 1 != record.context["sealedFromPlaintext"] {
            t.Fatalf("expected rows 3, boundFromUnbound 2, sealedFromPlaintext 1, got %v", record.context)
        }

        if "map[notes:accounts.notes]" != fmt.Sprint(record.context["sealBindings"]) {
            t.Fatalf("expected the record to name the bound column, got %v", record.context["sealBindings"])
        }

        return
    }

    t.Fatalf("expected the closing record, got %v", logger.records)
}

func TestEncryptDatabaseCommand_RefusesASealBindingWithoutAReference(t *testing.T) {
    var typedNil *pointerBinding

    for name, reference := range map[string]SealBindingReference{"nil": nil, "typed nil": typedNil} {
        t.Run(name, func(t *testing.T) {
            refusalContext := recoverRefusalContext(t, func() {
                NewEncryptDatabaseCommand(newFakeCipher(), EncryptDatabaseCommandConfig{Database: newMysqlDatabase(), SealBindings: []SealBindingConfig{{Reference: accountsNotesBinding{}}, {Reference: reference}}})
            })

            if "EncryptDatabaseCommandConfig.SealBindings" != refusalContext["field"] || 1 != refusalContext["index"] {
                t.Fatalf("expected the refusal to name the field and index 1, got %v", refusalContext)
            }
        })
    }
}

func TestEncryptDatabaseCommand_LogsAnUnboundRunAsBindingNothing(t *testing.T) {
    cipherInstance := newRotationCipher(t)
    command, _ := newScriptedNotesCommand(t, cipherInstance, [][]driver.Value{{"1", "plain"}})

    logger := &recordingLogger{}
    if runErr := runCommandLine(t, command, logger, "--table", "accounts", "--column", "notes"); nil != runErr {
        t.Fatalf("unexpected run error: %v", runErr)
    }

    for _, record := range logger.records {
        if "encrypt database migration finished" == record.message {
            if "map[]" != fmt.Sprint(record.context["sealBindings"]) {
                t.Fatalf("expected no bound column on the record, got %v", record.context["sealBindings"])
            }

            return
        }
    }

    t.Fatalf("expected the closing record, got %v", logger.records)
}

func TestEncryptDatabaseCommand_RefusesAColumnDifferingFromItsLabelByCase(t *testing.T) {
    cipherInstance := newRotationCipher(t)
    command, stub := newScriptedNotesCommand(t, cipherInstance, [][]driver.Value{{"1", "plain"}}, SealBindingConfig{Reference: accountsNotesBinding{}})

    runErr := runCommandLine(t, command, logging.NewNopLogger(), "--table", "accounts", "--column", "NOTES")
    if nil == runErr || "--table and --column differ only by case from a declared seal binding; spell them as the label does" != runErr.Error() {
        t.Fatalf("expected the case refusal, got %v", runErr)
    }

    if queries := runQueries(stub); 0 != len(queries) {
        t.Fatalf("expected no query before the refusal, saw %v", queries)
    }
}

func TestEncryptDatabaseCommand_RefusesALabelDeclaredTwice(t *testing.T) {
    refusalContext := recoverRefusalContext(t, func() {
        NewEncryptDatabaseCommand(newFakeCipher(), EncryptDatabaseCommandConfig{Database: newMysqlDatabase(), SealBindings: []SealBindingConfig{{Reference: accountsNotesBinding{}}, {Reference: accountsNotesBinding{}}}})
    })

    if "EncryptDatabaseCommandConfig.SealBindings" != refusalContext["field"] || 1 != refusalContext["index"] || "accounts.notes" != refusalContext["sealBinding"] {
        t.Fatalf("expected the refusal to name the field, index 1 and the label, got %v", refusalContext)
    }
}

func TestEncryptDatabaseCommand_RefusesOneLabelForTwoColumns(t *testing.T) {
    command, _ := newScriptedNotesCommand(t, newRotationCipher(t), [][]driver.Value{{"1", "plain"}}, SealBindingConfig{Reference: accountsNotesBinding{}})

    _, resolveErr := command.resolveSealBindings("archive", []string{"notes", "body"}, []string{"notes=accounts.notes", "body=accounts.notes"})
    if nil == resolveErr || "--seal-binding names one label for two columns" != resolveErr.Error() {
        t.Fatalf("expected the label named twice refused, got %v", resolveErr)
    }
}

func TestEncryptDatabaseCommand_RefusesAFlagItsModeDoesNotRead(t *testing.T) {
    for message, arguments := range map[string][]string{
        "--target-key is read by mode reencrypt alone": {"--table", "accounts", "--column", "notes", "--mode", "encrypt", "--target-key", "k2"},
        "--deterministic is not read by mode decrypt":  {"--table", "accounts", "--column", "notes", "--mode", "decrypt", "--deterministic"},
    } {
        command, _ := newScriptedNotesCommand(t, newRotationCipher(t), [][]driver.Value{{"1", "plain"}})

        runErr := runCommandLine(t, command, logging.NewNopLogger(), arguments...)
        if nil == runErr || message != runErr.Error() {
            t.Fatalf("expected %q, got %v", message, runErr)
        }
    }
}

func TestEncryptDatabaseCommand_TheErrorStreamOfARefusedDecryptWriteHoldsTheNumberNotTheValue(t *testing.T) {
    cipherInstance := NewCipher(NewStaticKeyProvider(KeyRing{CurrentKeyId: "v1", Keys: map[string][]byte{"v1": newKey(1)}}), CipherConfig{})
    sealed, sealErr := cipherInstance.Encrypt("secret plaintext", EncryptOptions{})
    if nil != sealErr {
        t.Fatalf("seal: %v", sealErr)
    }

    command, stub := newScriptedNotesCommand(t, cipherInstance, [][]driver.Value{{"1", sealed}})
    stub.execErr = &mysql.MySQLError{Number: 1062, SQLState: [5]byte{'2', '3', '0', '0', '0'}, Message: "Duplicate entry 'secret plaintext' for key 'notes'"}

    errorOutput := &bytes.Buffer{}
    engineCommand := &clicontract.CommandContext{
        Name:      command.Name(),
        Flags:     command.Flags(),
        Writer:    &bytes.Buffer{},
        ErrWriter: errorOutput,
        ExitErrHandler: func(context.Context, *clicontract.CommandContext, error) {
        },
        Action: func(_ context.Context, actionCommand *clicontract.CommandContext) error {
            return command.Run(fakeRuntime{}, actionCommand)
        },
    }
    _ = engineCommand.Run(context.Background(), []string{command.Name(), "--table", "accounts", "--column", "notes", "--mode", "decrypt"})

    if true == strings.Contains(errorOutput.String(), "secret plaintext") || false == strings.Contains(errorOutput.String(), "1062 (23000)") {
        t.Fatalf("expected the error stream to hold the number and not the value, got %q", errorOutput.String())
    }
}

func TestEncryptDatabaseCommand_OnPostgreSqlTheErrorStreamOfARefusedDecryptWriteHoldsTheSqlStateNotTheValue(t *testing.T) {
    cipherInstance := NewCipher(NewStaticKeyProvider(KeyRing{CurrentKeyId: "v1", Keys: map[string][]byte{"v1": newKey(1)}}), CipherConfig{})
    sealed, sealErr := cipherInstance.Encrypt("secret plaintext", EncryptOptions{})
    if nil != sealErr {
        t.Fatalf("seal: %v", sealErr)
    }

    migrator, stub := newScriptedMigrator(t, nil)
    onPgSql(migrator)
    responses := pgSqlGoldenResponses(sealed)
    for index, response := range responses {
        if "ORDER BY" == response.fragment {
            responses[index] = scriptedSqlResponse{fragment: "ORDER BY", columns: []string{"id", "notes"}, rows: [][]driver.Value{{int64(1), sealed}}}
        }
    }
    stub.responses = responses
    stub.execErr = fieldedServerError{fields: map[byte]string{'C': "23514", 'M': "new row violates check constraint with 'secret plaintext'"}}

    command := NewEncryptDatabaseCommand(cipherInstance, EncryptDatabaseCommandConfig{Database: migrator.database})
    errorOutput := &bytes.Buffer{}
    engineCommand := &clicontract.CommandContext{
        Name:      command.Name(),
        Flags:     command.Flags(),
        Writer:    &bytes.Buffer{},
        ErrWriter: errorOutput,
        ExitErrHandler: func(context.Context, *clicontract.CommandContext, error) {
        },
        Action: func(_ context.Context, actionCommand *clicontract.CommandContext) error {
            return command.Run(fakeRuntime{}, actionCommand)
        },
    }
    _ = engineCommand.Run(context.Background(), []string{command.Name(), "--table", "accounts", "--column", "notes", "--mode", "decrypt"})

    if true == strings.Contains(errorOutput.String(), "secret plaintext") || false == strings.Contains(errorOutput.String(), "SQLSTATE 23514") {
        t.Fatalf("expected the error stream to hold the SQLSTATE and not the value, got %q", errorOutput.String())
    }
}

func TestEncryptDatabaseCommand_LogsTheStoredSpelling(t *testing.T) {
    cipherInstance := newRotationCipher(t)
    sealed, _ := cipherInstance.Encrypt("sealed", EncryptOptions{})

    for mode, testCase := range map[string]struct {
        rows      [][]driver.Value
        arguments []string
    }{
        "encrypt":   {rows: [][]driver.Value{{"1", "plain"}}, arguments: []string{"--mode", "encrypt"}},
        "reencrypt": {rows: [][]driver.Value{{"1", sealed}}, arguments: []string{"--mode", "reencrypt", "--target-key", "v2"}},
        "decrypt":   {rows: [][]driver.Value{{"1", sealed}}, arguments: []string{"--mode", "decrypt"}},
    } {
        t.Run(mode, func(t *testing.T) {
            command, _ := newScriptedNotesCommand(t, cipherInstance, testCase.rows, SealBindingConfig{Reference: capitalisedNotesBinding{}, UnboundAdmitted: true})

            logger := &recordingLogger{}
            if runErr := runCommandLine(t, command, logger, append([]string{"--table", "Accounts", "--column", "Notes"}, testCase.arguments...)...); nil != runErr {
                t.Fatalf("unexpected run error: %v", runErr)
            }

            for _, record := range logger.records {
                if "encrypt database migration finished" != record.message {
                    continue
                }

                if "map[notes:Accounts.Notes]" != fmt.Sprint(record.context["sealBindings"]) {
                    t.Fatalf("expected the bound column in its stored spelling on the record, got %v", record.context["sealBindings"])
                }

                return
            }

            t.Fatalf("expected the closing record, got %v", logger.records)
        })
    }
}

type capitalisedNotesBinding struct {
    DefaultCipherReference
}

func (instance capitalisedNotesBinding) SealBinding() string {
    return "Accounts.Notes"
}

func TestEncryptDatabaseCommand_ASuccessfulRunWritesWhatItDidToTheCommandsWriter(t *testing.T) {
    cipherInstance := newRotationCipher(t)
    command, _ := newScriptedNotesCommand(t, cipherInstance, [][]driver.Value{{"1", "plain"}, {"2", "other"}})

    output := &bytes.Buffer{}
    if runErr := runCommandLineTo(t, output, command, &recordingLogger{}, "--table", "accounts", "--column", "notes"); nil != runErr {
        t.Fatalf("unexpected run error: %v", runErr)
    }

    if false == strings.Contains(output.String(), "encrypt database migration finished") || false == strings.Contains(output.String(), "accounts") || false == strings.Contains(output.String(), "2 rows") {
        t.Fatalf("expected the success line naming the table and the rows, got %q", output.String())
    }
}

func TestNewMigrator_RefusesATypedNilCipher(t *testing.T) {
    migrator, _ := newScriptedMigrator(t, scriptedNotesTable(nil))

    defer func() {
        if nil == recover() {
            t.Fatal("expected a typed-nil cipher refused at construction")
        }
    }()

    var typedNil *aes256Cipher
    NewMigrator(migrator.database, typedNil)
}

func TestNewEncryptDatabaseCommand_RefusesAMalformedCipherChainNamingItsArgument(t *testing.T) {
    cycling := &unwrappingCipher{}
    cycling.inner = &unwrappingCipher{inner: cycling}

    resolver := func(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
        return newMysqlDatabase(), nil
    }

    for name, cipherInstance := range map[string]Cipher{
        "cycle":    cycling,
        "too deep": newUnwrappingChain(NewCipher(NewStaticKeyProvider(KeyRing{CurrentKeyId: "v1", Keys: map[string][]byte{"v1": newKey(1)}}), CipherConfig{}), maxCipherUnwrapDepth+1),
    } {
        refusal := recoverRefusalContext(t, func() {
            NewEncryptDatabaseCommand(cipherInstance, EncryptDatabaseCommandConfig{DatabaseFactory: resolver})
        })
        if "cipher" != refusal["argument"] || nil == refusal["chain"] {
            t.Fatalf("%s: expected the command refused naming its cipher and the chain, got %v", name, refusal)
        }
    }
}

func TestRunsOverPgdriver_AnswersFalseForAHandleOnAnotherDriver(t *testing.T) {
    database := bun.NewDB(sql.OpenDB(refusingConnector{message: "unused"}), mysqldialect.New())
    t.Cleanup(func() { _ = database.Close() })

    if true == runsOverPgdriver(nil) || true == runsOverPgdriver(database) {
        t.Fatal("expected a nil handle and a handle on another driver not read as pgdriver")
    }
}

func TestModule_HandsThePgdriverWarningDoorToEveryCommand(t *testing.T) {
    database := bun.NewDB(sql.OpenDB(refusingConnector{message: "unused"}), mysqldialect.New())
    t.Cleanup(func() { _ = database.Close() })

    for _, silenced := range []bool{false, true} {
        module := NewModule(ModuleConfig{PgdriverWarningSilenced: silenced})
        resolver := func(runtimeInstance containercontract.Runtime) (*bun.DB, error) { return database, nil }

        for _, command := range []clicontract.Command{
            module.buildCommand(database, nil, commandCipher{cipher: newFakeCipher()}, "", "melody:encrypt:database", nil),
            module.buildCommand(nil, resolver, commandCipher{cipher: newFakeCipher()}, "archive", "melody:encrypt:database:archive", nil),
        } {
            if silenced != command.(*EncryptDatabaseCommand).pgdriverWarningSilenced {
                t.Fatalf("expected the command's pgdriver warning silenced %v", silenced)
            }
        }
    }
}

func TestEncryptDatabaseCommand_OnMySql_ARepeatedRotationLeavesADeterministicColumnByteIdenticalAndSearchable(t *testing.T) {
    table := "encrypt_command_repeated_rotation_probe"
    plaintexts := []string{"alice@example.com", "bob@example.com", "carol@example.com"}
    database := liveMySqlProbeTable(t, table, "CREATE TABLE "+table+" (id BIGINT NOT NULL PRIMARY KEY, secret TEXT NOT NULL)", plaintexts)

    cipher := NewCipher(NewStaticKeyProvider(KeyRing{CurrentKeyId: "v1", Keys: map[string][]byte{"v1": newKey(1), "v2": newKey(2)}}), CipherConfig{})
    command := NewEncryptDatabaseCommand(cipher, EncryptDatabaseCommandConfig{Database: database})
    base := []string{command.Name(), "--table=" + table, "--column=secret"}

    runCommand := func(arguments ...string) {
        t.Helper()

        if runErr := runEncryptCommand(t, command, append(append([]string{}, base...), arguments...)); nil != runErr {
            t.Fatalf("run %v: %v", arguments, runErr)
        }
    }

    assertSearchable := func(values []string, keyId string, searchable bool) {
        t.Helper()

        for index, plaintext := range plaintexts {
            if storedKeyId, _, _ := keyIdOf(values[index]); keyId != storedKeyId {
                t.Fatalf("expected row %d under %s, got %q", index+1, keyId, storedKeyId)
            }

            if opened, decryptErr := cipher.Decrypt(values[index]); nil != decryptErr || plaintext != opened {
                t.Fatalf("expected row %d to decrypt to %q, got %q %v", index+1, plaintext, opened, decryptErr)
            }

            if searchable != deterministicCandidateMatches(t, cipher, plaintext, values[index]) {
                t.Fatalf("expected row %d searchable %t", index+1, searchable)
            }
        }
    }

    runCommand("--deterministic")
    runCommand("--mode="+EncryptDatabaseModeReencrypt, "--target-key=v2")
    rotated := liveMySqlProbeValues(t, database, table)
    assertSearchable(rotated, "v2", true)

    runCommand("--mode="+EncryptDatabaseModeReencrypt, "--target-key=v2")
    repeated := liveMySqlProbeValues(t, database, table)
    for index := range plaintexts {
        if rotated[index] != repeated[index] {
            t.Fatalf("expected the repeated rotation to leave row %d byte-identical, got %q after %q", index+1, repeated[index], rotated[index])
        }
    }

    runCommand("--mode="+EncryptDatabaseModeReencrypt, "--target-key=v2", "--"+EncryptDatabaseRandomizeFlagName)
    randomized := liveMySqlProbeValues(t, database, table)
    assertSearchable(randomized, "v2", false)
}

func TestEncryptDatabaseCommand_RefusesItsFlagsBeforeTheResolverRuns(t *testing.T) {
    for name, arguments := range map[string][]string{
        "randomize with deterministic": {"--table=accounts", "--column=email", "--mode=" + EncryptDatabaseModeReencrypt, "--target-key=v2", "--" + EncryptDatabaseRandomizeFlagName, "--" + EncryptDatabaseDeterministicFlagName},
        "randomize outside reencrypt":  {"--table=accounts", "--column=email", "--" + EncryptDatabaseRandomizeFlagName},
        "an unknown mode":              {"--table=accounts", "--column=email", "--mode=rotate"},
        "no table":                     {"--column=email"},
    } {
        resolveCount := 0
        command := NewEncryptDatabaseCommand(newFakeCipher(), EncryptDatabaseCommandConfig{
            DatabaseFactory: func(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
                resolveCount = resolveCount + 1

                return newMysqlDatabase(), nil
            },
        })

        if runErr := runEncryptCommand(t, command, append([]string{command.Name()}, arguments...)); nil == runErr {
            t.Fatalf("%s: expected the run refused", name)
        }

        if 0 != resolveCount {
            t.Fatalf("%s: expected the resolver untouched by a refused invocation, got %d calls", name, resolveCount)
        }
    }
}

func TestEncryptDatabaseCommand_AResolverAnsweringNoDatabaseAndNoErrorIsRefusedNamingTheField(t *testing.T) {
    command := NewEncryptDatabaseCommand(newFakeCipher(), EncryptDatabaseCommandConfig{
        DatabaseFactory: func(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
            return nil, nil
        },
    })

    runErr := runEncryptCommand(t, command, []string{command.Name(), "--table=accounts", "--column=email"})

    var exceptionErr *exception.Error
    if false == errors.As(runErr, &exceptionErr) || "EncryptDatabaseCommandConfig.DatabaseFactory" != exceptionErr.Context()["field"] {
        t.Fatalf("expected the nil database refused naming the resolver, got %v", runErr)
    }
}
