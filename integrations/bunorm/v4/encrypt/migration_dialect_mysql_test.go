package encrypt

import (
    "database/sql/driver"
    "testing"
)

func mySqlGoldenResponses(sealed string) []scriptedSqlResponse {
    return []scriptedSqlResponse{
        {fragment: "CHARACTER_SET_NAME", columns: []string{"COLUMN_NAME", "CHARACTER_SET_NAME"}, rows: [][]driver.Value{{"id", nil}, {"notes", "latin1"}, {"email", "utf8mb4"}}},
        {
            fragment: "information_schema.COLUMNS",
            columns:  []string{"DATA_TYPE", "CHARACTER_MAXIMUM_LENGTH", "CHARACTER_OCTET_LENGTH"},
            rows:     [][]driver.Value{{"text", int64(65535), int64(65535)}},
        },
        {fragment: "MAX(LENGTH(", columns: []string{"longest"}, rows: [][]driver.Value{{int64(5)}}},
        {fragment: " > ", columns: []string{"id", "notes", "email"}, columnTypes: []string{"BIGINT", "TEXT", "TEXT"}},
        {fragment: "ORDER BY", columns: []string{"id", "notes", "email"}, columnTypes: []string{"BIGINT", "TEXT", "TEXT"}, rows: [][]driver.Value{{int64(1), "alpha", "alpha@example.com"}, {int64(2), sealed, nil}}},
    }
}

/* MELODY_GOLDEN_RECORD=1 logs each run's statements in place of comparing them */
var mySqlGoldenStatements = map[string][]string{
    "capacity": {
        "SELECT COLUMN_NAME, IS_NULLABLE FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? [accounts]",
        "SELECT COLUMN_NAME, CHARACTER_SET_NAME FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? [accounts]",
        "SELECT MAX(LENGTH(CONVERT(`notes` USING utf8mb4))) FROM `accounts` WHERE CAST(CONVERT(`notes` USING utf8mb4) AS BINARY) NOT LIKE ? [<ENC>\u0000%]",
        "SELECT DATA_TYPE, CHARACTER_MAXIMUM_LENGTH, CHARACTER_OCTET_LENGTH FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND COLUMN_NAME = ? [accounts notes]",
        "SELECT MAX(LENGTH(`email`)) FROM `accounts` WHERE CAST(`email` AS BINARY) NOT LIKE ? [<ENC>\u0000%]",
        "SELECT DATA_TYPE, CHARACTER_MAXIMUM_LENGTH, CHARACTER_OCTET_LENGTH FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND COLUMN_NAME = ? [accounts email]",
    },
    "capacityForReencrypt": {
        "SELECT COLUMN_NAME, IS_NULLABLE FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? [accounts]",
        "SELECT COLUMN_NAME, CHARACTER_SET_NAME FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? [accounts]",
        "SELECT MAX(LENGTH(CONVERT(`notes` USING utf8mb4))) FROM `accounts` WHERE CAST(CONVERT(`notes` USING utf8mb4) AS BINARY) NOT LIKE ? [<ENC>\u0000%]",
        "SELECT MAX(LENGTH(CONVERT(`notes` USING utf8mb4)) - LENGTH(SUBSTRING_INDEX(SUBSTRING(CAST(CONVERT(`notes` USING utf8mb4) AS BINARY), ?), ':', 1))) FROM `accounts` WHERE CAST(CONVERT(`notes` USING utf8mb4) AS BINARY) LIKE ? OR CAST(CONVERT(`notes` USING utf8mb4) AS BINARY) LIKE ? [12 <ENC>\u0000gcm1\u0000% <ENC>\u0000gcm2\u0000%]",
        "SELECT DATA_TYPE, CHARACTER_MAXIMUM_LENGTH, CHARACTER_OCTET_LENGTH FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND COLUMN_NAME = ? [accounts notes]",
        "SELECT MAX(LENGTH(`email`)) FROM `accounts` WHERE CAST(`email` AS BINARY) NOT LIKE ? [<ENC>\u0000%]",
        "SELECT MAX(LENGTH(`email`) - LENGTH(SUBSTRING_INDEX(SUBSTRING(CAST(`email` AS BINARY), ?), ':', 1))) FROM `accounts` WHERE CAST(`email` AS BINARY) LIKE ? OR CAST(`email` AS BINARY) LIKE ? [12 <ENC>\u0000gcm1\u0000% <ENC>\u0000gcm2\u0000%]",
        "SELECT DATA_TYPE, CHARACTER_MAXIMUM_LENGTH, CHARACTER_OCTET_LENGTH FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND COLUMN_NAME = ? [accounts email]",
    },
    "encrypt": {
        "SELECT COLUMN_NAME, IS_NULLABLE FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? [accounts]",
        "SELECT INDEX_NAME, COLUMN_NAME, NON_UNIQUE FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? [accounts]",
        "SELECT @@SESSION.autocommit []",
        "SELECT @@SESSION.character_set_client, @@SESSION.character_set_connection []",
        "SELECT COLUMN_NAME, CHARACTER_SET_NAME FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? [accounts]",
        "SELECT MAX(LENGTH(CONVERT(`notes` USING utf8mb4))) FROM `accounts` WHERE CAST(CONVERT(`notes` USING utf8mb4) AS BINARY) NOT LIKE ? [<ENC>\u0000%]",
        "SELECT DATA_TYPE, CHARACTER_MAXIMUM_LENGTH, CHARACTER_OCTET_LENGTH FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND COLUMN_NAME = ? [accounts notes]",
        "SELECT MAX(LENGTH(`email`)) FROM `accounts` WHERE CAST(`email` AS BINARY) NOT LIKE ? [<ENC>\u0000%]",
        "SELECT DATA_TYPE, CHARACTER_MAXIMUM_LENGTH, CHARACTER_OCTET_LENGTH FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND COLUMN_NAME = ? [accounts email]",
        "SELECT COLUMN_NAME, CHARACTER_SET_NAME FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? [accounts]",
        "SELECT `id`, `notes`, `email` FROM `accounts` ORDER BY `id` ASC LIMIT ? [500]",
        "UPDATE `accounts` SET `notes` = ?, `email` = ? WHERE `id` = ? AND CAST(CONVERT(`notes` USING utf8mb4) AS BINARY) = ? AND CAST(`email` AS BINARY) = ? {string:\"<sealed>\" string:\"<sealed>\" int64:\"1\" string:\"alpha\" string:\"alpha@example.com\"}",
    },
    "encryptPaged": {
        "SELECT COLUMN_NAME, IS_NULLABLE FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? [accounts]",
        "SELECT INDEX_NAME, COLUMN_NAME, NON_UNIQUE FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? [accounts]",
        "SELECT @@SESSION.autocommit []",
        "SELECT @@SESSION.character_set_client, @@SESSION.character_set_connection []",
        "SELECT COLUMN_NAME, CHARACTER_SET_NAME FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? [accounts]",
        "SELECT MAX(LENGTH(CONVERT(`notes` USING utf8mb4))) FROM `accounts` WHERE CAST(CONVERT(`notes` USING utf8mb4) AS BINARY) NOT LIKE ? [<ENC>\u0000%]",
        "SELECT DATA_TYPE, CHARACTER_MAXIMUM_LENGTH, CHARACTER_OCTET_LENGTH FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND COLUMN_NAME = ? [accounts notes]",
        "SELECT MAX(LENGTH(`email`)) FROM `accounts` WHERE CAST(`email` AS BINARY) NOT LIKE ? [<ENC>\u0000%]",
        "SELECT DATA_TYPE, CHARACTER_MAXIMUM_LENGTH, CHARACTER_OCTET_LENGTH FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND COLUMN_NAME = ? [accounts email]",
        "SELECT COLUMN_NAME, CHARACTER_SET_NAME FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? [accounts]",
        "SELECT `id`, `notes`, `email` FROM `accounts` ORDER BY `id` ASC LIMIT ? [2]",
        "UPDATE `accounts` SET `notes` = ?, `email` = ? WHERE `id` = ? AND CAST(CONVERT(`notes` USING utf8mb4) AS BINARY) = ? AND CAST(`email` AS BINARY) = ? {string:\"<sealed>\" string:\"<sealed>\" int64:\"1\" string:\"alpha\" string:\"alpha@example.com\"}",
        "SELECT `id`, `notes`, `email` FROM `accounts` WHERE `id` > ? ORDER BY `id` ASC LIMIT ? [2 2]",
    },
    "encryptBound": {
        "SELECT COLUMN_NAME, IS_NULLABLE FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? [accounts]",
        "SELECT INDEX_NAME, COLUMN_NAME, NON_UNIQUE FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? [accounts]",
        "SELECT @@SESSION.autocommit []",
        "SELECT @@SESSION.character_set_client, @@SESSION.character_set_connection []",
        "SELECT COLUMN_NAME, CHARACTER_SET_NAME FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? [accounts]",
        "SELECT MAX(LENGTH(CONVERT(`notes` USING utf8mb4))) FROM `accounts` WHERE CAST(CONVERT(`notes` USING utf8mb4) AS BINARY) NOT LIKE ? [<ENC>\u0000%]",
        "SELECT DATA_TYPE, CHARACTER_MAXIMUM_LENGTH, CHARACTER_OCTET_LENGTH FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND COLUMN_NAME = ? [accounts notes]",
        "SELECT MAX(LENGTH(`email`)) FROM `accounts` WHERE CAST(`email` AS BINARY) NOT LIKE ? [<ENC>\u0000%]",
        "SELECT DATA_TYPE, CHARACTER_MAXIMUM_LENGTH, CHARACTER_OCTET_LENGTH FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND COLUMN_NAME = ? [accounts email]",
        "SELECT COLUMN_NAME, CHARACTER_SET_NAME FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? [accounts]",
        "SELECT `id`, `notes`, `email` FROM `accounts` ORDER BY `id` ASC LIMIT ? [500]",
        "UPDATE `accounts` SET `notes` = ?, `email` = ? WHERE `id` = ? AND CAST(CONVERT(`notes` USING utf8mb4) AS BINARY) = ? AND CAST(`email` AS BINARY) = ? {string:\"<sealed>\" string:\"<sealed>\" int64:\"1\" string:\"alpha\" string:\"alpha@example.com\"}",
        "UPDATE `accounts` SET `notes` = ? WHERE `id` = ? AND CAST(CONVERT(`notes` USING utf8mb4) AS BINARY) = ? {string:\"<sealed>\" int64:\"2\" string:\"<sealed>\"}",
    },
    "encryptDeterministic": {
        "SELECT COLUMN_NAME, IS_NULLABLE FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? [accounts]",
        "SELECT INDEX_NAME, COLUMN_NAME, NON_UNIQUE FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? [accounts]",
        "SELECT @@SESSION.autocommit []",
        "SELECT @@SESSION.character_set_client, @@SESSION.character_set_connection []",
        "SELECT COLUMN_NAME, CHARACTER_SET_NAME FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? [accounts]",
        "SELECT MAX(LENGTH(CONVERT(`notes` USING utf8mb4))) FROM `accounts` WHERE CAST(CONVERT(`notes` USING utf8mb4) AS BINARY) NOT LIKE ? [<ENC>\u0000%]",
        "SELECT DATA_TYPE, CHARACTER_MAXIMUM_LENGTH, CHARACTER_OCTET_LENGTH FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND COLUMN_NAME = ? [accounts notes]",
        "SELECT MAX(LENGTH(`email`)) FROM `accounts` WHERE CAST(`email` AS BINARY) NOT LIKE ? [<ENC>\u0000%]",
        "SELECT DATA_TYPE, CHARACTER_MAXIMUM_LENGTH, CHARACTER_OCTET_LENGTH FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND COLUMN_NAME = ? [accounts email]",
        "SELECT COLUMN_NAME, CHARACTER_SET_NAME FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? [accounts]",
        "SELECT `id`, `notes`, `email` FROM `accounts` ORDER BY `id` ASC LIMIT ? [500]",
        "UPDATE `accounts` SET `notes` = ?, `email` = ? WHERE `id` = ? AND CAST(CONVERT(`notes` USING utf8mb4) AS BINARY) = ? AND CAST(`email` AS BINARY) = ? {string:\"<sealed>\" string:\"<sealed>\" int64:\"1\" string:\"alpha\" string:\"alpha@example.com\"}",
        "UPDATE `accounts` SET `notes` = ? WHERE `id` = ? AND CAST(CONVERT(`notes` USING utf8mb4) AS BINARY) = ? {string:\"<sealed>\" int64:\"2\" string:\"<sealed>\"}",
    },
    "encryptRefusedWrite": {
        "SELECT COLUMN_NAME, IS_NULLABLE FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? [accounts]",
        "SELECT INDEX_NAME, COLUMN_NAME, NON_UNIQUE FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? [accounts]",
        "SELECT @@SESSION.autocommit []",
        "SELECT @@SESSION.character_set_client, @@SESSION.character_set_connection []",
        "SELECT COLUMN_NAME, CHARACTER_SET_NAME FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? [accounts]",
        "SELECT MAX(LENGTH(CONVERT(`notes` USING utf8mb4))) FROM `accounts` WHERE CAST(CONVERT(`notes` USING utf8mb4) AS BINARY) NOT LIKE ? [<ENC>\u0000%]",
        "SELECT DATA_TYPE, CHARACTER_MAXIMUM_LENGTH, CHARACTER_OCTET_LENGTH FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND COLUMN_NAME = ? [accounts notes]",
        "SELECT MAX(LENGTH(`email`)) FROM `accounts` WHERE CAST(`email` AS BINARY) NOT LIKE ? [<ENC>\u0000%]",
        "SELECT DATA_TYPE, CHARACTER_MAXIMUM_LENGTH, CHARACTER_OCTET_LENGTH FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND COLUMN_NAME = ? [accounts email]",
        "SELECT COLUMN_NAME, CHARACTER_SET_NAME FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? [accounts]",
        "SELECT `id`, `notes`, `email` FROM `accounts` ORDER BY `id` ASC LIMIT ? [500]",
        "UPDATE `accounts` SET `notes` = ?, `email` = ? WHERE `id` = ? AND CAST(CONVERT(`notes` USING utf8mb4) AS BINARY) = ? AND CAST(`email` AS BINARY) = ? {string:\"<sealed>\" string:\"<sealed>\" int64:\"1\" string:\"alpha\" string:\"alpha@example.com\"}",
    },
    "encryptRefusedKey": {
        "SELECT COLUMN_NAME, IS_NULLABLE FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? [accounts]",
        "SELECT INDEX_NAME, COLUMN_NAME, NON_UNIQUE FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? [accounts]",
    },
    "reencrypt": {
        "SELECT COLUMN_NAME, IS_NULLABLE FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? [accounts]",
        "SELECT INDEX_NAME, COLUMN_NAME, NON_UNIQUE FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? [accounts]",
        "SELECT @@SESSION.autocommit []",
        "SELECT COLUMN_NAME, CHARACTER_SET_NAME FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? [accounts]",
        "SELECT MAX(LENGTH(CONVERT(`notes` USING utf8mb4))) FROM `accounts` WHERE CAST(CONVERT(`notes` USING utf8mb4) AS BINARY) NOT LIKE ? [<ENC>\u0000%]",
        "SELECT MAX(LENGTH(CONVERT(`notes` USING utf8mb4)) - LENGTH(SUBSTRING_INDEX(SUBSTRING(CAST(CONVERT(`notes` USING utf8mb4) AS BINARY), ?), ':', 1))) FROM `accounts` WHERE CAST(CONVERT(`notes` USING utf8mb4) AS BINARY) LIKE ? OR CAST(CONVERT(`notes` USING utf8mb4) AS BINARY) LIKE ? [12 <ENC>\u0000gcm1\u0000% <ENC>\u0000gcm2\u0000%]",
        "SELECT DATA_TYPE, CHARACTER_MAXIMUM_LENGTH, CHARACTER_OCTET_LENGTH FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND COLUMN_NAME = ? [accounts notes]",
        "SELECT MAX(LENGTH(`email`)) FROM `accounts` WHERE CAST(`email` AS BINARY) NOT LIKE ? [<ENC>\u0000%]",
        "SELECT MAX(LENGTH(`email`) - LENGTH(SUBSTRING_INDEX(SUBSTRING(CAST(`email` AS BINARY), ?), ':', 1))) FROM `accounts` WHERE CAST(`email` AS BINARY) LIKE ? OR CAST(`email` AS BINARY) LIKE ? [12 <ENC>\u0000gcm1\u0000% <ENC>\u0000gcm2\u0000%]",
        "SELECT DATA_TYPE, CHARACTER_MAXIMUM_LENGTH, CHARACTER_OCTET_LENGTH FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND COLUMN_NAME = ? [accounts email]",
        "SELECT COLUMN_NAME, CHARACTER_SET_NAME FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? [accounts]",
        "SELECT `id`, `notes`, `email` FROM `accounts` ORDER BY `id` ASC LIMIT ? [500]",
        "UPDATE `accounts` SET `notes` = ?, `email` = ? WHERE `id` = ? AND CAST(CONVERT(`notes` USING utf8mb4) AS BINARY) = ? AND CAST(`email` AS BINARY) = ? {string:\"<sealed>\" string:\"<sealed>\" int64:\"1\" string:\"alpha\" string:\"alpha@example.com\"}",
    },
    "decrypt": {
        "SELECT COLUMN_NAME, IS_NULLABLE FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? [accounts]",
        "SELECT INDEX_NAME, COLUMN_NAME, NON_UNIQUE FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? [accounts]",
        "SELECT @@SESSION.autocommit []",
        "SELECT COLUMN_NAME, CHARACTER_SET_NAME FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? [accounts]",
        "SELECT @@SESSION.sql_mode, @@SESSION.character_set_client, @@SESSION.character_set_connection []",
        "SELECT COLUMN_NAME, CHARACTER_SET_NAME FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? [accounts]",
        "SELECT `id`, `notes`, `email` FROM `accounts` ORDER BY `id` ASC LIMIT ? [500]",
        "UPDATE `accounts` SET `notes` = ? WHERE `id` = ? AND CAST(CONVERT(`notes` USING utf8mb4) AS BINARY) = ? {string:\"beta\" int64:\"2\" string:\"<sealed>\"}",
    },
}

func TestMigrationDialect_MySqlRendersTheStatementsOfTheGoldenList(t *testing.T) {
    assertGoldenStatements(t, mySqlGoldenStatements, func(migrator *Migrator) {}, mySqlGoldenResponses)
}
