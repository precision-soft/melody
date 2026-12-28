package encrypt

import (
    "context"
    "database/sql"
    "slices"
    "sort"
    "strings"

    "github.com/precision-soft/melody/v4/exception"
)

/* sqlSession is what the run asks the database through: the pool, or one connection pinned for a whole run, so the sql_mode the judge reads is the one the writes run under */
type sqlSession interface {
    QueryContext(ctx context.Context, query string, arguments ...any) (*sql.Rows, error)
    ExecContext(ctx context.Context, query string, arguments ...any) (sql.Result, error)
}

/* scanRow reads the first row through QueryContext, so a session's context guard covers a single-row read as well */
func scanRow(ctx context.Context, queries sqlSession, query string, arguments []any, targets ...any) error {
    rows, queryErr := queries.QueryContext(ctx, query, arguments...)
    if nil != queryErr {
        return queryErr
    }
    defer rows.Close()

    if false == rows.Next() {
        if rowsErr := rows.Err(); nil != rowsErr {
            return rowsErr
        }

        return sql.ErrNoRows
    }

    if scanErr := rows.Scan(targets...); nil != scanErr {
        return scanErr
    }

    return rows.Close()
}

func (instance *Migrator) queries() sqlSession {
    if nil != instance.session {
        return instance.migrationDialect().session(instance.session)
    }

    return instance.migrationDialect().session(instance.database.DB)
}

/* pinSession answers a copy of the migrator whose every query runs on one connection of the pool, and the release that hands it back */
func (instance *Migrator) pinSession(ctx context.Context) (*Migrator, func(), error) {
    connection, connectionErr := instance.database.DB.Conn(ctx)
    if nil != connectionErr {
        return nil, nil, exception.NewError("migrate could not take a connection for the run", nil, connectionErr)
    }

    /* a pinned connection gets no bad-connection retry from the pool, so a stale one, closed by the server while idle, is traded once for a fresh one before anything is judged */
    if pingErr := connection.PingContext(ctx); nil != pingErr {
        _ = connection.Close()

        connection, connectionErr = instance.database.DB.Conn(ctx)
        if nil != connectionErr {
            return nil, nil, exception.NewError("migrate could not take a connection for the run", nil, connectionErr)
        }
    }

    pinned := *instance
    pinned.session = connection

    return &pinned, func() { _ = connection.Close() }, nil
}

/* judgeSpecificationAgainstTheSchema runs before the capacity check and the first row: it answers the specification in the spelling the table stores, the key proved unique and never NULL, and the session the dialect requires. */
func (instance *Migrator) judgeSpecificationAgainstTheSchema(ctx context.Context, specification TableSpecification, mode string) (TableSpecification, error) {
    if "" == specification.Table || "" == specification.PrimaryKey || 0 == len(specification.Columns) {
        return specification, exception.NewError("migrate specification needs a table, primary key and at least one column", nil, nil)
    }

    migrationDialect := instance.migrationDialect()
    if identifierErr := migrationDialect.judgeIdentifiers(specification); nil != identifierErr {
        return specification, identifierErr
    }

    if connectionErr := migrationDialect.judgeConnection(ctx, instance.queries(), specification); nil != connectionErr {
        return specification, connectionErr
    }

    relation, relationErr := migrationDialect.resolveRelation(ctx, instance.queries(), specification.Table)
    if nil != relationErr {
        return specification, relationErr
    }
    instance.relation = relation

    nullableByColumn, columnsErr := instance.tableColumns(ctx, specification.Table)
    if nil != columnsErr {
        return specification, columnsErr
    }

    spelling := newStoredSpelling(nullableByColumn)

    resolve := func(column string, field string) (string, error) {
        return spelling.resolve(specification.Table, column, field)
    }

    resolved := specification
    primaryKey, primaryKeyErr := resolve(specification.PrimaryKey, "TableSpecification.PrimaryKey")
    if nil != primaryKeyErr {
        return specification, primaryKeyErr
    }
    resolved.PrimaryKey = primaryKey

    resolved.Columns = make([]string, 0, len(specification.Columns))
    seen := make(map[string]string, len(specification.Columns))
    for _, column := range specification.Columns {
        stored, columnErr := resolve(column, "TableSpecification.Columns")
        if nil != columnErr {
            return specification, columnErr
        }

        if first, duplicate := seen[stored]; true == duplicate {
            return specification, exception.NewError("migrate names the column "+stored+" twice", map[string]any{"table": specification.Table, "column": stored, "spelledAs": []string{first, column}, "field": "TableSpecification.Columns"}, nil)
        }

        seen[stored] = column
        resolved.Columns = append(resolved.Columns, stored)
    }

    if 0 < len(specification.SealBindings) {
        resolved.SealBindings = make(map[string]ColumnSealBinding, len(specification.SealBindings))
        boundAs := make(map[string]string, len(specification.SealBindings))
        for column, binding := range specification.SealBindings {
            stored, bindingErr := resolve(column, "TableSpecification.SealBindings")
            if nil != bindingErr {
                return specification, bindingErr
            }

            /* two keys naming one stored column would keep the binding map iteration picks, a different one on another run */
            if first, duplicate := boundAs[stored]; true == duplicate {
                return specification, exception.NewError("migrate binds the column "+stored+" twice", map[string]any{"table": specification.Table, "column": stored, "spelledAs": []string{first, column}, "field": "TableSpecification.SealBindings"}, nil)
            }

            boundAs[stored] = column
            resolved.SealBindings[stored] = binding
        }
    }

    if keyErr := instance.judgeTheKey(ctx, resolved.Table, resolved.PrimaryKey, nullableByColumn[resolved.PrimaryKey], spelling); nil != keyErr {
        return specification, keyErr
    }

    binaryKey, sessionErr := migrationDialect.judgeSession(ctx, instance, resolved, mode)
    if nil != sessionErr {
        return specification, sessionErr
    }
    instance.binaryKey = binaryKey

    return resolved, nil
}

/* tableColumns answers whether each column of the table admits NULL, keyed by its stored spelling */
func (instance *Migrator) tableColumns(ctx context.Context, table string) (map[string]bool, error) {
    rows, queryErr := instance.queries().QueryContext(
        ctx,
        instance.migrationDialect().tableColumnsQuery(),
        instance.migrationDialect().relationArgument(table, instance.relationOf(table)),
    )
    if nil != queryErr {
        return nil, exception.NewError("migrate column lookup failed", map[string]any{"table": table}, queryErr)
    }
    defer rows.Close()

    nullableByColumn := map[string]bool{}
    for rows.Next() {
        var column string
        var nullable string
        if scanErr := rows.Scan(&column, &nullable); nil != scanErr {
            return nil, exception.NewError("migrate column lookup failed", map[string]any{"table": table}, scanErr)
        }

        nullableByColumn[column] = "YES" == strings.ToUpper(nullable)
    }

    if rowsErr := rows.Err(); nil != rowsErr {
        return nil, exception.NewError("migrate column lookup failed", map[string]any{"table": table}, rowsErr)
    }

    if 0 == len(nullableByColumn) {
        return nil, exception.NewError("migrate names a table the database does not have: "+table, map[string]any{"table": table, "field": "TableSpecification.Table"}, nil)
    }

    return nullableByColumn, nil
}

/* judgeTheKey refuses a paging key that is not the only column of a unique index, or, for a unique index that is not the primary key, a key that admits NULL: `key > ?` never visits a NULL row, and a key two rows share skips one of them; an index column is the key when it resolves to the key's stored spelling, so a column stored in another letter case beside it is never taken for it */
func (instance *Migrator) judgeTheKey(ctx context.Context, table string, key string, nullable bool, spelling storedSpelling) error {
    isTheKey := func(column string) bool {
        stored, resolveErr := spelling.resolve(table, column, "")

        return nil == resolveErr && key == stored
    }

    parts, partsErr := instance.migrationDialect().indexParts(ctx, instance.queries(), table, instance.relationOf(table))
    if nil != partsErr {
        return partsErr
    }

    type index struct {
        columns []string
        unique  bool
        primary bool
    }

    indexes := map[string]*index{}
    for _, part := range parts {
        if _, known := indexes[part.name]; false == known {
            indexes[part.name] = &index{unique: false == part.nonUnique, primary: part.primary}
        }

        /* a functional key part has no column name: it is a part that is not the key */
        indexes[part.name].columns = append(indexes[part.name].columns, part.column.String)
    }

    found := "no unique index"
    names := make([]string, 0, len(indexes))
    for name := range indexes {
        names = append(names, name)
    }
    sort.Strings(names)

    for _, name := range names {
        candidate := indexes[name]
        if false == candidate.unique {
            continue
        }

        if 1 < len(candidate.columns) {
            for _, column := range candidate.columns {
                if true == isTheKey(column) {
                    found = "part of the composite unique index " + name
                }
            }

            continue
        }

        if false == isTheKey(candidate.columns[0]) {
            continue
        }

        if true == candidate.primary || false == nullable {
            return nil
        }

        found = "the unique index " + name + " admits NULL"
    }

    return exception.NewError(
        "the paging key is not unique: "+key+" of "+table+", "+found,
        map[string]any{"table": table, "primaryKey": key, "field": "TableSpecification.PrimaryKey", "found": found},
        nil,
    )
}

/* ucs2 holds the basic plane only */
func holdsEveryRune(charset string) bool {
    switch charset {
    case "", "utf8mb4", "binary", "utf16", "utf16le", "utf32", "gb18030":
        return true
    }

    return false
}

/* the server converts each string argument from the client's character set to the connection's before the column sees it, and a rune lost there is lost under a strict mode too */
func connectionConvertsTheText(clientCharset string, connectionCharset string) bool {
    client := strings.ToLower(clientCharset)
    connection := strings.ToLower(connectionCharset)

    return client != connection && ("utf8mb4" != client || "binary" != connection)
}

/* a binary argument lands in a text column byte for byte, so its UTF-8 reads as other text in a column of another character set, under a strict mode too; utf8mb3 shares the bytes and refuses the rest */
func judgeABinaryConnection(specification TableSpecification, charsetByColumn map[string]string, connectionCharset string) error {
    if "binary" != strings.ToLower(connectionCharset) {
        return nil
    }

    for _, column := range specification.Columns {
        charset := strings.ToLower(charsetByColumn[column])
        if true == slices.Contains([]string{"", "utf8mb4", "utf8mb3", "utf8"}, charset) {
            continue
        }

        return exception.NewError(
            "migrate decrypt would write UTF-8 bytes through a binary connection into the column "+column+" of character set "+charset+", which reads them as other text; connect with charset=utf8mb4",
            map[string]any{"table": specification.Table, "column": column, "characterSet": charset, "connectionCharacterSet": connectionCharset},
            nil,
        )
    }

    return nil
}

/* the run writes row by row outside a transaction, so without autocommit it would report rows its connection's close undoes */
func (instance *Migrator) judgeTheAutocommit(ctx context.Context, specification TableSpecification) error {
    var autocommit int
    if scanErr := scanRow(ctx, instance.queries(), "SELECT @@SESSION.autocommit", nil, &autocommit); nil != scanErr {
        return exception.NewError("migrate autocommit lookup failed", map[string]any{"table": specification.Table}, scanErr)
    }

    if 0 != autocommit {
        return nil
    }

    return exception.NewError("migrate refuses a session with autocommit off: every row it writes would be undone when the connection closes; set autocommit=1 in the DSN", map[string]any{"table": specification.Table}, nil)
}

/* judgeTheEncryptSession refuses the conversion under which a text read in the client's character set still matches the guard of its row, and is sealed as other bytes than the column held */
func (instance *Migrator) judgeTheEncryptSession(ctx context.Context, specification TableSpecification) error {
    var clientCharset string
    var connectionCharset string
    if scanErr := scanRow(ctx, instance.queries(), "SELECT @@SESSION.character_set_client, @@SESSION.character_set_connection", nil, &clientCharset, &connectionCharset); nil != scanErr {
        return exception.NewError("migrate character set lookup failed", map[string]any{"table": specification.Table}, scanErr)
    }

    if false == connectionConvertsTheText(clientCharset, connectionCharset) {
        return nil
    }

    charsetByColumn, charsetErr := instance.columnCharsets(ctx, specification.Table)
    if nil != charsetErr {
        return charsetErr
    }

    if false == slices.ContainsFunc(specification.Columns, func(column string) bool { return "" != charsetByColumn[column] }) {
        return nil
    }

    return exception.NewError(
        "migrate encrypt would read through a connection whose character_set_client ("+clientCharset+") the server converts to character_set_connection ("+connectionCharset+"), and could seal other bytes than the column holds; align the two in the DSN",
        map[string]any{"table": specification.Table, "clientCharacterSet": clientCharset, "connectionCharacterSet": connectionCharset},
        nil,
    )
}

/* a relaxed session writes '?' for a rune the column or the connection cannot hold, over the only copy of the plaintext; the mode and the connection's charset are read on the session the writes run on */
func (instance *Migrator) judgeTheDecryptSession(ctx context.Context, specification TableSpecification) error {
    charsetByColumn, charsetErr := instance.columnCharsets(ctx, specification.Table)
    if nil != charsetErr {
        return charsetErr
    }

    var sqlMode string
    var clientCharset string
    var connectionCharset string
    if scanErr := scanRow(ctx, instance.queries(), "SELECT @@SESSION.sql_mode, @@SESSION.character_set_client, @@SESSION.character_set_connection", nil, &sqlMode, &clientCharset, &connectionCharset); nil != scanErr {
        return exception.NewError("migrate sql_mode lookup failed", map[string]any{"table": specification.Table}, scanErr)
    }

    if true == connectionConvertsTheText(clientCharset, connectionCharset) {
        return exception.NewError(
            "migrate decrypt would write through a connection whose character_set_client ("+clientCharset+") the server converts to character_set_connection ("+connectionCharset+"), which can change the text under any sql_mode; align the two in the DSN",
            map[string]any{"table": specification.Table, "clientCharacterSet": clientCharset, "connectionCharacterSet": connectionCharset},
            nil,
        )
    }

    if columnErr := judgeABinaryConnection(specification, charsetByColumn, connectionCharset); nil != columnErr {
        return columnErr
    }

    for _, sessionMode := range strings.Split(strings.ToUpper(sqlMode), ",") {
        if "STRICT_TRANS_TABLES" == sessionMode || "STRICT_ALL_TABLES" == sessionMode {
            return nil
        }
    }

    /* a binary column takes the bytes as they are */
    writesText := slices.ContainsFunc(specification.Columns, func(column string) bool { return "" != charsetByColumn[column] })
    if true == writesText && "utf8mb4" != strings.ToLower(clientCharset) {
        return exception.NewError(
            "migrate decrypt would write through a connection of character set "+clientCharset+", which is not utf8mb4, under a non-strict sql_mode ("+sqlMode+"); set STRICT_TRANS_TABLES or STRICT_ALL_TABLES for the session or connect with charset=utf8mb4",
            map[string]any{"table": specification.Table, "clientCharacterSet": clientCharset, "sqlMode": sqlMode},
            nil,
        )
    }

    for _, column := range specification.Columns {
        charset := strings.ToLower(charsetByColumn[column])
        if true == holdsEveryRune(charset) {
            continue
        }

        return exception.NewError(
            "migrate decrypt would write into the column "+column+" of character set "+charset+", which is not utf8mb4, under a non-strict sql_mode ("+sqlMode+"); set STRICT_TRANS_TABLES or STRICT_ALL_TABLES for the session or convert the column to utf8mb4",
            map[string]any{"table": specification.Table, "column": column, "characterSet": charset, "sqlMode": sqlMode},
            nil,
        )
    }

    return nil
}

/* serverMessageWithheld is the message a withheld server refusal carries in place of the server's own */
const serverMessageWithheld = "the server's message is withheld: it may quote the value"

/* resolveColumnSpelling answers the specification with its columns in the table's spelling, for the capacity doors called on their own, outside a run; it resolves the relation on the migrator it is called on, a copy */
func (instance *Migrator) resolveColumnSpelling(ctx context.Context, specification TableSpecification) (TableSpecification, error) {
    if "" == specification.Table || 0 == len(specification.Columns) {
        return specification, nil
    }

    if identifierErr := instance.migrationDialect().judgeIdentifiers(specification); nil != identifierErr {
        return specification, identifierErr
    }

    if connectionErr := instance.migrationDialect().judgeConnection(ctx, instance.queries(), specification); nil != connectionErr {
        return specification, connectionErr
    }

    relation, relationErr := instance.migrationDialect().resolveRelation(ctx, instance.queries(), specification.Table)
    if nil != relationErr {
        return specification, relationErr
    }
    instance.relation = relation

    nullableByColumn, columnsErr := instance.tableColumns(ctx, specification.Table)
    if nil != columnsErr {
        return specification, columnsErr
    }

    spelling := newStoredSpelling(nullableByColumn)

    resolved := specification
    resolved.Columns = make([]string, 0, len(specification.Columns))
    for _, column := range specification.Columns {
        stored, resolveErr := spelling.resolve(specification.Table, column, "TableSpecification.Columns")
        if nil != resolveErr {
            return specification, resolveErr
        }

        resolved.Columns = append(resolved.Columns, stored)
    }

    return resolved, nil
}

/* PostgreSQL may store two columns that differ only by letter case: such a name is refused rather than guessed */
type storedSpelling struct {
    stored    map[string]bool
    byLower   map[string]string
    ambiguous map[string][]string
}

func newStoredSpelling(nullableByColumn map[string]bool) storedSpelling {
    spelling := storedSpelling{
        stored:    make(map[string]bool, len(nullableByColumn)),
        byLower:   make(map[string]string, len(nullableByColumn)),
        ambiguous: map[string][]string{},
    }

    for column := range nullableByColumn {
        spelling.stored[column] = true

        lower := strings.ToLower(column)
        if first, taken := spelling.byLower[lower]; true == taken {
            if 0 == len(spelling.ambiguous[lower]) {
                spelling.ambiguous[lower] = []string{first}
            }

            spelling.ambiguous[lower] = append(spelling.ambiguous[lower], column)

            continue
        }

        spelling.byLower[lower] = column
    }

    for lower := range spelling.ambiguous {
        sort.Strings(spelling.ambiguous[lower])
    }

    return spelling
}

func (instance storedSpelling) resolve(table string, column string, field string) (string, error) {
    if true == instance.stored[column] {
        return column, nil
    }

    lower := strings.ToLower(column)
    if candidates := instance.ambiguous[lower]; 0 < len(candidates) {
        return "", exception.NewError("migrate names a column the table "+table+" stores in more than one letter case: "+column, map[string]any{"table": table, "column": column, "field": field, "candidates": candidates}, nil)
    }

    stored, known := instance.byLower[lower]
    if false == known {
        return "", exception.NewError("migrate names a column the table "+table+" does not have: "+column, map[string]any{"table": table, "column": column, "field": field}, nil)
    }

    return stored, nil
}
