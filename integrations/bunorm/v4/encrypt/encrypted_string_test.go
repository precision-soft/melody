package encrypt

import (
    "context"
    "database/sql"
    "encoding/hex"
    "encoding/json"
    "fmt"
    "os"
    "strings"
    "testing"

    _ "github.com/go-sql-driver/mysql"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect/mysqldialect"

    "github.com/precision-soft/melody/v4/exception"
)

func TestEncryptedString_MarshalJSONRedactsPlaintext(t *testing.T) {
    payload, marshalErr := json.Marshal(EncryptedString("super-secret"))
    if nil != marshalErr {
        t.Fatalf("marshal: %v", marshalErr)
    }

    if true == strings.Contains(string(payload), "super-secret") {
        t.Fatalf("plaintext leaked through json: %s", payload)
    }

    var decoded string
    if unmarshalErr := json.Unmarshal(payload, &decoded); nil != unmarshalErr {
        t.Fatalf("unmarshal: %v", unmarshalErr)
    }
    if "<redacted>" != decoded {
        t.Fatalf("expected redacted json, got %q", decoded)
    }
}

func TestEncryptedString_MarshalJSONRedactsWhenNested(t *testing.T) {
    type holder struct {
        Email EncryptedString   `json:"email"`
        Tags  []EncryptedString `json:"tags"`
    }

    payload, marshalErr := json.Marshal(holder{Email: "ada@example.com", Tags: []EncryptedString{"tag-secret"}})
    if nil != marshalErr {
        t.Fatalf("marshal: %v", marshalErr)
    }

    if true == strings.Contains(string(payload), "ada@example.com") || true == strings.Contains(string(payload), "tag-secret") {
        t.Fatalf("nested plaintext leaked through json: %s", payload)
    }
}

func TestEncryptedString_ValueScanRoundTrip(t *testing.T) {
    provider := NewStaticKeyProvider(KeyRing{CurrentKeyId: "v1", Keys: map[string][]byte{"v1": newKey(7)}})
    installCipher(t, defaultCipherName, NewCipher(provider, CipherConfig{}))

    original := EncryptedString("personal data")

    stored, valueErr := original.Value()
    if nil != valueErr {
        t.Fatalf("value: %v", valueErr)
    }

    storedBytes, isBytes := stored.([]byte)
    if false == isBytes || "personal data" == string(storedBytes) {
        t.Fatalf("expected encrypted stored value, got %v", stored)
    }

    var loaded EncryptedString
    if scanErr := loaded.Scan(storedBytes); nil != scanErr {
        t.Fatalf("scan: %v", scanErr)
    }

    if "personal data" != string(loaded) {
        t.Fatalf("round-trip mismatch: %q", loaded)
    }
}

func TestEncryptedString_FailsClosedWithoutCipher(t *testing.T) {
    uninstallCipher(defaultCipherName)

    secret := EncryptedString("personal data")
    if _, valueErr := secret.Value(); nil == valueErr || false == strings.Contains(valueErr.Error(), "no cipher is installed; register the encrypt module with a Cipher") {
        t.Fatalf("expected Value to name the missing module registration, got %v", valueErr)
    }

    var loaded EncryptedString
    if scanErr := loaded.Scan("anything"); nil == scanErr {
        t.Fatalf("expected Scan to fail when no cipher is configured")
    }

    if scanErr := loaded.Scan(nil); nil != scanErr {
        t.Fatalf("scan of NULL should succeed: %v", scanErr)
    }
}

func TestEncryptedString_MasksPlaintextWhenFormatted(t *testing.T) {
    secret := EncryptedString("personal data")

    if "personal data" == secret.String() {
        t.Fatalf("expected String to mask the plaintext")
    }

    for _, formatted := range []string{
        fmt.Sprintf("%v", secret),
        fmt.Sprintf("%s", secret),
        fmt.Sprintf("the value is %v", secret),
    } {
        if true == strings.Contains(formatted, "personal data") {
            t.Fatalf("expected formatted output to hide the plaintext, got %q", formatted)
        }
    }

    if "personal data" != string(secret) {
        t.Fatalf("explicit string conversion must still expose the value")
    }
}

func TestEncryptedString_ScanReportsATruncatedCiphertext(t *testing.T) {
    provider := NewStaticKeyProvider(KeyRing{CurrentKeyId: "v1", Keys: map[string][]byte{"v1": newKey(7)}})
    cipherInstance := NewCipher(provider, CipherConfig{})
    installCipher(t, defaultCipherName, cipherInstance)

    sealed, encryptErr := cipherInstance.Encrypt("personal data", EncryptOptions{})
    if nil != encryptErr {
        t.Fatalf("encrypt: %v", encryptErr)
    }

    truncated := truncateSealed(t, sealed, 8)

    var scanned EncryptedString
    if scanErr := scanned.Scan([]byte(truncated)); nil == scanErr {
        t.Fatalf("expected scan to report the truncated ciphertext, got %q", string(scanned))
    }

    if "" != string(scanned) {
        t.Fatalf("expected no value on a failed scan, got %q", string(scanned))
    }
}

func TestEncryptedColumn_ScanRefusesAnUnknownSealFormat(t *testing.T) {
    installCipher(t, defaultCipherName, NewCipher(NewStaticKeyProvider(KeyRing{CurrentKeyId: "v1", Keys: map[string][]byte{"v1": newKey(7)}}), CipherConfig{}))
    installCipher(t, crmCipherReference{}.CipherName(), NewCipher(NewStaticKeyProvider(KeyRing{CurrentKeyId: "crm-v1", Keys: map[string][]byte{"crm-v1": newKey(11)}}), CipherConfig{}))

    stored := []byte("<ENC>\x00gcm9\x00v1:zzz")

    encryptedString := EncryptedString("kept")
    deterministicString := EncryptedDeterministicString("kept")
    encryptedStringFor := EncryptedStringFor[crmCipherReference]("kept")
    deterministicStringFor := EncryptedDeterministicStringFor[crmCipherReference]("kept")

    for name, column := range map[string]struct {
        scan func(any) error
        read func() string
    }{
        "EncryptedString":                 {scan: encryptedString.Scan, read: func() string { return string(encryptedString) }},
        "EncryptedDeterministicString":    {scan: deterministicString.Scan, read: func() string { return string(deterministicString) }},
        "EncryptedStringFor":              {scan: encryptedStringFor.Scan, read: func() string { return string(encryptedStringFor) }},
        "EncryptedDeterministicStringFor": {scan: deterministicStringFor.Scan, read: func() string { return string(deterministicStringFor) }},
    } {
        if scanErr := column.scan(stored); nil == scanErr || false == exception.ChainIs(scanErr, ErrSealFormatUnknown) {
            t.Fatalf("%s: expected ErrSealFormatUnknown, got %v", name, scanErr)
        }

        if "kept" != column.read() {
            t.Fatalf("%s: expected the destination left as it was, got %q", name, column.read())
        }
    }
}

func TestEncryptedString_ScanStillPassesGenuinePlaintextThrough(t *testing.T) {
    provider := NewStaticKeyProvider(KeyRing{CurrentKeyId: "v1", Keys: map[string][]byte{"v1": newKey(7)}})
    installCipher(t, defaultCipherName, NewCipher(provider, CipherConfig{}))

    var scanned EncryptedString
    if scanErr := scanned.Scan([]byte("not encrypted yet")); nil != scanErr {
        t.Fatalf("expected plaintext to pass through, got %v", scanErr)
    }

    if "not encrypted yet" != string(scanned) {
        t.Fatalf("expected the plaintext unchanged, got %q", string(scanned))
    }
}

func TestEncryptedColumn_ScanReadsASealAPostgresTextColumnKeepsInItsByteaHexForm(t *testing.T) {
    installCipher(t, defaultCipherName, NewCipher(NewStaticKeyProvider(KeyRing{CurrentKeyId: "v1", Keys: map[string][]byte{"v1": newKey(7)}}), CipherConfig{}))
    installCipher(t, crmCipherReference{}.CipherName(), NewCipher(NewStaticKeyProvider(KeyRing{CurrentKeyId: "crm-v1", Keys: map[string][]byte{"crm-v1": newKey(11)}}), CipherConfig{}))

    encryptedString := EncryptedString("personal data")
    deterministicString := EncryptedDeterministicString("personal data")
    encryptedStringFor := EncryptedStringFor[crmCipherReference]("personal data")
    deterministicStringFor := EncryptedDeterministicStringFor[crmCipherReference]("personal data")

    for name, column := range map[string]struct {
        value func() (any, error)
        scan  func(any) error
        read  func() string
    }{
        "EncryptedString":                 {value: func() (any, error) { return encryptedString.Value() }, scan: encryptedString.Scan, read: func() string { return string(encryptedString) }},
        "EncryptedDeterministicString":    {value: func() (any, error) { return deterministicString.Value() }, scan: deterministicString.Scan, read: func() string { return string(deterministicString) }},
        "EncryptedStringFor":              {value: func() (any, error) { return encryptedStringFor.Value() }, scan: encryptedStringFor.Scan, read: func() string { return string(encryptedStringFor) }},
        "EncryptedDeterministicStringFor": {value: func() (any, error) { return deterministicStringFor.Value() }, scan: deterministicStringFor.Scan, read: func() string { return string(deterministicStringFor) }},
    } {
        stored, valueErr := column.value()
        if nil != valueErr {
            t.Fatalf("%s: value: %v", name, valueErr)
        }

        textForm := `\x` + hex.EncodeToString(stored.([]byte))

        for _, source := range []any{textForm, []byte(textForm), textForm + "    "} {
            if scanErr := column.scan(source); nil != scanErr {
                t.Fatalf("%s: scan of the bytea hex form %T: %v", name, source, scanErr)
            }

            if "personal data" != column.read() {
                t.Fatalf("%s: expected the plaintext back from the bytea hex form, got %q", name, column.read())
            }
        }
    }

    var damaged EncryptedString
    if scanErr := damaged.Scan(byteaHexSealPrefix + "zz"); nil == scanErr {
        t.Fatalf("expected a bytea hex seal that does not decode to be refused, got %q", string(damaged))
    }

    var plaintext EncryptedString
    if scanErr := plaintext.Scan(`\x41`); nil != scanErr || `\x41` != string(plaintext) {
        t.Fatalf("expected a hex-looking plaintext without the marker to pass through, got %q, %v", string(plaintext), scanErr)
    }
}

type secretRecord struct {
    bun.BaseModel `bun:"table:secret_record"`

    Id     int64           `bun:"id,pk,autoincrement"`
    Secret EncryptedString `bun:"secret,notnull,type:varchar(255)"`
}

func TestBunormEncryption_CiphertextAtRest(t *testing.T) {
    dsn := os.Getenv("MYSQL_DSN")
    if "" == dsn {
        t.Skip("MYSQL_DSN not set; skipping bunorm encryption integration test")
    }

    ctx := context.Background()

    sqlDb, openErr := sql.Open("mysql", dsn)
    if nil != openErr {
        t.Fatalf("open: %v", openErr)
    }
    defer sqlDb.Close()

    database := bun.NewDB(sqlDb, mysqldialect.New())

    database.ExecContext(ctx, "DROP TABLE IF EXISTS secret_record")
    if _, createErr := database.NewCreateTable().Model((*secretRecord)(nil)).Exec(ctx); nil != createErr {
        t.Fatalf("create secret_record: %v", createErr)
    }

    installCipher(t, defaultCipherName, NewCipher(NewStaticKeyProvider(KeyRing{CurrentKeyId: "v1", Keys: map[string][]byte{"v1": newRampKey()}}), CipherConfig{}))

    record := &secretRecord{Secret: "classified-data"}
    if _, insertErr := database.NewInsert().Model(record).Exec(ctx); nil != insertErr {
        t.Fatalf("insert: %v", insertErr)
    }

    loaded := new(secretRecord)
    if scanErr := database.NewSelect().Model(loaded).Where("id = ?", record.Id).Scan(ctx); nil != scanErr {
        t.Fatalf("select: %v", scanErr)
    }
    if "classified-data" != string(loaded.Secret) {
        t.Fatalf("expected decrypted value, got %q", loaded.Secret)
    }

    var rawSecret string
    if rawErr := sqlDb.QueryRowContext(ctx, "SELECT secret FROM secret_record WHERE id = ?", record.Id).Scan(&rawSecret); nil != rawErr {
        t.Fatalf("raw select: %v", rawErr)
    }
    if "classified-data" == rawSecret {
        t.Fatalf("expected ciphertext at rest, got plaintext")
    }
    if false == strings.HasPrefix(rawSecret, "<ENC>\x00gcm1\x00") {
        t.Fatalf("expected the encryption marker (with nul glue bytes intact) at rest, got %q", rawSecret)
    }
}

type textColumnRecord struct {
    bun.BaseModel `bun:"table:melody_encrypt_text_column_probe"`

    Id                   int64                        `bun:"id,pk"`
    RandomText           EncryptedString              `bun:"random_text,type:text"`
    DeterministicVarchar EncryptedDeterministicString `bun:"deterministic_varchar,type:varchar(1024)"`
    DeterministicText    EncryptedDeterministicString `bun:"deterministic_text,type:text"`
}

func TestBunormEncryption_OnMySql_RoundTripsThroughATextColumnAndLooksUpAVarcharAndATextOne(t *testing.T) {
    dsn := os.Getenv("MYSQL_DSN")
    if "" == dsn {
        t.Skip("MYSQL_DSN not set; skipping bunorm encryption integration test")
    }

    ctx := context.Background()

    sqlDb, openErr := sql.Open("mysql", dsn)
    if nil != openErr {
        t.Fatalf("open: %v", openErr)
    }
    defer sqlDb.Close()

    database := bun.NewDB(sqlDb, mysqldialect.New())

    _, _ = database.ExecContext(ctx, "DROP TABLE IF EXISTS melody_encrypt_text_column_probe")
    /* a defer, not a t.Cleanup: the cleanup would run after the deferred Close and drop nothing */
    defer func() { _, _ = database.ExecContext(context.Background(), "DROP TABLE IF EXISTS melody_encrypt_text_column_probe") }()
    if _, createErr := database.NewCreateTable().Model((*textColumnRecord)(nil)).Exec(ctx); nil != createErr {
        t.Fatalf("create the probe table: %v", createErr)
    }

    cipher := NewCipher(NewStaticKeyProvider(KeyRing{CurrentKeyId: "v1", Keys: map[string][]byte{"v1": newRampKey()}}), CipherConfig{})
    installCipher(t, defaultCipherName, cipher)

    for index, plaintext := range []string{"alice@example.com", "o'neil", "ünïcödé ✓", "alice@example.com"} {
        record := &textColumnRecord{Id: int64(index + 1), RandomText: EncryptedString(plaintext), DeterministicVarchar: EncryptedDeterministicString(plaintext), DeterministicText: EncryptedDeterministicString(plaintext)}
        if _, insertErr := database.NewInsert().Model(record).Exec(ctx); nil != insertErr {
            t.Fatalf("insert %q: %v", plaintext, insertErr)
        }

        loaded := new(textColumnRecord)
        if selectErr := database.NewSelect().Model(loaded).Where("id = ?", record.Id).Scan(ctx); nil != selectErr {
            t.Fatalf("select %q: %v", plaintext, selectErr)
        }

        if plaintext != string(loaded.RandomText) || plaintext != string(loaded.DeterministicVarchar) || plaintext != string(loaded.DeterministicText) {
            t.Fatalf("expected %q back from every column, got %q, %q, %q", plaintext, loaded.RandomText, loaded.DeterministicVarchar, loaded.DeterministicText)
        }
    }

    candidates, candidatesErr := cipher.CiphertextCandidates("alice@example.com")
    if nil != candidatesErr {
        t.Fatalf("candidates: %v", candidatesErr)
    }

    for _, column := range []string{"deterministic_varchar", "deterministic_text"} {
        var matches []textColumnRecord
        if lookupErr := database.NewSelect().Model(&matches).Where("? IN (?)", bun.Ident(column), bun.In(candidates)).Order("id").Scan(ctx); nil != lookupErr {
            t.Fatalf("%s: deterministic lookup: %v", column, lookupErr)
        }

        if 2 != len(matches) || 1 != matches[0].Id || 4 != matches[1].Id {
            t.Fatalf("%s: expected the deterministic lookup to find rows 1 and 4, got %d rows", column, len(matches))
        }
    }
}

func TestEncryptedString_UnmarshalJSONRefusesTheRedactionPlaceholder(t *testing.T) {
    payload, marshalErr := json.Marshal(EncryptedString("super-secret"))
    if nil != marshalErr {
        t.Fatalf("marshal: %v", marshalErr)
    }

    decoded := EncryptedString("untouched")
    unmarshalErr := json.Unmarshal(payload, &decoded)
    if nil == unmarshalErr {
        t.Fatalf("expected the redacted document to be refused, got %q", string(decoded))
    }

    if false == strings.Contains(unmarshalErr.Error(), "redacted encrypted value cannot be decoded back into an encrypted column") {
        t.Fatalf("expected the refusal to name the placeholder, got: %v", unmarshalErr)
    }

    if "untouched" != string(decoded) {
        t.Fatalf("expected the refused document to leave the value untouched, got %q", string(decoded))
    }
}

func TestEncryptedString_UnmarshalJSONDecodesAPlaintextString(t *testing.T) {
    var decoded EncryptedString
    if unmarshalErr := json.Unmarshal([]byte(`"hello"`), &decoded); nil != unmarshalErr {
        t.Fatalf("unmarshal: %v", unmarshalErr)
    }

    if "hello" != string(decoded) {
        t.Fatalf("expected the plaintext to decode, got %q", string(decoded))
    }
}

func TestEncryptedString_UnmarshalJSONLeavesTheValueOnNull(t *testing.T) {
    type holder struct {
        Email EncryptedString `json:"email"`
    }

    decoded := holder{Email: "kept"}
    if unmarshalErr := json.Unmarshal([]byte(`{"email":null}`), &decoded); nil != unmarshalErr {
        t.Fatalf("unmarshal: %v", unmarshalErr)
    }

    if "kept" != string(decoded.Email) {
        t.Fatalf("expected a json null to leave the value untouched, got %q", string(decoded.Email))
    }
}

func TestEncryptedString_UnmarshalJSONLeavesTheValueOnAPaddedNull(t *testing.T) {
    plain := EncryptedString("kept")
    if unmarshalErr := plain.UnmarshalJSON([]byte(" null\n")); nil != unmarshalErr {
        t.Fatalf("unmarshal: %v", unmarshalErr)
    }
    if "kept" != string(plain) {
        t.Fatalf("expected a padded json null to leave the value untouched, got %q", string(plain))
    }

    deterministic := EncryptedDeterministicString("kept")
    if unmarshalErr := deterministic.UnmarshalJSON([]byte("\tnull ")); nil != unmarshalErr {
        t.Fatalf("unmarshal: %v", unmarshalErr)
    }
    if "kept" != string(deterministic) {
        t.Fatalf("expected a padded json null to leave the deterministic value untouched, got %q", string(deterministic))
    }
}

func TestEncryptedString_UnmarshalJSONRefusesANonStringValue(t *testing.T) {
    var decoded EncryptedString
    unmarshalErr := json.Unmarshal([]byte(`42`), &decoded)
    if nil == unmarshalErr {
        t.Fatalf("expected a number to be refused, got %q", string(decoded))
    }

    if false == strings.Contains(unmarshalErr.Error(), "encrypted column json value is not a string") {
        t.Fatalf("expected the refusal to name the shape, got: %v", unmarshalErr)
    }
}

func TestEncryptedString_FormatRedactsNumericVerbs(t *testing.T) {
    secret := "top-secret-plaintext"
    for _, verb := range []string{"%d", "%o", "%b", "%c", "%U"} {
        rendered := fmt.Sprintf(verb, EncryptedString(secret))
        if true == strings.Contains(rendered, secret) {
            t.Fatalf("verb %s leaked the plaintext through the badverb form: %s", verb, rendered)
        }
        if redactedPlaceholder != rendered {
            t.Fatalf("verb %s expected the redacted placeholder, got %q", verb, rendered)
        }
    }
}

func BenchmarkEncryptedString_UnmarshalJSON(b *testing.B) {
    payload := []byte(`"a value of the size a column holds"`)

    b.ReportAllocs()
    b.ResetTimer()

    for iteration := 0; iteration < b.N; iteration++ {
        var decoded EncryptedString
        if unmarshalErr := decoded.UnmarshalJSON(payload); nil != unmarshalErr {
            b.Fatalf("unmarshal: %v", unmarshalErr)
        }
    }
}

func TestEncryptedString_ASealWrittenAsDataIsSealedAndReadBackAsTheSeal(t *testing.T) {
    cipherInstance := NewCipher(NewStaticKeyProvider(KeyRing{CurrentKeyId: "v1", Keys: map[string][]byte{"v1": newKey(7)}}), CipherConfig{})
    installCipher(t, defaultCipherName, cipherInstance)

    otherRowsSeal, sealErr := cipherInstance.Encrypt("another account's iban", EncryptOptions{})
    if nil != sealErr {
        t.Fatalf("seal: %v", sealErr)
    }

    stored, valueErr := EncryptedString(otherRowsSeal).Value()
    if nil != valueErr {
        t.Fatalf("value: %v", valueErr)
    }

    if otherRowsSeal == string(stored.([]byte)) {
        t.Fatalf("expected the seal to be sealed as data, it was stored verbatim")
    }

    var loaded EncryptedString
    if scanErr := loaded.Scan(stored); nil != scanErr {
        t.Fatalf("scan: %v", scanErr)
    }

    if otherRowsSeal != string(loaded) {
        t.Fatalf("expected the column to read back the seal it was given, got %q", string(loaded))
    }
}

func TestEncryptedString_ScanRefusesABoundSeal(t *testing.T) {
    cipherInstance := NewCipher(NewStaticKeyProvider(KeyRing{CurrentKeyId: "v1", Keys: map[string][]byte{"v1": newKey(7)}}), CipherConfig{})
    installCipher(t, defaultCipherName, cipherInstance)

    bound, _ := cipherInstance.(*aes256Cipher).sealBoundValue("personal data", sealBinding{label: "users.email"}, false)

    var scanned EncryptedString
    if scanErr := scanned.Scan([]byte(bound)); nil == scanErr || false == exception.ChainIs(scanErr, ErrSealBound) {
        t.Fatalf("expected ErrSealBound, got %q (%v)", string(scanned), scanErr)
    }
}

func TestEncryptedString_AMarkerShapedValueThroughADecoratedCipherIsSealedAsDataNotRefused(t *testing.T) {
    packageCipher := NewCipher(NewStaticKeyProvider(KeyRing{CurrentKeyId: "v1", Keys: map[string][]byte{"v1": newKey(7)}}), CipherConfig{})
    applicationSeal, sealErr := packageCipher.Encrypt("another account's iban", EncryptOptions{})
    if nil != sealErr {
        t.Fatalf("seal: %v", sealErr)
    }

    for name, value := range map[string]string{"own seal": applicationSeal, "marker family": "<ENC>\x00gcm9\x00v1:zzz"} {
        installCipher(t, defaultCipherName, newUnwrappingChain(packageCipher, 2))

        for _, deterministic := range []bool{false, true} {
            var stored any
            var valueErr error
            if true == deterministic {
                stored, valueErr = EncryptedDeterministicString(value).Value()
            } else {
                stored, valueErr = EncryptedString(value).Value()
            }

            if nil != valueErr {
                t.Fatalf("%s (deterministic=%v): expected the value sealed, got: %v", name, deterministic, valueErr)
            }

            if value == stored {
                t.Fatalf("%s (deterministic=%v): expected the value sealed as data, stored bare", name, deterministic)
            }

            var scanned EncryptedString
            if scanErr := scanned.Scan(stored); nil != scanErr || value != string(scanned) {
                t.Fatalf("%s (deterministic=%v): expected the value read back byte for byte, got %q (%v)", name, deterministic, string(scanned), scanErr)
            }
        }
    }
}

func TestEncryptedString_TheDecoratorSeesEachColumnWriteAndReadOfAnOrdinaryValue(t *testing.T) {
    packageCipher := NewCipher(NewStaticKeyProvider(KeyRing{CurrentKeyId: "v1", Keys: map[string][]byte{"v1": newKey(7)}}), CipherConfig{})
    decorator := &unwrappingCipher{inner: packageCipher}
    installCipher(t, defaultCipherName, decorator)

    stored, valueErr := EncryptedString("alice@example.com").Value()
    if nil != valueErr {
        t.Fatalf("value: %v", valueErr)
    }

    deterministicStored, deterministicErr := EncryptedDeterministicString("alice@example.com").Value()
    if nil != deterministicErr {
        t.Fatalf("deterministic value: %v", deterministicErr)
    }

    var scanned EncryptedString
    if scanErr := scanned.Scan(stored); nil != scanErr || "alice@example.com" != string(scanned) {
        t.Fatalf("scan: %q %v", string(scanned), scanErr)
    }

    var deterministicScanned EncryptedDeterministicString
    if scanErr := deterministicScanned.Scan(deterministicStored); nil != scanErr || "alice@example.com" != string(deterministicScanned) {
        t.Fatalf("deterministic scan: %q %v", string(deterministicScanned), scanErr)
    }

    if 1 != decorator.encryptCalls || 1 != decorator.encryptDeterministicCalls || 2 != decorator.decryptCalls {
        t.Fatalf("expected the decorator to see one Encrypt, one EncryptDeterministic and two Decrypt, got %d %d %d", decorator.encryptCalls, decorator.encryptDeterministicCalls, decorator.decryptCalls)
    }
}
