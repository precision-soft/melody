package audit

import (
    "bytes"
    "context"
    "encoding/json"
    "fmt"
    "os"
    "sync"
    "time"

    "github.com/precision-soft/melody/v4/exception"
    "github.com/uptrace/bun"
)

/* Storage persists audit entries. Save writes the entries to the table in one call, all or none where the storage can promise it; nil or empty is a no-op. A storage that can ride the caller's transaction declares TransactionRider. Save takes the context of the recording, which carries the transaction, never a runtime. */
type Storage interface {
    Save(ctx context.Context, table string, entries []Entry) error
}

type databaseContextKey struct{}

/* boundDatabase is a handle bound onto the context, together with the database it was opened on when the binding was made by a Tracker rather than by the caller. The origin is compared by handle identity: a storage keeps the tracker's transaction only when it was built over the same *bun.DB instance the Tracker holds, so tracker-side atomicity requires sharing that handle — a second handle onto the same physical database writes outside the transaction. */
type boundDatabase struct {
    handle bun.IDB
    origin *bun.DB
}

/* WithDatabase binds a database/transaction handle onto the context so a Recorder's Record{Insert, Update,Delete} writes its entry through it — typically the caller's already-open transaction — keeping the audit entry atomic with the data change without forcing the write through the Tracker. A caller that runs its own write inside a unit-of-work transaction records with WithDatabase(ctx, tx); the binding is honoured unconditionally, so it is the caller's statement that the handle can carry the audit rows. */
func WithDatabase(ctx context.Context, database bun.IDB) context.Context {
    /* a nil handle — typed or bare — is a wiring error, and bound it would either be ignored in silence (losing the atomicity the caller asked for) or dereferenced inside the caller's own transaction; it is refused where it is written */
    if true == isNilInterface(database) {
        exception.Panic(exception.NewError("audit context database handle is nil", nil, nil))
    }

    return context.WithValue(ctx, databaseContextKey{}, &boundDatabase{handle: database})
}

/* withTransactionForDatabase is the tracker-side binding: it remembers which database the transaction belongs to, so a storage writing elsewhere keeps its own handle. */
func withTransactionForDatabase(ctx context.Context, handle bun.IDB, origin *bun.DB) context.Context {
    return context.WithValue(ctx, databaseContextKey{}, &boundDatabase{handle: handle, origin: origin})
}

func databaseFromContext(ctx context.Context, fallback bun.IDB) bun.IDB {
    bound, isBound := ctx.Value(databaseContextKey{}).(*boundDatabase)
    if false == isBound || nil == bound || nil == bound.handle {
        return fallback
    }

    /* a tracker-made binding is atomicity within one database, not a routing decision: a storage whose own database differs from the transaction's must keep writing to its own, or a split-database deployment would find its audit rows in the business database — or lose the business write when the insert fails there */
    if nil != bound.origin {
        fallbackDatabase, isDatabase := fallback.(*bun.DB)
        if true == isDatabase && fallbackDatabase != bound.origin {
            return fallback
        }
    }

    return bound.handle
}

/* TransactionRider is the question AsyncStorage asks its delegate about a bound transaction: whether the delegate's save would write through it. A delegate that does not answer is taken as one that cannot, and its entries are queued. A Storage that decorates another one, for metrics, tracing or retries, answers by forwarding the question to the storage it wraps, so a decorated BunStorage still rides the transaction. */
type TransactionRider interface {
    RidesTransactionOf(origin *bun.DB) bool
}

/* RidesTransactionOf answers what databaseFromContext decides: a caller-made binding, which carries no origin, is honoured unconditionally, and a tracker-made one only over the database this storage writes to */
func (instance *BunStorage) RidesTransactionOf(origin *bun.DB) bool {
    return nil == origin || origin == instance.database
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

func (instance *BunStorage) Save(ctx context.Context, table string, entries []Entry) error {
    if 0 == len(entries) {
        return nil
    }

    /* the table flows unquoted through ModelTableExpr as raw SQL and a direct caller bypasses the Registry, so its grammar is enforced here as an error, the empty table included */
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

/* fileEntry is the line's own shape, so the json keys stay camelCase without tagging Entry, which an application may already marshal in its own documents. */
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

/* a Changes that is not a json array, an Entry built by hand, is written as a json string rather than refused */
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

/* Save appends the entries as json lines and syncs the file once per batch. A context already cancelled is refused before the file is opened, so an AsyncStorage that cancels its worker gets the remaining entries back as dead-letters; an open or write already parked in the kernel is not interrupted. A failure after the first entry leaves the entries before it appended, so a failed batch is not retried whole. */
func (instance *FileStorage) Save(ctx context.Context, table string, entries []Entry) error {
    if 0 == len(entries) {
        return nil
    }

    if contextErr := ctx.Err(); nil != contextErr {
        return exception.NewError("could not append to the audit file, the context is done", map[string]any{"path": instance.path}, contextErr)
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    file, openErr := os.OpenFile(instance.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, instance.fileMode)
    if nil != openErr {
        return exception.NewError("could not open the audit file", map[string]any{"path": instance.path}, openErr)
    }
    defer file.Close()

    for _, entry := range entries {
        lineEntry, lineEntryErr := newFileEntry(entry)
        if nil != lineEntryErr {
            return exception.NewError("could not encode the audit entry", nil, lineEntryErr)
        }

        line, marshalErr := json.Marshal(fileRecord{Table: table, Entry: lineEntry})
        if nil != marshalErr {
            return exception.NewError("could not encode the audit entry", nil, marshalErr)
        }

        if _, writeErr := file.Write(append(line, '\n')); nil != writeErr {
            return exception.NewError("could not append to the audit file", map[string]any{"path": instance.path}, writeErr)
        }
    }

    if syncErr := file.Sync(); nil != syncErr {
        return exception.NewError("could not flush the audit file", map[string]any{"path": instance.path}, syncErr)
    }

    return nil
}

func isJsonArray(text json.RawMessage) bool {
    trimmed := bytes.TrimSpace(text)

    return 0 < len(trimmed) && '[' == trimmed[0] && true == json.Valid(trimmed)
}

var _ Storage = (*BunStorage)(nil)
var _ TransactionRider = (*BunStorage)(nil)
var _ Storage = (*FileStorage)(nil)
