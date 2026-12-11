package pgsql

import (
    "bytes"
    "context"
    "crypto/sha256"
    "database/sql"
    "database/sql/driver"
    "encoding/hex"
    "errors"
    "net/url"
    "os"
    "strconv"
    "strings"
    "sync/atomic"
    "testing"
    "time"

    "github.com/jackc/pgx/v5"
    "github.com/jackc/pgx/v5/stdlib"
    "github.com/precision-soft/melody/integrations/bunorm/v4/encrypt"
    "github.com/precision-soft/melody/v4/bound"
    melodycli "github.com/precision-soft/melody/v4/cli"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect/pgdialect"
    "github.com/uptrace/bun/driver/pgdriver"
)

type encryptProbeDriver struct {
    name         string
    interpolates bool
    open         func(t *testing.T, dsn string) *sql.DB
}

func openEncryptProbePgx(t *testing.T, dsn string) *sql.DB {
    config, parseErr := pgx.ParseConfig(dsn)
    if nil != parseErr {
        t.Fatalf("parse %s: %v", dsn, parseErr)
    }

    return stdlib.OpenDB(*config)
}

func encryptProbePgxMode(name string, execMode string, interpolates bool) encryptProbeDriver {
    return encryptProbeDriver{
        name:         name,
        interpolates: interpolates,
        open: func(t *testing.T, dsn string) *sql.DB {
            return openEncryptProbePgx(t, encryptProbeDsnWith(t, dsn, map[string]string{"default_query_exec_mode": execMode}))
        },
    }
}

var encryptProbeDrivers = []encryptProbeDriver{
    {
        name:         "pgdriver",
        interpolates: true,
        open: func(t *testing.T, dsn string) *sql.DB {
            return sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
        },
    },
    {
        name: "pgx",
        open: openEncryptProbePgx,
    },
    encryptProbePgxMode("pgx exec mode", "exec", false),
}

func encryptProbeDriversNamed(t *testing.T, names ...string) []encryptProbeDriver {
    t.Helper()

    var drivers []encryptProbeDriver
    for _, name := range names {
        found := false
        for _, driver := range append(append([]encryptProbeDriver{}, encryptProbeDrivers...), encryptProbeOtherPgxModes...) {
            if name == driver.name {
                drivers = append(drivers, driver)
                found = true
            }
        }

        if false == found {
            t.Fatalf("no encrypt probe driver is named %q", name)
        }
    }

    return drivers
}

var encryptProbeOtherPgxModes = []encryptProbeDriver{
    encryptProbePgxMode("pgx simple protocol", "simple_protocol", true),
    encryptProbePgxMode("pgx describe exec", "describe_exec", false),
    encryptProbePgxMode("pgx cache describe", "cache_describe", false),
}

func encryptProbeDsnWith(t *testing.T, dsn string, parameters map[string]string) string {
    t.Helper()

    if 0 == len(parameters) {
        return dsn
    }

    parsed, parseErr := url.Parse(dsn)
    if nil != parseErr {
        t.Fatalf("parse POSTGRES_DSN as a URL: %v", parseErr)
    }

    query := parsed.Query()
    for name, value := range parameters {
        query.Set(name, value)
    }
    parsed.RawQuery = query.Encode()

    return parsed.String()
}

func encryptProbeDsn(t *testing.T) string {
    t.Helper()

    dsn := os.Getenv("POSTGRES_DSN")
    if "" == dsn {
        t.Skip("POSTGRES_DSN not set; skipping pgsql encrypt integration test")
    }

    return dsn
}

func forEachEncryptProbeDriver(t *testing.T, test func(t *testing.T, database *bun.DB)) {
    forEachEncryptProbeDriverOver(t, encryptProbeDrivers, nil, func(t *testing.T, driver encryptProbeDriver, database *bun.DB) { test(t, database) })
}

func forEachEncryptProbeDriverOver(t *testing.T, drivers []encryptProbeDriver, parameters map[string]string, test func(t *testing.T, driver encryptProbeDriver, database *bun.DB)) {
    dsn := encryptProbeDsnWith(t, encryptProbeDsn(t), parameters)

    for _, driver := range drivers {
        t.Run(driver.name, func(t *testing.T) {
            sqlDatabase := driver.open(t, dsn)
            t.Cleanup(func() { _ = sqlDatabase.Close() })

            test(t, driver, bun.NewDB(sqlDatabase, pgdialect.New()))
        })
    }
}

var encryptProbePlaintexts = []string{"alpha", "o'neil", `back\slash`, "ünïcödé ✓", "", strings.Repeat("long", 80), "with\x00nul"}

func encryptProbeCipher(currentKeyId string, keyIds ...string) encrypt.Cipher {
    keys := map[string][]byte{}
    for _, keyId := range keyIds {
        keys[keyId] = bytes.Repeat([]byte{keyId[len(keyId)-1]}, 32)
    }

    return encrypt.NewCipher(encrypt.NewStaticKeyProvider(encrypt.KeyRing{CurrentKeyId: currentKeyId, Keys: keys}))
}

func createEncryptProbeTable(t *testing.T, database *bun.DB, table string, statements ...string) {
    t.Helper()

    drop := "DROP TABLE IF EXISTS " + table
    t.Cleanup(func() { _, _ = database.ExecContext(context.Background(), drop) })

    for _, statement := range append([]string{drop}, statements...) {
        if _, execErr := database.ExecContext(context.Background(), statement); nil != execErr {
            t.Fatalf("%s: %v", statement, execErr)
        }
    }
}

func insertEncryptProbeRows(t *testing.T, database *bun.DB, table string, plaintexts []string) {
    t.Helper()

    for index, plaintext := range plaintexts {
        if _, insertErr := database.ExecContext(context.Background(), "INSERT INTO "+table+" (id, secret) VALUES (?, ?)", index+1, []byte(plaintext)); nil != insertErr {
            t.Fatalf("insert %d: %v", index+1, insertErr)
        }
    }

    if _, insertErr := database.ExecContext(context.Background(), "INSERT INTO "+table+" (id, secret) VALUES (?, NULL)", len(plaintexts)+1); nil != insertErr {
        t.Fatalf("insert the NULL row: %v", insertErr)
    }
}

func storedEncryptProbeValues(t *testing.T, database *bun.DB, table string) []sql.NullString {
    t.Helper()

    rows, queryErr := database.DB.QueryContext(context.Background(), "SELECT secret FROM "+table+" ORDER BY id")
    if nil != queryErr {
        t.Fatalf("read %s: %v", table, queryErr)
    }
    defer rows.Close()

    var values []sql.NullString
    for rows.Next() {
        var value sql.NullString
        if scanErr := rows.Scan(&value); nil != scanErr {
            t.Fatalf("scan %s: %v", table, scanErr)
        }

        values = append(values, value)
    }

    return values
}

func isSealed(value sql.NullString) bool {
    return true == value.Valid && true == strings.HasPrefix(value.String, "<ENC>\x00")
}

func assertEncryptProbeSealedAs(t *testing.T, cipherInstance encrypt.Cipher, stored []sql.NullString, plaintexts []string) {
    t.Helper()

    for index, plaintext := range plaintexts {
        if false == isSealed(stored[index]) {
            t.Fatalf("expected row %d sealed, got %q", index+1, stored[index].String)
        }

        opened, decryptErr := cipherInstance.Decrypt(stored[index].String)
        if nil != decryptErr || plaintext != opened {
            t.Fatalf("expected row %d to open to %q, got %q %v", index+1, plaintext, opened, decryptErr)
        }
    }

    if true == stored[len(plaintexts)].Valid {
        t.Fatalf("expected the NULL row kept NULL, got %q", stored[len(plaintexts)].String)
    }
}

func encryptProbeErrorChain(err error) string {
    var messages []string
    for nil != err {
        messages = append(messages, err.Error())
        err = errors.Unwrap(err)
    }

    return strings.Join(messages, " <- ")
}

func encryptProbeSpecification(table string) encrypt.TableSpecification {
    return encrypt.TableSpecification{Table: table, PrimaryKey: "id", Columns: []string{"secret"}, BatchSize: bound.Of(2)}
}

type encryptedColumnProbeRecord struct {
    bun.BaseModel `bun:"table:melody_encrypt_column_probe"`

    Id                     int64                                `bun:"id,pk"`
    RandomVarchar          encrypt.EncryptedString              `bun:"random_varchar,type:varchar(1024)"`
    RandomText             encrypt.EncryptedString              `bun:"random_text,type:text"`
    RandomBytea            encrypt.EncryptedString              `bun:"random_bytea,type:bytea"`
    RandomCharacter        encrypt.EncryptedString              `bun:"random_character,type:character(1024)"`
    DeterministicVarchar   encrypt.EncryptedDeterministicString `bun:"deterministic_varchar,type:varchar(1024)"`
    DeterministicText      encrypt.EncryptedDeterministicString `bun:"deterministic_text,type:text"`
    DeterministicBytea     encrypt.EncryptedDeterministicString `bun:"deterministic_bytea,type:bytea"`
    DeterministicCharacter encrypt.EncryptedDeterministicString `bun:"deterministic_character,type:character(1024)"`
}

func TestEncryptedColumn_OnPostgreSql_RoundTripsThroughAVarcharATextACharacterAndAByteaColumn(t *testing.T) {
    cipher := encryptProbeCipher("k1", "k1")
    encrypt.NewModule(encrypt.ModuleConfig{Cipher: cipher}).RegisterServices(&spyServiceRegistrar{})

    forEachEncryptProbeDriver(t, func(t *testing.T, database *bun.DB) {
        ctx := context.Background()

        createEncryptProbeTable(t, database, "melody_encrypt_column_probe")
        if _, createErr := database.NewCreateTable().Model((*encryptedColumnProbeRecord)(nil)).Exec(ctx); nil != createErr {
            t.Fatalf("create the probe table: %v", createErr)
        }

        for index, plaintext := range []string{"alice@example.com", "o'neil", `back\slash`, "ünïcödé ✓", "alice@example.com"} {
            record := &encryptedColumnProbeRecord{
                Id:                     int64(index + 1),
                RandomVarchar:          encrypt.EncryptedString(plaintext),
                RandomText:             encrypt.EncryptedString(plaintext),
                RandomBytea:            encrypt.EncryptedString(plaintext),
                RandomCharacter:        encrypt.EncryptedString(plaintext),
                DeterministicVarchar:   encrypt.EncryptedDeterministicString(plaintext),
                DeterministicText:      encrypt.EncryptedDeterministicString(plaintext),
                DeterministicBytea:     encrypt.EncryptedDeterministicString(plaintext),
                DeterministicCharacter: encrypt.EncryptedDeterministicString(plaintext),
            }
            if _, insertErr := database.NewInsert().Model(record).Exec(ctx); nil != insertErr {
                t.Fatalf("insert %q: %v", plaintext, insertErr)
            }

            loaded := new(encryptedColumnProbeRecord)
            if selectErr := database.NewSelect().Model(loaded).Where("id = ?", record.Id).Scan(ctx); nil != selectErr {
                t.Fatalf("select %q: %v", plaintext, selectErr)
            }

            for column, read := range map[string]string{
                "random_varchar":          string(loaded.RandomVarchar),
                "random_text":             string(loaded.RandomText),
                "random_bytea":            string(loaded.RandomBytea),
                "random_character":        string(loaded.RandomCharacter),
                "deterministic_varchar":   string(loaded.DeterministicVarchar),
                "deterministic_text":      string(loaded.DeterministicText),
                "deterministic_bytea":     string(loaded.DeterministicBytea),
                "deterministic_character": string(loaded.DeterministicCharacter),
            } {
                if plaintext != read {
                    t.Fatalf("%s: expected %q back, got %q", column, plaintext, read)
                }
            }
        }

        var storedText string
        if rawErr := database.DB.QueryRowContext(ctx, "SELECT random_text FROM melody_encrypt_column_probe WHERE id = 1").Scan(&storedText); nil != rawErr {
            t.Fatalf("raw select: %v", rawErr)
        }
        if true == strings.Contains(storedText, "alice") || false == strings.HasPrefix(storedText, `\x3c454e433e00`) {
            t.Fatalf("expected the seal at rest in its bytea hex form, got %q", storedText)
        }

        candidates, candidatesErr := cipher.CiphertextCandidates("alice@example.com")
        if nil != candidatesErr {
            t.Fatalf("candidates: %v", candidatesErr)
        }

        for _, column := range []string{"deterministic_varchar", "deterministic_text", "deterministic_bytea", "deterministic_character"} {
            var matches []encryptedColumnProbeRecord
            if lookupErr := database.NewSelect().Model(&matches).Where("? IN (?)", bun.Ident(column), bun.In(candidates)).Order("id").Scan(ctx); nil != lookupErr {
                t.Fatalf("%s: deterministic lookup: %v", column, lookupErr)
            }

            if 2 != len(matches) || 1 != matches[0].Id || 5 != matches[1].Id {
                t.Fatalf("%s: expected the deterministic lookup to find rows 1 and 5, got %d rows", column, len(matches))
            }
        }
    })
}

func TestMigrator_OnPostgreSql_EncryptsRotatesAndDecryptsATableRoundTrip(t *testing.T) {
    forEachEncryptProbeDriver(t, func(t *testing.T, database *bun.DB) {
        table := "melody_encrypt_probe_round_trip"
        createEncryptProbeTable(t, database, table, "CREATE TABLE "+table+" (id bigint PRIMARY KEY, secret bytea)")
        insertEncryptProbeRows(t, database, table, encryptProbePlaintexts)

        cipherInstance := encryptProbeCipher("v1", "v1", "v2")
        migrator := encrypt.NewMigrator(database, cipherInstance)
        specification := encryptProbeSpecification(table)

        if capacityErr := migrator.EnsureColumnCapacity(newLockRuntime(), specification); nil != capacityErr {
            t.Fatalf("capacity: %v", capacityErr)
        }

        encrypted, encryptErr := migrator.MigrateEncrypt(newLockRuntime(), specification)
        if nil != encryptErr || len(encryptProbePlaintexts)+1 != encrypted {
            t.Fatalf("encrypt: %d %v", encrypted, encryptErr)
        }

        sealed := storedEncryptProbeValues(t, database, table)
        assertEncryptProbeSealedAs(t, cipherInstance, sealed, encryptProbePlaintexts)

        if _, againErr := migrator.MigrateEncrypt(newLockRuntime(), specification); nil != againErr {
            t.Fatalf("encrypt again: %v", againErr)
        }

        for index, value := range storedEncryptProbeValues(t, database, table) {
            if value != sealed[index] {
                t.Fatalf("expected a second encrypt to leave row %d as it was", index+1)
            }
        }

        if capacityErr := migrator.EnsureColumnCapacityForReencrypt(newLockRuntime(), specification, "v2"); nil != capacityErr {
            t.Fatalf("capacity for reencrypt: %v", capacityErr)
        }

        if _, rotateErr := migrator.MigrateReencrypt(newLockRuntime(), specification, "v2"); nil != rotateErr {
            t.Fatalf("reencrypt: %v", rotateErr)
        }

        assertEncryptProbeSealedAs(t, encryptProbeCipher("v2", "v2"), storedEncryptProbeValues(t, database, table), encryptProbePlaintexts)

        decrypted, decryptErr := migrator.MigrateDecrypt(newLockRuntime(), specification)
        if nil != decryptErr || len(encryptProbePlaintexts)+1 != decrypted {
            t.Fatalf("decrypt: %d %v", decrypted, decryptErr)
        }

        restored := storedEncryptProbeValues(t, database, table)
        for index, plaintext := range encryptProbePlaintexts {
            if false == restored[index].Valid || plaintext != restored[index].String {
                t.Fatalf("expected row %d restored to %q byte for byte, got %q", index+1, plaintext, restored[index].String)
            }
        }

        if true == restored[len(encryptProbePlaintexts)].Valid {
            t.Fatalf("expected the NULL row kept NULL")
        }
    })
}

type encryptedTextColumnProbeRecord struct {
    bun.BaseModel `bun:"table:melody_encrypt_probe_hex_text"`

    Id     int64                                `bun:"id,pk"`
    Secret encrypt.EncryptedDeterministicString `bun:"secret,type:text"`
}

func TestMigrator_OnPostgreSql_ATextColumnsByteaHexSealConvertedToByteaIsReadAsTheSealNotSealedAgain(t *testing.T) {
    cipherInstance := encryptProbeCipher("v1", "v1")
    encrypt.NewModule(encrypt.ModuleConfig{Cipher: cipherInstance}).RegisterServices(&spyServiceRegistrar{})

    forEachEncryptProbeDriver(t, func(t *testing.T, database *bun.DB) {
        ctx := context.Background()
        table := "melody_encrypt_probe_hex_text"
        createEncryptProbeTable(t, database, table, "CREATE TABLE "+table+" (id bigint PRIMARY KEY, secret text)")

        for index, plaintext := range []string{"alice@example.com", "o'neil"} {
            if _, insertErr := database.NewInsert().Model(&encryptedTextColumnProbeRecord{Id: int64(index + 1), Secret: encrypt.EncryptedDeterministicString(plaintext)}).Exec(ctx); nil != insertErr {
                t.Fatalf("insert %q: %v", plaintext, insertErr)
            }
        }
        if _, insertErr := database.ExecContext(ctx, "INSERT INTO "+table+" (id, secret) VALUES (3, 'plain')"); nil != insertErr {
            t.Fatalf("insert the plaintext row: %v", insertErr)
        }

        if _, alterErr := database.ExecContext(ctx, "ALTER TABLE "+table+" ALTER COLUMN secret TYPE bytea USING convert_to(secret, 'UTF8')"); nil != alterErr {
            t.Fatalf("convert the column: %v", alterErr)
        }

        specification := encryptProbeSpecification(table)
        specification.Deterministic = true

        migrator := encrypt.NewMigrator(database, cipherInstance)
        if _, encryptErr := migrator.MigrateEncrypt(newLockRuntime(), specification); nil != encryptErr {
            t.Fatalf("encrypt: %v", encryptErr)
        }

        stored := storedEncryptProbeValues(t, database, table)
        for index, plaintext := range []string{"alice@example.com", "o'neil", "plain"} {
            if false == isSealed(stored[index]) {
                t.Fatalf("expected row %d stored as the seal itself, got %q", index+1, stored[index].String)
            }

            opened, decryptErr := cipherInstance.Decrypt(stored[index].String)
            if nil != decryptErr || plaintext != opened {
                t.Fatalf("expected row %d sealed once and opening to %q, got %q %v", index+1, plaintext, opened, decryptErr)
            }
        }

        candidates, candidatesErr := cipherInstance.CiphertextCandidates("alice@example.com")
        if nil != candidatesErr {
            t.Fatalf("candidates: %v", candidatesErr)
        }

        var matches []encryptedTextColumnProbeRecord
        if lookupErr := database.NewSelect().Model(&matches).Where("secret IN (?)", bun.In(candidates)).Scan(ctx); nil != lookupErr || 1 != len(matches) || 1 != matches[0].Id {
            t.Fatalf("expected the deterministic lookup to find row 1 after the run, got %d rows %v", len(matches), lookupErr)
        }
    })
}

func TestMigrator_OnPostgreSql_ADeterministicRunSealsEqualPlaintextsAlike(t *testing.T) {
    forEachEncryptProbeDriver(t, func(t *testing.T, database *bun.DB) {
        table := "melody_encrypt_probe_deterministic"
        createEncryptProbeTable(t, database, table, "CREATE TABLE "+table+" (id bigint PRIMARY KEY, secret bytea)")
        insertEncryptProbeRows(t, database, table, []string{"same", "same", "other"})

        cipherInstance := encryptProbeCipher("v1", "v1")
        specification := encryptProbeSpecification(table)
        specification.Deterministic = true

        if _, encryptErr := encrypt.NewMigrator(database, cipherInstance).MigrateEncrypt(newLockRuntime(), specification); nil != encryptErr {
            t.Fatalf("encrypt: %v", encryptErr)
        }

        stored := storedEncryptProbeValues(t, database, table)
        assertEncryptProbeSealedAs(t, cipherInstance, stored, []string{"same", "same", "other"})

        if stored[0] != stored[1] || stored[0] == stored[2] {
            t.Fatalf("expected equal plaintexts sealed alike and a different one apart")
        }
    })
}

func TestMigrator_OnPostgreSql_RefusesAPagingKeyThatIsNotASingleUniqueNotNullColumn(t *testing.T) {
    forEachEncryptProbeDriver(t, func(t *testing.T, database *bun.DB) {
        table := "melody_encrypt_probe_paging_key"

        for name, statements := range map[string][]string{
            "a nullable unique column": {"CREATE TABLE " + table + " (id bigint UNIQUE, secret bytea)"},
            "a part of a composite key": {"CREATE TABLE " + table + " (id bigint, tenant bigint DEFAULT 1, secret bytea, PRIMARY KEY (id, tenant))"},
            "a partial unique index":    {"CREATE TABLE " + table + " (id bigint NOT NULL, secret bytea)", "CREATE UNIQUE INDEX " + table + "_partial ON " + table + " (id) WHERE id > 0"},
            "an index that is not unique": {"CREATE TABLE " + table + " (id bigint NOT NULL, secret bytea)", "CREATE INDEX " + table + "_plain ON " + table + " (id)"},
            "an expression index":         {"CREATE TABLE " + table + " (id bigint NOT NULL, secret bytea)", "CREATE UNIQUE INDEX " + table + "_expression ON " + table + " ((id + 1))"},
        } {
            t.Run(name, func(t *testing.T) {
                createEncryptProbeTable(t, database, table, statements...)
                insertEncryptProbeRows(t, database, table, []string{"alpha"})

                _, runErr := encrypt.NewMigrator(database, encryptProbeCipher("v1", "v1")).MigrateEncrypt(newLockRuntime(), encryptProbeSpecification(table))
                if nil == runErr || false == strings.Contains(runErr.Error(), "the paging key is not unique") {
                    t.Fatalf("expected the paging key refused, got %v", runErr)
                }

                if true == isSealed(storedEncryptProbeValues(t, database, table)[0]) {
                    t.Fatalf("expected nothing written")
                }
            })
        }

        for name, statements := range map[string][]string{
            "a unique not null column":          {"CREATE TABLE " + table + " (id bigint NOT NULL UNIQUE, secret bytea)"},
            "a unique index with included columns": {"CREATE TABLE " + table + " (id bigint NOT NULL, other bigint, secret bytea)", "CREATE UNIQUE INDEX " + table + "_including ON " + table + " (id) INCLUDE (other)"},
        } {
            t.Run(name, func(t *testing.T) {
                createEncryptProbeTable(t, database, table, statements...)
                insertEncryptProbeRows(t, database, table, []string{"alpha"})

                if _, runErr := encrypt.NewMigrator(database, encryptProbeCipher("v1", "v1")).MigrateEncrypt(newLockRuntime(), encryptProbeSpecification(table)); nil != runErr {
                    t.Fatalf("expected the key admitted, got %v", runErr)
                }
            })
        }
    })
}

func TestMigrator_OnPostgreSql_RefusesAColumnThatIsNotBytea(t *testing.T) {
    forEachEncryptProbeDriver(t, func(t *testing.T, database *bun.DB) {
        table := "melody_encrypt_probe_column_type"

        for _, columnType := range []string{"text", "character varying(255)", "character(16)"} {
            t.Run(columnType, func(t *testing.T) {
                createEncryptProbeTable(t, database, table, "CREATE TABLE "+table+" (id bigint PRIMARY KEY, secret "+columnType+")")
                if _, insertErr := database.ExecContext(context.Background(), "INSERT INTO "+table+" (id, secret) VALUES (1, 'alpha')"); nil != insertErr {
                    t.Fatalf("insert: %v", insertErr)
                }

                for mode, run := range map[string]func(migrator *encrypt.Migrator) error{
                    "encrypt": func(migrator *encrypt.Migrator) error {
                        _, runErr := migrator.MigrateEncrypt(newLockRuntime(), encryptProbeSpecification(table))
                        return runErr
                    },
                    "decrypt": func(migrator *encrypt.Migrator) error {
                        _, runErr := migrator.MigrateDecrypt(newLockRuntime(), encryptProbeSpecification(table))
                        return runErr
                    },
                } {
                    runErr := run(encrypt.NewMigrator(database, encryptProbeCipher("v1", "v1")))
                    if nil == runErr || false == strings.Contains(runErr.Error(), "only a bytea column") {
                        t.Fatalf("%s: expected the column type refused, got %v", mode, runErr)
                    }
                }
            })
        }
    })
}

type cancellingCipher struct {
    encrypt.Cipher
    remaining *atomic.Int64
    cancel    context.CancelFunc
}

func (instance cancellingCipher) Encrypt(plaintext string, options encrypt.EncryptOptions) (string, error) {
    if 0 == instance.remaining.Add(-1) {
        instance.cancel()
    }

    return instance.Cipher.Encrypt(plaintext, options)
}

func (instance cancellingCipher) Unwrap() encrypt.Cipher {
    return instance.Cipher
}

func TestMigrator_OnPostgreSql_ResumesFromTheCursorAfterAnInterruptedRun(t *testing.T) {
    forEachEncryptProbeDriver(t, func(t *testing.T, database *bun.DB) {
        table := "melody_encrypt_probe_resume"
        createEncryptProbeTable(t, database, table, "CREATE TABLE "+table+" (id bigint PRIMARY KEY, secret bytea)")
        insertEncryptProbeRows(t, database, table, encryptProbePlaintexts)

        packageCipher := encryptProbeCipher("v1", "v1")
        remaining := &atomic.Int64{}
        remaining.Store(4)
        ctx, cancel := context.WithCancel(context.Background())
        defer cancel()

        interrupted := cancellingCipher{Cipher: packageCipher, remaining: remaining, cancel: cancel}
        serviceContainer := container.NewContainer(container.ContainerConfig{})
        processed, runErr := encrypt.NewMigrator(database, interrupted).MigrateEncrypt(runtime.NewRun(ctx, serviceContainer.NewScope()), encryptProbeSpecification(table))
        if nil == runErr || false == strings.Contains(runErr.Error(), "interrupted") {
            t.Fatalf("expected the run interrupted, got %d %v", processed, runErr)
        }

        partial := storedEncryptProbeValues(t, database, table)
        sealedCount := 0
        for index := range encryptProbePlaintexts {
            if true == isSealed(partial[index]) {
                sealedCount++
                continue
            }

            if encryptProbePlaintexts[index] != partial[index].String {
                t.Fatalf("expected the untouched row %d kept as it was, got %q", index+1, partial[index].String)
            }
        }

        if 3 != sealedCount || processed != sealedCount {
            t.Fatalf("expected the three rows before the interruption sealed and counted, got %d sealed, %d processed", sealedCount, processed)
        }

        if _, resumeErr := encrypt.NewMigrator(database, packageCipher).MigrateEncrypt(newLockRuntime(), encryptProbeSpecification(table)); nil != resumeErr {
            t.Fatalf("resume: %v", resumeErr)
        }

        resumed := storedEncryptProbeValues(t, database, table)
        assertEncryptProbeSealedAs(t, packageCipher, resumed, encryptProbePlaintexts)

        for index := 0; index < 3; index++ {
            if resumed[index] != partial[index] {
                t.Fatalf("expected the re-run to leave the already sealed row %d as it was", index+1)
            }
        }
    })
}

type decryptCancellingCipher struct {
    encrypt.Cipher
    cancel context.CancelFunc
}

func (instance decryptCancellingCipher) Decrypt(encoded string) (string, error) {
    instance.cancel()

    return instance.Cipher.Decrypt(encoded)
}

func (instance decryptCancellingCipher) Unwrap() encrypt.Cipher {
    return instance.Cipher
}

func TestMigrator_OnPostgreSql_ACancellationOnAPageThatWritesNothingIsAnInterruption(t *testing.T) {
    forEachEncryptProbeDriver(t, func(t *testing.T, database *bun.DB) {
        table := "melody_encrypt_probe_cancel_between_pages"
        createEncryptProbeTable(t, database, table, "CREATE TABLE "+table+" (id bigint PRIMARY KEY, secret bytea)")
        insertEncryptProbeRows(t, database, table, []string{"alpha", "beta", "gamma", "delta", "epsilon"})

        packageCipher := encryptProbeCipher("v1", "v1")
        specification := encryptProbeSpecification(table)
        if _, encryptErr := encrypt.NewMigrator(database, packageCipher).MigrateEncrypt(newLockRuntime(), specification); nil != encryptErr {
            t.Fatalf("encrypt: %v", encryptErr)
        }

        ctx, cancel := context.WithCancel(context.Background())
        defer cancel()

        serviceContainer := container.NewContainer(container.ContainerConfig{})
        _, runErr := encrypt.NewMigrator(database, decryptCancellingCipher{Cipher: packageCipher, cancel: cancel}).MigrateEncrypt(runtime.NewRun(ctx, serviceContainer.NewScope()), specification)
        if nil == runErr || false == strings.Contains(runErr.Error(), "interrupted") {
            t.Fatalf("expected the run interrupted at the next page, got %v", runErr)
        }
    })
}

func TestMigrator_OnPostgreSql_AWriteTheServerRefusesLeavesItsRowAndTheRestSealedAndWithholdsTheMessage(t *testing.T) {
    forEachEncryptProbeDriver(t, func(t *testing.T, database *bun.DB) {
        table := "melody_encrypt_probe_refused_write"
        createEncryptProbeTable(t, database, table, "CREATE TABLE "+table+" (id bigint PRIMARY KEY, secret bytea, CONSTRAINT "+table+"_forbidden CHECK (secret <> convert_to('forbidden', 'UTF8')))")
        plaintexts := []string{"alpha", "forbidden-not", "omega"}
        insertEncryptProbeRows(t, database, table, plaintexts)

        cipherInstance := encryptProbeCipher("v1", "v1")
        migrator := encrypt.NewMigrator(database, cipherInstance)
        specification := encryptProbeSpecification(table)
        specification.BatchSize = bound.Count{}

        if _, encryptErr := migrator.MigrateEncrypt(newLockRuntime(), specification); nil != encryptErr {
            t.Fatalf("encrypt: %v", encryptErr)
        }

        forbidden, sealErr := cipherInstance.Encrypt("forbidden", encrypt.EncryptOptions{})
        if nil != sealErr {
            t.Fatalf("seal: %v", sealErr)
        }

        if _, updateErr := database.ExecContext(context.Background(), "UPDATE "+table+" SET secret = ? WHERE id = 2", []byte(forbidden)); nil != updateErr {
            t.Fatalf("store the forbidden seal: %v", updateErr)
        }

        sealed := storedEncryptProbeValues(t, database, table)

        _, decryptErr := migrator.MigrateDecrypt(newLockRuntime(), specification)
        chain := encryptProbeErrorChain(decryptErr)
        if nil == decryptErr || false == strings.Contains(chain, "the server refused the write, SQLSTATE 23514") || true == strings.Contains(chain, "violates") {
            t.Fatalf("expected the refusal with the server's message withheld, got %s", chain)
        }

        after := storedEncryptProbeValues(t, database, table)
        if "alpha" != after[0].String {
            t.Fatalf("expected the row before the refusal decrypted, got %q", after[0].String)
        }

        for index := 1; index < 3; index++ {
            if after[index] != sealed[index] {
                t.Fatalf("expected row %d left sealed as it was", index+1)
            }
        }

        if _, dropErr := database.ExecContext(context.Background(), "ALTER TABLE "+table+" DROP CONSTRAINT "+table+"_forbidden"); nil != dropErr {
            t.Fatalf("drop the constraint: %v", dropErr)
        }

        if _, rerunErr := migrator.MigrateDecrypt(newLockRuntime(), specification); nil != rerunErr {
            t.Fatalf("re-run: %v", rerunErr)
        }

        restored := storedEncryptProbeValues(t, database, table)
        for index, plaintext := range []string{"alpha", "forbidden", "omega"} {
            if plaintext != restored[index].String {
                t.Fatalf("expected row %d restored to %q, got %q", index+1, plaintext, restored[index].String)
            }
        }
    })
}

func TestMigrator_OnPostgreSql_ResolvesAColumnStoredInTwoLetterCasesOnlyAsSpelled(t *testing.T) {
    forEachEncryptProbeDriver(t, func(t *testing.T, database *bun.DB) {
        table := "melody_encrypt_probe_letter_case"
        createEncryptProbeTable(t, database, table, "CREATE TABLE "+table+` (id bigint PRIMARY KEY, secret bytea, "Secret" bytea)`)
        insertEncryptProbeRows(t, database, table, []string{"alpha"})

        migrator := encrypt.NewMigrator(database, encryptProbeCipher("v1", "v1"))
        specification := encryptProbeSpecification(table)
        specification.Columns = []string{"SECRET"}

        if _, runErr := migrator.MigrateEncrypt(newLockRuntime(), specification); nil == runErr || false == strings.Contains(runErr.Error(), "more than one letter case") {
            t.Fatalf("expected the ambiguous spelling refused, got %v", runErr)
        }

        if _, runErr := migrator.MigrateEncrypt(newLockRuntime(), encryptProbeSpecification(table)); nil != runErr {
            t.Fatalf("expected the exact spelling admitted, got %v", runErr)
        }

        if false == isSealed(storedEncryptProbeValues(t, database, table)[0]) {
            t.Fatalf("expected the column named as spelled sealed")
        }
    })
}

func insertEncryptProbeKeyedRows(t *testing.T, database *bun.DB, table string, keys [][]byte, secrets []any) {
    t.Helper()

    for index, key := range keys {
        if _, insertErr := database.ExecContext(context.Background(), "INSERT INTO "+table+" (id, secret) VALUES (?, ?)", key, secrets[index]); nil != insertErr {
            t.Fatalf("insert %x: %v", key, insertErr)
        }
    }
}

func encryptProbeRuntimeWithin(t *testing.T, timeout time.Duration) containercontract.Runtime {
    t.Helper()

    ctx, cancel := context.WithTimeout(context.Background(), timeout)
    t.Cleanup(cancel)

    serviceContainer := container.NewContainer(container.ContainerConfig{})

    return runtime.NewRun(ctx, serviceContainer.NewScope())
}

func storedEncryptProbeValuesByKey(t *testing.T, database *bun.DB, table string) map[string]sql.NullString {
    t.Helper()

    rows, queryErr := database.DB.QueryContext(context.Background(), "SELECT id, secret FROM "+table)
    if nil != queryErr {
        t.Fatalf("read %s: %v", table, queryErr)
    }
    defer rows.Close()

    values := map[string]sql.NullString{}
    for rows.Next() {
        var key []byte
        var value sql.NullString
        if scanErr := rows.Scan(&key, &value); nil != scanErr {
            t.Fatalf("scan %s: %v", table, scanErr)
        }

        values[string(key)] = value
    }

    return values
}

func TestMigrator_OnPostgreSql_PagesABinaryKeyByItsBytes(t *testing.T) {
    forEachEncryptProbeDriver(t, func(t *testing.T, database *bun.DB) {
        table := "melody_encrypt_probe_binary_key"
        cipherInstance := encryptProbeCipher("v1", "v1")

        hashKeys := make([][]byte, 0, 40)
        hashSecrets := make([]any, 0, 40)
        for index := 0; index < 40; index++ {
            digest := sha256.Sum256([]byte{byte(index)})
            hashKeys = append(hashKeys, digest[:16])

            plaintext := "hash-" + strconv.Itoa(index)
            if 0 == index%2 {
                sealed, sealErr := cipherInstance.Encrypt(plaintext, encrypt.EncryptOptions{})
                if nil != sealErr {
                    t.Fatalf("seal: %v", sealErr)
                }

                hashSecrets = append(hashSecrets, []byte(sealed))
                continue
            }

            hashSecrets = append(hashSecrets, []byte(plaintext))
        }

        for name, shape := range map[string]struct {
            keys    [][]byte
            secrets []any
        }{
            "a key the escape format reads as another byte, its row needing no write": {keys: [][]byte{[]byte(`\377`), []byte("a"), []byte("b"), []byte("z")}, secrets: []any{nil, []byte("plain-1"), []byte("plain-2"), []byte("plain-3")}},
            "a backslash":             {keys: [][]byte{[]byte(`\\`), []byte(`\\a`), []byte("]")}, secrets: []any{[]byte("plain-1"), []byte("plain-2"), []byte("plain-3")}},
            "a NUL":                   {keys: [][]byte{[]byte("a"), []byte("a\x00"), []byte("b")}, secrets: []any{[]byte("plain-1"), []byte("plain-2"), []byte("plain-3")}},
            "bytes above 0x7f":        {keys: [][]byte{{0x01}, {0x80}, {0x81}, {0xc3, 0x28}}, secrets: []any{[]byte("plain-1"), []byte("plain-2"), []byte("plain-3"), []byte("plain-4")}},
            "hash keys, half sealed":  {keys: hashKeys, secrets: hashSecrets},
        } {
            t.Run(name, func(t *testing.T) {
                createEncryptProbeTable(t, database, table, "CREATE TABLE "+table+" (id bytea PRIMARY KEY, secret bytea)")
                insertEncryptProbeKeyedRows(t, database, table, shape.keys, shape.secrets)
                before := storedEncryptProbeValuesByKey(t, database, table)

                specification := encryptProbeSpecification(table)
                specification.BatchSize = bound.Of(1)
                migrator := encrypt.NewMigrator(database, cipherInstance)

                if _, encryptErr := migrator.MigrateEncrypt(encryptProbeRuntimeWithin(t, 10*time.Second), specification); nil != encryptErr {
                    t.Fatalf("encrypt: %v", encryptErr)
                }

                for key, value := range storedEncryptProbeValuesByKey(t, database, table) {
                    if false == before[key].Valid {
                        if true == value.Valid {
                            t.Fatalf("expected the NULL row %x kept NULL", key)
                        }

                        continue
                    }

                    if false == isSealed(value) {
                        t.Fatalf("expected the row %x sealed, got %q", key, value.String)
                    }
                }

                if _, decryptErr := migrator.MigrateDecrypt(encryptProbeRuntimeWithin(t, 10*time.Second), specification); nil != decryptErr {
                    t.Fatalf("decrypt: %v", decryptErr)
                }

                for key, value := range storedEncryptProbeValuesByKey(t, database, table) {
                    expected := before[key]
                    if true == isSealed(expected) {
                        opened, openErr := cipherInstance.Decrypt(expected.String)
                        if nil != openErr {
                            t.Fatalf("open: %v", openErr)
                        }

                        expected = sql.NullString{String: opened, Valid: true}
                    }

                    if expected != value {
                        t.Fatalf("expected the row %x decrypted to %q, got %q", key, expected.String, value.String)
                    }
                }
            })
        }
    })
}

func TestMigrator_OnPostgreSql_RefusesAnInheritanceParentAndAdmitsAPartitionedTable(t *testing.T) {
    forEachEncryptProbeDriver(t, func(t *testing.T, database *bun.DB) {
        parent := "melody_encrypt_probe_inheritance_parent"
        child := "melody_encrypt_probe_inheritance_child"
        createEncryptProbeTable(
            t,
            database,
            child+", "+parent,
            "CREATE TABLE "+parent+" (id bigint PRIMARY KEY, secret bytea)",
            "CREATE TABLE "+child+" () INHERITS ("+parent+")",
            "INSERT INTO "+parent+" (id, secret) VALUES (1, 'parent-1'), (2, 'parent-2')",
            "INSERT INTO "+child+" (id, secret) VALUES (1, 'child-1'), (2, 'child-2'), (2, 'child-2')",
        )

        before := storedEncryptProbeValues(t, database, parent)
        migrator := encrypt.NewMigrator(database, encryptProbeCipher("v1", "v1"))
        specification := encryptProbeSpecification(parent)
        specification.BatchSize = bound.Of(1)

        for mode, run := range map[string]func() error{
            "encrypt":  func() error { _, runErr := migrator.MigrateEncrypt(newLockRuntime(), specification); return runErr },
            "decrypt":  func() error { _, runErr := migrator.MigrateDecrypt(newLockRuntime(), specification); return runErr },
            "capacity": func() error { return migrator.EnsureColumnCapacity(newLockRuntime(), specification) },
        } {
            if runErr := run(); nil == runErr || false == strings.Contains(runErr.Error(), "inheritance children") || false == strings.Contains(runErr.Error(), parent) {
                t.Fatalf("%s: expected the inheritance parent refused by name, got %v", mode, runErr)
            }
        }

        after := storedEncryptProbeValues(t, database, parent)
        if len(before) != len(after) {
            t.Fatalf("expected the rows untouched")
        }

        for index := range before {
            if before[index] != after[index] {
                t.Fatalf("expected row %d untouched, got %q", index, after[index].String)
            }
        }

        partitioned := "melody_encrypt_probe_partitioned"
        createEncryptProbeTable(
            t,
            database,
            partitioned,
            "CREATE TABLE "+partitioned+" (id bigint PRIMARY KEY, secret bytea) PARTITION BY RANGE (id)",
            "CREATE TABLE "+partitioned+"_low PARTITION OF "+partitioned+" FOR VALUES FROM (0) TO (3)",
            "CREATE TABLE "+partitioned+"_high PARTITION OF "+partitioned+" FOR VALUES FROM (3) TO (100)",
        )
        insertEncryptProbeRows(t, database, partitioned, []string{"alpha", "beta", "gamma", "delta"})

        partitionedSpecification := encryptProbeSpecification(partitioned)
        partitionedSpecification.BatchSize = bound.Of(1)
        cipherInstance := encryptProbeCipher("v1", "v1")
        if _, encryptErr := encrypt.NewMigrator(database, cipherInstance).MigrateEncrypt(newLockRuntime(), partitionedSpecification); nil != encryptErr {
            t.Fatalf("expected a partitioned table admitted, got %v", encryptErr)
        }

        assertEncryptProbeSealedAs(t, cipherInstance, storedEncryptProbeValues(t, database, partitioned), []string{"alpha", "beta", "gamma", "delta"})
    })
}

func TestMigrator_OnPostgreSql_TheCapacityDoorsRefuseAColumnThatIsNotBytea(t *testing.T) {
    forEachEncryptProbeDriver(t, func(t *testing.T, database *bun.DB) {
        table := "melody_encrypt_probe_capacity_type"
        migrator := encrypt.NewMigrator(database, encryptProbeCipher("v1", "v1"))

        for _, column := range []string{"secret", "narrow"} {
            for _, withRow := range []bool{false, true} {
                createEncryptProbeTable(t, database, table, "CREATE TABLE "+table+" (id bigint PRIMARY KEY, secret text, narrow varchar(8))")
                if true == withRow {
                    if _, insertErr := database.ExecContext(context.Background(), "INSERT INTO "+table+" (id, secret, narrow) VALUES (1, 'alpha', 'beta')"); nil != insertErr {
                        t.Fatalf("insert: %v", insertErr)
                    }
                }

                specification := encryptProbeSpecification(table)
                specification.Columns = []string{column}

                for door, run := range map[string]func() error{
                    "EnsureColumnCapacity":             func() error { return migrator.EnsureColumnCapacity(newLockRuntime(), specification) },
                    "EnsureColumnCapacityForReencrypt": func() error { return migrator.EnsureColumnCapacityForReencrypt(newLockRuntime(), specification, "v1") },
                } {
                    if doorErr := run(); nil == doorErr || false == strings.Contains(doorErr.Error(), "only a bytea column") || false == strings.Contains(doorErr.Error(), column) {
                        t.Fatalf("%s over %s (a row: %v): expected the column type refused by name, got %v", door, column, withRow, doorErr)
                    }
                }
            }
        }
    })
}

func TestMigrator_OnPostgreSql_JudgesAndWritesTheTableTheSessionResolves(t *testing.T) {
    forEachEncryptProbeDriver(t, func(t *testing.T, database *bun.DB) {
        database.DB.SetMaxOpenConns(1)

        table := "melody_encrypt_probe_temporary_shadow"
        createEncryptProbeTable(t, database, table, "CREATE TABLE "+table+" (id bigint PRIMARY KEY, secret bytea)", "INSERT INTO "+table+" (id, secret) VALUES (1, 'public-1')")

        for _, statement := range []string{
            "CREATE TEMPORARY TABLE " + table + " (id bigint, secret bytea)",
            "INSERT INTO " + table + " (id, secret) VALUES (1, 'temp-1a'), (1, 'temp-1b'), (2, 'temp-2')",
        } {
            if _, execErr := database.ExecContext(context.Background(), statement); nil != execErr {
                t.Fatalf("%s: %v", statement, execErr)
            }
        }

        migrator := encrypt.NewMigrator(database, encryptProbeCipher("v1", "v1"))
        specification := encryptProbeSpecification(table)
        specification.BatchSize = bound.Of(1)

        if _, runErr := migrator.MigrateEncrypt(newLockRuntime(), specification); nil == runErr || false == strings.Contains(runErr.Error(), "the paging key is not unique") {
            t.Fatalf("expected the temporary table the session resolves judged and refused, got %v", runErr)
        }

        for _, query := range []string{"SELECT secret FROM " + table + " ORDER BY id, secret", "SELECT secret FROM public." + table} {
            rows, queryErr := database.DB.QueryContext(context.Background(), query)
            if nil != queryErr {
                t.Fatalf("%s: %v", query, queryErr)
            }

            for rows.Next() {
                var value sql.NullString
                if scanErr := rows.Scan(&value); nil != scanErr {
                    t.Fatalf("scan: %v", scanErr)
                }

                if true == isSealed(value) {
                    t.Fatalf("expected nothing written, %s holds a seal", query)
                }
            }

            rows.Close()
        }

        if _, dropErr := database.ExecContext(context.Background(), "DROP TABLE pg_temp."+table); nil != dropErr {
            t.Fatalf("drop the temporary table: %v", dropErr)
        }

        if _, runErr := migrator.MigrateEncrypt(newLockRuntime(), specification); nil != runErr {
            t.Fatalf("expected the public table migrated once nothing shadows it, got %v", runErr)
        }

        if false == isSealed(storedEncryptProbeValues(t, database, table)[0]) {
            t.Fatalf("expected the public row sealed")
        }
    })
}

func TestMigrator_OnPostgreSql_RefusesARelationThatIsNotATableAndATableItDoesNotHave(t *testing.T) {
    forEachEncryptProbeDriver(t, func(t *testing.T, database *bun.DB) {
        table := "melody_encrypt_probe_relation_kind"
        view := "melody_encrypt_probe_relation_kind_view"
        sequence := "melody_encrypt_probe_relation_kind_sequence"
        t.Cleanup(func() { _, _ = database.ExecContext(context.Background(), "DROP SEQUENCE IF EXISTS "+sequence) })
        createEncryptProbeTable(
            t,
            database,
            table+" CASCADE",
            "CREATE TABLE "+table+" (id bigint PRIMARY KEY, secret bytea)",
            "INSERT INTO "+table+" (id, secret) VALUES (1, 'plain-1')",
            "CREATE VIEW "+view+" AS SELECT id, secret FROM "+table,
            "DROP SEQUENCE IF EXISTS "+sequence,
            "CREATE SEQUENCE "+sequence,
        )

        migrator := encrypt.NewMigrator(database, encryptProbeCipher("v1", "v1"))
        for _, testCase := range []struct {
            relation string
            refusal  string
        }{
            {relation: view, refusal: view + " is a relation of kind v"},
            {relation: sequence, refusal: sequence + " is a relation of kind S"},
            {relation: "melody_encrypt_probe_relation_kind_missing", refusal: "migrate names a table the database does not have: melody_encrypt_probe_relation_kind_missing"},
        } {
            specification := encryptProbeSpecification(testCase.relation)
            for mode, run := range map[string]func() error{
                "encrypt":  func() error { _, runErr := migrator.MigrateEncrypt(newLockRuntime(), specification); return runErr },
                "capacity": func() error { return migrator.EnsureColumnCapacity(newLockRuntime(), specification) },
            } {
                if runErr := run(); nil == runErr || false == strings.Contains(runErr.Error(), testCase.refusal) {
                    t.Fatalf("%s %s: expected %q, got %v", testCase.relation, mode, testCase.refusal, runErr)
                }
            }
        }

        stored := storedEncryptProbeValues(t, database, table)
        if 1 != len(stored) || "plain-1" != stored[0].String {
            t.Fatalf("expected the table under the view untouched, got %v", stored)
        }
    })
}

func TestMigrator_OnPostgreSql_PagesEveryCommonKeyTypeByItsCursor(t *testing.T) {
    forEachEncryptProbeDriver(t, func(t *testing.T, database *bun.DB) {
        cipherInstance := encryptProbeCipher("v1", "v1")

        for index, testCase := range []struct {
            keyType string
            keys    []string
        }{
            {keyType: "smallint", keys: []string{"-5", "0", "7"}},
            {keyType: "integer", keys: []string{"-2147483648", "0", "2147483647"}},
            {keyType: "bigint", keys: []string{"-9223372036854775808", "1", "9223372036854775807"}},
            {keyType: "numeric", keys: []string{"-1.5", "0.000001", "12345678901234567890.123"}},
            {keyType: "real", keys: []string{"-1.5", "0.1", "3.4e38"}},
            {keyType: "double precision", keys: []string{"-1e-300", "0.1", "1.7976931348623157e308"}},
            {keyType: "text", keys: []string{"a", "é", "ü✓", "z"}},
            {keyType: "character varying(16)", keys: []string{"a", "é", "ü✓", "z"}},
            {keyType: "uuid", keys: []string{"00000000-0000-0000-0000-000000000001", "7f000000-0000-4000-8000-000000000000", "ffffffff-ffff-ffff-ffff-ffffffffffff"}},
            {keyType: "timestamp", keys: []string{"1999-12-31 23:59:59", "2024-01-01 00:00:00.000001", "2024-06-01 12:00:00.5"}},
            {keyType: "timestamp with time zone", keys: []string{"1999-12-31 23:59:59+02", "2024-01-01 00:00:00.000001+00", "2024-06-01 12:00:00.5-05"}},
            {keyType: "date", keys: []string{"0001-01-01", "2024-02-29", "9999-12-31"}},
        } {
            t.Run(testCase.keyType, func(t *testing.T) {
                table := "melody_encrypt_probe_key_type_" + strconv.Itoa(index)
                createEncryptProbeTable(t, database, table, "CREATE TABLE "+table+" (id "+testCase.keyType+" PRIMARY KEY, secret bytea)")
                for keyIndex, key := range testCase.keys {
                    if _, insertErr := database.ExecContext(context.Background(), "INSERT INTO "+table+" (id, secret) VALUES (?, ?)", key, []byte("plain-"+strconv.Itoa(keyIndex))); nil != insertErr {
                        t.Fatalf("insert %s: %v", key, insertErr)
                    }
                }

                specification := encryptProbeSpecification(table)
                specification.BatchSize = bound.Of(1)
                migrator := encrypt.NewMigrator(database, cipherInstance)

                encrypted, encryptErr := migrator.MigrateEncrypt(encryptProbeRuntimeWithin(t, 10*time.Second), specification)
                if nil != encryptErr || len(testCase.keys) != encrypted {
                    t.Fatalf("encrypt: %d of %d, %s", encrypted, len(testCase.keys), encryptProbeErrorChain(encryptErr))
                }

                for _, value := range storedEncryptProbeValues(t, database, table) {
                    if false == isSealed(value) {
                        t.Fatalf("expected every row sealed, got %q", value.String)
                    }
                }

                decrypted, decryptErr := migrator.MigrateDecrypt(encryptProbeRuntimeWithin(t, 10*time.Second), specification)
                if nil != decryptErr || len(testCase.keys) != decrypted {
                    t.Fatalf("decrypt: %d of %d, %v", decrypted, len(testCase.keys), decryptErr)
                }

                for _, value := range storedEncryptProbeValues(t, database, table) {
                    if false == strings.HasPrefix(value.String, "plain-") {
                        t.Fatalf("expected every row restored, got %q", value.String)
                    }
                }
            })
        }
    })
}

type statementObservingCipher struct {
    encrypt.Cipher
    calls   *atomic.Int64
    observe func()
}

func (instance statementObservingCipher) Encrypt(plaintext string, options encrypt.EncryptOptions) (string, error) {
    if 2 == instance.calls.Add(1) {
        instance.observe()
    }

    return instance.Cipher.Encrypt(plaintext, options)
}

func (instance statementObservingCipher) Unwrap() encrypt.Cipher {
    return instance.Cipher
}

func TestMigrator_OnPostgreSql_TheServerSeesTheRunsValuesInTheStatementTextOnlyUnderAnInterpolatingDriver(t *testing.T) {
    applicationName := "melody_encrypt_probe_statement_text"
    drivers := append(append([]encryptProbeDriver{}, encryptProbeDrivers...), encryptProbeOtherPgxModes...)
    forEachEncryptProbeDriverOver(t, drivers, map[string]string{"application_name": applicationName}, func(t *testing.T, driver encryptProbeDriver, database *bun.DB) {
        table := "melody_encrypt_probe_statement_text"
        createEncryptProbeTable(t, database, table, "CREATE TABLE "+table+" (id bigint PRIMARY KEY, secret bytea)")
        insertEncryptProbeRows(t, database, table, []string{"statement-text-alpha", "statement-text-beta"})

        var statements []string
        observe := func() {
            rows, queryErr := database.DB.QueryContext(
                context.Background(),
                "SELECT query FROM pg_stat_activity WHERE application_name = '"+applicationName+"' AND pid <> pg_backend_pid() AND query LIKE 'UPDATE %'",
            )
            if nil != queryErr {
                t.Errorf("read pg_stat_activity: %v", queryErr)
                return
            }
            defer rows.Close()

            for rows.Next() {
                var statement string
                if scanErr := rows.Scan(&statement); nil != scanErr {
                    t.Errorf("scan pg_stat_activity: %v", scanErr)
                    return
                }

                statements = append(statements, statement)
            }
        }

        cipherInstance := statementObservingCipher{Cipher: encryptProbeCipher("v1", "v1"), calls: &atomic.Int64{}, observe: observe}
        if _, encryptErr := encrypt.NewMigrator(database, cipherInstance).MigrateEncrypt(newLockRuntime(), encryptProbeSpecification(table)); nil != encryptErr {
            t.Fatalf("encrypt: %v", encryptErr)
        }

        if 1 != len(statements) {
            t.Fatalf("expected the run's first write as the one write the server shows, got %q", statements)
        }

        plaintextHex := hex.EncodeToString([]byte("statement-text-alpha"))
        holdsTheValue := strings.Contains(statements[0], plaintextHex)
        if driver.interpolates != holdsTheValue || driver.interpolates == strings.Contains(statements[0], "$1") {
            t.Fatalf("expected the statement text to hold the plaintext only under an interpolating driver (%v), got %q", driver.interpolates, statements[0])
        }
    })
}

func TestMigrator_OnPostgreSql_RefusesBeforeItsRowsWriteAKeyItsDriverModeCannotCarry(t *testing.T) {
    encryptProbeDsn(t)

    pgxModes := []string{"pgx", "pgx exec mode", "pgx simple protocol", "pgx describe exec", "pgx cache describe"}
    textModes := []string{"pgdriver", "pgx exec mode", "pgx simple protocol"}

    for _, testCase := range []struct {
        name       string
        keyType    string
        key        string
        parameters map[string]string
        refusedBy  []string
    }{
        {name: "a date key before the common era", keyType: "date", key: "0044-03-15 BC", refusedBy: pgxModes},
        {name: "a timestamp key before the common era", keyType: "timestamp", key: "0044-03-15 10:00:00 BC", refusedBy: append([]string{"pgdriver"}, pgxModes...)},
        {name: "a timestamptz key before the common era", keyType: "timestamptz", key: "0044-03-15 10:00:00+00 BC", refusedBy: append([]string{"pgdriver"}, pgxModes...)},
        {name: "a date key past the year 9999", keyType: "date", key: "20000-01-01"},
        {name: "a timestamp key past the year 9999", keyType: "timestamp", key: "20000-01-01 00:00:00", refusedBy: textModes},
        {name: "a timestamptz key past the year 9999", keyType: "timestamptz", key: "20000-01-01 00:00:00+00", refusedBy: textModes},
        {name: "a timestamp infinity key", keyType: "timestamp", key: "infinity", refusedBy: []string{"pgdriver"}},
        {name: "a timestamptz infinity key", keyType: "timestamptz", key: "infinity", refusedBy: []string{"pgdriver"}},
        {name: "a date infinity key", keyType: "date", key: "infinity"},
        {name: "a key read under a DateStyle that is not ISO", keyType: "timestamp", key: "2024-03-15 10:00:00", parameters: map[string]string{"DateStyle": "SQL, DMY"}, refusedBy: textModes},
    } {
        t.Run(testCase.name, func(t *testing.T) {
            forEachEncryptProbeDriverOver(t, encryptProbeDriversNamed(t, append([]string{"pgdriver"}, pgxModes...)...), testCase.parameters, func(t *testing.T, driver encryptProbeDriver, database *bun.DB) {
                table := "melody_encrypt_probe_key_refusal"
                createEncryptProbeTable(t, database, table, "CREATE TABLE "+table+" (id "+testCase.keyType+" PRIMARY KEY, secret bytea)")
                if _, insertErr := database.ExecContext(context.Background(), "INSERT INTO "+table+" (id, secret) VALUES (?, ?)", testCase.key, []byte("plain-key")); nil != insertErr {
                    t.Fatalf("insert %s: %v", testCase.key, insertErr)
                }

                refused := false
                for _, name := range testCase.refusedBy {
                    refused = refused || name == driver.name
                }

                encrypted, encryptErr := encrypt.NewMigrator(database, encryptProbeCipher("v1", "v1")).MigrateEncrypt(encryptProbeRuntimeWithin(t, 10*time.Second), encryptProbeSpecification(table))
                stored := storedEncryptProbeValues(t, database, table)
                if true == refused {
                    if nil == encryptErr || 0 != encrypted || "plain-key" != stored[0].String {
                        t.Fatalf("expected a refusal before its row's write, got %d sealed, %q stored, %s", encrypted, stored[0].String, encryptProbeErrorChain(encryptErr))
                    }

                    return
                }

                if nil != encryptErr || 1 != encrypted || false == isSealed(stored[0]) {
                    t.Fatalf("expected the key paged and its row sealed, got %d sealed, %s", encrypted, encryptProbeErrorChain(encryptErr))
                }
            })
        })
    }
}

func TestMigrator_OnPostgreSql_APgxPoolThatCachedTheStatementsOfAnEarlierTableDefinitionFailsLoudlyOncePerCachedStatement(t *testing.T) {
    expectedFailures := map[string]int{"pgx": 3, "pgx exec mode": 0}
    forEachEncryptProbeDriverOver(t, encryptProbeDriversNamed(t, "pgx", "pgx exec mode"), nil, func(t *testing.T, driver encryptProbeDriver, database *bun.DB) {
        database.DB.SetMaxOpenConns(1)
        table := "melody_encrypt_probe_statement_cache"
        cipherInstance := encryptProbeCipher("v1", "v1")
        migrator := encrypt.NewMigrator(database, cipherInstance)

        createEncryptProbeTable(t, database, table, "CREATE TABLE "+table+" (id bigint PRIMARY KEY, secret bytea)")
        insertEncryptProbeRows(t, database, table, []string{"warm-alpha", "warm-beta"})
        if _, encryptErr := migrator.MigrateEncrypt(newLockRuntime(), encryptProbeSpecification(table)); nil != encryptErr {
            t.Fatalf("warm encrypt: %v", encryptErr)
        }
        if _, decryptErr := migrator.MigrateDecrypt(newLockRuntime(), encryptProbeSpecification(table)); nil != decryptErr {
            t.Fatalf("warm decrypt: %v", decryptErr)
        }

        createEncryptProbeTable(t, database, table, "CREATE TABLE "+table+" (id uuid PRIMARY KEY, secret bytea)")
        for _, row := range []struct {
            key    string
            secret []byte
        }{
            {key: "00000000-0000-0000-0000-000000000001", secret: []byte("plain-alpha")},
            {key: "00000000-0000-0000-0000-000000000002", secret: []byte("plain-beta")},
            {key: "00000000-0000-0000-0000-000000000003"},
        } {
            if _, insertErr := database.ExecContext(context.Background(), "INSERT INTO "+table+" (id, secret) VALUES (?, ?)", row.key, row.secret); nil != insertErr {
                t.Fatalf("insert %s: %v", row.key, insertErr)
            }
        }

        var failures []string
        for attempt := 0; attempt < 6; attempt++ {
            _, encryptErr := migrator.MigrateEncrypt(newLockRuntime(), encryptProbeSpecification(table))
            if nil == encryptErr {
                break
            }

            failures = append(failures, encryptProbeErrorChain(encryptErr))
        }

        if expectedFailures[driver.name] != len(failures) {
            t.Fatalf("expected %d failed runs before one that passes, got %d: %q", expectedFailures[driver.name], len(failures), failures)
        }

        assertEncryptProbeSealedAs(t, cipherInstance, storedEncryptProbeValues(t, database, table), []string{"plain-alpha", "plain-beta"})
    })
}

func TestMigrator_OnPostgreSql_TheEncryptDatabaseCommandEncryptsAndDecryptsATable(t *testing.T) {
    forEachEncryptProbeDriver(t, func(t *testing.T, database *bun.DB) {
        table := "melody_encrypt_probe_command"
        createEncryptProbeTable(t, database, table, "CREATE TABLE "+table+" (id bigint PRIMARY KEY, secret bytea)")
        insertEncryptProbeRows(t, database, table, encryptProbePlaintexts)

        cipherInstance := encryptProbeCipher("v1", "v1")
        command := encrypt.NewEncryptDatabaseCommand(cipherInstance, encrypt.EncryptDatabaseCommandConfig{Database: database})
        run := func(arguments ...string) string {
            output := &bytes.Buffer{}
            arguments = append([]string{command.Name(), "--table", table, "--column", "secret"}, arguments...)
            if runErr := melodycli.DispatchCommand(context.Background(), command, encryptProbeRuntimeWithin(t, 10*time.Second), arguments, output, melodycli.DispatchOptions{}); nil != runErr {
                t.Fatalf("%q: %s", arguments, encryptProbeErrorChain(runErr))
            }

            return output.String()
        }

        encryptOutput := run()
        assertEncryptProbeSealedAs(t, cipherInstance, storedEncryptProbeValues(t, database, table), encryptProbePlaintexts)

        decryptOutput := run("--mode", encrypt.EncryptDatabaseModeDecrypt)
        for index, value := range storedEncryptProbeValues(t, database, table)[:len(encryptProbePlaintexts)] {
            if encryptProbePlaintexts[index] != value.String {
                t.Fatalf("expected row %d restored, got %q; outputs %q, %q", index+1, value.String, encryptOutput, decryptOutput)
            }
        }
    })
}

func TestEncryptDatabaseCommand_WarnsWhenItRunsOverPgdriverAndNotOverPgx(t *testing.T) {
    pgxConfig, parseErr := pgx.ParseConfig("postgres://melody:melody@127.0.0.1:1/melody?sslmode=disable&connect_timeout=1")
    if nil != parseErr {
        t.Fatalf("parse: %v", parseErr)
    }

    unreachablePgdriver := func() *pgdriver.Connector {
        return pgdriver.NewConnector(pgdriver.WithAddr("127.0.0.1:1"), pgdriver.WithInsecure(true), pgdriver.WithDialTimeout(time.Second))
    }

    for _, currentCase := range []struct {
        name     string
        database *bun.DB
        silenced bool
        warned   bool
    }{
        {"pgdriver", bun.NewDB(sql.OpenDB(unreachablePgdriver()), pgdialect.New()), false, true},
        {"pgdriver behind a decorating wrapper", bun.NewDB(sql.OpenDB(&decoratingConnector{parent: &decoratingConnector{parent: unreachablePgdriver()}}), pgdialect.New()), false, true},
        {"pgdriver with the warning silenced", bun.NewDB(sql.OpenDB(unreachablePgdriver()), pgdialect.New()), true, false},
        {"pgx", bun.NewDB(stdlib.OpenDB(*pgxConfig), pgdialect.New()), false, false},
    } {
        t.Cleanup(func() { _ = currentCase.database.Close() })

        command := encrypt.NewEncryptDatabaseCommand(encryptProbeCipher("v1", "v1"), encrypt.EncryptDatabaseCommandConfig{Database: currentCase.database, PgdriverWarningSilenced: currentCase.silenced})
        output := &bytes.Buffer{}

        runErr := melodycli.DispatchCommand(context.Background(), command, encryptProbeRuntimeWithin(t, 5*time.Second), []string{command.Name(), "--table", "unreachable", "--column", "secret"}, output, melodycli.DispatchOptions{})
        if nil == runErr {
            t.Fatalf("%s: expected the unreachable database to fail the run", currentCase.name)
        }

        if currentCase.warned != strings.Contains(output.String(), "runs over bun's pgdriver") {
            t.Fatalf("%s: expected the pgdriver warning %v, got %q", currentCase.name, currentCase.warned, output.String())
        }
    }
}

/* decoratingConnector and decoratingDriver wrap a connector as otelsql or a logging driver does, the parent kept in a field */
type decoratingConnector struct {
    parent driver.Connector
}

func (instance *decoratingConnector) Connect(ctx context.Context) (driver.Conn, error) {
    return instance.parent.Connect(ctx)
}

func (instance *decoratingConnector) Driver() driver.Driver {
    return decoratingDriver{parent: instance.parent.Driver()}
}

type decoratingDriver struct {
    parent driver.Driver
}

func (instance decoratingDriver) Open(name string) (driver.Conn, error) {
    return instance.parent.Open(name)
}
