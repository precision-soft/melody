package encrypt

import (
    "context"
    "database/sql"
    "encoding/hex"
    "errors"
    "fmt"
    "strconv"
    "strings"

    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/uptrace/bun"
)

const defaultMigrateBatchSize = 500

type TableSpecification struct {
    Table      string
    PrimaryKey string
    Columns    []string

    /* BatchSize is the rows one select and one update carry, 500 when left out, at least 1, unlimited refused; a run outside the rule is refused before its first query, naming the field */
    BatchSize bound.Count

    Deterministic bool

    /* Randomize, read by a re-encryption alone, re-seals with a random nonce a deterministic seal already under the target key, the door that leaves a searchable column; without it a value already under the target key is left as it is, whatever its mode, so a repeated or resumed rotation keeps the column searchable. Set with Deterministic, or for an encryption or a decryption, it is refused before the run's first query, naming the field. */
    Randomize bool

    /* SealBindings names, per column, the binding its seals are opened and written under; a column left out is unbound. A key that is not one of Columns, a label outside <table>.<column> with each part of [A-Za-z0-9_]{1,64} and any binding over a cipher implemented outside the package are refused before the run's first query, naming the field. */
    SealBindings map[string]ColumnSealBinding
}

/* ColumnSealBinding is one column's binding as a run reads it: the label, and UnboundAdmitted, without which the run stops on a value that is not bound to it, a seal without a binding or a value without the marker, before any key is asked for. */
type ColumnSealBinding struct {
    Label           string
    UnboundAdmitted bool
}

var tableSpecificationBatchSizeRule = bound.Rule[int]{
    Name:    "TableSpecification.BatchSize",
    Default: defaultMigrateBatchSize,
    Minimum: 1,
}

/* refuseRandomizeOutsideItsMode refuses Randomize where it means nothing or contradicts the run: beside Deterministic, and for any mode other than reencrypt */
func refuseRandomizeOutsideItsMode(specification TableSpecification, mode string) error {
    if false == specification.Randomize {
        return nil
    }

    if EncryptDatabaseModeReencrypt != mode {
        return exception.NewError(
            "migrate randomize is read by a re-encryption alone",
            map[string]any{"field": "TableSpecification.Randomize", "table": specification.Table, "mode": mode},
            nil,
        )
    }

    if true == specification.Deterministic {
        return exception.NewError(
            "migrate randomize and deterministic contradict each other; set one of them",
            map[string]any{"fields": []string{"TableSpecification.Randomize", "TableSpecification.Deterministic"}, "table": specification.Table},
            nil,
        )
    }

    return nil
}

func resolveBatchSize(specification TableSpecification) (int, error) {
    resolved, resolveErr := bound.Resolve(specification.BatchSize, tableSpecificationBatchSizeRule)
    if nil != resolveErr {
        return 0, resolveErr
    }

    return resolved.Value, nil
}

func (instance *Migrator) resolveSpecificationBindings(specification TableSpecification) (map[string]sealBinding, error) {
    if 0 == len(specification.SealBindings) {
        return nil, nil
    }

    listed := make(map[string]bool, len(specification.Columns))
    for _, column := range specification.Columns {
        listed[column] = true
        listed[strings.ToLower(column)] = true
    }

    if _, carriesBinding := instance.cipher.(bindingSealer); false == carriesBinding {
        return nil, exception.NewError(
            "migrate seal binding needs the package cipher; a cipher implemented outside the package, a wrapper included, cannot bind a seal",
            map[string]any{"field": "TableSpecification.SealBindings", "table": specification.Table},
            nil,
        )
    }

    bindings := make(map[string]sealBinding, len(specification.SealBindings))
    for column, columnBinding := range specification.SealBindings {
        /* a binding may spell its column in another letter case; it is judged once the schema has resolved both */
        if false == listed[column] && false == listed[strings.ToLower(column)] {
            return nil, exception.NewError(
                "migrate seal binding names a column the specification does not list",
                map[string]any{"field": "TableSpecification.SealBindings", "table": specification.Table, "column": column},
                nil,
            )
        }

        if false == sealBindingLabelPattern.MatchString(columnBinding.Label) {
            return nil, exception.NewError(
                "migrate seal binding label must match "+sealBindingLabelPattern.String(),
                map[string]any{"field": "TableSpecification.SealBindings", "table": specification.Table, "column": column, "sealBinding": columnBinding.Label},
                nil,
            )
        }

        bindings[column] = sealBinding{label: columnBinding.Label, refuseUnbound: false == columnBinding.UnboundAdmitted}
    }

    return bindings, nil
}

type Migrator struct {
    database  *bun.DB
    cipher    Cipher
    session   sqlSession
    relation  string
    binaryKey bool
}

func NewMigrator(database *bun.DB, cipher Cipher) *Migrator {
    if nil == database {
        exception.Panic(exception.NewError("migrator database is nil", nil, nil))
    }

    if true == exception.IsNil(cipher) {
        exception.Panic(exception.NewError("migrator cipher is nil", nil, nil))
    }

    refuseMalformedCipherChain(cipher, map[string]any{"argument": "cipher"})

    refuseUnsupportedMigrationDialect(database, "migrator requires a mysql or pgsql dialect", map[string]any{})

    return &Migrator{database: database, cipher: cipher}
}

func (instance *Migrator) judged(ctx context.Context, specification TableSpecification, mode string) (*Migrator, TableSpecification, func(), error) {
    pinned, release, pinErr := instance.pinSession(ctx)
    if nil != pinErr {
        return nil, specification, nil, instance.classifyRunError(specification, 0, "", pinErr)
    }

    /* released here on every way out but success, a panic included, before the caller's defer exists */
    succeeded := false
    defer func() {
        if false == succeeded {
            release()
        }
    }()

    resolved, judgeErr := pinned.judgeSpecificationAgainstTheSchema(ctx, specification, mode)
    if nil != judgeErr {
        return nil, specification, nil, pinned.classifyRunError(specification, 0, "", judgeErr)
    }

    succeeded = true

    return pinned, resolved, release, nil
}

/* MigrateEncrypt runs EnsureColumnCapacity before the first write, so a programmatic caller gets the width check the command runs. Over a column TableSpecification.SealBindings binds, a value without the marker is sealed under the binding and a seal without one is re-sealed under it, its key and mode kept, so the run brings the column to the form its bound type writes. */
func (instance *Migrator) MigrateEncrypt(runtimeInstance containercontract.Runtime, specification TableSpecification) (int, error) {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "encrypt.Migrator.MigrateEncrypt"); nil != nilErr {
        return 0, nilErr
    }

    ctx := runtimeInstance.Context()
    stats, runErr := instance.migrateEncrypt(ctx, specification)

    return stats.rows, runErr
}

func (instance *Migrator) migrateEncrypt(ctx context.Context, specification TableSpecification) (migrateStats, error) {
    if randomizeErr := refuseRandomizeOutsideItsMode(specification, EncryptDatabaseModeEncrypt); nil != randomizeErr {
        return migrateStats{}, randomizeErr
    }

    batchSize, batchSizeErr := resolveBatchSize(specification)
    if nil != batchSizeErr {
        return migrateStats{}, batchSizeErr
    }

    if _, bindingsErr := instance.resolveSpecificationBindings(specification); nil != bindingsErr {
        return migrateStats{}, bindingsErr
    }

    pinned, resolved, release, judgeErr := instance.judged(ctx, specification, EncryptDatabaseModeEncrypt)
    if nil != judgeErr {
        return migrateStats{}, judgeErr
    }
    defer release()

    bindings, bindingsErr := pinned.resolveSpecificationBindings(resolved)
    if nil != bindingsErr {
        return migrateStats{}, bindingsErr
    }

    if capacityErr := pinned.ensureColumnCapacity(ctx, resolved, ""); nil != capacityErr {
        return migrateStats{}, pinned.classifyRunError(resolved, 0, "", capacityErr)
    }

    stats, runErr := pinned.run(ctx, resolved, batchSize, columnTransform(bindings, pinned.encryptTransform(resolved), pinned.encryptBoundTransform(resolved)))
    stats.specification = resolved

    return stats, runErr
}

/* MigrateReencrypt runs its own EnsureColumnCapacityForReencrypt first, for the reason on MigrateEncrypt. Over a bound column every value it writes is sealed under the binding, and a stored seal is already the target only when it is bound and under the target key. */
func (instance *Migrator) MigrateReencrypt(runtimeInstance containercontract.Runtime, specification TableSpecification, targetKeyId string) (int, error) {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "encrypt.Migrator.MigrateReencrypt"); nil != nilErr {
        return 0, nilErr
    }

    ctx := runtimeInstance.Context()
    stats, runErr := instance.migrateReencrypt(ctx, specification, targetKeyId)

    return stats.rows, runErr
}

func (instance *Migrator) migrateReencrypt(ctx context.Context, specification TableSpecification, targetKeyId string) (migrateStats, error) {
    if randomizeErr := refuseRandomizeOutsideItsMode(specification, EncryptDatabaseModeReencrypt); nil != randomizeErr {
        return migrateStats{}, randomizeErr
    }

    batchSize, batchSizeErr := resolveBatchSize(specification)
    if nil != batchSizeErr {
        return migrateStats{}, batchSizeErr
    }

    if "" == targetKeyId {
        return migrateStats{}, exception.NewError("migrate reencrypt needs the key id it will rotate to", map[string]any{"table": specification.Table}, nil)
    }

    if _, bindingsErr := instance.resolveSpecificationBindings(specification); nil != bindingsErr {
        return migrateStats{}, bindingsErr
    }

    pinned, resolved, release, judgeErr := instance.judged(ctx, specification, EncryptDatabaseModeReencrypt)
    if nil != judgeErr {
        return migrateStats{}, judgeErr
    }
    defer release()

    bindings, bindingsErr := pinned.resolveSpecificationBindings(resolved)
    if nil != bindingsErr {
        return migrateStats{}, bindingsErr
    }

    if capacityErr := pinned.ensureColumnCapacity(ctx, resolved, targetKeyId); nil != capacityErr {
        return migrateStats{}, pinned.classifyRunError(resolved, 0, "", capacityErr)
    }

    stats, runErr := pinned.run(ctx, resolved, batchSize, columnTransform(bindings, pinned.reencryptTransform(resolved, targetKeyId), pinned.reencryptBoundTransform(resolved, targetKeyId)))
    stats.specification = resolved

    return stats, runErr
}

/* MigrateDecrypt stops the run on a row whose stored value is of a seal format this build does not read, whatever the cipher's Decrypt answers for it, and on a row whose decrypted value is itself marker-shaped: written bare, such a value would be read as a seal by a column type that still decrypts. A bound column is opened under its binding. */
func (instance *Migrator) MigrateDecrypt(runtimeInstance containercontract.Runtime, specification TableSpecification) (int, error) {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "encrypt.Migrator.MigrateDecrypt"); nil != nilErr {
        return 0, nilErr
    }

    ctx := runtimeInstance.Context()
    stats, runErr := instance.migrateDecrypt(ctx, specification)

    return stats.rows, runErr
}

func (instance *Migrator) migrateDecrypt(ctx context.Context, specification TableSpecification) (migrateStats, error) {
    if randomizeErr := refuseRandomizeOutsideItsMode(specification, EncryptDatabaseModeDecrypt); nil != randomizeErr {
        return migrateStats{}, randomizeErr
    }

    batchSize, batchSizeErr := resolveBatchSize(specification)
    if nil != batchSizeErr {
        return migrateStats{}, batchSizeErr
    }

    bindings, bindingsErr := instance.resolveSpecificationBindings(specification)
    if nil != bindingsErr {
        return migrateStats{}, bindingsErr
    }

    /* the switch comes off first: a column refusing unbound values cannot read the bare values this run writes */
    for column, binding := range bindings {
        if true == binding.refuseUnbound {
            return migrateStats{}, exception.NewError(
                "migrate decrypt cannot write bare values into a column that refuses unbound values; deploy the binding with UnboundAdmitted first",
                map[string]any{"field": "TableSpecification.SealBindings", "table": specification.Table, "column": column, "sealBinding": binding.label},
                nil,
            )
        }
    }

    pinned, resolved, release, judgeErr := instance.judged(ctx, specification, EncryptDatabaseModeDecrypt)
    if nil != judgeErr {
        return migrateStats{}, judgeErr
    }
    defer release()

    resolvedBindings, resolvedBindingsErr := pinned.resolveSpecificationBindings(resolved)
    if nil != resolvedBindingsErr {
        return migrateStats{}, resolvedBindingsErr
    }

    stats, runErr := pinned.run(ctx, resolved, batchSize, columnTransform(resolvedBindings, pinned.decryptTransform(), pinned.decryptBoundTransform()))
    stats.specification = resolved

    return stats, runErr
}

func (instance *Migrator) decryptTransform() func(string) (string, error) {
    return func(value string) (string, error) {
        if _, _, keyIdErr := keyIdOf(value); nil != keyIdErr {
            return "", keyIdErr
        }

        plaintext, decryptErr := instance.cipher.Decrypt(value)
        if nil != decryptErr {
            return "", errUnboundRunOverABoundSeal(decryptErr)
        }

        if true == carriesMarkerFamily(plaintext) {
            return "", errDecryptedValueIsASeal()
        }

        return plaintext, nil
    }
}

func errUnboundRunOverABoundSeal(cause error) error {
    if false == exception.ChainIs(cause, ErrSealBound) {
        return cause
    }

    return exception.NewError(
        "migrate found a seal bound to a column in a column the run leaves unbound; bind the column through TableSpecification.SealBindings, or --seal-binding on the command",
        nil,
        cause,
    )
}

func errDecryptedValueIsASeal() error {
    return exception.NewError(
        "migrate decrypt found a stored value whose plaintext is itself an encrypted value; written bare it would be read as one, so the row is left sealed",
        map[string]any{"mode": "decrypt"},
        nil,
    )
}

func columnTransform(
    bindings map[string]sealBinding,
    unbound func(string) (string, error),
    bound func(sealBinding, string) (string, error),
) func(string, string) (string, error) {
    return func(column string, value string) (string, error) {
        binding, isBound := bindings[column]
        if false == isBound {
            return unbound(value)
        }

        return bound(binding, value)
    }
}

func (instance *Migrator) openBoundStored(binding sealBinding, value string) (openedSeal, error) {
    opened, openErr := instance.cipher.(bindingSealer).openStored(value, binding)
    if nil == openErr {
        return opened, nil
    }

    if true == exception.ChainIs(openErr, ErrSealFormatUnknown) || true == exception.ChainIs(openErr, ErrUnboundValueRefused) {
        return openedSeal{}, openErr
    }

    keyId, _, _ := keyIdOf(value)

    return openedSeal{}, exception.NewError(
        "migrate found a stored encrypted value that does not open under its column's binding: another binding's seal, damage or a retired key; restore the key or repair the row before re-running",
        map[string]any{"keyId": keyId, "sealBinding": binding.label},
        openErr,
    )
}

func (instance *Migrator) encryptBoundTransform(specification TableSpecification) func(sealBinding, string) (string, error) {
    return func(binding sealBinding, value string) (string, error) {
        opened, openErr := instance.openBoundStored(binding, value)
        if nil != openErr {
            return "", openErr
        }

        sealer := instance.cipher.(bindingSealer)

        switch opened.format {
        case formatGcmV1:
            return sealer.sealBoundValueWithKeyId(opened.plaintext, opened.keyId, binding, true == opened.deterministic || true == specification.Deterministic)
        case formatGcmV2:
            if false == specification.Deterministic || true == opened.deterministic {
                return value, nil
            }

            return sealer.sealBoundValueWithKeyId(opened.plaintext, opened.keyId, binding, true)
        }

        return sealer.sealBoundValue(opened.plaintext, binding, specification.Deterministic)
    }
}

func (instance *Migrator) reencryptBoundTransform(specification TableSpecification, targetKeyId string) func(sealBinding, string) (string, error) {
    return func(binding sealBinding, value string) (string, error) {
        opened, openErr := instance.openBoundStored(binding, value)
        if nil != openErr {
            return "", openErr
        }

        sealer := instance.cipher.(bindingSealer)

        if true == specification.Deterministic {
            return sealer.sealBoundValueWithKeyId(opened.plaintext, targetKeyId, binding, true)
        }

        if formatGcmV2 == opened.format && targetKeyId == opened.keyId {
            if false == opened.deterministic || false == specification.Randomize {
                return value, nil
            }

            return sealer.sealBoundValueWithKeyId(opened.plaintext, targetKeyId, binding, false)
        }

        return sealer.sealBoundValueWithKeyId(opened.plaintext, targetKeyId, binding, opened.deterministic)
    }
}

func (instance *Migrator) decryptBoundTransform() func(sealBinding, string) (string, error) {
    return func(binding sealBinding, value string) (string, error) {
        opened, openErr := instance.openBoundStored(binding, value)
        if nil != openErr {
            return "", openErr
        }

        if true == carriesMarkerFamily(opened.plaintext) {
            return "", errDecryptedValueIsASeal()
        }

        return opened.plaintext, nil
    }
}

/* the package cipher seals a value as data itself; a decorator sees every other value through its own doors */
func (instance *Migrator) resealWithKeyId(sealer valueSealer, plaintext string, keyId string, deterministic bool) (string, error) {
    if _, isPackageCipher := instance.cipher.(valueSealer); true == isPackageCipher || true == carriesMarkerFamily(plaintext) {
        return sealer.sealValueWithKeyId(plaintext, keyId, deterministic)
    }

    if true == deterministic {
        return instance.cipher.EncryptDeterministic(plaintext, EncryptOptions{KeyId: keyId})
    }

    return instance.cipher.Encrypt(plaintext, EncryptOptions{KeyId: keyId})
}

/* the unwrapped sealer reads the mode of its own seal; a seal it cannot open is judged through the outer cipher, deterministic when its deterministic re-seal under the stored key is the stored value, and refused when that judgement cannot be made */
func (instance *Migrator) storedModeOf(sealer valueSealer, value string, plaintext string, keyId string) (bool, error) {
    if stored, isOwnSeal := sealer.authenticatedSeal(value); true == isOwnSeal {
        return stored.deterministic, nil
    }

    _, isPackageCipher := instance.cipher.(valueSealer)
    if true == isPackageCipher || true == carriesMarkerFamily(plaintext) {
        return false, errStoredModeUnreadable(keyId, nil)
    }

    deterministic, deterministicErr := instance.cipher.EncryptDeterministic(plaintext, EncryptOptions{KeyId: keyId})
    if nil != deterministicErr {
        return false, errStoredModeUnreadable(keyId, deterministicErr)
    }

    return value == deterministic, nil
}

func errStoredModeUnreadable(keyId string, cause error) error {
    return exception.NewError(
        "migrate cannot read whether a stored value was sealed deterministically, so it does not re-seal it in either mode; the row is left as it is",
        map[string]any{"keyId": keyId},
        cause,
    )
}

func errSealStoredAsDataThroughForeignCipher(keyId string, chainErr error) error {
    if nil != chainErr {
        return chainErr
    }

    return exception.NewError(
        "migrate found a stored value whose plaintext is itself an encrypted value, which a cipher implemented outside this package cannot re-seal as data; the row is left as it is",
        map[string]any{"keyId": keyId},
        nil,
    )
}

/* a marker that does not decrypt stops the run: sealing over it would lose the only copy */
func (instance *Migrator) encryptTransform(specification TableSpecification) func(string) (string, error) {
    sealer, chainErr := unwrapCipherChain(instance.cipher)
    isSealer := nil != sealer

    return func(value string) (string, error) {
        keyId, markerShaped, keyIdErr := keyIdOf(value)
        if nil != keyIdErr {
            return "", keyIdErr
        }

        if false == markerShaped {
            if false == specification.Deterministic {
                return instance.cipher.Encrypt(value, EncryptOptions{})
            }

            return instance.cipher.EncryptDeterministic(value, EncryptOptions{})
        }

        plaintext, decryptErr := instance.cipher.Decrypt(value)
        if true == exception.ChainIs(decryptErr, ErrSealBound) {
            return "", errUnboundRunOverABoundSeal(decryptErr)
        }

        if nil != decryptErr {
            return "", exception.NewError(
                "migrate found a stored encrypted value that no longer decrypts; restore the key or repair the row before re-running",
                map[string]any{"keyId": keyId},
                decryptErr,
            )
        }

        if false == specification.Deterministic {
            return value, nil
        }

        if false == isSealer {
            if true == carriesMarkerFamily(plaintext) {
                return "", errSealStoredAsDataThroughForeignCipher(keyId, chainErr)
            }

            return instance.cipher.EncryptDeterministic(plaintext, EncryptOptions{KeyId: keyId})
        }

        storedDeterministic, modeErr := instance.storedModeOf(sealer, value, plaintext, keyId)
        if nil != modeErr {
            return "", modeErr
        }

        if true == storedDeterministic {
            return value, nil
        }

        return instance.resealWithKeyId(sealer, plaintext, keyId, true)
    }
}

/* decides on the stored value and seals the decrypted value as data, so a seal stored as data stays data */
func (instance *Migrator) reencryptTransform(specification TableSpecification, targetKeyId string) func(string) (string, error) {
    sealer, chainErr := unwrapCipherChain(instance.cipher)
    isSealer := nil != sealer

    return func(value string) (string, error) {
        currentKeyId, encrypted, keyIdErr := keyIdOf(value)
        if nil != keyIdErr {
            return "", keyIdErr
        }

        sameKey := true == encrypted && currentKeyId == targetKeyId

        plaintext, decryptErr := instance.cipher.Decrypt(value)
        if nil != decryptErr {
            return "", errUnboundRunOverABoundSeal(decryptErr)
        }

        if true == isSealer {
            if true == specification.Deterministic {
                return instance.resealWithKeyId(sealer, plaintext, targetKeyId, true)
            }

            if true == sameKey && false == specification.Randomize {
                return value, nil
            }

            storedDeterministic := false
            if true == encrypted {
                mode, modeErr := instance.storedModeOf(sealer, value, plaintext, currentKeyId)
                if nil != modeErr {
                    return "", modeErr
                }

                storedDeterministic = mode
            }

            if true == sameKey {
                if false == storedDeterministic {
                    return value, nil
                }

                return instance.resealWithKeyId(sealer, plaintext, targetKeyId, false)
            }

            return instance.resealWithKeyId(sealer, plaintext, targetKeyId, storedDeterministic)
        }

        if true == carriesMarkerFamily(plaintext) {
            return "", errSealStoredAsDataThroughForeignCipher(currentKeyId, chainErr)
        }

        if true == specification.Deterministic {
            return instance.cipher.EncryptDeterministic(plaintext, EncryptOptions{KeyId: targetKeyId})
        }

        if true == sameKey {
            if false == specification.Randomize {
                return value, nil
            }

            deterministic, deterministicErr := instance.cipher.EncryptDeterministic(plaintext, EncryptOptions{KeyId: targetKeyId})
            if nil != deterministicErr {
                return "", deterministicErr
            }

            if value != deterministic {
                return value, nil
            }

            return instance.cipher.Encrypt(plaintext, EncryptOptions{KeyId: targetKeyId})
        }

        /* a foreign cipher exposes no mode: a deterministic re-seal equal to the stored one is deterministic */
        if true == encrypted {
            storedDeterministic, deterministicErr := instance.cipher.EncryptDeterministic(plaintext, EncryptOptions{KeyId: currentKeyId})
            if nil != deterministicErr {
                return "", deterministicErr
            }

            if value == storedDeterministic {
                return instance.cipher.EncryptDeterministic(plaintext, EncryptOptions{KeyId: targetKeyId})
            }
        }

        return instance.cipher.Encrypt(plaintext, EncryptOptions{KeyId: targetKeyId})
    }
}

/* EnsureColumnCapacity refuses a migration whose ciphertext could not fit back into the column it is read from. Under a non-strict sql_mode an overflowing UPDATE succeeds with a truncated ciphertext that never authenticates again, so the requirement is set before the first row by sealing a probe as long as the longest value not yet sealed, with the cipher the run uses. It cannot bound a longer value written concurrently, and a key rotation is covered by EnsureColumnCapacityForReencrypt. */
func (instance *Migrator) EnsureColumnCapacity(runtimeInstance containercontract.Runtime, specification TableSpecification) error {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "encrypt.Migrator.EnsureColumnCapacity"); nil != nilErr {
        return nilErr
    }

    ctx := runtimeInstance.Context()
    scoped := *instance
    resolved, resolveErr := scoped.resolveColumnSpelling(ctx, specification)
    if nil != resolveErr {
        return resolveErr
    }

    return scoped.ensureColumnCapacity(ctx, resolved, "")
}

/* EnsureColumnCapacityForReencrypt is EnsureColumnCapacity for a key rotation, which rewrites values already sealed: re-sealing under another key id changes each stored length by the difference between the two ids. The widest result comes from one aggregate over the column, and the plaintext still in it is sized under the target key id. */
func (instance *Migrator) EnsureColumnCapacityForReencrypt(runtimeInstance containercontract.Runtime, specification TableSpecification, targetKeyId string) error {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "encrypt.Migrator.EnsureColumnCapacityForReencrypt"); nil != nilErr {
        return nilErr
    }

    ctx := runtimeInstance.Context()
    if "" == targetKeyId {
        return exception.NewError("migrate reencrypt needs the key id it will rotate to", map[string]any{"table": specification.Table}, nil)
    }

    scoped := *instance
    resolved, resolveErr := scoped.resolveColumnSpelling(ctx, specification)
    if nil != resolveErr {
        return resolveErr
    }

    return scoped.ensureColumnCapacity(ctx, resolved, targetKeyId)
}

func (instance *Migrator) ensureColumnCapacity(ctx context.Context, specification TableSpecification, targetKeyId string) error {
    if "" == specification.Table || 0 == len(specification.Columns) {
        return exception.NewError("migrate specification needs a table and at least one column", nil, nil)
    }

    if unbounded, columnsErr := instance.migrationDialect().judgeCapacityColumns(ctx, instance, specification); nil != columnsErr || true == unbounded {
        return columnsErr
    }

    charsetByColumn, charsetErr := instance.columnCharsets(ctx, specification.Table)
    if nil != charsetErr {
        return charsetErr
    }

    for _, column := range specification.Columns {
        longest, hasUnsealed, longestErr := instance.longestUnsealedLength(ctx, specification.Table, column, charsetByColumn[column])
        if nil != longestErr {
            return longestErr
        }

        required := 0

        if true == hasUnsealed {
            sealedLength, sealedErr := instance.sealedProbeLength(longest, targetKeyId)
            if nil != sealedErr {
                return sealedErr
            }

            required = sealedLength
        }

        if "" != targetKeyId {
            withoutKeyId, hasSealed, withoutKeyIdErr := instance.longestSealedLengthWithoutKeyId(ctx, specification.Table, column, charsetByColumn[column])
            if nil != withoutKeyIdErr {
                return withoutKeyIdErr
            }

            if true == hasSealed && required < withoutKeyId+len(targetKeyId) {
                required = withoutKeyId + len(targetKeyId)
            }
        }

        if 0 == required {
            continue
        }

        width, widthErr := instance.columnWidth(ctx, specification.Table, column)
        if nil != widthErr {
            return widthErr
        }

        if width < required {
            diagnostic := map[string]any{
                "table":         specification.Table,
                "column":        column,
                "width":         width,
                "requiredWidth": required,
            }

            if true == hasUnsealed {
                diagnostic["longestPlaintextBytes"] = longest
            }

            if "" != targetKeyId {
                diagnostic["targetKeyId"] = targetKeyId
            }

            return exception.NewError(
                "migrate target column is too narrow to hold the encrypted value; widen it before running",
                diagnostic,
                nil,
            )
        }
    }

    return nil
}

func (instance *Migrator) longestUnsealedLength(ctx context.Context, table string, column string, charset string) (int, bool, error) {
    migrationDialect := instance.migrationDialect()

    /* the byte comparison keeps a case-insensitive collation from reading a marker look-alike as sealed */
    probeSql := fmt.Sprintf(
        "SELECT MAX(%s) FROM %s WHERE %s NOT LIKE ?",
        migrationDialect.byteLength(migrationDialect.columnBytes(column, charset)),
        instance.relationOf(table),
        migrationDialect.binaryComparison(column, charset),
    )

    var longest sql.NullInt64

    scanErr := scanRow(ctx, instance.queries(), probeSql, []any{migrationDialect.valueArgument(markerFamily + "%")}, &longest)
    if nil != scanErr {
        return 0, false, exception.NewError(
            "migrate could not measure the widest value of the target column",
            map[string]any{"table": table, "column": column},
            scanErr,
        )
    }

    if false == longest.Valid {
        return 0, false, nil
    }

    return int(longest.Int64), true, nil
}

func (instance *Migrator) longestSealedLengthWithoutKeyId(ctx context.Context, table string, column string, charset string) (int, bool, error) {
    migrationDialect := instance.migrationDialect()
    probeSql := migrationDialect.sealedLengthWithoutKeyIdQuery(instance.relationOf(table), column, charset)

    var longest sql.NullInt64

    scanErr := scanRow(ctx, instance.queries(), probeSql, []any{len(markerPrefix) + 1, migrationDialect.valueArgument(markerPrefix + "%"), migrationDialect.valueArgument(boundMarkerPrefix + "%")}, &longest)
    if nil != scanErr {
        return 0, false, exception.NewError(
            "migrate could not measure the widest encrypted value of the target column",
            map[string]any{"table": table, "column": column},
            scanErr,
        )
    }

    if false == longest.Valid {
        return 0, false, nil
    }

    return int(longest.Int64), true, nil
}

func (instance *Migrator) columnWidth(ctx context.Context, table string, column string) (int, error) {
    var dataType sql.NullString
    var width sql.NullInt64
    var octetWidth sql.NullInt64

    migrationDialect := instance.migrationDialect()

    scanErr := scanRow(
        ctx,
        instance.queries(),
        migrationDialect.columnWidthQuery(),
        []any{migrationDialect.relationArgument(table, instance.relationOf(table)), column},
        &dataType,
        &width,
        &octetWidth,
    )

    if nil != scanErr {
        if true == errors.Is(scanErr, sql.ErrNoRows) {
            return 0, exception.NewError("migrate target column does not exist", map[string]any{"table": table, "column": column}, nil)
        }

        return 0, exception.NewError("migrate column width lookup failed", map[string]any{"table": table, "column": column}, scanErr)
    }

    characterWidth, isCharacterColumn := migrationDialect.characterWidth(dataType, width, octetWidth)
    if false == isCharacterColumn {
        return 0, exception.NewError("migrate target column is not a character column", map[string]any{"table": table, "column": column}, nil)
    }

    return characterWidth, nil
}

/* a LONGTEXT's 4GiB-1 octets would overflow a 32-bit int */
func clampWidthToInt(width int64) int {
    maxInt := int64(^uint(0) >> 1)
    if width > maxInt {
        return int(maxInt)
    }

    return int(width)
}

const sealedProbeFiller = "a"

const (
    base64GroupPlaintextBytes    = 3
    base64GroupEncodedCharacters = 4
)

func (instance *Migrator) sealedProbeLength(plaintextByteLength int, keyId string) (int, error) {
    if 0 > plaintextByteLength {
        return 0, exception.NewError("migrate cannot measure a negative plaintext width", map[string]any{"plaintextByteLength": plaintextByteLength}, nil)
    }

    /* only the remainder modulo three is sealed: each further three bytes add four characters */
    remainderLength := plaintextByteLength % base64GroupPlaintextBytes
    wholeGroupCount := (plaintextByteLength - remainderLength) / base64GroupPlaintextBytes

    probe := strings.Repeat(sealedProbeFiller, remainderLength)

    sealed, sealErr := instance.cipher.Encrypt(probe, EncryptOptions{KeyId: keyId})
    if nil != sealErr {
        return 0, exception.NewError("migrate could not measure the encrypted width", map[string]any{"keyId": keyId}, sealErr)
    }

    return len(sealed) + wholeGroupCount*base64GroupEncodedCharacters, nil
}

const skippedSampleSize = 10

type migrateStats struct {
    rows                int
    boundFromUnbound    int
    sealedFromPlaintext int
    specification TableSpecification
}

func (instance *Migrator) run(ctx context.Context, specification TableSpecification, batchSize int, transform func(string, string) (string, error)) (migrateStats, error) {
    if "" == specification.Table || "" == specification.PrimaryKey || 0 == len(specification.Columns) {
        return migrateStats{}, exception.NewError("migrate specification needs a table, primary key and at least one column", nil, nil)
    }

    migrationDialect := instance.migrationDialect()

    selectColumns := make([]string, 0, len(specification.Columns)+1)
    for _, column := range append([]string{specification.PrimaryKey}, specification.Columns...) {
        selectColumns = append(selectColumns, migrationDialect.quoteIdentifier(column))
    }

    selectClause := strings.Join(selectColumns, ", ")
    firstSelectSql := fmt.Sprintf(
        "SELECT %s FROM %s ORDER BY %s ASC LIMIT ?",
        selectClause,
        instance.relationOf(specification.Table),
        migrationDialect.quoteIdentifier(specification.PrimaryKey),
    )
    nextSelectSql := fmt.Sprintf(
        "SELECT %s FROM %s WHERE %s > ? ORDER BY %s ASC LIMIT ?",
        selectClause,
        instance.relationOf(specification.Table),
        migrationDialect.quoteIdentifier(specification.PrimaryKey),
        migrationDialect.quoteIdentifier(specification.PrimaryKey),
    )

    charsetByColumn, charsetErr := instance.columnCharsets(ctx, specification.Table)
    if nil != charsetErr {
        return migrateStats{}, instance.classifyRunError(specification, 0, "", charsetErr)
    }

    guardByColumn := make([]string, 0, len(specification.Columns))
    for _, column := range specification.Columns {
        guardByColumn = append(guardByColumn, migrationDialect.binaryComparison(column, charsetByColumn[column])+" = ?")
    }

    var cursor any
    cursorKey := ""
    hasCursor := false
    pagingKeyJudged := false
    stats := migrateStats{}
    skippedCount := 0
    skippedSample := make([]string, 0, skippedSampleSize)

    for {
        var rows *sql.Rows
        var queryErr error

        /* no keyset filter on the first page: WHERE pk > '' coerces to pk > 0 and skips keys at or below zero */
        if false == hasCursor {
            rows, queryErr = instance.queries().QueryContext(ctx, firstSelectSql, batchSize)
        } else {
            rows, queryErr = instance.queries().QueryContext(ctx, nextSelectSql, cursor, batchSize)
        }
        if nil != queryErr {
            return stats, instance.classifyRunError(specification, stats.rows, "migrate select failed", queryErr)
        }

        batch, primaryKeyTypeName, scanErr := scanMigrateRows(rows, len(specification.Columns), instance.binaryKey)
        rows.Close()
        if nil != scanErr {
            return stats, instance.classifyRunError(specification, stats.rows, "", scanErr)
        }

        if 0 == len(batch) {
            break
        }

        if false == pagingKeyJudged {
            pagingKeyJudged = true
            if keyErr := migrationDialect.judgePagingKeyType(ctx, instance.queries(), specification, primaryKeyTypeName); nil != keyErr {
                return stats, instance.classifyRunError(specification, stats.rows, "", keyErr)
            }
        }

        for _, row := range batch {
            /* a key equal to the cursor is not past it under any ordering, so the server compared the cursor as another value and the run would page forever */
            if true == hasCursor && cursorKey == row.primaryKey {
                return stats, exception.NewError(
                    "migrate paging did not advance: the server answered the row the cursor names, so it compares the cursor as another value; the run stopped",
                    map[string]any{"table": specification.Table, "primaryKey": specification.PrimaryKey, "processed": stats.rows},
                    nil,
                )
            }

            cursor = row.primaryKeyArgument
            cursorKey = row.primaryKey
            hasCursor = true

            applied, changes, updateErr := instance.applyRow(ctx, specification, guardByColumn, row, transform)
            if nil != updateErr {
                return stats, instance.classifyRunError(specification, stats.rows, "", updateErr)
            }

            if false == applied {
                skippedCount++
                if skippedSampleSize > len(skippedSample) {
                    skippedSample = append(skippedSample, row.primaryKey)
                }

                continue
            }

            stats.rows++
            stats.boundFromUnbound += changes.boundFromUnbound
            stats.sealedFromPlaintext += changes.sealedFromPlaintext
        }

        if len(batch) < batchSize {
            break
        }
    }

    /* an update that matched no row leaves the run incomplete, so the exit code does not pass it */
    if 0 < skippedCount {
        return stats, exception.NewError(
            "migrate left rows untouched because they changed under the run; re-run to pick them up",
            map[string]any{
                "table":             specification.Table,
                "skippedCount":      skippedCount,
                "skippedPrimaryKey": skippedSample,
            },
            nil,
        )
    }

    return stats, nil
}

func (instance *Migrator) classifyRunError(specification TableSpecification, processed int, message string, cause error) error {
    if true == exception.ChainIs(cause, context.Canceled) || true == exception.ChainIs(cause, context.DeadlineExceeded) {
        return exception.NewError(
            "migrate was interrupted by the caller's context; the run is incomplete and a re-run picks up the remaining rows",
            map[string]any{"table": specification.Table, "processed": processed},
            cause,
        )
    }

    if "" == message {
        return cause
    }

    return exception.NewError(message, map[string]any{"table": specification.Table}, cause)
}

func (instance *Migrator) applyRow(ctx context.Context, specification TableSpecification, guardByColumn []string, row migrateRow, transform func(string, string) (string, error)) (bool, migrateStats, error) {
    assignments := make([]string, 0, len(specification.Columns))
    setArguments := make([]any, 0, len(specification.Columns))
    valuePredicates := make([]string, 0, len(specification.Columns))
    valueArguments := make([]any, 0, len(specification.Columns))
    changes := migrateStats{}
    migrationDialect := instance.migrationDialect()

    for index, column := range specification.Columns {
        value := row.values[index]
        if false == value.Valid {
            continue
        }

        /* a seal a text column held in bytea hex form keeps that form through convert_to, so it is read as Scan reads it, never sealed again as plaintext, and written back as the seal */
        stored, _, hexErr := sealOfByteaHexText(value.String)
        if nil != hexErr {
            return false, migrateStats{}, exception.NewError("migrate transform failed", map[string]any{"table": specification.Table, "column": column, "id": row.primaryKey}, hexErr)
        }

        transformed, transformErr := transform(column, stored)
        if nil != transformErr {
            return false, migrateStats{}, exception.NewError("migrate transform failed", map[string]any{"table": specification.Table, "column": column, "id": row.primaryKey}, transformErr)
        }

        if transformed == value.String {
            continue
        }

        switch storedShape := sealShapeOf(stored); {
        case sealShapeNone == storedShape:
            changes.sealedFromPlaintext++
        case sealShapeGcmV1 == storedShape && sealShapeGcmV2 == sealShapeOf(transformed):
            changes.boundFromUnbound++
        }

        assignments = append(assignments, migrationDialect.quoteIdentifier(column)+" = ?")
        setArguments = append(setArguments, migrationDialect.valueArgument(transformed))
        valuePredicates = append(valuePredicates, guardByColumn[index])
        valueArguments = append(valueArguments, migrationDialect.valueArgument(value.String))
    }

    if 0 == len(assignments) {
        return true, changes, nil
    }

    arguments := make([]any, 0, len(setArguments)+1+len(valueArguments))
    arguments = append(arguments, setArguments...)
    arguments = append(arguments, row.primaryKeyArgument)
    arguments = append(arguments, valueArguments...)

    /* guarded on the value read, byte-exact, so a concurrent write is not reverted */
    whereClause := migrationDialect.quoteIdentifier(specification.PrimaryKey) + " = ?"
    for _, predicate := range valuePredicates {
        whereClause += " AND " + predicate
    }

    updateSql := fmt.Sprintf(
        "UPDATE %s SET %s WHERE %s",
        instance.relationOf(specification.Table),
        strings.Join(assignments, ", "),
        whereClause,
    )

    result, execErr := instance.queries().ExecContext(ctx, updateSql, arguments...)
    if nil != execErr {
        /* the server quotes the value, a plaintext under a decrypt, so the message stays out of the journal */
        if withheld, isWithheld := migrationDialect.withholdQuotedValue(execErr); true == isWithheld {
            return false, migrateStats{}, exception.NewError("migrate update failed", map[string]any{"table": specification.Table, "columns": specification.Columns, "id": row.primaryKey}, withheld)
        }

        return false, migrateStats{}, exception.NewError("migrate update failed", map[string]any{"table": specification.Table, "id": row.primaryKey}, execErr)
    }

    /* a driver that cannot report the affected count is taken as applied */
    affected, affectedErr := result.RowsAffected()
    if nil != affectedErr {
        return true, changes, nil
    }

    return 0 < affected, changes, nil
}

type migrateRow struct {
    primaryKey string
    /* MySQL compares an integer column with a string parameter as doubles, which collapse keys above 2^53 */
    primaryKeyArgument any
    values             []sql.NullString
}

func scanMigrateRows(rows *sql.Rows, columnCount int, binaryKey bool) ([]migrateRow, string, error) {
    var batch []migrateRow

    primaryKeyTypeName := ""
    if columnTypes, columnTypesErr := rows.ColumnTypes(); nil == columnTypesErr && 0 < len(columnTypes) {
        primaryKeyTypeName = columnTypes[0].DatabaseTypeName()
    }

    for rows.Next() {
        primaryKey := sql.NullString{}
        values := make([]sql.NullString, columnCount)

        targets := make([]any, 0, columnCount+1)
        targets = append(targets, &primaryKey)
        for index := range values {
            targets = append(targets, &values[index])
        }

        if scanErr := rows.Scan(targets...); nil != scanErr {
            return nil, "", exception.NewError("migrate row scan failed", nil, scanErr)
        }

        /* a NULL cursor renders as '' and the next page would skip keys at or below zero */
        if false == primaryKey.Valid {
            return nil, "", exception.NewError("migrate read a NULL primary key value; the --primary-key column cannot serve as the pagination cursor", nil, nil)
        }

        /* a binary key travels as its bytes, a text form would lose a NUL or a byte above 0x7f */
        if true == binaryKey {
            batch = append(batch, migrateRow{
                primaryKey:         "0x" + hex.EncodeToString([]byte(primaryKey.String)),
                primaryKeyArgument: []byte(primaryKey.String),
                values:             values,
            })

            continue
        }

        batch = append(batch, migrateRow{
            primaryKey:         primaryKey.String,
            primaryKeyArgument: typedPrimaryKeyArgument(primaryKey.String, primaryKeyTypeName),
            values:             values,
        })
    }

    if rowsErr := rows.Err(); nil != rowsErr {
        return nil, "", exception.NewError("migrate row iteration failed", nil, rowsErr)
    }

    return batch, primaryKeyTypeName, nil
}

func typedPrimaryKeyArgument(primaryKey string, databaseTypeName string) any {
    if false == isIntegerDatabaseType(databaseTypeName) {
        return primaryKey
    }

    if signedValue, signedErr := strconv.ParseInt(primaryKey, 10, 64); nil == signedErr {
        return signedValue
    }

    if unsignedValue, unsignedErr := strconv.ParseUint(primaryKey, 10, 64); nil == unsignedErr {
        return unsignedValue
    }

    return primaryKey
}

func isIntegerDatabaseType(databaseTypeName string) bool {
    normalized := strings.ToUpper(strings.TrimSpace(databaseTypeName))
    normalized = strings.TrimPrefix(normalized, "UNSIGNED ")
    normalized = strings.TrimSuffix(normalized, " UNSIGNED")

    switch normalized {
    case "TINYINT", "SMALLINT", "MEDIUMINT", "INT", "INTEGER", "BIGINT", "INT2", "INT4", "INT8":
        return true
    default:
        return false
    }
}

func (instance *Migrator) columnCharsets(ctx context.Context, table string) (map[string]string, error) {
    return instance.migrationDialect().columnCharsets(ctx, instance.queries(), table)
}
