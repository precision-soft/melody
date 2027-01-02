# encrypt — transparent column encryption for bun

Go-native field encryption at rest for [bun](https://bun.uptrace.dev/) models, using **AES-256-GCM**. Designed as a **drop-in over existing plaintext tables**: deploy it, and existing plaintext rows keep reading while new writes are encrypted — no separate migration step required to start.

## Encoding & drop-in behaviour

Encrypted values are stored as:

```
<ENC>\0gcm1\0<keyId>:<base64(nonce || ciphertext+tag)>
```

The `<ENC>\0gcm1\0` marker lets reads distinguish ciphertext from plaintext:

- `Decrypt` returns an **unmarked** value (legacy/un-migrated plaintext) unchanged — that pass-through is what lets a column be encrypted one write at a time.
- `Decrypt` **fails** on a **marked** value whose payload no longer decodes (malformed body, a key id outside `^[A-Za-z0-9_.-]{1,32}$` — the grammar the write side seals under, so such an id never reaches the `KeyProvider` —, invalid base64, shorter than a nonce). The marker is written by this cipher and nothing else, so a broken body behind it is damage, not plaintext — in practice a column too narrow for the ciphertext under a non-strict `sql_mode`, where MySQL truncates the write and only warns. Reading it back verbatim would hand the application a marker plus half a base64 blob as if it had stored them. `Scan` and the bulk `Migrator` report it for the same reason.
- `Decrypt` **fails** as well on a value that begins with `<ENC>\0` under a format this build does not read, `ErrSealFormatUnknown` in the chain, the format named only when it is a lower-case token of at most 16 characters: the NUL after `<ENC>` is the claim of provenance, so a seal of a newer build or a damaged marker is never served as text, and the `Scan` of every column type over the package cipher and every `Migrator` mode, whatever its cipher, stop on it the same way; through a wrapped or foreign cipher a column's `Value` refuses to write a value of that family, as it refuses a `gcm1` one.
- `Encrypt` is a **no-op** on an already-marked value (no double-encryption). The deterministic doors ask one question more: a marked value that authenticates but was sealed with a random nonce is not passed through by `EncryptDeterministic` — it is re-sealed deterministically under the key id it already carries (never the one `EncryptOptions.KeyId` names, so it is not a rotation), because a random-nonce seal in a deterministic column is a value `CiphertextCandidates` can never produce and the equality lookup would miss the row; a seal that is deterministic already passes through, whatever key it carries. The marker alone is not trusted: a marked value passes through only if it actually decrypts under its (known) key, so a plaintext that merely *looks* like ciphertext is sealed normally instead of being stored raw and poisoning later reads. A marked value carrying an **unknown** `keyId` is sealed the same way — to the write path it is application data, since this cipher only ever
  writes ids from its own key set. That is why a retired key must **stay in the `KeyProvider`** until every value sealed under it has been re-encrypted: drop it early and the next write that touches such a value seals it a second time, unrecoverably. The bulk `Migrator` is the strict counterpart: reading STORED values, it stops the run on any marked value that no longer decrypts — a missing key or a truncated write — instead of sealing over it.
- The column types (`EncryptedString`, `EncryptedStringFor`, `EncryptedDeterministicString`, `EncryptedDeterministicStringFor`) do **not** take that pass-through: their `Value` seals every application value, a marked one included, and reading the column back returns the value as it was written. Otherwise a column an attacker can write and later read in the clear would hand back the plaintext of any seal of the compartment, from any row, column or table. The `Migrator` keeps that guarantee across its runs: it decides on the STORED value alone — whether it is sealed, under which key, deterministically or not — and seals the value it decrypted as data, so a rotation or a re-run never turns a seal stored as data back into a bare seal. A `Cipher` implemented outside this package, a wrapper over `NewCipher` for metrics or tracing included, loses the seal-as-data door: the column types refuse a value that carries the encryption marker instead of storing a bare seal, and the `Migrator` stops
  on such a row (see `decrypt` below). Install the package cipher directly where applications may store ciphertext as data.
- The `keyId` travels in the value, so decryption always uses the key that wrote it (rotation-safe).

> **A sealed value is binary, never a `string` argument.** The marker's two `\0` glue bytes are what makes it a marker, and bun's formatter drops embedded NUL bytes when it inlines a `string` into the SQL text. Through the model — `EncryptedString`, `EncryptedDeterministicString`, or a pointer to either — this never arises: their `Value()` returns `[]byte`, so bun emits a binary literal and every byte survives. It arises when userland writes the raw statement itself: `db.ExecContext(ctx, "update ... set email = ?", string(sealed))` stores the value with its glue bytes stripped, which no longer matches the marker, so the next read takes the unmarked pass-through and hands the application the base64 body as if it were plaintext. Pass `[]byte` for a sealed value in a raw statement, and see [Searchable (deterministic) encryption](#searchable-deterministic-encryption) for the same reason behind `CiphertextCandidates` returning `[][]byte`.

### Column sizing

Encryption **expands** the value, so a column that held the plaintext will not hold the ciphertext. The stored form is 11 marker characters, the key id, a colon, and the base64 of a 12-byte nonce + the plaintext + a 16-byte GCM tag:

```
width = 12 + len(keyId) + ceil(4 * (plaintextBytes + 28) / 3)
```

That is roughly **1.34 characters per plaintext byte, plus 52**. The expansion is over **bytes**, not characters, so a multi-byte UTF-8 character costs its full encoded length. Reference points for a two-character key id such as `v1`:

| Longest plaintext | Column width needed                       |
|-------------------|-------------------------------------------|
| 32 bytes          | 94                                        |
| 64 bytes          | 137                                       |
| 152 bytes         | 254                                       |
| **153 bytes**     | **256** — a `VARCHAR(255)` no longer fits |
| 255 bytes         | 392                                       |

Widen the column **before** running the bulk migration. `MigrateEncrypt` and `MigrateReencrypt` refuse to start when a target column is too narrow for the widest value it holds — the check runs inside the migration itself, so the CLI command and the programmatic caller are covered alike, and the refusal reports the `requiredWidth`; the standalone `Migrator.EnsureColumnCapacity` answers the same question without running anything. The TEXT family is measured in bytes (`CHARACTER_OCTET_LENGTH`), which is what bounds the pure-ASCII ciphertext there; a `VARCHAR(n)` in its `n` characters. The check matters most on a server whose `sql_mode` is not strict: MySQL then accepts an overflowing `UPDATE` with a warning, storing a **truncated** ciphertext that can never be decrypted again while reporting the row as migrated and exiting `0`. The check measures with an aggregate over every row of the column, which no index serves, run once under the handle's read deadline and not retried, so on a table
whose scan outlasts that deadline — `TimeoutConfig.ReadTimeout`, 30s by default on the `mysql` and `pgsql` providers — the run is refused before its first write: hand the command a handle opened through `OpenForMigration`, whose deadlines are lifted, or one with a longer read timeout.

A **key rotation** grows the column too: the key id is stored inside every sealed value, so rotating from `v1` to `2026-07-rotated` adds thirteen characters to every row at once, and a column sized exactly to the ciphertext it already holds is then too narrow for all of it. `mode=reencrypt` is checked against that growth as well — `Migrator.EnsureColumnCapacityForReencrypt` for programmatic callers — and the refusal names the `targetKeyId` alongside the `requiredWidth`. Rotating onto a key id of the same length or a shorter one needs no room and is never refused.

> **Nullable columns:** `EncryptedString`/`EncryptedDeterministicString` are non-nullable value types — a SQL `NULL` scans to the Go zero value `""`, and writing it back encrypts the empty string into a non-`NULL` ciphertext (and, for a deterministic column, makes the row match an equality search on the empty plaintext). For a nullable column declare the field as a **pointer** (`*EncryptedString` / `*EncryptedDeterministicString`): bun leaves a `NULL` column as a `nil` pointer and never calls `Value`, so `NULL` round-trips faithfully.

## Quick start

```go
provider := encrypt.NewStaticKeyProvider(encrypt.KeyRing{
    CurrentKeyId: "v1",
    Keys:         map[string][]byte{"v1": key32Bytes},
})

app.RegisterModule(encrypt.NewModule(encrypt.ModuleConfig{
    Cipher: encrypt.NewCipher(provider, encrypt.CipherConfig{}),
}))
```

The module installs the cipher the columns read when the application registers its services, in every process mode — http, worker and cli alike — so every process that reads an encrypted column registers the module. It also publishes the cipher as the `encrypt.ServiceCipher` service, for a component that takes it by injection. An application registers the module once, since a module's name is its identity and the framework refuses a second module of one name in its boot report, so every compartment and every bound column is declared on one `ModuleConfig`. A registration installs its whole state: a later application booted in the same process replaces the whole cipher and binding tables of the earlier one, once that one closed or in `dev`, and keeps none of its compartment names or bound markers.

The tables belong to the process, so two applications open at once share them. Outside `MELODY_ENV=dev` the boot of the second is refused when it would change what the first reads: another cipher under a name the first uses, or a compartment or a seal binding the first declares and the second does not. Two ciphers count as the same when they are one instance, or `NewCipher` over `StaticKeyProvider`s with equal keys and the same current key; a key provider of your own is never compared, so the applications share one cipher instance. Close the first application with `CloseWithContext` before booting the second, or run one application per process. In `dev` the later application still replaces the tables, so a test suite boots several without closing them.

Generate every key from `crypto/rand` (32 bytes). `NewStaticKeyProvider` refuses a `KeyRing` whose `CurrentKeyId` is empty or names no key, a key id outside `^[A-Za-z0-9_.-]{1,32}$`, a key of the wrong length and a key of **all zero bytes** — the shape of a key that was never generated — naming the field, and judges nothing else about a key: its strength is yours. The provider keeps a copy of the ring.

Type a column as `EncryptedString` to encrypt it transparently:

```go
type User struct {
    Id    int64                  `bun:"id,pk"`
    Email encrypt.EncryptedString `bun:"email"`
}
```

`EncryptedString` masks its plaintext in `fmt`/`slog`/error/json output (`String`/`LogValue`/`MarshalJSON` return `<redacted>`); use an explicit `string(value)` conversion to read the real value. The redaction is one-way on purpose: `UnmarshalJSON` decodes a plaintext string as itself and leaves the value untouched on `null`, but **refuses the placeholder** — a document this package redacted, decoded back into the column, would otherwise seal `<redacted>` over the secret on the next write. It **fails closed** — `Value`/`Scan` return an error if no cipher is installed — no module registered with a `Cipher` — so a misconfigured app never silently writes plaintext into an "encrypted" column.

## Key rotation

`KeyProvider` exposes every active key; `EncryptOptions.KeyId` seals under a chosen key, the provider's current key when left out (an empty `KeyId` included), on `Encrypt` and `EncryptDeterministic` alike:

```go
provider := encrypt.NewStaticKeyProvider(encrypt.KeyRing{
    CurrentKeyId: "v2",
    Keys:         map[string][]byte{"v1": oldKey, "v2": newKey},
})
provider.ActiveKeyIds()          // ["v2", "v1"] — current first
cipher.Encrypt(value, encrypt.EncryptOptions{KeyId: "v2"})
```

With more than one replica, or with a deploy that replaces them one by one, a value sealed under a key a replica does not hold yet fails its read there. Rotate in four steps, each deployed everywhere before the next:

1. Add the new key to `Keys` and leave `CurrentKeyId` on the old one: every replica can read the new key, none writes it.
2. Point `CurrentKeyId` at the new key: new values are sealed under it, old ones still open.
3. Re-encrypt every encrypted column onto the new key, then count what is left under the old one. The answer is 0 on every column before the next step. The query reads a MySQL column and a PostgreSQL `bytea` one; on a PostgreSQL column still of a text type it always answers 0, since the seals stand there in hex, so convert the column first:

   ```sql
   SELECT COUNT(*) FROM users WHERE email LIKE '<ENC>_gcm__v1:%';
   ```

4. Remove the old key. A value still sealed under it cannot be read any more, restored backups included, so keep the key where the backups are kept.

A unique index over a deterministic column does not hold between steps 2 and 3: the same text sealed under the two keys gives two values, so a duplicate gets in, and the re-encryption then stops on it. Check for the value through `CiphertextCandidates`, which covers every key, before an insert in that window.

Bulk re-encrypt a table after rotating keys with the `melody:encrypt:database` command (see below). A `KeyProvider` of your own carries two more obligations the compiler cannot see: every id `CurrentKeyId` or `ActiveKeyIds` answers stays resolvable through `Key` for as long as it is answered, since the cipher reads the id and then the key, so an id retired between the two fails a write that should have succeeded; and every id matches the key id grammar `^[A-Za-z0-9_.-]{1,32}$`, since the id is written into the stored value in front of a `:` separator and a seal refuses one that would corrupt the wire format. Every key `Key` answers is 32 bytes, the cipher being AES-256-GCM: a key of another length is refused at the seal or the open that asks for it, with `ErrEncryptionKeyLengthInvalid` naming `KeyProvider.Key` and the key id, never sealed under AES-128 or AES-192.

## Multiple key compartments (multi-context binaries)

`ModuleConfig.Cipher` is one default cipher — fine for one database, but a binary consolidating several apps should keep each context's keys in its own compartment instead of merging the key maps under a single current key. Declare one context per compartment on the module, which installs its cipher under its name, and bind columns through a zero-size marker type:

```go
app.RegisterModule(encrypt.NewModule(encrypt.ModuleConfig{
    Contexts: []encrypt.CommandContextConfig{
        {Name: "crm", Cipher: encrypt.NewCipher(crmProvider, encrypt.CipherConfig{})},
        {Name: "billing", Cipher: encrypt.NewCipher(billingProvider, encrypt.CipherConfig{})},
    },
}))

type CrmCipher struct{}

func (instance CrmCipher) CipherName() string {
    return "crm"
}

type Customer struct {
    Iban encrypt.EncryptedStringFor[CrmCipher] `bun:"iban"`
}
```

The marker parameterizes the generic column types `EncryptedStringFor[R]` and `EncryptedDeterministicStringFor[R]`, so the binding lives in the Go type — the only channel available, because `database/sql` gives `Value()`/`Scan()` no context. Compartments are isolated only as far as their keys are: the name selects the registry entry and is not bound into the ciphertext, so two compartments whose providers hold the same key under the same id decrypt each other's ciphertext. Give each compartment keys of its own. Key rotation inside one compartment keeps working through the key id embedded in each ciphertext. The plain `EncryptedString` keeps using the default cipher.

## Several applications with their own keys in one process

The columns read one table for the whole process, so two applications with different keys cannot be open together: the second is refused at boot. A process that hosts several gives each its own encrypt module under `BoundDialectsOnly` and opens each database over that module's dialect:

```go
secrets := encrypt.NewModule(encrypt.ModuleConfig{Cipher: cipher, BoundDialectsOnly: true})

provider := pgsql.NewProvider(pgsql.ProviderConfig{Dialect: secrets.BindDialect})

app.RegisterModule(secrets)
```

[`(*Module).BindDialect`](./cipher_dialect.go) wraps a bun dialect. An encrypted column in a model, embedded and related ones included, and an encrypted value in a query argument (`Where`, `Set`, `bun.In`) are then sealed and opened under the module's ciphers and seal bindings, on the database, its connections and its transactions. The SQL is the one written without the wrapper, so existing rows are read as before. The module is read when a query runs, so the provider may be built before the application registers the module. A database opened by hand takes `bun.NewDB(sqlDatabase, secrets.BindDialect(pgdialect.New()))`.

- `BoundDialectsOnly` keeps the process-wide table empty. What carries no dialect reads that table and is refused, naming the missing cipher: a database opened without the wrapper, a value scanned outside a model (`Scan(ctx, &column)`), a PostgreSQL array of encrypted values, `database/sql` without bun. Scan into a model instead.
- A lookup across a key rotation takes `LookupCandidatesFor[R]`, resolved when the query runs, `Where("iban IN (?)", encrypt.LookupCandidatesFor[CustomerIban](iban))`; `CiphertextCandidatesFor[R]` reads the process-wide table and is refused. A column of the default cipher names `encrypt.DefaultCipherReference`.
- Over a bound dialect, an encrypted column under bun's `msgpack` option is refused: bun encodes the plaintext itself. Without the wrapper bun writes it in clear, so do not combine the two.
- `encrypttest.Install` fills the process-wide table, so it refuses the option; a test registers the module and opens its database over `BindDialect`.
- Outside development, an application with the option and one without it are not open together: the second is refused, naming `ModuleConfig.BoundDialectsOnly`.
- One module serves one application at a time; build a module per application.
- Without the option, `BindDialect` works too, and the module still installs the process-wide table.

## Binding a seal to its column

A marker that also implements `SealBinding()` binds its columns' seals to a label, `<table>.<column>` with each part `[A-Za-z0-9_]{1,64}`. Its `EncryptedStringFor[R]` and `EncryptedDeterministicStringFor[R]` write the format `gcm2`: the label, the key id and the format are authenticated as associated data, and the deterministic nonce is taken over them too, so the seal opens through a column of that marker alone and equal values of two bound columns are not equal seals. A seal without a binding, `gcm1`, is what every unbound column and the third major write, and still opens. Embed `DefaultCipherReference` to bind a column of the default cipher; any other marker naming the empty compartment is refused.

```go
type CustomerIban struct{}

func (instance CustomerIban) CipherName() string {
    return "crm"
}

func (instance CustomerIban) SealBinding() string {
    return "customer.iban"
}

app.RegisterModule(encrypt.NewModule(encrypt.ModuleConfig{
    Contexts:     []encrypt.CommandContextConfig{{Name: "crm", Cipher: crmCipher}},
    SealBindings: []encrypt.SealBindingConfig{{Reference: CustomerIban{}}},
}))

type Customer struct {
    Iban encrypt.EncryptedStringFor[CustomerIban] `bun:"iban"`
}
```

Every bound marker is declared in `ModuleConfig.SealBindings`, a zero-size value type whose methods have value receivers, `DefaultCipherReference` embedded by value. A declaration the module cannot hold is refused at registration, naming the field and the index: a nil or pointer `Reference`, a label outside the grammar, a cipher name the module installs no cipher under, a marker with fields or with `SealBinding` on its pointer receiver, a marker declared twice, a label declared twice over one cipher instance under one name or two, or a cipher implemented outside the package, a wrapper included, since sealing unbound would drop the binding without a word. An undeclared bound marker is refused at its column's first `Value` or `Scan`.

A bound column closes the downgrade by default: it refuses a `gcm1` seal and a value without the marker with `ErrUnboundValueRefused`, on the format alone and before any key is asked for; a non-NULL empty string is a value without the marker too, so a `NOT NULL DEFAULT ''` column needs its empty values sealed. `SealBindingConfig.UnboundAdmitted` is the door: while it is set the column also reads both, so a `gcm1` seal of the same key written into the column by someone who can write the database still opens there. Bind a column holding values in three steps: deploy the marker and its declaration with `UnboundAdmitted: true`, so new writes are `gcm2` and the old rows still read; run `melody:encrypt:database --mode=encrypt` over the column, which seals each value without the marker and re-seals each `gcm1` seal under the binding with the key and mode it carries; then deploy the declaration without the door. `Cipher.Decrypt` and the plain column types refuse a bound seal with
`ErrSealBound`.

| An attacker who can write the database…                 | Unbound column             | Bound, `UnboundAdmitted`                                    | Bound (the default)          |
|---------------------------------------------------------|----------------------------|-------------------------------------------------------------|------------------------------|
| moves a seal from another column or table of the key    | opens                      | a bound one fails; an unbound one opens                     | fails                        |
| moves a seal between two rows of the same column        | opens                      | opens                                                       | opens                        |
| writes a bare value into the column                     | served                     | served                                                      | refused                      |
| compares equal values across two deterministic columns  | equal seals                | different seals for bound rows; the `gcm1` rows still equal | different seals              |
| plants a seal before the bulk run that binds the column | taken as the application's | taken, if unbound                                           | — (the run already happened) |

The bulk run binds what it reads: a seal moved in from another bound column stops it at its row, but a `gcm1` seal written into the column before the run, by the third major or any unbound column of the key, opens and is re-sealed under the binding, since `gcm1` carries no provenance. The window closes for good at the third step; run the second before untrusted writers can reach the column and keep the window short. The command's closing record names the label each column ran under, `sealBindings`, and counts, per column value, `boundFromUnbound` and `sealedFromPlaintext` beside `rows`, so a run that bound nothing and a surprise are both visible. `rows`, the count `MigrateEncrypt`, `MigrateReencrypt` and `MigrateDecrypt` answer too, is every row the run visited, a row it left as it was included (a NULL, a value already in the target form), so a re-run over a migrated table reports the whole table; the two per-value counts are writes. A key per compartment gives the cross-column
separation without any of this.

Two designs were considered and rejected: per-column key ids over one merged `KeyProvider` (the compartments stay merged — either context can decrypt the other's rows, exactly the isolation loss the feature exists to prevent) and a cipher per `bunorm.Manager` (a `driver.Valuer` has no manager context; bun query hooks would miss raw SQL paths).

For the bulk command with several compartments, give the contexts their databases — each context with a `Database` or a `DatabaseFactory` gets its own `melody:encrypt:database:<name>`, and one with neither registers no command:

```go
app.RegisterModule(encrypt.NewModule(encrypt.ModuleConfig{
    Contexts: []encrypt.CommandContextConfig{
        {Name: "crm", Database: crmDatabase, Cipher: crmCipher},
        {Name: "billing", Database: billingDatabase, Cipher: billingCipher},
    },
}))
```

## Searchable (deterministic) encryption

Random nonces make a column un-queryable. For lookup columns, `EncryptedDeterministicString` derives the nonce from the plaintext, so equal plaintext yields equal ciphertext under a key:

```go
type User struct {
    Email encrypt.EncryptedDeterministicString `bun:"email"`
}

// build the right-hand side of an equality / IN lookup (one candidate per active key, rotation-safe):
candidates, _ := cipher.CiphertextCandidates("user@example.com")
db.NewSelect().Model(&user).Where("email IN (?)", bun.In(candidates)).Scan(ctx)
```

For an `EncryptedDeterministicStringFor[R]` column, `encrypt.CiphertextCandidatesFor[R]("user@example.com")` reads the cipher, the binding and its switch from the process-wide table, as the column does without a bound dialect (`LookupCandidatesFor[R]` under one): a bound marker answers a `gcm2` candidate per active key, followed by the `gcm1` ones while its binding admits unbound values. `Cipher.CiphertextCandidates` answers `gcm1` alone and finds no row a bound column wrote. The current key comes first, and the `gcm1` candidates of the same keys let a row not yet re-sealed under the binding still match; a marker without a binding answers what its cipher's `CiphertextCandidates` answers.

`CiphertextCandidates` returns `[][]byte` (not `[]string`) on purpose: the ciphertext marker carries `\0` glue bytes, and bun inlines a `string` argument into the SQL text through a formatter that drops embedded NUL bytes — which would corrupt the right-hand side and break the match. As `[][]byte` each candidate is emitted as an `X'…'` binary literal, so every byte survives and the lookup compares equal to the stored `EncryptedDeterministicString` column (whose `Value()` is likewise a binary `[]byte`).

> ⚠️ Deterministic mode **reveals plaintext equality** (equal values produce identical ciphertext). The
> nonce of an unbound column is keyed only by `(key, plaintext)`, so equal plaintext yields byte-identical ciphertext **across
> every unbound deterministic column and table under the same key**; a bound column's nonce takes its label, so equality shows within that column alone — an observer of the stored values can correlate
> equal values across rows and tables, not just within one column. Use it only on low-entropy lookup fields,
> never on secrets where cross-column equality must stay hidden. Use `EncryptedString` (random nonce) everywhere else.

## Bulk migration

`Migrator` (and the `melody:encrypt:database` CLI command) stream a table in keyset-paginated batches of `TableSpecification.BatchSize` rows, a `bound.Count`, 500 when left out, at least 1, unlimited refused; a run outside the rule is refused before its first query, naming the field. `--batch` reads `0` as left out, and a negative value is refused naming the flag:

| Mode        | What it does                                                                                                                                                                          |
|-------------|---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| `encrypt`   | encrypt plaintext columns (idempotent — already-encrypted values are skipped)                                                                                                         |
| `reencrypt` | decrypt with whichever key wrote each value, re-encrypt under `--target-key` (rotation); a value already under it is left as it is, so a repeated or resumed rotation changes nothing |
| `decrypt`   | rewrite columns as plaintext                                                                                                                                                          |

A row the run rewrites is an updated row: a MySQL column declared `ON UPDATE CURRENT_TIMESTAMP` moves to the time of the run. Where that matters, take the clause off the column for the run, or keep a copy of the column.

```bash
melody melody:encrypt:database --table=users --primary-key=id --column=email --column=ssn --mode=encrypt
melody melody:encrypt:database --table=users --column=email --mode=reencrypt --target-key=v2
```

Before the first row, on the one connection the whole run uses, every run judges its specification against the schema (the PostgreSQL differences are listed under [On PostgreSQL](#on-postgresql)): each `--column` and the `--primary-key` are matched to the table's columns letter case aside and the run uses the table's own spelling, a name the table does not have or two names for one column refused; the key must be the only column of the primary key, or of a unique index of its own over a `NOT NULL` column, since the run pages by `primary key > last seen` and a key two rows share, or a NULL it never visits, would skip rows, refused as `the paging key is not unique` naming what was found, a view included, since it lists no index: name the table under it; and `--mode=decrypt` into a character column whose character set cannot hold every rune (`utf8mb4`, `utf16`, `utf16le`, `utf32` and `gb18030` can), or into any character column through a connection whose `character_set_client` is not
`utf8mb4`, is refused unless the session's `sql_mode` holds `STRICT_TRANS_TABLES` or `STRICT_ALL_TABLES`, since a non-strict server stores `?` over the only copy of a plaintext the character set cannot hold, where a strict one refuses the write and the row keeps its seal. Every write the server refuses is reported with its error number and SQLSTATE in the message, the table, the columns and the row's key in the journal, and a `*mysql.MySQLError` carrying the number in the chain, the server's message withheld: a duplicate entry, an invalid string, a truncation or a trigger's `SIGNAL` quote the statement's values, the plaintext written by a decrypt or guarded by an encrypt. The standalone `EnsureColumnCapacity` doors resolve the columns' spelling the same way, without the run's other checks. A run that succeeds writes `encrypt database migration finished: table <table>, mode <mode>, <n> rows` on the command's output stream, `<n>` the rows it visited, not the rows it wrote, beside the
journal's record; a refused one writes its cause chain on the error stream.

On MySQL a connection whose `character_set_client` differs from its `character_set_connection` is refused before the first row, under any `sql_mode`, by a `decrypt` and by an `encrypt` over a character column: the server converts the text between the two, so a `decrypt` could store `?` and an `encrypt` could seal other bytes than the column held. The pair `utf8mb4` and `binary`, which keeps the bytes, is admitted, but a `decrypt` through a `binary` connection is refused into a character column that is not `utf8mb4` or `utf8mb3`. `charset=utf8mb4` in the DSN sets both variables. A character or binary paging key asks for more: the two must be equal, `utf8mb4` and `binary` included.

A strict server does not refuse the bytes of a `charset=latin1` connection: each is a valid character there. A `decrypt` through it stores the text as that connection spells it, which the application reads back right through the same DSN and every `utf8mb4` reader reads garbled. Run `decrypt` with the DSN the application itself uses.

On MySQL the server converts a string argument from `character_set_client` to `character_set_connection`, so a cursor read back from a character or binary paging key compares as another value when the two differ. A run over such a key reads both on its connection at its first page and, when they differ, refuses before any row is decrypted or written, naming the key, both values and the fix: align them in the DSN. On either engine a page that answers the row its cursor names stops the run, naming the table and the key, rather than paging over it again.

`decrypt` **stops** on a row whose decrypted value is itself a seal of this cipher, or the `bytea` hex form of one — an application stored a ciphertext as data — and names the row in the error's `id`, leaving it sealed: written bare, the value would be read as a seal by a column type that still decrypts, and would hand back another row's secret. Rewrite or clear that value through the application, then re-run. With a `Cipher` implemented outside this package, `reencrypt` and a deterministic `encrypt` stop on a row holding the seal itself the same way, since its own doors may pass the seal through; the hex form they seal as data. The column types over such a cipher refuse the write of a marker-shaped value for the same reason. `encrypt` over a column that still holds plaintext cannot tell a ciphertext an application stored there before the column was encrypted from one it wrote itself, and skips both as already sealed: run it before untrusted writers can reach the column. Over a bound column it re-seals such a `gcm1` seal under the binding instead, the window [Binding
a seal to its column](#binding-a-seal-to-its-column) describes.

A column `TableSpecification.SealBindings` binds, `ColumnSealBinding{Label, UnboundAdmitted}`, is read and written under its label. `encrypt` seals a value without the marker under the binding and the current key, re-seals a `gcm1` seal under it with the key and mode it carries, and leaves a bound seal as it is, so a second run changes nothing; `reencrypt` writes every value bound under `--target-key`, a `gcm1` seal under that key being re-sealed with its mode kept; `decrypt` opens under the binding. Every mode stops at the row of a seal of another binding, and, without `UnboundAdmitted`, of a `gcm1` seal or a value without the marker, with no update; `decrypt` over a binding without `UnboundAdmitted` is refused before the first query, since the column could not read the bare values it writes, so the door is set first; a column the spec leaves unbound stops at a bound seal with `ErrSealBound`, the message naming `TableSpecification.SealBindings` and `--seal-binding`. A binding for a
column the spec does not list, a label outside the grammar and any binding over a cipher implemented outside the package are refused before the first query. The command binds a `--column` whose `<table>.<column>` is a declared label by itself, the module handing each command the declarations of its compartment; `--seal-binding column=label` binds a column of a table spelled otherwise to a declared label, and a malformed pair, an unlisted column, a column named twice, an undeclared label and a label other than the one the column's own `<table>.<column>` declares are refused naming the flag before any query, as is a `--table` and `--column` differing from a declared label only by case. A command reads the declarations of its own compartment: a column whose marker names a context is migrated through `melody:encrypt:database:<name>`, even when the default cipher is the same instance.

```bash
melody melody:encrypt:database --table=customer_archive --column=iban --seal-binding=iban=customer.iban --mode=encrypt
```

> ⚠️ A `reencrypt` onto another key keeps each value's mode, and a value already under the target key is
> left as it is, whatever its mode, so a searchable column stays searchable however many times the
> rotation runs. Set `TableSpecification.Deterministic = true` / `--deterministic` to CONVERT a random column to
> searchable while rotating; to convert a searchable column to random, run `reencrypt` onto the key it
> already carries with `TableSpecification.Randomize = true` / `--randomize`. The two together are refused
> as contradictory, and `--randomize` outside `--mode=reencrypt` is refused, both before the first query.
> Over a bound column, a `gcm1` seal under that key is re-sealed bound, random under `--randomize` and with
> its mode kept without it, in the same run.

### On PostgreSQL

The `Migrator`, the bulk command and the module run on a `*bun.DB` of the PostgreSQL dialect as on MySQL, with the same modes, batches, refusals and exit codes; only the statements and the schema judgements differ.

- **A migrated column is `bytea`.** A seal carries NUL bytes, which `text`, `character varying` and `character` cannot hold, so every run and both capacity doors refuse such a column after the session and schema judgements and before the first row is read or anything is written, naming it and its type. Convert it first, and back after a `decrypt` if the plaintext should be text again:

```sql
ALTER TABLE users ALTER COLUMN email TYPE bytea USING convert_to(email, 'UTF8');
ALTER TABLE users ALTER COLUMN email TYPE text USING convert_from(email, 'UTF8');
```

A seal the text column already held in its bytea hex form, written by the column types as the next point describes, keeps that form through `convert_to`: every run reads such a value as `Scan` does, as the seal it spells, never seals it again as plaintext, and writes the seal itself back, so a deterministic lookup over the `bytea` column matches it after the run; a hex form that does not decode stops the run as damage.

- The column types read and write a `bytea` column as they do a MySQL one: their `Value()` is `[]byte`. A `bytea` column has no declared width, so the capacity check stops at the column type and runs no aggregate over the table.
- The column types also round-trip through a `text`, `character varying` or `character` column the bulk run does not convert: bun writes their `[]byte` as a `bytea` literal in hex, `\x` followed by two hex digits per byte, which such a column keeps as its characters, so it needs twice the seal's width plus two, and `Scan` reads a value that starts with the hex form of the encryption marker back as the seal it spells, the blanks a `character(n)` column pads it with trimmed, a hex form that does not decode refused as damage. A deterministic lookup's candidates, formatted the same way, match it.
- The table is resolved once, as the server resolves its quoted name through the session's `search_path`, and every lookup and statement of the run names it schema-qualified. A view or another relation that is not a table is refused, and so is a table with inheritance children, whose key is not unique across them; a partitioned table is migrated as one table. The paging key must be the primary key, or the only key column of a unique index over a `NOT NULL` column; a partial unique index, one not yet valid and an expression index do not count, and the columns an index `INCLUDE`s are not parts of its key. A `bytea` key pages by its bytes.
- A column is matched as spelled, else letter case aside; when the table stores two columns that differ only by letter case, a name that spells neither exactly is refused, naming both.
- The session must have `standard_conforming_strings` on, and a table, key or column name holding `$`, `'` or a NUL is refused by name, as is a schema holding one, whatever the driver: bun's `pgdriver` writes the arguments into the statement, reads `$<digit>` as a placeholder even inside a quoted name and `'` as the start of a string, and the migrator cannot tell from `database/sql` which driver runs.
- A write the server refuses is reported with its SQLSTATE in the message and the error's context, the server's message withheld from the error and the journal. A cancelled run stops before its next statement.
- **pgx is the recommended driver.** `github.com/jackc/pgx/v5` through its `database/sql` driver (`stdlib.OpenDB`) under bun's `pgdialect`, in its default extended-protocol mode or in `exec`, `describe_exec` or `cache_describe` (`default_query_exec_mode`), sends every value as a parameter beside the statement, so the statement PostgreSQL shows or logs holds `$1`, `$2`: `pg_stat_activity.query`, the `STATEMENT` line of a refused write and the line `log_statement` writes carry no value. The server still logs the parameters themselves in a `DETAIL: parameters:` line beside each statement `log_statement` or `log_min_duration_statement` logs, unless `log_parameter_max_length = 0` or `log_error_verbosity = terse`, either of which alone drops that line on PostgreSQL 13 or later (an older server is not measured), and beside a refused statement in a `CONTEXT` line whenever `log_parameter_max_length_on_error` is not its default 0, `-1` included, unless `log_error_verbosity = terse`; and a
  constraint's `DETAIL` and a trigger's own message quote values whatever the driver. On pgx, run the migration with `log_parameter_max_length = 0`, `log_error_verbosity = terse`, and `log_min_messages = fatal` when a trigger or a function on the table puts a value into its own error message, set as the next point describes. pgx keeps each statement prepared per connection, so on a pool that ran the same statements before the table's definition changed, each cached statement fails one run before pgx drops it: up to three failed runs per connection that ran them (the first page, the write, the next page), one with SQLSTATE `0A000` (`cached plan must not change result type`), one reported as a write the server refused (`22P02`) and one with a type error, each writing nothing wrong, after which a run resumes from its cursor; open such a pool with `default_query_exec_mode=exec`, or open a new one, and no run fails. **Never run the migration on pgx in `simple_protocol`: pgx then writes
  every argument, plaintext and seal, into the statement text, as bun's `pgdriver` does, and the migrator cannot tell the mode behind `database/sql`.** The paging key travels as the driver reads it, so a key the driver mode cannot carry is refused, loudly and before its row's write: a `date`, `timestamp` or `timestamp with time zone` key before the common era on every pgx mode; a `timestamp` or `timestamp with time zone` key past the year 9999 on `exec`, `simple_protocol` and bun's `pgdriver`, while a `date` key past it is paged on every driver; a key read under a `DateStyle` that is not `ISO` on `exec` and `simple_protocol`, and a `timestamp` key so read on `pgdriver`; and on `pgdriver` also a `timestamp` or `timestamp with time zone` key before the common era or holding `infinity`, which every pgx mode pages.
- **On bun's `pgdriver`, keep the server's log away from the run's values.** Because the bun driver writes every argument into the statement text, the statement PostgreSQL logs or shows carries the plaintext and the seal of each row: `log_min_error_statement` (`error` by default) logs a refused write whole, `log_statement` and `log_min_duration_statement` log every write they cover, and `pg_stat_activity.query` shows the write in flight. A refused write also logs a `DETAIL` line: a CHECK or NOT NULL violation quotes the whole new row (`Failing row contains (…)`) and a unique violation the key it repeats. Run the migration with `log_min_error_statement = panic` (no `STATEMENT` line), `log_statement = none`, `log_min_duration_statement = -1` (no statement logged by duration) and `log_error_verbosity = terse` (no `DETAIL`, `HINT`, `QUERY` or `CONTEXT` line), and with `log_min_messages = fatal` as well when a trigger or a function on the table puts a value into its own error message, which
  only dropping the `ERROR` line keeps out, for its role or database (`ALTER ROLE … SET`, which takes a superuser or, from PostgreSQL 15, a `GRANT SET ON PARAMETER`), and restrict `pg_stat_activity` to that role, or run it on pgx. The migrator does not set them itself, on either driver: a role that is not a superuser may not. `melody:encrypt:database` writes a warning to its error output and the journal when its handle runs over `pgdriver`, also behind a wrapper (otelsql, a logging or metrics driver) that keeps the driver or connector it decorates in a field, up to eight wrappers deep; a wrapper that keeps it nowhere a field can be read, and pgx in `simple_protocol`, cannot be told apart behind `database/sql` and run without one. A deployment that set the log settings above silences the warning with `ModuleConfig.PgdriverWarningSilenced` (or `EncryptDatabaseCommandConfig.PgdriverWarningSilenced` on a command it builds), in Go only.

## Register as a module

The module installs the ciphers and wires the `melody:encrypt:database` command, which like every Melody command has to be registered with the application:

```go
app.RegisterModule(encrypt.NewModule(encrypt.ModuleConfig{
    Cipher:   cipher,
    Database: database, // *bun.DB (MySQL or PostgreSQL dialect)
}))
```

This implements [`ServiceModule`](../../../../v4/application/contract/service_module.go), whose `RegisterServices` installs the ciphers and publishes `encrypt.ServiceCipher`, and [`CliModule`](../../../../v4/application/contract/cli_module.go), whose `RegisterCliCommands` adds the commands through the registrar it is handed. A `DatabaseFactory` in place of `Database` resolves the database at the first command run, so a process in another mode never opens it. If you wire the application's `RegisterCliCommands` by hand instead, add each command of the slice from `encrypt.Commands(cipher, encrypt.EncryptDatabaseCommandConfig{Database, DatabaseFactory, CommandName})`, or the one command `encrypt.NewEncryptDatabaseCommand` builds from the same arguments, exactly one of the two database fields set. The command runs on the cipher it is handed, but the columns read only what the module installs: register the module with the `Cipher` in that process as well. With neither, the module registers
no unsuffixed `melody:encrypt:database` command. `EncryptDatabaseCommandConfig.DatabaseFactory` runs at the first command run whose flags are accepted, under the run's runtime, and is memoized on success; a failure or a nil database is answered from the run and resolved again on the next one. Both database fields or neither are refused, naming the two; `CommandName` is `melody:encrypt:database` when left out.

### A key from the configuration: `CipherFactory`

The module is built before the application boots, and an application's parameters exist only once it boots. A key a parameter holds is read through `ModuleConfig.CipherFactory`, in place of `Cipher`:

```go
app.RegisterModule(encrypt.NewModule(encrypt.ModuleConfig{
    CipherFactory: func(runtimeInstance containercontract.Runtime) (encrypt.Cipher, error) {
        keys, keysErr := keyRingFrom(config.ConfigMustFromRuntime(runtimeInstance)) // the application's own reading of its parameters
        if nil != keysErr {
            return nil, keysErr
        }

        return encrypt.NewCipher(encrypt.NewStaticKeyProvider(keys), encrypt.CipherConfig{}), nil
    },
    DatabaseFactory: databaseFactory,
}))
```

The module registers `encrypt.ServiceCipher` built at boot, its failure failing the boot: inside `Boot`, after the configuration is resolved, it calls the factory once under the boot runtime, checks the cipher it answers as `Cipher` is checked at registration (no cipher, a typed nil, a malformed `Unwrap` chain, the fake outside development, a bound column under a cipher that cannot bind a seal), and only then installs it as the default cipher. A refusal names `ModuleConfig.CipherFactory` and installs nothing. Until the boot built it, the columns of the default cipher answer that no cipher is installed, so a service of its own built at boot that reads or writes such a column, registered before the encrypt module, resolves `encrypt.ServiceCipher` first in its provider, which builds and installs the cipher; and the unsuffixed command runs, after `Boot`, under the cipher its own module built, never under a default a later registration in the process installed. A `KeyProvider` of the
application's own, reading the parameter at its first call under `encrypt.NewCipher`, stays a valid form; a `Cipher` of its own built at its first use does not, since it is refused a marker-shaped value and a bound column as any cipher outside the package is.

A config the module cannot wire **panics** at registration, naming the field ([`module.go`](./module.go)), and nothing is installed:

- both `Cipher` and `CipherFactory` set — `encrypt module received both a cipher and a cipher factory - set exactly one`, judged first;
- no `Cipher`, no `CipherFactory` and no `Contexts` — `encrypt module needs a cipher or at least one context`;
- a `Database` (or `DatabaseFactory`) with neither `Cipher` nor `CipherFactory` — `encrypt module database needs a cipher`;
- both `Database` and `DatabaseFactory` set — `encrypt module received both a database and a database factory - set exactly one`;
- a prebuilt `Database`, the module's or a context's, of neither the MySQL nor the PostgreSQL dialect — `encrypt module database requires a mysql or pgsql dialect`; a factory's database is judged at the first command run;
- a context with an empty or repeated `Name`, a `Name` that is not a lower-case ASCII letter followed by lower-case ASCII letters, digits, `_` or `-` (the grammar of the migrate contexts, since it ends the command name `melody:encrypt:database:<Name>`), with no `Cipher`, or with both a `Database` and a `DatabaseFactory`, each naming the context's index.
- a cipher whose `Unwrap` chain cycles or runs past eight links — `encrypt cipher chain unwraps back to a cipher already in the chain` / `encrypt cipher chain unwraps past the maximum depth` (see "Decorating a cipher").

## Decorating a cipher

A decorator over the package cipher, for metrics, tracing or a tenant switch, implements `CipherUnwrapper`, `Unwrap() Cipher`, answering the cipher it wraps. Every `Encrypt`, `EncryptDeterministic` and `Decrypt`, the column types' and the Migrator's alike, goes through the decorator, so it observes every value written, read, rotated or converted; only a value that itself carries the encryption marker is sealed as data through the package cipher at the end of the chain, where a decorator without `Unwrap` is refused that value as a cipher implemented outside the package is. A decorator that changes the value it seals therefore reads back every value but a marker-shaped one. The Migrator reads whether a stored seal is random or deterministic through the package cipher at the end of the chain; a seal that cipher cannot open, as under a tenant switch whose `Unwrap` answers another tenant's cipher, is judged through the decorator, deterministic when its deterministic re-seal under the stored
key id is the stored value, and a row whose mode cannot be judged that way, its plaintext marker-shaped or the re-seal refused, stops the run naming the key id and is never re-sealed in another mode.

```go
type countingCipher struct {
    encrypt.Cipher
}

func (instance *countingCipher) Unwrap() encrypt.Cipher {
    return instance.Cipher
}
```

`Unwrap` is followed until a package cipher is found; a nil answer ends the chain with none. A chain of more than eight links, or one that returns to a cipher already in it, is a wiring error refused where the cipher is configured, naming the field (`ModuleConfig.Cipher`, a context's `CommandContextConfig.Cipher`, the `cipher` argument of `NewMigrator` and of `NewEncryptDatabaseCommand`), the depth reached, the cipher types of the chain (`chain`) and, for a cycle, the type that closes it (`closingCipher`); a chain that turns malformed after that is answered with the same refusal by the next seal of a marker-shaped value. A bound column (`SealBindings`) still needs the package cipher itself: a decorator is refused there, since a bound seal goes through no door the decorator could observe.

## Formatting boundaries

The column types redact their plaintext when `fmt` calls their `Format` method, which it does for the value itself under every verb, `%#v` included, but `%p` and `%w`: fmt prints the operand of either by reflection, the plaintext with it. It is not an access-control boundary: a value held in an unexported field of another struct is printed by reflection without calling any method, so `fmt.Sprintf("%+v", holder)` prints the plaintext, and an explicit `string(value)` conversion is the plaintext. Format the encrypted value itself, and do not log the structs that hold it or the key material.

## Testing / dev

`encrypttest.NewFakeCipher()` (package [`encrypt/encrypttest`](encrypttest/encrypttest.go)) is an identity cipher (no confidentiality) for tests and local development. The module refuses it at registration outside `MELODY_ENV=dev`, as `ModuleConfig.Cipher` or a context's `CommandContextConfig.Cipher`, naming the field, the cipher, the environment and the admitted one; a process whose kernel names no environment refuses it too. `RegisterServices` refuses it before any cipher is installed, reading the environment through `ServiceRegistrar.Environment()`; `RegisterCliCommands` refuses it again from the kernel's environment, a guard that fires only where the kernel names another environment than the registrar answered, such as a harness registering the module through a registrar of its own, and that refusal withdraws the ciphers and bindings the module's `RegisterServices` installed, so a process that recovers the boot panic seals through no fake. A bound column over the fake cipher stores
the plaintext as well, its binding and `UnboundAdmitted` meaning nothing, since there is no format to read.

`encrypttest.Install(t, encrypt.ModuleConfig{…})` installs the ciphers and seal bindings a config names for a test that runs no application, as `RegisterServices` does, a config the module refuses panicking as the module does, and restores the tables it replaced when the test ends. A `CipherFactory` is refused: only a boot calls it, so the test builds its cipher and hands it as `Cipher`. The tables are process-wide, so a test that installs them does not run in parallel with another that reads them.

`encrypttest.InstallForPackage(encrypt.ModuleConfig{…})` does the same for every test of a package, from a `TestMain`, which holds no `testing.TB`, and answers the restore:

```go
func TestMain(m *testing.M) {
    restore := encrypttest.InstallForPackage(encrypt.ModuleConfig{Cipher: encrypttest.NewFakeCipher()})
    exitCode := m.Run()
    restore()

    os.Exit(exitCode)
}
```
