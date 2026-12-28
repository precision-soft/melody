package audit

import (
    "context"
    "encoding/json"
    "os"
    "sync"

    "github.com/precision-soft/melody/v3/exception"
    "github.com/uptrace/bun"
)

type Storage interface {
    Save(ctx context.Context, table string, entries ...Entry) error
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

func (instance *BunStorage) Save(ctx context.Context, table string, entries ...Entry) error {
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

func NewFileStorage(path string) *FileStorage {
    if "" == path {
        exception.Panic(exception.NewError("audit file storage path is empty", nil, nil))
    }

    return &FileStorage{path: path}
}

type FileStorage struct {
    mutex sync.Mutex
    path  string
}

type fileRecord struct {
    Table string `json:"table"`
    Entry Entry  `json:"entry"`
}

/* Save appends the entries as json lines and syncs the file once per batch. A context already cancelled is refused before the file is opened, so an AsyncStorage that cancels its worker gets the remaining entries back as dead-letters; an open or write already parked in the kernel is not interrupted. A failure after the first entry leaves the entries before it appended, so a failed batch is not retried whole. */
func (instance *FileStorage) Save(ctx context.Context, table string, entries ...Entry) error {
    if 0 == len(entries) {
        return nil
    }

    if contextErr := ctx.Err(); nil != contextErr {
        return exception.NewError("could not append to the audit file, the context is done", map[string]any{"path": instance.path}, contextErr)
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    file, openErr := os.OpenFile(instance.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o640)
    if nil != openErr {
        return exception.NewError("could not open the audit file", map[string]any{"path": instance.path}, openErr)
    }
    defer file.Close()

    separator := ""
    if true == instance.endsInsideALine(file) {
        separator = "\n"
    }

    for _, entry := range entries {
        line, marshalErr := json.Marshal(fileRecord{Table: table, Entry: entry})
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

var _ Storage = (*BunStorage)(nil)
var _ TransactionRider = (*BunStorage)(nil)
var _ Storage = (*FileStorage)(nil)
