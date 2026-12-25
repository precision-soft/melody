package migration

import (
    "context"

    "github.com/uptrace/bun"
)

func init() {
    ArchiveMigrations.MustRegister(upArchiveSchema, downArchiveSchema)
}

/* CatalogReadingTableName is the one spelling of the archive's table */
const CatalogReadingTableName = "melody_example_v4_catalog_reading"

/* upArchiveSchema creates the one table the archive owns, a single migration for the reason the catalogue set is one */
func upArchiveSchema(ctx context.Context, database *bun.DB) error {
    built, beginErr := beginSchemaSet(ctx, database, archiveSchemaSetRecord, archiveTableNameList)
    if nil != beginErr {
        return beginErr
    }

    if true == built {
        return nil
    }

    for _, statement := range archiveUpStatementList {
        /* the record's own table is created by beginSchemaSet, ahead of the row it holds */
        if archiveSchemaSetRecord.createTableSql == statement {
            continue
        }

        if _, execErr := database.ExecContext(ctx, statement); nil != execErr {
            return execErr
        }
    }

    return sealSchemaSet(ctx, database, archiveSchemaSetRecord)
}

func downArchiveSchema(ctx context.Context, database *bun.DB) error {
    for _, statement := range archiveDownStatementList {
        if _, execErr := database.ExecContext(ctx, statement); nil != execErr {
            return execErr
        }
    }

    return nil
}

/* the postgres spelling of the catalogue's DATETIME(6) is TIMESTAMPTZ(6), and the difference is not only notation */
const createCatalogReadingTableSql = "CREATE TABLE IF NOT EXISTS " + CatalogReadingTableName + " (" +
    "taken_at TIMESTAMPTZ(6) NOT NULL PRIMARY KEY, " +
    "headline TEXT NOT NULL, " +
    "payload TEXT NOT NULL, " +
    "product_count INTEGER NOT NULL, " +
    "journal_count INTEGER NOT NULL" +
    ")"

var archiveUpStatementList = []string{
    createCatalogReadingTableSql,
    createArchiveSchemaFingerprintTableSql,
}

/* archiveTableNameList names the tables this migration owns, in the order it drops them */
var archiveTableNameList = []string{
    ArchiveSchemaFingerprintTableName,
    CatalogReadingTableName,
}

var archiveDownStatementList = archiveDropStatementList(archiveTableNameList)

/* the catalogue's dropStatementList cannot be reused */
func archiveDropStatementList(tableNameList []string) []string {
    statementList := make([]string, 0, len(tableNameList))
    for _, table := range tableNameList {
        statementList = append(statementList, "DROP TABLE IF EXISTS "+table)
    }

    return statementList
}
