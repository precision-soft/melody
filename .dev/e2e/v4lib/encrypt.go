package main

import (
    "context"
    "database/sql/driver"
    "encoding/json"
    "fmt"
    "strings"

    "github.com/precision-soft/melody/integrations/bunorm/v4/encrypt"
    melodyconfig "github.com/precision-soft/melody/v4/config"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/uptrace/bun"
)

/* the markers bind a column type to a key compartment, each naming a cipher the module installs under that name */
type crmCipherRef struct{}

func (instance crmCipherRef) CipherName() string {
    return "crm"
}

type billingCipherRef struct{}

func (instance billingCipherRef) CipherName() string {
    return "billing"
}

type unregisteredCipherRef struct{}

func (instance unregisteredCipherRef) CipherName() string {
    return "unregistered"
}

/* two columns of one compartment, each sealed bound to its own label */
type ibanSealRef struct{}

func (instance ibanSealRef) CipherName() string {
    return "crm"
}

func (instance ibanSealRef) SealBinding() string {
    return "customer.iban"
}

type noteSealRef struct{}

func (instance noteSealRef) CipherName() string {
    return "crm"
}

func (instance noteSealRef) SealBinding() string {
    return "customer.note"
}

/* harnessRegistrar hands the module a container to register into, the way an application does at boot */
type harnessRegistrar struct {
    containercontract.Container
}

func (instance harnessRegistrar) RegisterService(serviceName string, provider any, options containercontract.RegisterOptions) {
    instance.MustRegister(serviceName, provider, options)
}

func (instance harnessRegistrar) Environment() string {
    return melodyconfig.EnvironmentProduction
}

/* runEncryptCompartmentCheck installs two compartments through the v4 encrypt module, each with a key provider of its own: a column round trips through its compartment and the other cannot read it, the deterministic variant is searchable inside one and differs across them, every rendering is redacted, an unregistered compartment refuses rather than fall back, and a seal bound to one column does not open through another of the same compartment */
func runEncryptCompartmentCheck() {
    crmCipher := encrypt.NewCipher(encrypt.NewStaticKeyProvider(encrypt.KeyRing{CurrentKeyId: "crm-v1", Keys: map[string][]byte{"crm-v1": []byte("0123456789abcdef0123456789abcdef")}}), encrypt.CipherConfig{})
    billingCipher := encrypt.NewCipher(encrypt.NewStaticKeyProvider(encrypt.KeyRing{CurrentKeyId: "billing-v1", Keys: map[string][]byte{"billing-v1": []byte("fedcba9876543210fedcba9876543210")}}), encrypt.CipherConfig{})

    encrypt.NewModule(encrypt.ModuleConfig{
        Contexts: []encrypt.CommandContextConfig{
            {Name: "crm", Cipher: crmCipher},
            {Name: "billing", Cipher: billingCipher},
        },
        SealBindings: []encrypt.SealBindingConfig{{Reference: ibanSealRef{}}, {Reference: noteSealRef{}}},
    }).RegisterServices(harnessRegistrar{Container: container.NewContainer(container.ContainerConfig{})})

    plaintext := "RO49 AAAA 1B31 0075 9384 0000"
    crmColumn := encrypt.EncryptedStringFor[crmCipherRef](plaintext)
    ciphertext := driverValueString(crmColumn.Value())
    if true == strings.Contains(ciphertext, plaintext) {
        fail("v4 encrypt: the ciphertext contains the plaintext")
    }

    var restored encrypt.EncryptedStringFor[crmCipherRef]
    if scanErr := restored.Scan(ciphertext); nil != scanErr || plaintext != string(restored) {
        fail("v4 encrypt: the crm column read back %q (%v), wanted the plaintext", string(restored), scanErr)
    }
    pass("v4 encrypt: a compartment's column round trips through its own cipher")

    var crossColumn encrypt.EncryptedStringFor[billingCipherRef]
    if crossErr := crossColumn.Scan(ciphertext); nil == crossErr || plaintext == string(crossColumn) {
        fail("v4 encrypt: the billing compartment read a crm ciphertext (err %v)", crossErr)
    }
    if ciphertext == driverValueString(encrypt.EncryptedStringFor[billingCipherRef](plaintext).Value()) {
        fail("v4 encrypt: both compartments sealed the same plaintext alike")
    }
    pass("v4 encrypt: the compartments are isolated, billing cannot read crm, and their ciphertexts differ")

    firstDeterministic := encrypt.EncryptedDeterministicStringFor[crmCipherRef](plaintext)
    firstStored := driverValueString(firstDeterministic.Value())
    if firstStored != driverValueString(encrypt.EncryptedDeterministicStringFor[crmCipherRef](plaintext).Value()) {
        fail("v4 encrypt: the deterministic cipher sealed one plaintext two ways")
    }
    if firstStored == driverValueString(encrypt.EncryptedDeterministicStringFor[billingCipherRef](plaintext).Value()) {
        fail("v4 encrypt: the deterministic seal is equal across compartments, so equality leaks across keys")
    }
    pass("v4 encrypt: deterministic values are searchable inside a compartment and differ across compartments")

    if true == strings.Contains(fmt.Sprintf("%v %s %+v %#v %v %#v", crmColumn, crmColumn, crmColumn, crmColumn, firstDeterministic, firstDeterministic), plaintext) {
        fail("v4 encrypt: the plaintext leaked through a formatting verb")
    }
    encoded, marshalErr := json.Marshal(map[string]any{"iban": crmColumn})
    if nil != marshalErr || true == strings.Contains(string(encoded), plaintext) || true == strings.Contains(crmColumn.LogValue().String(), plaintext) {
        fail("v4 encrypt: the plaintext leaked through json %s (%v) or the log value", encoded, marshalErr)
    }
    pass("v4 encrypt redacts the plaintext in string, format, log and json renderings")

    if _, unregisteredErr := encrypt.EncryptedStringFor[unregisteredCipherRef](plaintext).Value(); nil == unregisteredErr {
        fail("v4 encrypt: an unregistered compartment sealed with a fallback cipher")
    }
    pass("v4 encrypt refuses to seal for an unregistered compartment")

    ibanSeal := driverValueString(encrypt.EncryptedStringFor[ibanSealRef](plaintext).Value())

    var ibanRead encrypt.EncryptedStringFor[ibanSealRef]
    if scanErr := ibanRead.Scan(ibanSeal); nil != scanErr || plaintext != string(ibanRead) {
        fail("v4 encrypt: the bound iban column read back %q (%v)", string(ibanRead), scanErr)
    }

    var noteRead encrypt.EncryptedStringFor[noteSealRef]
    if moveErr := noteRead.Scan(ibanSeal); nil == moveErr || plaintext == string(noteRead) {
        fail("v4 encrypt: a seal bound to customer.iban opened through customer.note (err %v)", moveErr)
    }
    pass("v4 encrypt: a seal bound to customer.iban opens through its own column and not through customer.note, under one key")
}

/* driverValueString renders what a column hands the driver, a string or bytes */
func driverValueString(value driver.Value, valueErr error) string {
    if nil != valueErr {
        fail("v4 encrypt: column Value: %v", valueErr)
    }

    switch typed := value.(type) {
    case string:
        return typed
    case []byte:
        return string(typed)
    }

    fail("v4 encrypt: column Value returned %T, wanted a string or bytes", value)

    return ""
}

func readEncryptMigrateProbe(database *bun.DB, table string) []string {
    rows, queryErr := database.DB.QueryContext(context.Background(), "SELECT secret FROM "+table+" ORDER BY id")
    if nil != queryErr {
        fail("v4 encrypt on postgresql: read the probe table: %v", queryErr)
    }
    defer rows.Close()

    var values []string
    for rows.Next() {
        var value []byte
        if scanErr := rows.Scan(&value); nil != scanErr {
            fail("v4 encrypt on postgresql: scan the probe table: %v", scanErr)
        }

        values = append(values, string(value))
    }

    return values
}

type encryptMigrateRow struct {
    bun.BaseModel `bun:"table:e2e_v4_encrypt_migrate"`

    Id     int64                                    `bun:"id,pk"`
    Secret encrypt.EncryptedStringFor[crmCipherRef] `bun:"secret"`
}

func assertEncryptMigrateRowsRead(database *bun.DB, plaintexts []string, stage string) {
    var rows []encryptMigrateRow
    if selectErr := database.NewSelect().Model(&rows).Order("id").Scan(context.Background()); nil != selectErr {
        fail("v4 encrypt on postgresql: the column type read %s: %v", stage, selectErr)
    }

    if len(plaintexts) != len(rows) {
        fail("v4 encrypt on postgresql: the column type read %d rows %s, wanted %d", len(rows), stage, len(plaintexts))
    }

    for index, row := range rows {
        if plaintexts[index] != string(row.Secret) {
            fail("v4 encrypt on postgresql: the column type read row %d as %q %s, wanted %q", index+1, string(row.Secret), stage, plaintexts[index])
        }
    }
}

func runEncryptMigratePostgresCheck(dsn string) {
    database := openPostgres(dsn)
    defer database.Close()

    table := "e2e_v4_encrypt_migrate"
    plaintexts := []string{"RO49 AAAA 1B31 0075 9384 0000", "o'neil", "ünïcödé ✓"}

    for _, statement := range []string{"DROP TABLE IF EXISTS " + table, "CREATE TABLE " + table + " (id bigint PRIMARY KEY, secret bytea NOT NULL)"} {
        if _, execErr := database.ExecContext(context.Background(), statement); nil != execErr {
            fail("v4 encrypt on postgresql: %s: %v", statement, execErr)
        }
    }
    defer database.ExecContext(context.Background(), "DROP TABLE IF EXISTS "+table)

    for index, plaintext := range plaintexts {
        if _, insertErr := database.ExecContext(context.Background(), "INSERT INTO "+table+" (id, secret) VALUES (?, ?)", index+1, []byte(plaintext)); nil != insertErr {
            fail("v4 encrypt on postgresql: insert: %v", insertErr)
        }
    }

    keys := map[string][]byte{"v1": []byte("0123456789abcdef0123456789abcdef"), "v2": []byte("fedcba9876543210fedcba9876543210")}
    cipherInstance := encrypt.NewCipher(encrypt.NewStaticKeyProvider(encrypt.KeyRing{CurrentKeyId: "v1", Keys: keys}), encrypt.CipherConfig{})
    encrypt.NewModule(encrypt.ModuleConfig{
        Contexts: []encrypt.CommandContextConfig{{Name: "crm", Cipher: cipherInstance}},
    }).RegisterServices(harnessRegistrar{Container: container.NewContainer(container.ContainerConfig{})})
    migrator := encrypt.NewMigrator(database, cipherInstance)
    specification := encrypt.TableSpecification{Table: table, PrimaryKey: "id", Columns: []string{"secret"}}

    if _, encryptErr := migrator.MigrateEncrypt(newRuntime(), specification); nil != encryptErr {
        fail("v4 encrypt on postgresql: encrypt: %v", encryptErr)
    }

    rotatedOnly := encrypt.NewCipher(encrypt.NewStaticKeyProvider(encrypt.KeyRing{CurrentKeyId: "v2", Keys: map[string][]byte{"v2": keys["v2"]}}), encrypt.CipherConfig{})
    for index, stored := range readEncryptMigrateProbe(database, table) {
        if true == strings.Contains(stored, plaintexts[index]) {
            fail("v4 encrypt on postgresql: row %d still holds its plaintext", index+1)
        }

        if _, rotatedErr := rotatedOnly.Decrypt(stored); nil == rotatedErr {
            fail("v4 encrypt on postgresql: row %d opens under the key it was not sealed with", index+1)
        }
    }
    assertEncryptMigrateRowsRead(database, plaintexts, "after the encrypt")
    pass("v4 encrypt on postgresql: every row of a bytea column sealed in place, and the column type reads it")

    if _, rotateErr := migrator.MigrateReencrypt(newRuntime(), specification, "v2"); nil != rotateErr {
        fail("v4 encrypt on postgresql: reencrypt: %v", rotateErr)
    }

    for index, stored := range readEncryptMigrateProbe(database, table) {
        if opened, openErr := rotatedOnly.Decrypt(stored); nil != openErr || plaintexts[index] != opened {
            fail("v4 encrypt on postgresql: row %d does not open under the rotated key alone: %q %v", index+1, opened, openErr)
        }
    }
    assertEncryptMigrateRowsRead(database, plaintexts, "after the rotation")

    written := "written through the column type"
    if _, insertErr := database.NewInsert().Model(&encryptMigrateRow{Id: int64(len(plaintexts) + 1), Secret: encrypt.EncryptedStringFor[crmCipherRef](written)}).Exec(context.Background()); nil != insertErr {
        fail("v4 encrypt on postgresql: write through the column type: %v", insertErr)
    }
    plaintexts = append(plaintexts, written)
    pass("v4 encrypt on postgresql: the rotation reseals every row under the target key, and the column type reads and writes beside it")

    if _, decryptErr := migrator.MigrateDecrypt(newRuntime(), specification); nil != decryptErr {
        fail("v4 encrypt on postgresql: decrypt: %v", decryptErr)
    }

    for index, stored := range readEncryptMigrateProbe(database, table) {
        if plaintexts[index] != stored {
            fail("v4 encrypt on postgresql: row %d decrypted to %q, wanted %q", index+1, stored, plaintexts[index])
        }
    }
    pass("v4 encrypt on postgresql: the decrypt restores every plaintext byte for byte")
}
