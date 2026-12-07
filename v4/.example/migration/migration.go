package migration

import (
    "github.com/uptrace/bun/migrate"
)

/* Migrations is the single source of this example's schema on mysql */
var Migrations = migrate.NewMigrations()

/* SchemaTableNameList names every table this example's set owns, in the order the schema drops them */
func SchemaTableNameList() []string {
    return append([]string{}, schemaTableNameList...)
}

/* ArchiveMigrations is the single source of the reading archive's schema, on postgres, run by EnsureArchiveMigrated at first resolution and by the db:archive:* context from the operator's side */
var ArchiveMigrations = migrate.NewMigrations()

/* ArchiveTableNameList names the tables the archive set owns, the way SchemaTableNameList names the catalogue's */
func ArchiveTableNameList() []string {
    return append([]string{}, archiveTableNameList...)
}
