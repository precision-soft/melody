package audit

import (
    "context"
    "database/sql"
    "encoding/json"
    "errors"
    "os"
    "path/filepath"
    "strings"
    "syscall"
    "testing"
    "time"

    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect/mysqldialect"

    "github.com/precision-soft/melody/integrations/bunorm/v4"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
)

func TestWithDatabase_BindsHandleForRecorder(t *testing.T) {
    bound := newTestDatabase()
    fallback := newTestDatabase()

    ctx := WithDatabase(context.Background(), bound)
    if resolved := databaseFromContext(ctx, fallback); bound != resolved {
        t.Fatalf("a bound handle must resolve back, got the fallback")
    }

    if resolved := databaseFromContext(context.Background(), fallback); fallback != resolved {
        t.Fatalf("an unbound context must resolve the fallback")
    }
}

func TestFileStorage_AppendsJsonLines(t *testing.T) {
    path := filepath.Join(t.TempDir(), "audit.log")
    storage := NewFileStorage(path, FileStorageConfig{})

    first := Entry{Entity: "parityAccount", EntityId: "1", Operation: OperationInsert}
    second := Entry{Entity: "parityAccount", EntityId: "2", Operation: OperationDelete}

    if saveErr := storage.Save(auditTestRuntime(context.Background()), "account_audit", []Entry{first, second}, SaveOptions{}); nil != saveErr {
        t.Fatalf("save: %v", saveErr)
    }

    content, readErr := os.ReadFile(path)
    if nil != readErr {
        t.Fatalf("read: %v", readErr)
    }

    lines := strings.Split(strings.TrimSpace(string(content)), "\n")
    if 2 != len(lines) {
        t.Fatalf("expected two json lines, got %d", len(lines))
    }

    var decoded map[string]any
    if unmarshalErr := json.Unmarshal([]byte(lines[0]), &decoded); nil != unmarshalErr {
        t.Fatalf("line is not valid json: %v", unmarshalErr)
    }

    if "account_audit" != decoded["table"] {
        t.Fatalf("expected the table name in the record, got %v", decoded["table"])
    }
}

func readFileStorageLine(t *testing.T, path string) map[string]any {
    t.Helper()

    content, readErr := os.ReadFile(path)
    if nil != readErr {
        t.Fatalf("read: %v", readErr)
    }

    var decoded map[string]any
    if unmarshalErr := json.Unmarshal([]byte(strings.TrimSpace(string(content))), &decoded); nil != unmarshalErr {
        t.Fatalf("line is not valid json: %v", unmarshalErr)
    }

    return decoded
}

func assertExactKeys(t *testing.T, label string, decoded map[string]any, expected []string) {
    t.Helper()

    if len(expected) != len(decoded) {
        t.Fatalf("expected the %s keys %v, got %v", label, expected, decoded)
    }

    for _, key := range expected {
        if _, present := decoded[key]; false == present {
            t.Fatalf("expected the %s key %q, got %v", label, key, decoded)
        }
    }
}

func TestFileStorage_WritesEveryKeyInCamelCase(t *testing.T) {
    path := filepath.Join(t.TempDir(), "audit.log")

    entry := Entry{
        Id:            1,
        TransactionId: 7,
        Entity:        "product",
        EntityId:      "42",
        Operation:     OperationUpdate,
        Changes:       `[{"field":"name","old":"a","new":"b"}]`,
        Actor:         "ana",
        CreatedAt:     time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC),
    }

    if saveErr := NewFileStorage(path, FileStorageConfig{}).Save(auditTestRuntime(context.Background()), "melody_audit", []Entry{entry}, SaveOptions{}); nil != saveErr {
        t.Fatalf("save: %v", saveErr)
    }

    decoded := readFileStorageLine(t, path)
    assertExactKeys(t, "record", decoded, []string{"table", "entry"})

    decodedEntry, isObject := decoded["entry"].(map[string]any)
    if false == isObject {
        t.Fatalf("expected the entry as an object, got %T", decoded["entry"])
    }

    assertExactKeys(t, "entry", decodedEntry, []string{"id", "transactionId", "entity", "entityId", "operation", "changes", "actor", "createdAt"})

    changes, isArray := decodedEntry["changes"].([]any)
    if false == isArray || 1 != len(changes) {
        t.Fatalf("expected changes as the json array itself, got %T %v", decodedEntry["changes"], decodedEntry["changes"])
    }

    if "ana" != decodedEntry["actor"] || "2026-11-13T09:00:00Z" != decodedEntry["createdAt"] {
        t.Fatalf("expected the entry's values under their keys, got %v", decodedEntry)
    }
}

func TestFileStorage_WritesChangesThatAreNotAJsonArrayAsAString(t *testing.T) {
    for _, changes := range []string{"name: a -> b", "", "null", "42", `{"field":"name"}`, `"abc"`} {
        path := filepath.Join(t.TempDir(), "audit.log")

        entry := Entry{Entity: "product", Operation: OperationUpdate, Changes: changes}

        if saveErr := NewFileStorage(path, FileStorageConfig{}).Save(auditTestRuntime(context.Background()), "melody_audit", []Entry{entry}, SaveOptions{}); nil != saveErr {
            t.Fatalf("expected an entry whose changes are %q to be written, got: %v", changes, saveErr)
        }

        decodedEntry, _ := readFileStorageLine(t, path)["entry"].(map[string]any)
        if changes != decodedEntry["changes"] {
            t.Fatalf("expected the changes %q written as a json string, got %T %v", changes, decodedEntry["changes"], decodedEntry["changes"])
        }
    }
}

func TestDatabaseFromContext_TheStoragesOwnTransactionWinsOverACallerBindingInEitherNesting(t *testing.T) {
    ownDatabase := newTestDatabase()
    otherDatabase := newTestDatabase()

    ownInside := withTransactionForDatabase(WithDatabase(context.Background(), otherDatabase), ownDatabase, ownDatabase)
    ownOutside := WithDatabase(withTransactionForDatabase(context.Background(), ownDatabase, ownDatabase), otherDatabase)

    for name, ctx := range map[string]context.Context{"own inside": ownInside, "own outside": ownOutside} {
        if bun.IDB(ownDatabase) != databaseFromContext(ctx, ownDatabase) {
            t.Fatalf("%s: expected the storage to write through the transaction over its own database", name)
        }
    }
}

func TestDatabaseFromContext_TrackerBindingIsIgnoredByAnotherDatabase(t *testing.T) {
    businessDatabase := newTestDatabase()
    auditDatabase := newTestDatabase()

    trackerContext := withTransactionForDatabase(context.Background(), businessDatabase, businessDatabase)

    if bun.IDB(auditDatabase) != databaseFromContext(trackerContext, auditDatabase) {
        t.Fatalf("expected the storage over another database to keep its own handle")
    }

    if bun.IDB(businessDatabase) != databaseFromContext(trackerContext, businessDatabase) {
        t.Fatalf("expected the storage over the transaction's own database to use the bound handle")
    }

    explicitContext := WithDatabase(context.Background(), businessDatabase)

    if bun.IDB(businessDatabase) != databaseFromContext(explicitContext, auditDatabase) {
        t.Fatalf("expected the caller's explicit binding to be honoured unconditionally")
    }
}

func TestDatabaseFromContext_FindsItsOwnDatabasesTransactionBehindAnotherDatabasesOne(t *testing.T) {
    businessDatabase := newTestDatabase()
    auditDatabase := newTestDatabase()
    unboundDatabase := newTestDatabase()

    auditTransaction := newTestDatabase()
    businessTransaction := newTestDatabase()

    nestedContext := withTransactionForDatabase(withTransactionForDatabase(context.Background(), auditTransaction, auditDatabase), businessTransaction, businessDatabase)

    if bun.IDB(auditTransaction) != databaseFromContext(nestedContext, auditDatabase) {
        t.Fatalf("expected the audit database's transaction found behind the business one")
    }

    if bun.IDB(businessTransaction) != databaseFromContext(nestedContext, businessDatabase) {
        t.Fatalf("expected the innermost transaction for its own database")
    }

    if bun.IDB(unboundDatabase) != databaseFromContext(nestedContext, unboundDatabase) {
        t.Fatalf("expected a database without a transaction to keep its own handle")
    }
}

func TestBunStorage_SaveRefusesATableTheGrammarDoesNotAllow(t *testing.T) {
    storage := NewBunStorage(newTestDatabase())

    for _, table := range []string{"audit; DROP TABLE users", "", "audit`s"} {
        saveErr := storage.Save(auditTestRuntime(context.Background()), table, []Entry{Entry{Entity: "user"}}, SaveOptions{})
        if nil == saveErr {
            t.Fatalf("expected the table %q to be refused", table)
        }

        if false == strings.Contains(saveErr.Error(), "not a valid identifier") {
            t.Fatalf("expected the grammar refusal for %q, got: %v", table, saveErr)
        }
    }
}

func TestWithDatabase_RefusesANilHandle(t *testing.T) {
    defer func() {
        if nil == recover() {
            t.Fatalf("expected the typed-nil handle to be refused where it is written")
        }
    }()

    var handle *bun.DB

    WithDatabase(context.Background(), handle)
}

func TestFileStorage_RefusesAContextAlreadyDone(t *testing.T) {
    path := filepath.Join(t.TempDir(), "audit.jsonl")
    storage := NewFileStorage(path, FileStorageConfig{})

    ctx, cancel := context.WithCancel(context.Background())
    cancel()

    saveErr := storage.Save(auditTestRuntime(ctx), "melody_audit", []Entry{Entry{Entity: "widget", EntityId: "1", Operation: OperationInsert}}, SaveOptions{})
    if false == errors.Is(saveErr, context.Canceled) {
        t.Fatalf("expected the cancelled context reported, got: %v", saveErr)
    }

    if _, statErr := os.Stat(path); false == os.IsNotExist(statErr) {
        t.Fatalf("expected no file written on a cancelled context, stat: %v", statErr)
    }
}

func TestBunStorage_RidesACallersBindingAndATransactionOfItsOwnDatabase(t *testing.T) {
    ownDatabase := newTestDatabase()
    storage := NewBunStorage(ownDatabase)

    if false == storage.RidesTransactionOf(nil) {
        t.Fatal("expected a caller-made binding ridden")
    }

    if false == storage.RidesTransactionOf(ownDatabase) {
        t.Fatal("expected a transaction of its own database ridden")
    }

    if true == storage.RidesTransactionOf(newTestDatabase()) {
        t.Fatal("expected a transaction of another database not ridden")
    }
}

func TestStorage_ANilOrEmptySliceIsANoOp(t *testing.T) {
    path := filepath.Join(t.TempDir(), "audit.log")
    delegate := newRecordingStorage()
    close(delegate.release)
    asyncStorage := NewAsyncStorage(delegate, auditTestContainer(), AsyncStorageConfig{})

    for name, storage := range map[string]Storage{
        "bun":   NewBunStorage(newTestDatabase()),
        "file":  NewFileStorage(path, FileStorageConfig{}),
        "async": asyncStorage,
    } {
        for _, entries := range [][]Entry{nil, {}} {
            if saveErr := storage.Save(auditTestRuntime(context.Background()), "melody_audit", entries, SaveOptions{}); nil != saveErr {
                t.Fatalf("%s: expected a no-op, got %v", name, saveErr)
            }
        }
    }

    if closeErr := asyncStorage.CloseWithContext(t.Context()); nil != closeErr {
        t.Fatalf("close: %v", closeErr)
    }

    if 0 != len(delegate.saved) {
        t.Fatalf("expected nothing queued, the delegate stored %d", len(delegate.saved))
    }

    if _, statErr := os.Stat(path); false == errors.Is(statErr, os.ErrNotExist) {
        t.Fatalf("expected no file written, got %v", statErr)
    }
}

func TestFileStorage_CreatesTheFileAt0640ByDefaultAndAtTheConfiguredMode(t *testing.T) {
    previousUmask := syscall.Umask(0)
    defer syscall.Umask(previousUmask)

    if os.FileMode(0o640) != DefaultFileStorageFileMode {
        t.Fatalf("expected the default 0640, got %#o", uint32(DefaultFileStorageFileMode))
    }

    for configured, expected := range map[os.FileMode]os.FileMode{0: 0o640, 0o600: 0o600, 0o664: 0o664} {
        path := filepath.Join(t.TempDir(), "audit.log")
        if saveErr := NewFileStorage(path, FileStorageConfig{FileMode: configured}).Save(auditTestRuntime(context.Background()), "melody_audit", []Entry{{Entity: "account", EntityId: "1", Operation: OperationInsert}}, SaveOptions{}); nil != saveErr {
            t.Fatalf("save: %v", saveErr)
        }

        information, statErr := os.Stat(path)
        if nil != statErr {
            t.Fatalf("stat: %v", statErr)
        }

        if expected != information.Mode().Perm() {
            t.Fatalf("%#o: expected the audit file at %#o, got %#o", uint32(configured), uint32(expected), uint32(information.Mode().Perm()))
        }
    }
}

func TestNewFileStorage_RefusesAFileModeOutsideItsRuleNamingTheField(t *testing.T) {
    for configured, value := range map[os.FileMode]string{0o400: "0400", 0o200: "0200", 0o1640: "01640"} {
        refusal := func() (refusal *exception.Error) {
            defer func() {
                refusal, _ = recover().(*exception.Error)
            }()

            NewFileStorage(filepath.Join(t.TempDir(), "audit.log"), FileStorageConfig{FileMode: configured})

            return nil
        }()

        if nil == refusal || "FileStorageConfig.FileMode" != refusal.Context()["field"] || value != refusal.Context()["value"] {
            t.Fatalf("%s: expected the refusal naming the field and the value, got %v", value, refusal)
        }
    }
}

func TestFileStorage_LeavesOutAnIdTheStorageNeverAssigned(t *testing.T) {
    path := filepath.Join(t.TempDir(), "audit.log")

    entry := Entry{Entity: "product", EntityId: "42", Operation: OperationInsert, Changes: `[]`, CreatedAt: time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC)}
    if saveErr := NewFileStorage(path, FileStorageConfig{}).Save(auditTestRuntime(context.Background()), "melody_audit", []Entry{entry}, SaveOptions{}); nil != saveErr {
        t.Fatalf("save: %v", saveErr)
    }

    decodedEntry, _ := readFileStorageLine(t, path)["entry"].(map[string]any)
    if _, present := decodedEntry["id"]; true == present {
        t.Fatalf("expected no id key for an entry no storage numbered, got %v", decodedEntry)
    }
}

func TestWithDatabase_ATransactionBoundByHandIsJoinedByTheUnitOfWork(t *testing.T) {
    scripted := &scriptedDatabase{}
    database := bun.NewDB(sql.OpenDB(&scriptedConnector{database: scripted}), mysqldialect.New())

    callerTransaction, beginErr := database.BeginTx(context.Background(), nil)
    if nil != beginErr {
        t.Fatalf("begin: %v", beginErr)
    }
    defer func() {
        _ = callerTransaction.Rollback()
    }()

    handBound := auditTestRuntime(WithDatabase(context.Background(), callerTransaction))

    if _, isTransaction := bunorm.Executor(handBound, database).(bun.Tx); false == isTransaction {
        t.Fatalf("expected Executor to answer the transaction bound by hand")
    }

    runErr := bunorm.RunInTransaction(handBound, database.WithNamedArg("tenant", 7), bunorm.TransactionOptions{}, func(containercontract.Runtime) error {
        return nil
    })
    if nil != runErr {
        t.Fatalf("run: %v", runErr)
    }

    if 1 != scripted.begins || 0 != scripted.commits {
        t.Fatalf("expected the unit to join the hand-bound transaction, got %d begins and %d commits", scripted.begins, scripted.commits)
    }
}

func TestBunStorage_OverATwinInsideAUnitWritesThroughTheTwinsBuilder(t *testing.T) {
    scripted := &scriptedDatabase{}
    database := bun.NewDB(sql.OpenDB(&scriptedConnector{database: scripted}), mysqldialect.New())
    originHook := &countingInsertQueryHook{}
    database.AddQueryHook(originHook)

    twin := bun.NewDB(database.DB, mysqldialect.New())
    twinHook := &countingInsertQueryHook{}
    twin.AddQueryHook(twinHook)

    storage := NewBunStorage(twin)

    runErr := bunorm.RunInTransaction(auditTestRuntime(context.Background()), database, bunorm.TransactionOptions{}, func(transactionRuntime containercontract.Runtime) error {
        return storage.Save(auditTestRuntime(transactionRuntime.Context()), "account_audit", []Entry{{Entity: "parityAccount", EntityId: "1", Operation: OperationInsert}}, SaveOptions{})
    })
    if nil != runErr {
        t.Fatalf("run: %v", runErr)
    }

    if 1 != twinHook.queries || 0 != originHook.queries {
        t.Fatalf("expected the twin's hook to see the audit write and the origin's none, got twin %d origin %d", twinHook.queries, originHook.queries)
    }

    if 1 != scripted.begins || 1 != scripted.commits {
        t.Fatalf("expected the write inside the unit, got %d begins and %d commits", scripted.begins, scripted.commits)
    }
}

func TestFileStorage_Save_StartsItsOwnLineAfterOneAnEarlierWriteLeftCut(t *testing.T) {
    path := filepath.Join(t.TempDir(), "audit.log")
    storage := NewFileStorage(path, FileStorageConfig{})
    save := func(identifiers ...string) {
        entries := make([]Entry, 0, len(identifiers))
        for _, identifier := range identifiers {
            entries = append(entries, Entry{Entity: "account", EntityId: identifier, Operation: OperationInsert})
        }

        if saveErr := storage.Save(auditTestRuntime(context.Background()), "account_audit", entries, SaveOptions{}); nil != saveErr {
            t.Fatalf("save %v: %v", identifiers, saveErr)
        }
    }

    save("1", "2")

    complete, readErr := os.ReadFile(path)
    if nil != readErr {
        t.Fatal(readErr)
    }
    if writeErr := os.WriteFile(path, complete[:len(complete)-20], 0o600); nil != writeErr {
        t.Fatal(writeErr)
    }

    save("3", "4")
    save("5")

    content, contentErr := os.ReadFile(path)
    if nil != contentErr {
        t.Fatal(contentErr)
    }

    readable := []string{}
    lines := strings.Split(strings.TrimSuffix(string(content), "\n"), "\n")
    for _, line := range lines {
        var record fileRecord
        if nil == json.Unmarshal([]byte(line), &record) {
            readable = append(readable, record.Entry.EntityId)
        }
    }

    if "1,3,4,5" != strings.Join(readable, ",") || 5 != len(lines) {
        t.Fatalf("expected the cut line alone unreadable, got %v of:\n%s", readable, content)
    }
}
