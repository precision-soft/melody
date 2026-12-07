package migrate

import (
    "context"
    "errors"
    "fmt"
    "io"
    "os"
    "regexp"

    "github.com/precision-soft/melody/v4/cli"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/uptrace/bun"
)

type Query struct {
    Name string
    Sql  string
}

/* RunnerOptions shapes the per-query lines a migration prints: Writer, the run's own writer when left out — the posture the migrate command put on the context, else standard output; NoColor, true to print without colour, false to follow the run's posture. The zero value prints as the command prints. */
type RunnerOptions struct {
    Writer  io.Writer
    NoColor bool
}

/* runnerOptionContextKey is the key under which a migrate command hands its parsed posture to the migrations it runs. A generated migration's signature is fixed by bun as (ctx, db) and cannot receive the parsed flags any other way, and bun passes the command's context into every migration unchanged, so the context is the one channel that reaches the migration and belongs to that run alone. */
type runnerOptionContextKey struct{}

/* emptyMigrationWarnerContextKey is the key under which a migrate command hands RunQueries the door an empty migration's warning goes through when the command's writer is discarded, under --format=json, so the machine document still carries it. It rides the context beside the option rather than inside it, since a function field would make RunnerOptions incomparable. */
type emptyMigrationWarnerContextKey struct{}

func withEmptyMigrationWarner(ctx context.Context, warn func(message string)) context.Context {
    return context.WithValue(ctx, emptyMigrationWarnerContextKey{}, warn)
}

func emptyMigrationWarnerFromContext(ctx context.Context) func(message string) {
    if nil == ctx {
        return nil
    }

    warn, _ := ctx.Value(emptyMigrationWarnerContextKey{}).(func(message string))

    return warn
}

/* withRunnerOptions returns a context carrying the option RunQueries reads first; the migrate commands derive it from their parsed flags and run the migrator under it. */
func withRunnerOptions(ctx context.Context, options RunnerOptions) context.Context {
    return context.WithValue(ctx, runnerOptionContextKey{}, options)
}

/* runnerOptionsFromContext answers the option a migrate command put on the context, and false when the context carries none — a migration invoked outside any command, or one that dropped the context it receives. */
func runnerOptionsFromContext(ctx context.Context) (RunnerOptions, bool) {
    if nil == ctx {
        return RunnerOptions{}, false
    }

    option, present := ctx.Value(runnerOptionContextKey{}).(RunnerOptions)

    return option, present
}

/* RunQueries executes the queries in order, printing each under the direction and the migration's name, and stops at the first failure naming the step. The posture is the option's where set, the command's otherwise: a migration passes on the context it is given, which carries the command's writer and colour, and one that drops it prints to standard output. It takes that context, never a runtime, since its caller is a bun migration function, whose signature is bun's. */
func RunQueries(ctx context.Context, database *bun.DB, direction string, migrationName string, queries []Query, options RunnerOptions) error {
    commandOption, _ := runnerOptionsFromContext(ctx)

    /* an option that names no writer takes the one the command prints under, so a migration that passes its own option to set the colour alone does not print its per-query lines past the writer its command chose, into the middle of a --format=json document */
    writer := options.Writer
    if nil == writer {
        writer = commandOption.Writer
    }
    if nil == writer {
        writer = os.Stdout
    }
    total := len(queries)
    printer := &migrationPrinter{writer: writer, noColor: true == options.NoColor || true == commandOption.NoColor, warn: emptyMigrationWarnerFromContext(ctx)}

    /* an empty set is almost always a builder that produced nothing, and the migrator marks it applied, so the run warns instead of reading as if queries ran */
    if 0 == total {
        printer.printEmpty(direction, migrationName)

        return nil
    }

    /* the author's migration name is escaped once for every line that prints the prefix */
    escapedMigrationName := escapeControlCharacters(migrationName, false)

    for index, query := range queries {
        step := index + 1
        prefix := fmt.Sprintf("[migration:%s] %s [%d/%d]", escapeControlCharacters(direction, false), escapedMigrationName, step, total)

        printer.printExecuting(prefix, query.Name)

        if _, execErr := database.ExecContext(ctx, query.Sql); nil != execErr {
            failure := withheldServerMessage(execErr)
            printer.printFailed(prefix, query.Name, failure)

            return exception.NewError(
                fmt.Sprintf("migration %s failed at step %d/%d (%s)", migrationName, step, total, query.Name),
                map[string]any{"migration": migrationName, "direction": direction, "step": step, "total": total, "query": query.Name},
                failure,
            )
        }

        printer.printCompleted(prefix, query.Name)
    }

    printer.printSuccess(direction, migrationName, total)

    return nil
}

/* serverMessageWithheld stands where a server refusal of a migration statement carried its own message, which may quote the statement and a credential in it */
const serverMessageWithheld = "the server's message is withheld: it may quote the statement"

const pgSqlSqlStateField = 'C'

var mySqlServerErrorPattern = regexp.MustCompile(`^Error (\d+)(?: \(([0-9A-Z]{5})\))?: `)

/* withheldServerMessage answers a server refusal with its error code and SQLSTATE and without its message: a PostgreSQL error read through its SQLState or its fields, a MySQL one through the number and SQLSTATE its text opens with; any other failure, which quotes no statement, is answered as it is */
func withheldServerMessage(execErr error) error {
    var stateErr interface{ SQLState() string }
    if true == errors.As(execErr, &stateErr) {
        return withheldRefusal(map[string]any{"sqlState": stateErr.SQLState()})
    }

    var fieldedErr interface{ Field(field byte) string }
    if true == errors.As(execErr, &fieldedErr) {
        return withheldRefusal(map[string]any{"sqlState": fieldedErr.Field(pgSqlSqlStateField)})
    }

    for link := execErr; nil != link; link = errors.Unwrap(link) {
        if match := mySqlServerErrorPattern.FindStringSubmatch(link.Error()); nil != match {
            return withheldRefusal(map[string]any{"mysqlErrorNumber": match[1], "sqlState": match[2]})
        }
    }

    return execErr
}

func withheldRefusal(codes map[string]any) error {
    message := "the server refused the statement"
    if number, _ := codes["mysqlErrorNumber"].(string); "" != number {
        message += ", error " + number
    }

    if sqlState, _ := codes["sqlState"].(string); "" != sqlState {
        message += ", SQLSTATE " + sqlState
    }

    return exception.NewError(message+"; "+serverMessageWithheld, codes, nil)
}

/* Up is RunQueries in the up direction, on the context of the bun migration function that calls it. */
func Up(ctx context.Context, database *bun.DB, migrationName string, queries []Query, options RunnerOptions) error {
    return RunQueries(ctx, database, "up", migrationName, queries, options)
}

/* Down is RunQueries in the down direction, on the context of the bun migration function that calls it. */
func Down(ctx context.Context, database *bun.DB, migrationName string, queries []Query, options RunnerOptions) error {
    return RunQueries(ctx, database, "down", migrationName, queries, options)
}

type migrationPrinter struct {
    writer  io.Writer
    noColor bool
    /* warn receives the empty migration's warning in place of the writer, set by a command whose writer is discarded under --format=json */
    warn func(message string)
}

func (instance *migrationPrinter) printExecuting(prefix string, queryName string) {
    escapedQueryName := escapeControlCharacters(queryName, false)

    if true == instance.noColor {
        _, _ = fmt.Fprintf(instance.writer, "%s executing: %s\n", prefix, escapedQueryName)
        return
    }

    _, _ = fmt.Fprintf(instance.writer, "%s%s%s executing: %s\n", cli.AnsiCyan, prefix, cli.AnsiReset, escapedQueryName)
}

func (instance *migrationPrinter) printCompleted(prefix string, queryName string) {
    escapedQueryName := escapeControlCharacters(queryName, false)

    if true == instance.noColor {
        _, _ = fmt.Fprintf(instance.writer, "%s completed: %s\n", prefix, escapedQueryName)
        return
    }

    _, _ = fmt.Fprintf(instance.writer, "%s%s%s completed: %s%s%s\n", cli.AnsiCyan, prefix, cli.AnsiReset, cli.AnsiGreen, escapedQueryName, cli.AnsiReset)
}

/* printFailed names the step and the error, never the statement, which may carry a secret into a CI or deploy log, a server refusal arriving with its message withheld; the error text came off the wire and is escaped before the terminal sees it */
func (instance *migrationPrinter) printFailed(prefix string, queryName string, failure error) {
    escapedQueryName := escapeControlCharacters(queryName, false)
    escapedErrorMessage := escapeControlCharacters(failure.Error(), false)

    if true == instance.noColor {
        _, _ = fmt.Fprintf(instance.writer, "%s FAILED: %s\n", prefix, escapedQueryName)
        _, _ = fmt.Fprintf(instance.writer, "%s ERROR: %s\n", prefix, escapedErrorMessage)
        return
    }

    _, _ = fmt.Fprintf(instance.writer, "%s%s%s %sFAILED:%s %s\n",
        cli.AnsiCyan, prefix, cli.AnsiReset,
        cli.AnsiRed, cli.AnsiReset,
        escapedQueryName,
    )
    _, _ = fmt.Fprintf(instance.writer, "%s%s ERROR: %s%s\n",
        cli.AnsiRed, cli.AnsiBold, escapedErrorMessage, cli.AnsiReset,
    )
}

func (instance *migrationPrinter) printEmpty(direction string, migrationName string) {
    message := fmt.Sprintf("[migration:%s] %s: WARNING no queries to execute; the migration is marked applied without running anything", escapeControlCharacters(direction, false), escapeControlCharacters(migrationName, false))

    if nil != instance.warn {
        instance.warn(message)

        return
    }

    if true == instance.noColor {
        _, _ = fmt.Fprintf(instance.writer, "%s\n", message)
        return
    }

    _, _ = fmt.Fprintf(instance.writer, "%s%s%s%s\n", cli.AnsiYellow, cli.AnsiBold, message, cli.AnsiReset)
}

func (instance *migrationPrinter) printSuccess(direction string, migrationName string, total int) {
    message := fmt.Sprintf("[migration:%s] %s: all %d queries executed successfully", escapeControlCharacters(direction, false), escapeControlCharacters(migrationName, false), total)

    if true == instance.noColor {
        _, _ = fmt.Fprintf(instance.writer, "%s\n", message)
        return
    }

    _, _ = fmt.Fprintf(instance.writer, "%s%s%s%s\n", cli.AnsiGreen, cli.AnsiBold, message, cli.AnsiReset)
}
