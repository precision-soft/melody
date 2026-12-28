package audit

import (
    "bytes"
    "context"
    "encoding/json"
    "fmt"
    "os"
    "sync"
    "time"

    "github.com/precision-soft/melody/integrations/bunorm/v4/internal/transactioncontext"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/uptrace/bun"
)

/* Storage persists audit entries under the runtime of the recording, whose context carries the bound transaction; see the README. */
type Storage interface {
    Save(runtimeInstance containercontract.Runtime, table string, entries []Entry, options SaveOptions) error
}

/* SaveOptions is what one Save is asked beside its entries; empty today. */
type SaveOptions struct{}

/* WithDatabase binds a database or transaction handle onto the context for the audit writes; see the README. */
func WithDatabase(ctx context.Context, database bun.IDB) context.Context {
    if true == exception.IsNil(database) {
        exception.Panic(exception.NewError("audit context database handle is nil", nil, nil))
    }

    return transactioncontext.With(ctx, &transactioncontext.Binding{Handle: database, Pool: transactioncontext.PoolOf(database)})
}

func withTransactionForDatabase(ctx context.Context, handle bun.IDB, origin *bun.DB) context.Context {
    return transactioncontext.With(ctx, &transactioncontext.Binding{Handle: handle, Origin: origin, Pool: origin.DB})
}

func databaseFromContext(ctx context.Context, fallback bun.IDB) bun.IDB {
    bound, isBound := transactioncontext.From(ctx)
    if false == isBound {
        return fallback
    }

    fallbackDatabase, isDatabase := fallback.(*bun.DB)
    if false == isDatabase {
        return bound.Handle
    }

    /* the binding is atomicity, not routing: a binding over the storage's own pool wins at any nesting depth, and a caller-made one is honoured only when none is */
    var callerMade *transactioncontext.Binding
    for ; nil != bound; bound = bound.Outer {
        if nil != bound.Pool && fallbackDatabase.DB == bound.Pool {
            return transactioncontext.ExecutorFor(bound, fallbackDatabase)
        }

        if nil == bound.Origin && nil == callerMade {
            callerMade = bound
        }
    }

    if nil != callerMade {
        return callerMade.Handle
    }

    return fallback
}

/* TransactionRider answers whether a storage's save would write through the bound transaction; see the README. */
type TransactionRider interface {
    RidesTransactionOf(origin *bun.DB) bool
}

/* RidesTransactionOf answers what databaseFromContext decides: a caller-made binding, which carries no origin, is ridden, and a tracker-made one only over the connection pool this storage writes to */
func (instance *BunStorage) RidesTransactionOf(origin *bun.DB) bool {
    return nil == origin || origin.DB == instance.database.DB
}

func NewBunStorage(database *bun.DB) *BunStorage {
    if nil == database {
        exception.Panic(exception.NewError("audit storage database is nil", nil, nil))
    }

    return &BunStorage{database: database}
}

type BunStorage struct {
    database *bun.DB
}

func (instance *BunStorage) Save(runtimeInstance containercontract.Runtime, table string, entries []Entry, options SaveOptions) error {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "audit.BunStorage.Save"); nil != nilErr {
        return nilErr
    }

    if 0 == len(entries) {
        return nil
    }

    ctx := runtimeInstance.Context()

    /* the table reaches ModelTableExpr unquoted and a direct caller bypasses the Registry */
    if false == auditTableNamePattern.MatchString(table) {
        return exception.NewError("audit table name is not a valid identifier", map[string]any{"table": table}, nil)
    }

    rows := make([]Entry, len(entries))
    copy(rows, entries)

    database := databaseFromContext(ctx, instance.database)

    _, insertErr := database.NewInsert().Model(&rows).ModelTableExpr(table).Exec(ctx)
    if nil != insertErr {
        return exception.NewError("could not write the audit entries", map[string]any{"table": table}, insertErr)
    }

    return nil
}

/* DefaultFileStorageFileMode is the permission the audit file is created with when FileStorageConfig.FileMode is left out. */
const DefaultFileStorageFileMode os.FileMode = 0o640

/* FileStorageConfig is what a FileStorage is built from beside its path. */
type FileStorageConfig struct {
    /* FileMode is the permission the audit file is created with: DefaultFileStorageFileMode when left out; permission bits only, the owner's read and write required. A creation mode: the umask narrows it and an existing file keeps its own. */
    FileMode os.FileMode
}

/* NewFileStorage appends to the file at path, refusing an empty path and a FileMode outside its rule naming the field and the value in octal. */
func NewFileStorage(path string, config FileStorageConfig) *FileStorage {
    if "" == path {
        exception.Panic(exception.NewError("audit file storage path is empty", nil, nil))
    }

    fileMode := config.FileMode
    if 0 == fileMode {
        fileMode = DefaultFileStorageFileMode
    }

    if 0 != fileMode&^os.ModePerm || 0o600 != fileMode&0o600 {
        exception.Panic(exception.NewError(
            "the audit file mode must be an octal permission that lets the owner read and write",
            map[string]any{"field": "FileStorageConfig.FileMode", "value": fmt.Sprintf("%#o", uint32(fileMode))},
            nil,
        ))
    }

    return &FileStorage{path: path, fileMode: fileMode}
}

type FileStorage struct {
    mutex    sync.Mutex
    path     string
    fileMode os.FileMode
}

type fileRecord struct {
    Table string    `json:"table"`
    Entry fileEntry `json:"entry"`
}

/* its own shape keeps the json keys camelCase without tagging Entry */
type fileEntry struct {
    Id            int64           `json:"id,omitempty"`
    TransactionId int64           `json:"transactionId"`
    Entity        string          `json:"entity"`
    EntityId      string          `json:"entityId"`
    Operation     string          `json:"operation"`
    Changes       json.RawMessage `json:"changes"`
    Actor         string          `json:"actor"`
    CreatedAt     time.Time       `json:"createdAt"`
}

/* a Changes that is not a json array is written as a json string rather than refused */
func newFileEntry(entry Entry) (fileEntry, error) {
    changes := json.RawMessage(entry.Changes)
    if false == isJsonArray(changes) {
        quoted, quoteErr := json.Marshal(entry.Changes)
        if nil != quoteErr {
            return fileEntry{}, quoteErr
        }

        changes = quoted
    }

    return fileEntry{
        Id:            entry.Id,
        TransactionId: entry.TransactionId,
        Entity:        entry.Entity,
        EntityId:      entry.EntityId,
        Operation:     entry.Operation,
        Changes:       changes,
        Actor:         entry.Actor,
        CreatedAt:     entry.CreatedAt,
    }, nil
}

/* Save appends the entries as json lines and syncs the file once per batch; see the README. */
func (instance *FileStorage) Save(runtimeInstance containercontract.Runtime, table string, entries []Entry, options SaveOptions) error {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "audit.FileStorage.Save"); nil != nilErr {
        return nilErr
    }

    if 0 == len(entries) {
        return nil
    }

    if contextErr := runtimeInstance.Context().Err(); nil != contextErr {
        return exception.NewError("could not append to the audit file, the context is done", map[string]any{"path": instance.path}, contextErr)
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    file, openErr := os.OpenFile(instance.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, instance.fileMode)
    if nil != openErr {
        return exception.NewError("could not open the audit file", map[string]any{"path": instance.path}, openErr)
    }
    defer file.Close()

    separator := ""
    if true == instance.endsInsideALine(file) {
        separator = "\n"
    }

    for _, entry := range entries {
        lineEntry, lineEntryErr := newFileEntry(entry)
        if nil != lineEntryErr {
            return exception.NewError("could not encode the audit entry", nil, lineEntryErr)
        }

        line, marshalErr := json.Marshal(fileRecord{Table: table, Entry: lineEntry})
        if nil != marshalErr {
            return exception.NewError("could not encode the audit entry", nil, marshalErr)
        }

        if _, writeErr := file.Write([]byte(separator + string(line) + "\n")); nil != writeErr {
            return exception.NewError("could not append to the audit file", map[string]any{"path": instance.path}, writeErr)
        }

        separator = ""
    }

    if syncErr := file.Sync(); nil != syncErr {
        return exception.NewError("could not flush the audit file", map[string]any{"path": instance.path}, syncErr)
    }

    return nil
}

/* endsInsideALine tells a file an earlier write left cut, on a full disk or by a crash: the next entry on the same line would be lost to every reader. A file that cannot be read back is written as before. */
func (instance *FileStorage) endsInsideALine(file *os.File) bool {
    fileInfo, statErr := file.Stat()
    if nil != statErr || false == fileInfo.Mode().IsRegular() || 0 == fileInfo.Size() {
        return false
    }

    reader, openErr := os.Open(instance.path)
    if nil != openErr {
        return false
    }
    defer reader.Close()

    last := make([]byte, 1)
    if _, readErr := reader.ReadAt(last, fileInfo.Size()-1); nil != readErr {
        return false
    }

    return '\n' != last[0]
}

func isJsonArray(text json.RawMessage) bool {
    trimmed := bytes.TrimSpace(text)

    return 0 < len(trimmed) && '[' == trimmed[0] && true == json.Valid(trimmed)
}

var _ Storage = (*BunStorage)(nil)
var _ TransactionRider = (*BunStorage)(nil)
var _ Storage = (*FileStorage)(nil)
