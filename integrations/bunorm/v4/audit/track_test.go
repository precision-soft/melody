package audit

import (
    "context"
    "database/sql"
    "database/sql/driver"
    "errors"
    "io"
    "strings"
    "testing"
    "time"

    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect/mysqldialect"

    "github.com/precision-soft/melody/integrations/bunorm/v4"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
)

type fakeDriver struct{}

func (instance fakeDriver) Open(string) (driver.Conn, error) {
    return nil, errors.New("fake driver never opens")
}

type embeddedPrimaryKey struct {
    Id int64 `bun:"id,pk"`
}

type embeddedPrimaryKeyEntity struct {
    bun.BaseModel `bun:"table:before_image_embedded_key"`

    *embeddedPrimaryKey
    Name string `bun:"name"`
}

func TestBeforeImageModel_LeavesANilEmbeddedKeyOfTheCallersModelNil(t *testing.T) {
    model := &embeddedPrimaryKeyEntity{Name: "new"}

    if _, imageErr := beforeImageModel(newTestDatabase(), model); nil != imageErr {
        t.Fatalf("before image: %v", imageErr)
    }

    if nil != model.embeddedPrimaryKey {
        t.Fatalf("expected the caller's nil embedded key left nil, got %+v", model.embeddedPrimaryKey)
    }
}

func TestBeforeImageModel_HoldsThePrimaryKeyAndNothingElseOfTheModel(t *testing.T) {
    type entity struct {
        bun.BaseModel `bun:"table:before_image_entity"`

        Id     int64             `bun:"id,pk"`
        Tenant string            `bun:"tenant,pk"`
        Name   *string           `bun:"name"`
        Tags   []string          `bun:"tags"`
        Labels map[string]string `bun:"labels"`
    }

    name := "new"
    model := &entity{Id: 7, Tenant: "acme", Name: &name, Tags: []string{"x"}, Labels: map[string]string{"k": "new"}}

    image, imageErr := beforeImageModel(newTestDatabase(), model)
    if nil != imageErr {
        t.Fatalf("before image: %v", imageErr)
    }

    typedImage := image.(*entity)
    if 7 != typedImage.Id || "acme" != typedImage.Tenant {
        t.Fatalf("expected the primary key carried over, got %d %q", typedImage.Id, typedImage.Tenant)
    }

    if nil != typedImage.Name || nil != typedImage.Tags || nil != typedImage.Labels {
        t.Fatalf("expected nothing else of the model carried over, got %+v", typedImage)
    }

    type pointerKeyEntity struct {
        bun.BaseModel `bun:"table:before_image_pointer_key"`

        Id   *string `bun:"id,pk"`
        Name string  `bun:"name"`
    }

    key := "ABC"
    pointerModel := &pointerKeyEntity{Id: &key, Name: "new"}

    pointerImage, pointerImageErr := beforeImageModel(newTestDatabase(), pointerModel)
    if nil != pointerImageErr {
        t.Fatalf("before image of a pointer key: %v", pointerImageErr)
    }

    typedPointerImage := pointerImage.(*pointerKeyEntity)
    if nil == typedPointerImage.Id || "ABC" != *typedPointerImage.Id || "" != typedPointerImage.Name {
        t.Fatalf("expected the pointer key alone carried over, got %+v", typedPointerImage)
    }

    *typedPointerImage.Id = "abc"
    if "ABC" != *pointerModel.Id {
        t.Fatalf("expected a read into the image to leave the caller's key alone, got %q", *pointerModel.Id)
    }

    for _, refused := range []any{nil, entity{}, (*entity)(nil), new(int)} {
        if _, refusedErr := beforeImageModel(newTestDatabase(), refused); nil == refusedErr {
            t.Fatalf("expected %T refused as no pointer to a struct", refused)
        }
    }
}

func TestEntityIdFromModel_DerivesPrimaryKey(t *testing.T) {
    database := newTestDatabase()

    type single struct {
        bun.BaseModel `bun:"table:single"`

        Id   int64  `bun:"id,pk,autoincrement"`
        Name string `bun:"name"`
    }
    if got := entityIdFromModel(database, &single{Id: 42, Name: "x"}); "42" != got {
        t.Fatalf("single pk: got %q, want 42", got)
    }

    if got := entityIdFromModel(database, &single{Id: 0, Name: "x"}); "0" != got {
        t.Fatalf("zero pk: got %q, want 0", got)
    }

    type pointerKey struct {
        bun.BaseModel `bun:"table:pointer_key"`

        Id *uint64 `bun:"id,pk"`
    }
    id := uint64(7)
    if got := entityIdFromModel(database, &pointerKey{Id: &id}); "7" != got {
        t.Fatalf("pointer pk: got %q, want 7", got)
    }
    if got := entityIdFromModel(database, &pointerKey{Id: nil}); "" != got {
        t.Fatalf("nil pointer pk: got %q, want empty", got)
    }

    type composite struct {
        bun.BaseModel `bun:"table:composite"`

        A int64 `bun:"a,pk"`
        B int64 `bun:"b,pk"`
    }
    if got := entityIdFromModel(database, &composite{A: 1, B: 2}); "1:2" != got {
        t.Fatalf("composite pk: got %q, want 1:2", got)
    }

    type noKey struct {
        bun.BaseModel `bun:"table:no_key"`

        Name string `bun:"name"`
    }
    if got := entityIdFromModel(database, &noKey{Name: "x"}); "" != got {
        t.Fatalf("no pk: got %q, want empty", got)
    }

    if got := entityIdFromModel(database, "not a struct pointer"); "" != got {
        t.Fatalf("non-struct: got %q, want empty", got)
    }
}

var auditedAccountColumnList = []string{"id", "name", "email", "balance"}

type scriptedTransaction struct {
    database *scriptedDatabase
}

func (instance scriptedTransaction) Commit() error {
    instance.database.commits++

    return instance.database.commitErr
}

func (instance scriptedTransaction) Rollback() error {
    return nil
}

type scriptedResult struct {
    affected int64
    insertId int64
}

func (instance scriptedResult) LastInsertId() (int64, error) {
    return instance.insertId, nil
}

func (instance scriptedResult) RowsAffected() (int64, error) {
    return instance.affected, nil
}

type scriptedRows struct {
    columns []string
    values  [][]driver.Value
    index   int
}

func (instance *scriptedRows) Columns() []string {
    return instance.columns
}

func (instance *scriptedRows) Close() error {
    return nil
}

func (instance *scriptedRows) Next(destination []driver.Value) error {
    if instance.index >= len(instance.values) {
        return io.EOF
    }

    copy(destination, instance.values[instance.index])
    instance.index++

    return nil
}

func newScriptedTracker(storedRow *auditedAccount, options ...EntityOptions) (*Tracker, *scriptedDatabase, *fakeStorage) {
    scripted := &scriptedDatabase{row: storedRow}
    database := bun.NewDB(sql.OpenDB(&scriptedConnector{database: scripted}), mysqldialect.New())
    storage := &fakeStorage{}
    registry := NewRegistry(RegistryConfig{DefaultTable: "melody_audit"})

    for _, entityOptions := range options {
        registry.Register("user", entityOptions)
    }

    return NewTracker(database, NewRecorder(storage, RecorderConfig{Registry: registry})), scripted, storage
}

func TestTracker_DeleteClaimsNothingItDidNotRead(t *testing.T) {
    tracker, scripted, storage := newScriptedTracker(&auditedAccount{
        Id:      42,
        Name:    "real name",
        Email:   "real@example.com",
        Balance: 9999,
    })

    model := &auditedAccount{Id: 42, Name: "FABRICATED", Email: "fake@example.com", Balance: 1}

    if deleteErr := tracker.Delete(auditTestRuntime(context.Background()), "user", "", model, TrackOptions{}); nil != deleteErr {
        t.Fatalf("delete: %v", deleteErr)
    }

    for _, statement := range scripted.statements {
        if true == strings.Contains(statement, "SELECT") {
            t.Fatalf("the default delete must not read the row, got %q", statement)
        }
    }

    if 1 != len(storage.saves) {
        t.Fatalf("expected one audit entry, got %d", len(storage.saves))
    }

    entry := storage.saves[0].entries[0]
    if "42" != entry.EntityId {
        t.Fatalf("expected the entity id derived from the pk, got %q", entry.EntityId)
    }

    for _, forbidden := range []string{"FABRICATED", "fake@example.com", `"old":""`, `"old":0`} {
        if true == strings.Contains(entry.Changes, forbidden) {
            t.Fatalf("the trail must assert nothing about unread fields, found %s in %s", forbidden, entry.Changes)
        }
    }

    if "[]" != entry.Changes {
        t.Fatalf("expected an empty change set rather than the json literal null, got %q", entry.Changes)
    }
}

func TestTracker_DeleteRecordsNothingWhenNoRowMatched(t *testing.T) {
    tracker, _, storage := newScriptedTracker(nil)

    if deleteErr := tracker.Delete(auditTestRuntime(context.Background()), "user", "", &auditedAccount{Id: 42}, TrackOptions{}); nil != deleteErr {
        t.Fatalf("a delete that matched no row must not fail: %v", deleteErr)
    }

    if 0 != len(storage.saves) {
        t.Fatalf("expected no audit entry for a delete that removed nothing, got %d", len(storage.saves))
    }
}

func TestTracker_DeleteCapturesTheStoredRowWhenTheEntityOptsIn(t *testing.T) {
    tracker, scripted, storage := newScriptedTracker(
        &auditedAccount{Id: 42, Name: "real name", Email: "real@example.com", Balance: 9999},
        EntityOptions{CaptureDeleteBeforeImage: true},
    )

    model := &auditedAccount{Id: 42, Name: "FABRICATED", Email: "fake@example.com", Balance: 1}

    if deleteErr := tracker.Delete(auditTestRuntime(context.Background()), "user", "", model, TrackOptions{}); nil != deleteErr {
        t.Fatalf("delete: %v", deleteErr)
    }

    if 2 != len(scripted.statements) {
        t.Fatalf("expected a select followed by a delete, got %d statements: %v", len(scripted.statements), scripted.statements)
    }
    if false == strings.Contains(scripted.statements[0], "SELECT") || false == strings.Contains(scripted.statements[0], "FOR UPDATE") {
        t.Fatalf("expected the row to be loaded and locked before the delete, got %q", scripted.statements[0])
    }

    entry := storage.saves[0].entries[0]
    for _, expected := range []string{`"old":"real name"`, `"old":"real@example.com"`, `"old":9999`} {
        if false == strings.Contains(entry.Changes, expected) {
            t.Fatalf("the before-image must carry the stored row, expected %s in %s", expected, entry.Changes)
        }
    }
    if true == strings.Contains(entry.Changes, "FABRICATED") {
        t.Fatalf("a caller-written before-image must not reach the trail: %s", entry.Changes)
    }

    if "FABRICATED" != model.Name {
        t.Fatalf("the caller model must not be overwritten by the load, got %q", model.Name)
    }
}

func TestTracker_DeleteFailsWhenAnOptedInRowIsAlreadyAbsent(t *testing.T) {
    tracker, scripted, storage := newScriptedTracker(nil, EntityOptions{CaptureDeleteBeforeImage: true})

    deleteErr := tracker.Delete(auditTestRuntime(context.Background()), "user", "", &auditedAccount{Id: 42}, TrackOptions{})
    if nil == deleteErr {
        t.Fatalf("an opted-in delete must fail when the row it must capture is gone")
    }

    for _, statement := range scripted.statements {
        if true == strings.Contains(statement, "DELETE") {
            t.Fatalf("no delete may run once the row could not be loaded, got %q", statement)
        }
    }

    if 0 != len(storage.saves) {
        t.Fatalf("expected no audit entry, got %d", len(storage.saves))
    }
}

func TestResolveEntityId_PrefersCallerSuppliedId(t *testing.T) {
    tracker := &Tracker{database: newTestDatabase()}

    type single struct {
        bun.BaseModel `bun:"table:single"`

        Id int64 `bun:"id,pk,autoincrement"`
    }

    if got := tracker.resolveEntityId("caller-42", &single{Id: 99}); "caller-42" != got {
        t.Fatalf("a caller-supplied id must win, got %q", got)
    }
    if got := tracker.resolveEntityId("", &single{Id: 99}); "99" != got {
        t.Fatalf("an empty id must be derived from the pk, got %q, want 99", got)
    }
}

func TestTracker_RefusesACallerBoundContext(t *testing.T) {
    database := newTestDatabase()
    tracker := NewTracker(database, NewRecorder(&fakeStorage{}, RecorderConfig{}))

    boundCtx := WithDatabase(context.Background(), database)

    insertErr := tracker.Insert(auditTestRuntime(boundCtx), "parityAccount", "1", &parityAccount{Id: 1}, TrackOptions{})
    if nil == insertErr {
        t.Fatalf("expected the caller-bound context to be refused")
    }

    if false == strings.Contains(insertErr.Error(), "refuses a context bound with WithDatabase") {
        t.Fatalf("expected the refusal to name the misuse and the alternative, got: %v", insertErr)
    }
}

func TestTracker_WrapsTheCommitMarginWithTheEntity(t *testing.T) {
    commitErr := errors.New("driver: commit deadlock")
    scripted := &scriptedDatabase{commitErr: commitErr}
    database := bun.NewDB(sql.OpenDB(&scriptedConnector{database: scripted}), mysqldialect.New())
    tracker := NewTracker(database, NewRecorder(&fakeStorage{}, RecorderConfig{}))

    insertErr := tracker.Insert(auditTestRuntime(context.Background()), "parityAccount", "1", &parityAccount{Id: 1, Email: "a@example.com"}, TrackOptions{})
    if nil == insertErr {
        t.Fatalf("expected the commit failure to surface")
    }

    if false == strings.Contains(insertErr.Error(), "audited write transaction failed") {
        t.Fatalf("expected the margin wrap, got: %v", insertErr)
    }

    if false == errors.Is(insertErr, commitErr) {
        t.Fatalf("expected the commit cause to stay reachable by identity, got: %v", insertErr)
    }
}

func TestTracker_LeavesTheUnitOfWorkErrorUnwrapped(t *testing.T) {
    scripted := &scriptedDatabase{}
    database := bun.NewDB(sql.OpenDB(&scriptedConnector{database: scripted}), mysqldialect.New())
    saveErr := errors.New("storage refused")
    tracker := NewTracker(database, NewRecorder(&fakeStorage{failWith: saveErr}, RecorderConfig{}))

    insertErr := tracker.Insert(auditTestRuntime(context.Background()), "parityAccount", "1", &parityAccount{Id: 1}, TrackOptions{})
    if saveErr != insertErr {
        t.Fatalf("expected the unit-of-work error to keep its identity, got: %v", insertErr)
    }
}

func TestEntityIdFromModel_EscapesTheCompositeJoin(t *testing.T) {
    database := newTestDatabase()

    type composite struct {
        bun.BaseModel `bun:"table:composite"`

        Left  string `bun:"left_part,pk"`
        Right string `bun:"right_part,pk"`
    }

    ambiguousLeft := entityIdFromModel(database, &composite{Left: "a:b", Right: "c"})
    ambiguousRight := entityIdFromModel(database, &composite{Left: "a", Right: "b:c"})

    if ambiguousLeft == ambiguousRight {
        t.Fatalf("expected the two composite keys to derive distinct ids, both derived %q", ambiguousLeft)
    }

    if `a\:b:c` != ambiguousLeft {
        t.Fatalf("expected the colon inside a part to be escaped, got %q", ambiguousLeft)
    }
}

func TestEntityIdFromModel_ASingleColumnKeyCarryingAColonIsNotEscaped(t *testing.T) {
    database := newTestDatabase()

    type single struct {
        bun.BaseModel `bun:"table:single"`

        Id string `bun:"id,pk"`
    }

    if derived := entityIdFromModel(database, &single{Id: "tenant:42"}); "tenant:42" != derived {
        t.Fatalf("expected the single-column key unescaped, got %q", derived)
    }

    if derived := entityIdFromModel(database, &single{Id: `a\b`}); `a\b` != derived {
        t.Fatalf("expected the single-column key unescaped, got %q", derived)
    }
}

type nonComparableStorageError struct {
    fields []string
}

func (instance nonComparableStorageError) Error() string {
    return "storage refused " + strings.Join(instance.fields, ",")
}

func TestTracker_AStorageErrorOfANonComparableTypeIsReportedNotPanicked(t *testing.T) {
    scripted := &scriptedDatabase{}
    database := bun.NewDB(sql.OpenDB(&scriptedConnector{database: scripted}), mysqldialect.New())
    tracker := NewTracker(database, NewRecorder(&fakeStorage{failWith: nonComparableStorageError{fields: []string{"iban"}}}, RecorderConfig{}))

    defer func() {
        if recovered := recover(); nil != recovered {
            t.Fatalf("expected the failure reported, it panicked: %v", recovered)
        }
    }()

    insertErr := tracker.Insert(auditTestRuntime(context.Background()), "parityAccount", "1", &parityAccount{Id: 1}, TrackOptions{})

    var storageErr nonComparableStorageError
    if false == errors.As(insertErr, &storageErr) {
        t.Fatalf("expected the storage's failure reachable, got: %v", insertErr)
    }
}

type nonComparableCyclicStorageError struct {
    parts []string
}

func (instance nonComparableCyclicStorageError) Error() string {
    return "non comparable cyclic storage failure"
}

func (instance nonComparableCyclicStorageError) Unwrap() error {
    return instance
}

func TestTracker_AStorageErrorOnACyclicChainIsReported(t *testing.T) {
    scripted := &scriptedDatabase{}
    database := bun.NewDB(sql.OpenDB(&scriptedConnector{database: scripted}), mysqldialect.New())
    tracker := NewTracker(database, NewRecorder(&fakeStorage{failWith: nonComparableCyclicStorageError{parts: []string{"storage"}}}, RecorderConfig{}))

    insertReturned := make(chan error, 1)
    go func() {
        insertReturned <- tracker.Insert(auditTestRuntime(context.Background()), "parityAccount", "1", &parityAccount{Id: 1}, TrackOptions{})
    }()

    select {
    case insertErr := <-insertReturned:
        if nil == insertErr {
            t.Fatal("expected the storage's failure")
        }
    case <-time.After(5 * time.Second):
        t.Fatal("expected the insert to return on an error chain that reaches itself")
    }
}

type auditedLabelled struct {
    bun.BaseModel `bun:"table:audited_labelled"`

    Id     int64             `bun:"id,pk"`
    Labels map[string]string `bun:"labels"`
}

func TestTracker_UpdateReadsTheBeforeImageIntoAModelHoldingNothingOfTheNewOne(t *testing.T) {
    scripted := &scriptedDatabase{rowColumns: []string{"id", "labels"}, rowValues: []driver.Value{int64(42), []byte(`{"tier":"gold"}`)}}
    database := bun.NewDB(sql.OpenDB(&scriptedConnector{database: scripted}), mysqldialect.New())
    storage := &fakeStorage{}
    tracker := NewTracker(database, NewRecorder(storage, RecorderConfig{Registry: NewRegistry(RegistryConfig{DefaultTable: "melody_audit"})}))

    model := &auditedLabelled{Id: 42, Labels: map[string]string{"tier": "gold", "region": "eu"}}

    if updateErr := tracker.Update(auditTestRuntime(context.Background()), "labelled", "", model, TrackOptions{}); nil != updateErr {
        t.Fatalf("update: %v", updateErr)
    }

    if 1 != len(storage.saves) {
        t.Fatalf("expected one audit entry, got %d", len(storage.saves))
    }

    changes := storage.saves[0].entries[0].Changes
    if false == strings.Contains(changes, "region") || true == strings.Contains(changes, `"old":{"region"`) || false == strings.Contains(changes, `"old":{"tier":"gold"}`) {
        t.Fatalf("expected the added key recorded against the stored map alone, got %s", changes)
    }
}

func TestTracker_InsertOfASliceRecordsOneEntryPerRow(t *testing.T) {
    tracker, _, storage := newScriptedTracker(nil)

    rows := []*auditedAccount{{Id: 41, Name: "first"}, {Id: 42, Name: "second"}}
    if insertErr := tracker.Insert(auditTestRuntime(context.Background()), "user", "", &rows, TrackOptions{}); nil != insertErr {
        t.Fatalf("insert: %v", insertErr)
    }

    if 2 != len(storage.saves) {
        t.Fatalf("expected one entry per row, got %d", len(storage.saves))
    }

    for index, expected := range []struct {
        entityId string
        name     string
    }{{entityId: "41", name: "first"}, {entityId: "42", name: "second"}} {
        entry := storage.saves[index].entries[0]
        if expected.entityId != entry.EntityId || false == strings.Contains(entry.Changes, expected.name) {
            t.Fatalf("row %d: expected entity %s carrying %s, got %q %s", index, expected.entityId, expected.name, entry.EntityId, entry.Changes)
        }
    }

    values := []auditedAccount{{Id: 43, Name: "third"}}
    if insertErr := tracker.Insert(auditTestRuntime(context.Background()), "user", "", &values, TrackOptions{}); nil != insertErr || 3 != len(storage.saves) || "43" != storage.saves[2].entries[0].EntityId {
        t.Fatalf("expected a slice of values recorded per row, got %v", insertErr)
    }
}

func TestTracker_InsertOfASliceRefusesACallerSuppliedIdentifier(t *testing.T) {
    tracker, scripted, storage := newScriptedTracker(nil)

    rows := []*auditedAccount{{Id: 41, Name: "first"}}
    if insertErr := tracker.Insert(auditTestRuntime(context.Background()), "user", "41", &rows, TrackOptions{}); nil == insertErr {
        t.Fatal("expected one identifier for several rows refused")
    }

    if 0 != len(storage.saves) || 0 != len(scripted.statements) {
        t.Fatalf("expected nothing written, got %d entries and %q", len(storage.saves), scripted.statements)
    }
}

type contextCapturingStorage struct {
    contexts []context.Context
}

func (instance *contextCapturingStorage) Save(runtimeInstance containercontract.Runtime, table string, entries []Entry, options SaveOptions) error {
    ctx := runtimeInstance.Context()

    instance.contexts = append(instance.contexts, ctx)

    return nil
}

func TestAuditTracker_StillWritesInsideTheCallersUnit(t *testing.T) {
    scripted := &scriptedDatabase{}
    database := bun.NewDB(sql.OpenDB(&scriptedConnector{database: scripted}), mysqldialect.New())
    storage := &contextCapturingStorage{}
    tracker := NewTracker(database, NewRecorder(storage, RecorderConfig{}))

    runErr := bunorm.RunInTransaction(melodyruntime.NewRun(context.Background(), container.NewContainer(container.ContainerConfig{}).NewScope()), database, bunorm.TransactionOptions{}, func(transactionRuntime containercontract.Runtime) error {
        return tracker.Insert(auditTestRuntime(transactionRuntime.Context()), "parityAccount", "1", &parityAccount{Id: 1, Email: "a@example.com"}, TrackOptions{})
    })
    if nil != runErr {
        t.Fatalf("run: %v", runErr)
    }

    if 1 != scripted.begins || 1 != scripted.commits {
        t.Fatalf("expected the tracker to join the unit's transaction, got %d begins and %d commits", scripted.begins, scripted.commits)
    }

    if 1 != len(storage.contexts) {
        t.Fatalf("expected one recording, got %d", len(storage.contexts))
    }

    if _, isTransaction := databaseFromContext(storage.contexts[0], database).(bun.Tx); false == isTransaction {
        t.Fatalf("expected the entry recorded through the unit's transaction")
    }

    if other := bun.NewDB(sql.OpenDB(fakeConnector{}), mysqldialect.New()); other != databaseFromContext(storage.contexts[0], other) {
        t.Fatalf("expected a storage of another database to keep its own")
    }

    boundCtx := WithDatabase(context.Background(), database)
    if insertErr := tracker.Insert(auditTestRuntime(boundCtx), "parityAccount", "1", &parityAccount{Id: 1}, TrackOptions{}); nil == insertErr || false == strings.Contains(insertErr.Error(), "refuses a context bound with WithDatabase") {
        t.Fatalf("expected a caller-made binding still refused, got: %v", insertErr)
    }
}

func TestAuditTracker_RefusesAHandBindingBehindAUnitOfAnotherDatabase(t *testing.T) {
    scripted := &scriptedDatabase{}
    database := bun.NewDB(sql.OpenDB(&scriptedConnector{database: scripted}), mysqldialect.New())
    otherScripted := &scriptedDatabase{}
    other := bun.NewDB(sql.OpenDB(&scriptedConnector{database: otherScripted}), mysqldialect.New())
    tracker := NewTracker(database, NewRecorder(&contextCapturingStorage{}, RecorderConfig{}))

    callerTransaction, beginErr := database.BeginTx(context.Background(), nil)
    if nil != beginErr {
        t.Fatalf("begin: %v", beginErr)
    }
    defer func() {
        _ = callerTransaction.Rollback()
    }()

    handBound := auditTestRuntime(WithDatabase(context.Background(), callerTransaction))

    var insertErr error
    runErr := bunorm.RunInTransaction(handBound, other, bunorm.TransactionOptions{}, func(transactionRuntime containercontract.Runtime) error {
        insertErr = tracker.Insert(auditTestRuntime(transactionRuntime.Context()), "parityAccount", "1", &parityAccount{Id: 1, Email: "a@example.com"}, TrackOptions{})

        return nil
    })
    if nil != runErr {
        t.Fatalf("run: %v", runErr)
    }

    if nil == insertErr || false == strings.Contains(insertErr.Error(), "refuses a context bound with WithDatabase") {
        t.Fatalf("expected the hand binding behind the other database's unit refused, got: %v", insertErr)
    }

    if 1 != scripted.begins {
        t.Fatalf("expected no second transaction begun on the tracker's database, got %d begins", scripted.begins)
    }
}

func TestAuditTracker_OverASecondDatabaseOfThePoolJoinsTheUnit(t *testing.T) {
    scripted := &scriptedDatabase{}
    database := bun.NewDB(sql.OpenDB(&scriptedConnector{database: scripted}), mysqldialect.New())
    twin := bun.NewDB(database.DB, mysqldialect.New())
    tracker := NewTracker(twin, NewRecorder(&contextCapturingStorage{}, RecorderConfig{}))

    runErr := bunorm.RunInTransaction(auditTestRuntime(context.Background()), database, bunorm.TransactionOptions{}, func(transactionRuntime containercontract.Runtime) error {
        return tracker.Insert(auditTestRuntime(transactionRuntime.Context()), "parityAccount", "1", &parityAccount{Id: 1, Email: "a@example.com"}, TrackOptions{})
    })
    if nil != runErr {
        t.Fatalf("run: %v", runErr)
    }

    if 1 != scripted.begins || 1 != scripted.commits {
        t.Fatalf("expected the tracker over the twin to join the unit, got %d begins and %d commits", scripted.begins, scripted.commits)
    }
}

func TestAuditTracker_OverATwinInsideAUnitBuildsItsStatementsThroughTheTwin(t *testing.T) {
    scripted := &scriptedDatabase{}
    database := bun.NewDB(sql.OpenDB(&scriptedConnector{database: scripted}), mysqldialect.New())
    originHook := &countingInsertQueryHook{}
    database.AddQueryHook(originHook)

    twin := bun.NewDB(database.DB, mysqldialect.New())
    twinHook := &countingInsertQueryHook{}
    twin.AddQueryHook(twinHook)

    tracker := NewTracker(twin, NewRecorder(&contextCapturingStorage{}, RecorderConfig{}))

    runErr := bunorm.RunInTransaction(auditTestRuntime(context.Background()), database, bunorm.TransactionOptions{}, func(transactionRuntime containercontract.Runtime) error {
        return tracker.Insert(auditTestRuntime(transactionRuntime.Context()), "parityAccount", "1", &parityAccount{Id: 1, Email: "a@example.com"}, TrackOptions{})
    })
    if nil != runErr {
        t.Fatalf("run: %v", runErr)
    }

    if 1 != twinHook.queries || 0 != originHook.queries {
        t.Fatalf("expected the twin's hook to see the tracked insert and the origin's none, got twin %d origin %d", twinHook.queries, originHook.queries)
    }
}

type skipUpdateArticle struct {
    bun.BaseModel `bun:"table:article"`

    Id        int64  `bun:"id,pk"`
    Title     string `bun:"title"`
    CreatedBy string `bun:"created_by,skipupdate"`
}

type autoincrementCounter struct {
    bun.BaseModel `bun:"table:counter"`

    Id   int64  `bun:"id,pk,autoincrement"`
    Name string `bun:"name"`
}

func recordedIdentifiers(storage *fakeStorage) []string {
    identifiers := []string{}
    for _, save := range storage.saves {
        for _, entry := range save.entries {
            identifiers = append(identifiers, entry.EntityId)
        }
    }

    return identifiers
}

func TestTracker_UpdateLeavesOutAColumnTheStatementSkips(t *testing.T) {
    scripted := &scriptedDatabase{rowColumns: []string{"id", "title", "created_by"}, rowValues: []driver.Value{int64(7), "old", "alice"}}
    storage := &fakeStorage{}
    tracker := NewTracker(bun.NewDB(sql.OpenDB(&scriptedConnector{database: scripted}), mysqldialect.New()), NewRecorder(storage, RecorderConfig{}))

    if updateErr := tracker.Update(auditTestRuntime(context.Background()), "article", "", &skipUpdateArticle{Id: 7, Title: "new"}, TrackOptions{}); nil != updateErr {
        t.Fatal(updateErr)
    }

    changes := string(storage.saves[0].entries[0].Changes)
    if false == strings.Contains(changes, "title") || true == strings.Contains(changes, "created_by") {
        t.Fatalf("expected the title alone, got %s", changes)
    }
}

func TestTracker_InsertOfASliceKeepsTheIdentifiersTheCallerSet(t *testing.T) {
    scripted := &scriptedDatabase{insertId: 12}
    storage := &fakeStorage{}
    tracker := NewTracker(bun.NewDB(sql.OpenDB(&scriptedConnector{database: scripted}), mysqldialect.New()), NewRecorder(storage, RecorderConfig{}))

    rows := []autoincrementCounter{{Id: 10}, {Id: 11}, {Id: 12}}
    if insertErr := tracker.Insert(auditTestRuntime(context.Background()), "counter", "", &rows, TrackOptions{}); nil != insertErr {
        t.Fatal(insertErr)
    }

    if recorded := strings.Join(recordedIdentifiers(storage), ","); "10,11,12" != recorded || 10 != rows[0].Id || 1 != len(scripted.statements) {
        t.Fatalf("expected one statement and the caller's identifiers, got %s, %+v, %v", recorded, rows, scripted.statements)
    }
}

func TestTracker_InsertOfASliceAsksEachGeneratedIdentifier(t *testing.T) {
    scripted := &scriptedDatabase{insertId: 5}
    scripted.execErr = func(query string) error {
        if true == strings.HasPrefix(query, "INSERT") {
            scripted.insertId += 2
        }

        return nil
    }
    storage := &fakeStorage{}
    tracker := NewTracker(bun.NewDB(sql.OpenDB(&scriptedConnector{database: scripted}), mysqldialect.New()), NewRecorder(storage, RecorderConfig{}))

    rows := []*autoincrementCounter{{Name: "a"}, {Id: 40, Name: "b"}, {Name: "c"}}
    if insertErr := tracker.Insert(auditTestRuntime(context.Background()), "counter", "", &rows, TrackOptions{}); nil != insertErr {
        t.Fatal(insertErr)
    }

    if recorded := strings.Join(recordedIdentifiers(storage), ","); "7,9,11" != recorded {
        t.Fatalf("expected each row's own answer, got %s", recorded)
    }
}

func TestTracker_AFailedRowOfASliceRollsBackToTheSavepoint(t *testing.T) {
    inserts := 0
    scripted := &scriptedDatabase{insertId: 5, execErr: func(query string) error {
        if true == strings.HasPrefix(query, "INSERT") {
            inserts++
        }

        if 2 == inserts && true == strings.HasPrefix(query, "INSERT") {
            return errors.New("duplicate")
        }

        return nil
    }}
    storage := &fakeStorage{}
    tracker := NewTracker(bun.NewDB(sql.OpenDB(&scriptedConnector{database: scripted}), mysqldialect.New()), NewRecorder(storage, RecorderConfig{}))

    rows := []autoincrementCounter{{Name: "a"}, {Name: "b"}, {Name: "c"}}
    insertErr := tracker.Insert(auditTestRuntime(context.Background()), "counter", "", &rows, TrackOptions{})

    last := scripted.statements[len(scripted.statements)-1]
    if nil == insertErr || 0 != rows[0].Id || 0 != len(storage.saves) || "ROLLBACK TO SAVEPOINT "+bulkInsertSavepoint != last {
        t.Fatalf("expected the slice undone whole, got %v, %+v, %d saves, last %q", insertErr, rows, len(storage.saves), last)
    }
}

type SkipUpdateEmbed struct {
    CreatedBy string `bun:"created_by,skipupdate"`
    Note      string `bun:"note"`
}

type skipUpdateEmbeddedArticle struct {
    bun.BaseModel `bun:"table:article"`

    Id    int64  `bun:"id,pk"`
    Title string `bun:"title"`
    *SkipUpdateEmbed
}

func TestTracker_UpdateLeavesOutASkippedColumnOfAnEmbeddedPointer(t *testing.T) {
    for name, testCase := range map[string]struct {
        embedded *SkipUpdateEmbed
        note     string
    }{
        "nil": {note: `{"field":"note","old":"kept"}`},
        "set": {embedded: &SkipUpdateEmbed{CreatedBy: "mallory", Note: "changed"}, note: `{"field":"note","old":"kept","new":"changed"}`},
    } {
        t.Run(name, func(t *testing.T) {
            scripted := &scriptedDatabase{rowColumns: []string{"id", "title", "created_by", "note"}, rowValues: []driver.Value{int64(7), "old", "alice", "kept"}}
            storage := &fakeStorage{}
            tracker := NewTracker(bun.NewDB(sql.OpenDB(&scriptedConnector{database: scripted}), mysqldialect.New()), NewRecorder(storage, RecorderConfig{}))

            model := &skipUpdateEmbeddedArticle{Id: 7, Title: "new", SkipUpdateEmbed: testCase.embedded}
            if updateErr := tracker.Update(auditTestRuntime(context.Background()), "article", "", model, TrackOptions{}); nil != updateErr {
                t.Fatal(updateErr)
            }

            if changes := string(storage.saves[0].entries[0].Changes); true == strings.Contains(changes, "created_by") || false == strings.Contains(changes, testCase.note) {
                t.Fatalf("expected the skipped column left out and %s recorded, got %s", testCase.note, changes)
            }

            if testCase.embedded != model.SkipUpdateEmbed || (nil != testCase.embedded && "mallory" != testCase.embedded.CreatedBy) {
                t.Fatalf("expected the caller's model left alone, got %+v", model.SkipUpdateEmbed)
            }
        })
    }
}

type pointerKeyCounter struct {
    bun.BaseModel `bun:"table:counter"`

    Id   *int64 `bun:"id,pk,autoincrement"`
    Name string `bun:"name"`
}

func TestTracker_InsertOfASliceKeepsThePointerKeysTheCallerSet(t *testing.T) {
    storage := &fakeStorage{}
    tracker := NewTracker(bun.NewDB(sql.OpenDB(&scriptedConnector{database: &scriptedDatabase{insertId: 12}}), mysqldialect.New()), NewRecorder(storage, RecorderConfig{}))

    first, second := int64(10), int64(11)
    rows := []pointerKeyCounter{{Id: &first}, {Id: &second}}
    if insertErr := tracker.Insert(auditTestRuntime(context.Background()), "counter", "", &rows, TrackOptions{}); nil != insertErr {
        t.Fatal(insertErr)
    }

    if recorded := strings.Join(recordedIdentifiers(storage), ","); "10,11" != recorded || 10 != first || 11 != second || &first != rows[0].Id {
        t.Fatalf("expected the caller's keys, got %s, %d, %d", recorded, first, second)
    }
}

func TestTracker_DeleteReadsTheBeforeImageIntoAModelHoldingNothingOfThePassedOne(t *testing.T) {
    scripted := &scriptedDatabase{row: &auditedAccount{Id: 42}, rowColumns: []string{"id", "labels"}, rowValues: []driver.Value{int64(42), []byte(`{"tier":"gold"}`)}}
    database := bun.NewDB(sql.OpenDB(&scriptedConnector{database: scripted}), mysqldialect.New())
    storage := &fakeStorage{}
    registry := NewRegistry(RegistryConfig{DefaultTable: "melody_audit"}).Register("labelled", EntityOptions{CaptureDeleteBeforeImage: true})
    tracker := NewTracker(database, NewRecorder(storage, RecorderConfig{Registry: registry}))

    model := &auditedLabelled{Id: 42, Labels: map[string]string{"tier": "gold", "region": "eu"}}

    if deleteErr := tracker.Delete(auditTestRuntime(context.Background()), "labelled", "", model, TrackOptions{}); nil != deleteErr {
        t.Fatalf("delete: %v", deleteErr)
    }

    if 1 != len(storage.saves) {
        t.Fatalf("expected one audit entry, got %d", len(storage.saves))
    }

    changes := storage.saves[0].entries[0].Changes
    if false == strings.Contains(changes, `"old":{"tier":"gold"}`) || true == strings.Contains(changes, "region") {
        t.Fatalf("expected the stored map alone in the deleted row's image, got %s", changes)
    }
}

type SkipUpdateAddress struct {
    City      string `bun:"city"`
    CreatedBy string `bun:"created_by,skipupdate"`
}

type skipUpdatePrefixedArticle struct {
    bun.BaseModel `bun:"table:article"`

    Id      int64             `bun:"id,pk"`
    Address SkipUpdateAddress `bun:"embed:address_"`
}

func TestTracker_UpdateRecordsAPrefixedEmbedAsTheRowHoldsIt(t *testing.T) {
    for city, expected := range map[string]string{
        "Cluj": `[]`,
        "Iasi": `[{"field":"Address","old":{"City":"Cluj","CreatedBy":"alice"},"new":{"City":"Iasi","CreatedBy":"alice"}}]`,
    } {
        t.Run(city, func(t *testing.T) {
            scripted := &scriptedDatabase{rowColumns: []string{"id", "address_city", "address_created_by"}, rowValues: []driver.Value{int64(7), "Cluj", "alice"}}
            storage := &fakeStorage{}
            tracker := NewTracker(bun.NewDB(sql.OpenDB(&scriptedConnector{database: scripted}), mysqldialect.New()), NewRecorder(storage, RecorderConfig{}))

            model := &skipUpdatePrefixedArticle{Id: 7, Address: SkipUpdateAddress{City: city, CreatedBy: "mallory"}}
            if updateErr := tracker.Update(auditTestRuntime(context.Background()), "article", "", model, TrackOptions{}); nil != updateErr {
                t.Fatal(updateErr)
            }

            if changes := string(storage.saves[0].entries[0].Changes); expected != changes || "mallory" != model.Address.CreatedBy {
                t.Fatalf("expected %s and the caller's model left alone, got %s and %+v", expected, changes, model.Address)
            }
        })
    }
}

type skipUpdatePointerArticle struct {
    bun.BaseModel `bun:"table:article"`

    Id      int64              `bun:"id,pk"`
    Address *SkipUpdateAddress `bun:"embed:address_"`
}

func TestTracker_UpdateToANilPrefixedEmbedKeepsTheSkippedColumn(t *testing.T) {
    scripted := &scriptedDatabase{rowColumns: []string{"id", "address_city", "address_created_by"}, rowValues: []driver.Value{int64(7), "Cluj", "alice"}}
    storage := &fakeStorage{}
    tracker := NewTracker(bun.NewDB(sql.OpenDB(&scriptedConnector{database: scripted}), mysqldialect.New()), NewRecorder(storage, RecorderConfig{}))

    model := &skipUpdatePointerArticle{Id: 7}
    if updateErr := tracker.Update(auditTestRuntime(context.Background()), "article", "", model, TrackOptions{}); nil != updateErr {
        t.Fatal(updateErr)
    }

    if changes := string(storage.saves[0].entries[0].Changes); false == strings.Contains(changes, `"new":{"City":"","CreatedBy":"alice"}`) || nil != model.Address {
        t.Fatalf("expected the column the statement leaves out kept, got %s", changes)
    }
}
