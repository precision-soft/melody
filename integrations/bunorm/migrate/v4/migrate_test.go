package migrate

import (
    "bytes"
    "context"
    "errors"
    "fmt"
    "io"
    "os"
    "strings"
    "testing"

    "github.com/precision-soft/melody/v4/cli"
    "github.com/precision-soft/melody/v4/exception"
)

func TestUp_ExecutesAllQueriesInOrder(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    buffer := &bytes.Buffer{}

    queries := []Query{
        {Name: "create table", Sql: "CREATE TABLE users (id INTEGER)"},
        {Name: "create index", Sql: "CREATE INDEX users_id ON users (id)"},
    }

    runErr := Up(context.Background(), database, "add_users", queries, RunnerOptions{Writer: buffer, NoColor: true})
    if nil != runErr {
        t.Fatalf("unexpected error: %s", runErr.Error())
    }

    executed := recorder.recordedQueries()
    if 2 != len(executed) {
        t.Fatalf("expected 2 executed queries, got %d (%v)", len(executed), executed)
    }

    if "CREATE TABLE users (id INTEGER)" != executed[0] || "CREATE INDEX users_id ON users (id)" != executed[1] {
        t.Fatalf("queries executed out of order: %v", executed)
    }

    rendered := buffer.String()

    if false == strings.Contains(rendered, "[migration:up] add_users [1/2] executing: create table") {
        t.Fatalf("missing first executing line in %q", rendered)
    }

    if false == strings.Contains(rendered, "[migration:up] add_users [1/2] completed: create table") {
        t.Fatalf("missing first completed line in %q", rendered)
    }

    if false == strings.Contains(rendered, "[migration:up] add_users [2/2] executing: create index") {
        t.Fatalf("missing second executing line in %q", rendered)
    }

    if false == strings.Contains(rendered, "[migration:up] add_users: all 2 queries executed successfully") {
        t.Fatalf("missing success summary in %q", rendered)
    }
}

func TestDown_UsesDownDirection(t *testing.T) {
    database, _ := newFakeBunDatabase()
    buffer := &bytes.Buffer{}

    queries := []Query{{Name: "drop table", Sql: "DROP TABLE users"}}

    runErr := Down(context.Background(), database, "add_users", queries, RunnerOptions{Writer: buffer, NoColor: true})
    if nil != runErr {
        t.Fatalf("unexpected error: %s", runErr.Error())
    }

    if false == strings.Contains(buffer.String(), "[migration:down] add_users [1/1] executing: drop table") {
        t.Fatalf("missing down direction in %q", buffer.String())
    }
}

func TestRunQueries_StopsOnFailureAndReportsQuery(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.execHook = func(query string) error {
        if true == strings.Contains(query, "CREATE INDEX") {
            return errors.New("index already exists")
        }

        return nil
    }

    buffer := &bytes.Buffer{}
    queries := []Query{
        {Name: "create table", Sql: "CREATE TABLE users (id INTEGER)"},
        {Name: "create index", Sql: "CREATE INDEX users_id\n    ON users (id)"},
        {Name: "seed data", Sql: "INSERT INTO users VALUES (1)"},
    }

    runErr := RunQueries(context.Background(), database, "up", "add_users", queries, RunnerOptions{Writer: buffer, NoColor: true})
    if nil == runErr {
        t.Fatal("expected an error when a query fails")
    }

    if false == strings.Contains(runErr.Error(), "migration add_users failed at step 2/3 (create index)") {
        t.Fatalf("error = %q, want step context", runErr.Error())
    }

    executed := recorder.recordedQueries()
    if 2 != len(executed) {
        t.Fatalf("execution did not stop at the failing query: %v", executed)
    }

    rendered := buffer.String()

    if false == strings.Contains(rendered, "[migration:up] add_users [2/3] FAILED: create index") {
        t.Fatalf("missing FAILED line in %q", rendered)
    }

    if false == strings.Contains(rendered, "ERROR: index already exists") {
        t.Fatalf("missing ERROR line in %q", rendered)
    }

    if true == strings.Contains(rendered, "QUERY") || true == strings.Contains(rendered, "CREATE INDEX") {
        t.Fatalf("expected the failing statement left out of the output, since it may carry a secret, got %q", rendered)
    }
}

type sqlStateRefusal struct{}

func (instance sqlStateRefusal) Error() string {
    return "ERROR: syntax error at or near \"IDENTIFIED BY 's3cret'\" (SQLSTATE 42601)"
}

func (instance sqlStateRefusal) SQLState() string {
    return "42601"
}

type fieldedRefusal struct{}

func (instance fieldedRefusal) Error() string {
    return "ERROR #42601 syntax error at or near \"IDENTIFIED BY 's3cret'\""
}

func (instance fieldedRefusal) Field(field byte) string {
    if 'C' == field {
        return "42601"
    }

    return "syntax error at or near \"IDENTIFIED BY 's3cret'\""
}

func TestRunQueries_AServerRefusalKeepsItsCodesAndWithholdsItsMessageEverywhere(t *testing.T) {
    for name, refusal := range map[string]struct {
        err   error
        codes []string
    }{
        "mysql":           {err: errors.New("Error 1064 (42000): You have an error in your SQL syntax near 'IDENTIFIED BY 's3cret''"), codes: []string{"error 1064", "SQLSTATE 42000"}},
        "mysql wrapped":   {err: fmt.Errorf("exec: %w", errors.New("Error 1064: near 'IDENTIFIED BY 's3cret''")), codes: []string{"error 1064"}},
        "pgx":             {err: sqlStateRefusal{}, codes: []string{"SQLSTATE 42601"}},
        "pgdriver fields": {err: fieldedRefusal{}, codes: []string{"SQLSTATE 42601"}},
    } {
        t.Run(name, func(t *testing.T) {
            database, recorder := newFakeBunDatabase()
            recorder.execHook = func(query string) error { return refusal.err }

            buffer := &bytes.Buffer{}
            runErr := RunQueries(context.Background(), database, "up", "add_user", []Query{{Name: "create user", Sql: "CREATE USER app IDENTIFIED BY 's3cret'"}}, RunnerOptions{Writer: buffer, NoColor: true})
            if nil == runErr {
                t.Fatal("expected the refusal")
            }

            rendered := buffer.String() + exception.FromError(runErr).Error()
            for _, link := range []error{runErr, errors.Unwrap(runErr)} {
                rendered += fmt.Sprintf("%+v", link)
            }

            if true == strings.Contains(rendered, "s3cret") {
                t.Fatalf("expected the server's message withheld, got %q", rendered)
            }

            for _, code := range refusal.codes {
                if false == strings.Contains(buffer.String(), code) {
                    t.Fatalf("expected the output to keep %q, got %q", code, buffer.String())
                }
            }

            if false == strings.Contains(buffer.String(), serverMessageWithheld) {
                t.Fatalf("expected the output to say the message is withheld, got %q", buffer.String())
            }
        })
    }
}

func TestRunQueries_NilWriterFallsBackToStdout(t *testing.T) {
    database, _ := newFakeBunDatabase()

    readEnd, writeEnd, pipeErr := os.Pipe()
    if nil != pipeErr {
        t.Fatalf("failed to create pipe: %s", pipeErr.Error())
    }

    originalStdout := os.Stdout
    os.Stdout = writeEnd
    defer func() {
        os.Stdout = originalStdout
    }()

    runErr := RunQueries(
        context.Background(),
        database,
        "up",
        "add_users",
        []Query{{Name: "create table", Sql: "CREATE TABLE users (id INTEGER)"}},
        RunnerOptions{Writer: nil, NoColor: true},
    )

    os.Stdout = originalStdout
    _ = writeEnd.Close()

    captured, readErr := io.ReadAll(readEnd)
    if nil != readErr {
        t.Fatalf("failed to read captured stdout: %s", readErr.Error())
    }

    if nil != runErr {
        t.Fatalf("unexpected error: %s", runErr.Error())
    }

    if false == strings.Contains(string(captured), "all 1 queries executed successfully") {
        t.Fatalf("nil writer did not fall back to stdout, captured %q", string(captured))
    }
}

func TestMigrationPrinter_ColoredOutput(t *testing.T) {
    buffer := &bytes.Buffer{}
    printer := &migrationPrinter{writer: buffer, noColor: false}

    printer.printExecuting("[migration:up] add_users [1/1]", "create table")
    printer.printCompleted("[migration:up] add_users [1/1]", "create table")
    printer.printFailed("[migration:up] add_users [1/1]", "create table", errors.New("boom"))
    printer.printSuccess("up", "add_users", 1)

    rendered := buffer.String()

    if false == strings.Contains(rendered, cli.AnsiCyan+"[migration:up] add_users [1/1]"+cli.AnsiReset+" executing: create table") {
        t.Fatalf("missing colored executing line in %q", rendered)
    }

    if false == strings.Contains(rendered, cli.AnsiGreen+"create table"+cli.AnsiReset) {
        t.Fatalf("missing colored completed query name in %q", rendered)
    }

    if false == strings.Contains(rendered, cli.AnsiRed+"FAILED:"+cli.AnsiReset) {
        t.Fatalf("missing colored FAILED marker in %q", rendered)
    }

    if false == strings.Contains(rendered, cli.AnsiRed+cli.AnsiBold+" ERROR: boom"+cli.AnsiReset) {
        t.Fatalf("missing colored error line in %q", rendered)
    }

    if false == strings.Contains(rendered, cli.AnsiGreen+cli.AnsiBold+"[migration:up] add_users: all 1 queries executed successfully"+cli.AnsiReset) {
        t.Fatalf("missing colored success summary in %q", rendered)
    }
}

func TestRunQueries_EmptySetWarnsInsteadOfReportingSuccess(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    buffer := &bytes.Buffer{}

    runErr := RunQueries(
        context.Background(),
        database,
        "up",
        "20240101000000_create_users",
        nil,
        RunnerOptions{Writer: buffer, NoColor: true},
    )
    if nil != runErr {
        t.Fatalf("expected an empty set to still succeed, got %v", runErr)
    }

    rendered := buffer.String()
    if false == strings.Contains(rendered, "WARNING") {
        t.Fatalf("expected the empty set to be reported as a warning, got %q", rendered)
    }

    if true == strings.Contains(rendered, "executed successfully") {
        t.Fatalf("expected no success line for a set that executed nothing, got %q", rendered)
    }

    if 0 != len(recorder.recordedQueries()) {
        t.Fatalf("expected no statement to reach the database, got %v", recorder.recordedQueries())
    }
}

func TestMigrationPrinter_PrintFailedEscapesForeignText(t *testing.T) {
    buffer := &bytes.Buffer{}
    printer := &migrationPrinter{writer: buffer, noColor: true}

    printer.printFailed(
        "[migration:up] add_users [1/1]",
        "create\rtable",
        errors.New("server said\x1b[2J"),
    )

    rendered := buffer.String()

    if false == strings.Contains(rendered, `create\rtable`) {
        t.Fatalf("expected the query name escaped, got:\n%s", rendered)
    }

    if false == strings.Contains(rendered, `server said\x1b[2J`) {
        t.Fatalf("expected the error text escaped, got:\n%s", rendered)
    }

    if true == strings.Contains(rendered, "\x1b") {
        t.Fatalf("a raw control byte reached the terminal:\n%s", rendered)
    }
}

func TestMigrationPrinter_EscapesTheMigrationNameOnTheEmptyAndSuccessLines(t *testing.T) {
    for _, noColor := range []bool{true, false} {
        buffer := &bytes.Buffer{}
        printer := &migrationPrinter{writer: buffer, noColor: noColor}

        printer.printEmpty("up", "2024\r0101_forged")
        printer.printSuccess("up", "2024\r0101_forged", 1)

        rendered := buffer.String()

        if 2 != strings.Count(rendered, `2024\r0101_forged`) {
            t.Fatalf("noColor=%v: expected the escaped name on both lines, got %q", noColor, rendered)
        }

        if true == strings.Contains(rendered, "\r") {
            t.Fatalf("noColor=%v: a raw carriage return survived: %q", noColor, rendered)
        }
    }
}

func TestRunQueries_ReadsTheOptionCarriedByTheContext(t *testing.T) {
    var carried bytes.Buffer
    ctx := withRunnerOptions(context.Background(), RunnerOptions{Writer: &carried, NoColor: true})

    if runErr := RunQueries(ctx, nil, "up", "20240101000000_probe", nil, RunnerOptions{}); nil != runErr {
        t.Fatalf("run: %v", runErr)
    }

    if false == strings.Contains(carried.String(), "20240101000000_probe") {
        t.Fatalf("expected the run to print on the writer the context carries, got %q", carried.String())
    }
}

func TestRunQueries_EscapesTheMigrationNameInsideThePrefixOfEveryPerQueryLine(t *testing.T) {
    for _, noColor := range []bool{true, false} {
        database, recorder := newFakeBunDatabase()
        recorder.execHook = func(query string) error {
            if true == strings.Contains(query, "CREATE INDEX") {
                return errors.New("index already exists")
            }

            return nil
        }

        buffer := &bytes.Buffer{}
        queries := []Query{
            {Name: "create table", Sql: "CREATE TABLE users (id INTEGER)"},
            {Name: "create index", Sql: "CREATE INDEX users_id ON users (id)"},
        }

        runErr := RunQueries(context.Background(), database, "up", "m\x1b[31mred", queries, RunnerOptions{Writer: buffer, NoColor: noColor})
        if nil == runErr {
            t.Fatalf("noColor=%v: expected the second query to fail", noColor)
        }

        rendered := buffer.String()

        prefixedLines := 4
        if true == noColor {
            prefixedLines = 5
        }

        if prefixedLines != strings.Count(rendered, `[migration:up] m\x1b[31mred [`) {
            t.Fatalf("noColor=%v: expected the escaped name in the prefix of all %d per-query lines, got %q", noColor, prefixedLines, rendered)
        }

        if true == strings.Contains(rendered, "m\x1b[31mred") {
            t.Fatalf("noColor=%v: the raw escape sequence of the migration name reached the writer: %q", noColor, rendered)
        }
    }
}

func TestRunQueries_EscapesTheDirectionOnEveryLine(t *testing.T) {
    database, _ := newFakeBunDatabase()
    buffer := &bytes.Buffer{}
    queries := []Query{{Name: "create table", Sql: "CREATE TABLE users (id INTEGER)"}}

    runErr := RunQueries(context.Background(), database, "up\rinjected", "add_users", queries, RunnerOptions{Writer: buffer, NoColor: true})
    if nil != runErr {
        t.Fatalf("expected the run to succeed, got %v", runErr)
    }

    emptyErr := RunQueries(context.Background(), database, "up\rinjected", "empty", nil, RunnerOptions{Writer: buffer, NoColor: true})
    if nil != emptyErr {
        t.Fatalf("expected the empty run to succeed, got %v", emptyErr)
    }

    rendered := buffer.String()
    if true == strings.Contains(rendered, "\r") {
        t.Fatalf("expected no raw carriage return from the direction, got %q", rendered)
    }
    if 4 != strings.Count(rendered, `[migration:up\rinjected]`) {
        t.Fatalf("expected the escaped direction on all four lines, got %q", rendered)
    }
}

func TestUp_AnOptionWithoutAWriterPrintsUnderTheCommandsPosture(t *testing.T) {
    var commandWriter bytes.Buffer
    ctx := withRunnerOptions(context.Background(), RunnerOptions{Writer: &commandWriter, NoColor: true})

    if upErr := Up(ctx, nil, "probe", nil, RunnerOptions{NoColor: true}); nil != upErr {
        t.Fatalf("expected the empty set to succeed, got %v", upErr)
    }

    if false == strings.Contains(commandWriter.String(), "[migration:up] probe") {
        t.Fatalf("expected the line printed on the command's writer, got %q", commandWriter.String())
    }
}

func TestRunQueries_AZeroOptionFollowsTheCommandsColourPosture(t *testing.T) {
    for _, commandNoColor := range []bool{true, false} {
        var commandWriter bytes.Buffer
        ctx := withRunnerOptions(context.Background(), RunnerOptions{Writer: &commandWriter, NoColor: commandNoColor})

        if runErr := RunQueries(ctx, nil, "up", "probe", nil, RunnerOptions{}); nil != runErr {
            t.Fatalf("expected the empty set to succeed, got %v", runErr)
        }

        if commandNoColor == strings.Contains(commandWriter.String(), "\x1b[") {
            t.Fatalf("command noColor=%v: expected the line to follow the command's colour posture, got %q", commandNoColor, commandWriter.String())
        }
    }
}

func TestRunQueries_AnOptionTurningColourOffWinsOverAColourPosture(t *testing.T) {
    var commandWriter bytes.Buffer
    ctx := withRunnerOptions(context.Background(), RunnerOptions{Writer: &commandWriter})

    if runErr := RunQueries(ctx, nil, "up", "probe", nil, RunnerOptions{NoColor: true}); nil != runErr {
        t.Fatalf("expected the empty set to succeed, got %v", runErr)
    }

    if true == strings.Contains(commandWriter.String(), "\x1b[") {
        t.Fatalf("expected the option's plain output, got %q", commandWriter.String())
    }
}
