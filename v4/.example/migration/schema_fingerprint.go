package migration

import (
    "context"
    "crypto/sha256"
    "database/sql"
    "encoding/hex"
    "errors"
    "slices"
    "sort"
    "strings"

    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/uptrace/bun"
)

const (
    SchemaFingerprintTableName        = "melody_example_v4_schema_fingerprint"
    ArchiveSchemaFingerprintTableName = "melody_example_v4_archive_schema_fingerprint"
)

const createSchemaFingerprintTableSql = "CREATE TABLE IF NOT EXISTS `" + SchemaFingerprintTableName + "` (" +
    "`set_name` VARCHAR(64) NOT NULL, " +
    "`fingerprint` CHAR(64) NOT NULL, " +
    "`state` VARCHAR(16) NOT NULL, " +
    "PRIMARY KEY (`set_name`))"

const createArchiveSchemaFingerprintTableSql = "CREATE TABLE IF NOT EXISTS " + ArchiveSchemaFingerprintTableName + " (" +
    "set_name VARCHAR(64) NOT NULL PRIMARY KEY, " +
    "fingerprint CHAR(64) NOT NULL, " +
    "state VARCHAR(16) NOT NULL" +
    ")"

const (
    schemaSetBuilding = "building"
    schemaSetBuilt    = "built"
)

type schemaSetRecord struct {
    setName         string
    tableName       string
    createTableSql  string
    markBuildingSql string
    sealSql         string
    readSql         string
    fingerprint     string
}

var catalogueSchemaSetRecord = schemaSetRecord{
    setName:         catalogMigrationSetName,
    tableName:       SchemaFingerprintTableName,
    createTableSql:  createSchemaFingerprintTableSql,
    markBuildingSql: "INSERT INTO `" + SchemaFingerprintTableName + "` (`set_name`, `fingerprint`, `state`) VALUES (?, ?, '" + schemaSetBuilding + "')",
    sealSql:         "UPDATE `" + SchemaFingerprintTableName + "` SET `state` = '" + schemaSetBuilt + "' WHERE `set_name` = ?",
    readSql:         "SELECT fingerprint, state FROM " + SchemaFingerprintTableName + " WHERE set_name = ?",
    fingerprint:     catalogueSchemaFingerprint,
}

var archiveSchemaSetRecord = schemaSetRecord{
    setName:         archiveMigrationSetName,
    tableName:       ArchiveSchemaFingerprintTableName,
    createTableSql:  createArchiveSchemaFingerprintTableSql,
    markBuildingSql: "INSERT INTO " + ArchiveSchemaFingerprintTableName + " (set_name, fingerprint, state) VALUES (?, ?, '" + schemaSetBuilding + "')",
    sealSql:         "UPDATE " + ArchiveSchemaFingerprintTableName + " SET state = '" + schemaSetBuilt + "' WHERE set_name = ?",
    readSql:         "SELECT fingerprint, state FROM " + ArchiveSchemaFingerprintTableName + " WHERE set_name = ?",
    fingerprint:     archiveSchemaFingerprint,
}

var catalogueSchemaFingerprint = schemaFingerprintOf(schemaUpStatementList...)

var archiveSchemaFingerprint = schemaFingerprintOf(archiveUpStatementList...)

func schemaFingerprintOf(statementList ...string) string {
    hash := sha256.New()
    for _, statement := range statementList {
        hash.Write([]byte(statement))
        hash.Write([]byte{0})
    }

    return hex.EncodeToString(hash.Sum(nil))
}

type heldSchemaSetRecord struct {
    present     bool
    fingerprint string
    state       string
}

func readSchemaSetRecord(ctx context.Context, database *bun.DB, record schemaSetRecord) (heldSchemaSetRecord, error) {
    held := heldSchemaSetRecord{}

    scanErr := database.QueryRowContext(ctx, record.readSql, record.setName).Scan(&held.fingerprint, &held.state)
    if nil != scanErr {
        if true == errors.Is(scanErr, sql.ErrNoRows) {
            return heldSchemaSetRecord{}, nil
        }

        return heldSchemaSetRecord{}, exception.NewError(
            "migration: reading the schema fingerprint the volume holds did not complete on the "+record.setName+" set",
            exceptioncontract.Context{"set": record.setName, "table": record.tableName},
            scanErr,
        )
    }

    held.present = true

    return held, nil
}

func sealSchemaSet(ctx context.Context, database *bun.DB, record schemaSetRecord) error {
    _, execErr := database.ExecContext(ctx, record.sealSql, record.setName)

    return execErr
}

func refuseSchemaFingerprint(ctx context.Context, database *bun.DB, record schemaSetRecord) error {
    setName := record.setName
    expectedFingerprint := record.fingerprint

    held, readErr := readSchemaSetRecord(ctx, database, record)
    if nil != readErr {
        return readErr
    }

    heldFingerprint := held.fingerprint

    /* a row still building vouches for nothing: only a run that reaches its seal says every statement ran */
    if expectedFingerprint == heldFingerprint && schemaSetBuilt == held.state {
        return nil
    }

    described := "holds none"
    if true == held.present && schemaSetBuilt != held.state {
        described = "holds an unfinished build of " + shortFingerprint(heldFingerprint)
    } else if true == held.present {
        described = "holds " + shortFingerprint(heldFingerprint)
    }

    return exception.NewError(
        "migration: the "+setName+" set finds the volume built from another schema than this code (the volume "+described+", this code "+shortFingerprint(expectedFingerprint)+"); run "+schemaResetCommand,
        exceptioncontract.Context{
            "set":                 setName,
            "heldFingerprint":     heldFingerprint,
            "heldState":           held.state,
            "expectedFingerprint": expectedFingerprint,
            "remedy":              schemaResetCommand,
        },
        nil,
    )
}

func shortFingerprint(fingerprint string) string {
    if 12 >= len(fingerprint) {
        return fingerprint
    }

    return fingerprint[:12]
}

func beginSchemaSet(ctx context.Context, database *bun.DB, record schemaSetRecord, tableNameList []string) (bool, error) {
    setName := record.setName

    placeholderList := make([]string, 0, len(tableNameList))
    argumentList := make([]any, 0, len(tableNameList))
    for _, tableName := range tableNameList {
        placeholderList = append(placeholderList, "?")
        argumentList = append(argumentList, tableName)
    }

    rows, queryErr := database.QueryContext(
        ctx,
        "SELECT table_name FROM information_schema.tables WHERE table_schema = "+informationSchemaScopeOf(database)+" AND table_name IN ("+strings.Join(placeholderList, ", ")+")",
        argumentList...,
    )
    if nil != queryErr {
        return false, exception.NewError(
            "migration: reading which of its tables the volume already holds did not complete on the "+setName+" set",
            exceptioncontract.Context{"set": setName},
            queryErr,
        )
    }
    defer rows.Close()

    presentList := []string{}
    for rows.Next() {
        tableName := ""
        if scanErr := rows.Scan(&tableName); nil != scanErr {
            return false, exception.NewError(
                "migration: reading which of its tables the volume already holds did not complete on the "+setName+" set",
                exceptioncontract.Context{"set": setName},
                scanErr,
            )
        }

        presentList = append(presentList, tableName)
    }
    if rowsErr := rows.Err(); nil != rowsErr {
        return false, exception.NewError(
            "migration: reading which of its tables the volume already holds did not complete on the "+setName+" set",
            exceptioncontract.Context{"set": setName},
            rowsErr,
        )
    }

    if 0 < len(presentList) {
        held := heldSchemaSetRecord{}
        for _, presentTable := range presentList {
            if record.tableName != presentTable {
                continue
            }

            readHeld, readErr := readSchemaSetRecord(ctx, database, record)
            if nil != readErr {
                return false, readErr
            }
            held = readHeld
        }

        if true == held.present && schemaSetBuilding == held.state && record.fingerprint == held.fingerprint {
            return false, nil
        }

        if true == held.present && schemaSetBuilt == held.state && record.fingerprint == held.fingerprint && len(tableNameList) == len(presentList) {
            return true, nil
        }

        standsAloneAndEmpty := 1 == len(presentList) && record.tableName == presentList[0] && false == held.present
        if false == standsAloneAndEmpty {
            return false, adoptionRefusal(setName, tableNameList, presentList, held)
        }
    }

    if _, createErr := database.ExecContext(ctx, record.createTableSql); nil != createErr {
        return false, createErr
    }

    _, markErr := database.ExecContext(ctx, record.markBuildingSql, setName, record.fingerprint)

    return false, markErr
}

func adoptionRefusal(setName string, tableNameList []string, presentList []string, held heldSchemaSetRecord) error {
    sort.Strings(presentList)

    missingList := []string{}
    for _, tableName := range tableNameList {
        if false == slices.Contains(presentList, tableName) {
            missingList = append(missingList, tableName)
        }
    }
    sort.Strings(missingList)

    message := "migration: the " + setName + " set is not recorded on this volume but finds its tables already there (" + strings.Join(presentList, ", ") + "); it does not adopt tables it did not build — run " + schemaResetCommand
    switch {
    case true == held.present && schemaSetBuilding == held.state:
        message = "migration: the " + setName + " set finds an unfinished build of another schema on this volume (" + shortFingerprint(held.fingerprint) + ", tables " + strings.Join(presentList, ", ") + "); it does not finish a build of other statements — run " + schemaResetCommand
    case true == held.present && schemaSetBuilt == held.state && 0 < len(missingList):
        message = "migration: the " + setName + " set is recorded as built on this volume (" + shortFingerprint(held.fingerprint) + ") but is missing " + strings.Join(missingList, ", ") + "; it does not rebuild part of a schema — run " + schemaResetCommand
    }

    return exception.NewError(
        message,
        exceptioncontract.Context{
            "set":           setName,
            "presentTables": presentList,
            "missingTables": missingList,
            "heldState":     held.state,
            "remedy":        schemaResetCommand,
        },
        nil,
    )
}
