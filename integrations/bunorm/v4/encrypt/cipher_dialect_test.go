package encrypt

import (
    "database/sql"
    "reflect"
    "strings"
    "testing"

    melodyconfig "github.com/precision-soft/melody/v4/config"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect/mysqldialect"
    "github.com/uptrace/bun/schema"
)

type dialectSecrets struct {
    Iban EncryptedDeterministicString `bun:"iban"`
}

type dialectModel struct {
    Id      int64                                           `bun:"id,pk"`
    Email   EncryptedDeterministicString                    `bun:"email"`
    Note    *EncryptedDeterministicString                   `bun:"note"`
    Json    EncryptedDeterministicString                    `bun:"json,type:json"`
    Bound   EncryptedDeterministicStringFor[crmIbanBinding] `bun:"bound"`
    Secrets dialectSecrets                                  `bun:"embed:secret_"`
}

func dialectDatabase(dialect schema.Dialect) *bun.DB {
    return bun.NewDB(sql.OpenDB(refusingConnector{message: "unused"}), dialect)
}

func dialectConfig(fill byte) ModuleConfig {
    return ModuleConfig{
        Cipher:            ringCipher("k1", fill),
        Contexts:          []CommandContextConfig{{Name: "test-crm", Cipher: ringCipher("k1", fill+100)}},
        SealBindings:      []SealBindingConfig{{Reference: crmIbanBinding{}}},
        BoundDialectsOnly: true,
    }
}

func insertOf(database *bun.DB) string {
    note := EncryptedDeterministicString("note")

    return database.NewInsert().Model(&dialectModel{Id: 1, Email: "email", Note: &note, Json: "json", Bound: "bound", Secrets: dialectSecrets{Iban: "iban"}}).String()
}

func TestBindDialect_WritesTheSqlTheProcessTablesWriteUnderTheSameKeysAndAnotherUnderOthers(t *testing.T) {
    preserveOpenRegistrations(t)

    processConfig := dialectConfig(1)
    processConfig.BoundDialectsOnly = false
    registerIn(melodyconfig.EnvironmentProduction, processConfig)
    database := dialectDatabase(mysqldialect.New())
    expected := insertOf(database)
    expectedWhere := database.NewSelect().Model((*dialectModel)(nil)).Where("email = ?", EncryptedDeterministicString("email")).String()

    if true == strings.Contains(expected, "?!(") {
        t.Fatalf("expected a statement without an error, got %s", expected)
    }

    first := registerIn(melodyconfig.EnvironmentProduction, dialectConfig(1))
    second := registerIn(melodyconfig.EnvironmentProduction, dialectConfig(2))
    firstDatabase := dialectDatabase(first.module.BindDialect(mysqldialect.New()))
    secondDatabase := dialectDatabase(second.module.BindDialect(mysqldialect.New()))

    if bound := insertOf(firstDatabase); expected != bound {
        t.Fatalf("expected the same statement under the same keys:\n%s\n%s", expected, bound)
    }

    if bound := firstDatabase.NewSelect().Model((*dialectModel)(nil)).Where("email = ?", EncryptedDeterministicString("email")).String(); expectedWhere != bound {
        t.Fatalf("expected the same lookup under the same keys:\n%s\n%s", expectedWhere, bound)
    }

    if other := insertOf(secondDatabase); expected == other || true == strings.Contains(other, "?!(") {
        t.Fatalf("expected the second module's own key, got %s", other)
    }

    if unbound := insertOf(database); false == strings.Contains(unbound, "?!(") {
        t.Fatalf("expected a database without the bound dialect refused, got %s", unbound)
    }
}

func TestBindDialect_AModelReadsUnderItsOwnModule(t *testing.T) {
    preserveOpenRegistrations(t)

    module := registerIn(melodyconfig.EnvironmentProduction, dialectConfig(1)).module
    registerIn(melodyconfig.EnvironmentProduction, dialectConfig(2))
    table := dialectDatabase(module.BindDialect(mysqldialect.New())).Table(reflect.TypeOf(dialectModel{}))

    sealed, sealErr := EncryptedDeterministicString("plain").sealUnder(&module.columnCiphers)
    if nil != sealErr {
        t.Fatal(sealErr)
    }

    read := dialectModel{}
    for _, column := range []string{"email", "note", "json", "secret_iban"} {
        if scanErr := table.FieldMap[column].ScanValue(valueOf(&read), sealed); nil != scanErr {
            t.Fatalf("%s: %v", column, scanErr)
        }
    }

    if "plain" != string(read.Email) || nil == read.Note || "plain" != string(*read.Note) || "plain" != string(read.Json) || "plain" != string(read.Secrets.Iban) {
        t.Fatal("expected every column opened under the module's key")
    }

    for _, column := range []string{"email", "note"} {
        if scanErr := table.FieldMap[column].ScanValue(valueOf(&read), nil); nil != scanErr {
            t.Fatalf("%s: %v", column, scanErr)
        }
    }

    if "" != string(read.Email) {
        t.Fatal("expected a null read as the empty value")
    }
}

func TestBindDialect_RefusesNoDialectAndASecondBinding(t *testing.T) {
    module := NewModule(dialectConfig(1))
    for _, dialect := range []schema.Dialect{nil, module.BindDialect(mysqldialect.New())} {
        assertPanics(t, func() { module.BindDialect(dialect) })
    }
}

func TestModule_ApplicationsUnderBoundDialectsOnlyShareTheProcessAndNoOtherDoes(t *testing.T) {
    preserveOpenRegistrations(t)

    first, firstErr := bootIn(melodyconfig.EnvironmentProduction, dialectConfig(1))
    if nil != firstErr {
        t.Fatal(firstErr)
    }

    if _, secondErr := bootIn(melodyconfig.EnvironmentProduction, dialectConfig(2)); nil != secondErr {
        t.Fatal(secondErr)
    }

    if refusal := refusedBoot(func() error {
        _, bootErr := bootIn(melodyconfig.EnvironmentProduction, ModuleConfig{Cipher: ringCipher("k1", 1)})

        return bootErr
    }); false == strings.Contains(refusal, "BoundDialectsOnly") {
        t.Fatalf("expected an application over the process-wide tables refused, got %q", refusal)
    }

    if refusal := refusedBoot(func() error {
        first.module.RegisterServices(configuredModuleRegistrar{moduleRegistrar: newModuleRegistrar(), environment: melodyconfig.EnvironmentProduction})

        return nil
    }); false == strings.Contains(refusal, "one application at a time") {
        t.Fatalf("expected the module of an open application refused, got %q", refusal)
    }
}

func TestModule_BoundDialectsOnlyIsRefusedBesideAnOpenApplicationOverTheProcessTables(t *testing.T) {
    preserveOpenRegistrations(t)

    open, openErr := bootIn(melodyconfig.EnvironmentProduction, ModuleConfig{Cipher: ringCipher("k1", 1)})
    if nil != openErr {
        t.Fatal(openErr)
    }

    boot := func() error {
        _, bootErr := bootIn(melodyconfig.EnvironmentProduction, dialectConfig(2))

        return bootErr
    }
    if refusal := refusedBoot(boot); false == strings.Contains(refusal, "BoundDialectsOnly") {
        t.Fatalf("expected the boot refused, got %q", refusal)
    }
    expectDefaultWritesUnder(t, ringCipher("k1", 1))

    open.close(t)
    if refusal := refusedBoot(boot); "" != refusal {
        t.Fatalf("expected the boot admitted once the other closed, got %q", refusal)
    }
}

func TestBindDialect_AFactoryCipherReachesTheColumnsOnceBuilt(t *testing.T) {
    preserveOpenRegistrations(t)

    config := ModuleConfig{CipherFactory: factoryOf(ringCipher("k1", 1)), BoundDialectsOnly: true}
    module := registerIn(melodyconfig.EnvironmentProduction, config).module
    if _, sealErr := EncryptedString("plain").sealUnder(&module.columnCiphers); nil == sealErr {
        t.Fatal("expected no cipher before the boot built it")
    }

    booted, bootErr := bootIn(melodyconfig.EnvironmentProduction, config)
    if nil != bootErr {
        t.Fatal(bootErr)
    }

    if _, sealErr := EncryptedString("plain").sealUnder(&booted.module.columnCiphers); nil != sealErr {
        t.Fatal(sealErr)
    }
}

type dialectOwner struct {
    Id    int64           `bun:"id,pk"`
    Phone EncryptedString `bun:"phone"`
}

type dialectClient struct {
    Id    int64         `bun:"id,pk"`
    Owner *dialectOwner `bun:"rel:belongs-to,join:id=id"`
}

func TestBindDialect_AColumnReadThroughANestedStructOpensUnderTheModule(t *testing.T) {
    preserveOpenRegistrations(t)

    module := registerIn(melodyconfig.EnvironmentProduction, dialectConfig(1)).module
    sealed, sealErr := EncryptedString("plain").sealUnder(&module.columnCiphers)
    if nil != sealErr {
        t.Fatal(sealErr)
    }

    field := dialectDatabase(module.BindDialect(mysqldialect.New())).Table(reflect.TypeFor[dialectClient]()).LookupField("owner__phone")
    if nil == field {
        t.Fatal("expected the nested column found")
    }

    read := dialectClient{}
    if scanErr := field.ScanValue(reflect.ValueOf(&read).Elem(), sealed); nil != scanErr {
        t.Fatal(scanErr)
    }

    if nil == read.Owner || "plain" != string(read.Owner.Phone) {
        t.Fatalf("expected the nested column opened, got %+v", read.Owner)
    }
}

type dialectShapes struct {
    Id     int64             `bun:"id,pk"`
    Double **EncryptedString `bun:"double"`
    Packed EncryptedString   `bun:"packed,msgpack"`
}

func TestBindDialect_APointerToAPointerIsSealedAndMsgpackRefused(t *testing.T) {
    preserveOpenRegistrations(t)

    module := registerIn(melodyconfig.EnvironmentProduction, dialectConfig(1)).module
    database := dialectDatabase(module.BindDialect(mysqldialect.New()))
    column := EncryptedString("plain")
    pointer := &column

    if statement := database.NewInsert().Model(&dialectShapes{Double: &pointer}).Column("double").String(); true == strings.Contains(statement, "plain") || true == strings.Contains(statement, "?!(") || false == strings.Contains(statement, "X'") {
        t.Fatalf("expected the column sealed, got %s", statement)
    }

    var none *EncryptedString
    if statement := database.NewInsert().Model(&dialectShapes{Double: &none}).Column("double").String(); false == strings.Contains(statement, "NULL") {
        t.Fatalf("expected a nil pointer written null, got %s", statement)
    }

    sealed, sealErr := column.sealUnder(&module.columnCiphers)
    if nil != sealErr {
        t.Fatal(sealErr)
    }

    read := dialectShapes{}
    table := database.Table(reflect.TypeFor[dialectShapes]())
    if scanErr := table.FieldMap["double"].ScanValue(reflect.ValueOf(&read).Elem(), sealed); nil != scanErr || "plain" != string(**read.Double) {
        t.Fatalf("expected the column opened, got %v", scanErr)
    }

    if statement := database.NewInsert().Model(&dialectShapes{Packed: "plain"}).Column("packed").String(); false == strings.Contains(statement, "msgpack") || true == strings.Contains(strings.ToLower(statement), "706c61696e") {
        t.Fatalf("expected msgpack refused, got %s", statement)
    }

    if scanErr := table.FieldMap["packed"].ScanValue(reflect.ValueOf(&read).Elem(), []byte("plain")); nil == scanErr {
        t.Fatal("expected the read of a msgpack column refused")
    }
}

func TestLookupCandidatesFor_ReadsTheCiphersOfTheDatabaseTheQueryRunsOver(t *testing.T) {
    preserveOpenRegistrations(t)

    lookup := func(database *bun.DB) string {
        return database.NewSelect().Model((*dialectModel)(nil)).Where("bound IN (?)", LookupCandidatesFor[crmIbanBinding]("iban")).String()
    }

    processConfig := dialectConfig(1)
    processConfig.BoundDialectsOnly = false
    registerIn(melodyconfig.EnvironmentProduction, processConfig)
    candidates, candidatesErr := CiphertextCandidatesFor[crmIbanBinding]("iban")
    if nil != candidatesErr {
        t.Fatal(candidatesErr)
    }
    unboundDatabase := dialectDatabase(mysqldialect.New())
    expected := unboundDatabase.NewSelect().Model((*dialectModel)(nil)).Where("bound IN (?)", bun.In(candidates)).String()
    if written := lookup(unboundDatabase); expected != written {
        t.Fatalf("expected what bun.In writes:\n%s\n%s", expected, written)
    }

    first := registerIn(melodyconfig.EnvironmentProduction, dialectConfig(1)).module
    second := registerIn(melodyconfig.EnvironmentProduction, dialectConfig(2)).module
    if written := lookup(dialectDatabase(first.BindDialect(mysqldialect.New()))); expected != written {
        t.Fatalf("expected the first module's candidates:\n%s\n%s", expected, written)
    }

    if written := lookup(dialectDatabase(second.BindDialect(mysqldialect.New()))); expected == written || true == strings.Contains(written, "?!(") {
        t.Fatalf("expected the second module's candidates, got %s", written)
    }

    if written := lookup(unboundDatabase); false == strings.Contains(written, "?!(") {
        t.Fatalf("expected a database without the bound dialect refused, got %s", written)
    }
}

func TestModule_ARefusedMixLeavesTheProcessTablesEmpty(t *testing.T) {
    preserveOpenRegistrations(t)

    bound := registerIn(melodyconfig.EnvironmentProduction, dialectConfig(1))
    process := registerIn(melodyconfig.EnvironmentProduction, ModuleConfig{Cipher: ringCipher("k1", 2)})
    bound.claim()

    if refusal := refusedBoot(func() error {
        process.claim()

        return nil
    }); false == strings.Contains(refusal, "BoundDialectsOnly") {
        t.Fatalf("expected the mix refused, got %q", refusal)
    }

    if _, valueErr := EncryptedString("plain").Value(); nil == valueErr {
        t.Fatal("expected no cipher left by the refused application")
    }

    withdrawRegistries()
    if _, valueErr := EncryptedString("plain").Value(); nil == valueErr {
        t.Fatal("expected a withdrawal to leave out the bound application's ciphers")
    }
}

func valueOf(model *dialectModel) reflect.Value {
    return reflect.ValueOf(model).Elem()
}
