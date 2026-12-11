package migration

import (
    "context"

    "github.com/uptrace/bun"
)

func init() {
    Migrations.MustRegister(upSchema, downSchema)
}

/* CurrencyCodeIndexName is the one spelling of the currency code's unique key, read by the repository that maps its refusal onto a taken code */
const CurrencyCodeIndexName = "melody_example_v4_currency_code"

/* UserUsernameIndexName is the one spelling of the unique key on the folded username */
const UserUsernameIndexName = "melody_example_v4_user_username_normalized"

/* UserEmailIndexName is the one spelling of the unique key on the stored address, which the application writes lower-cased */
const UserEmailIndexName = "melody_example_v4_user_email"

/* ProductCurrencyForeignKeyName and ProductCategoryForeignKeyName are read by the repositories that map the database's refusal. */
const (
    ProductCurrencyForeignKeyName = "melody_example_v4_product_currency"
    ProductCategoryForeignKeyName = "melody_example_v4_product_category"
)

/* IdentifierSequenceTableName holds, per entity, the highest identifier suffix ever minted, so a deleted entity's identifier is never handed to the next one */
const IdentifierSequenceTableName = "melody_example_v4_identifier_sequence"


/* upSchema creates the tables this example owns, every constraint declared with its table, in one step */
func upSchema(ctx context.Context, database *bun.DB) error {
    built, beginErr := beginSchemaSet(ctx, database, catalogueSchemaSetRecord, schemaTableNameList)
    if nil != beginErr {
        return beginErr
    }

    if true == built {
        return nil
    }

    for _, statement := range schemaUpStatementList {
        /* the record's own table is created by beginSchemaSet, ahead of the row it holds */
        if catalogueSchemaSetRecord.createTableSql == statement {
            continue
        }

        if _, execErr := database.ExecContext(ctx, statement); nil != execErr {
            return execErr
        }
    }

    return sealSchemaSet(ctx, database, catalogueSchemaSetRecord)
}

/* downSchema reverses upSchema: the tables go in the reverse order of their creation, so a table is dropped before the one it references. */
func downSchema(ctx context.Context, database *bun.DB) error {
    for _, statement := range schemaDownStatementList {
        if _, execErr := database.ExecContext(ctx, statement); nil != execErr {
            return execErr
        }
    }

    return nil
}

/* every column that holds an entity identifier is compared under utf8mb4_bin, because the identity of an id is exact everywhere else in this application */
const createCategoryTableSql = "CREATE TABLE IF NOT EXISTS `melody_example_v4_category` (" +
    "`id` VARCHAR(255) COLLATE utf8mb4_bin NOT NULL, " +
    "`name` VARCHAR(255) NOT NULL, " +
    "PRIMARY KEY (`id`))"

/* the rate is a DOUBLE beside the code, and the reading's two instants are DATETIME(6) for the reason the product timestamps are */
const createCurrencyTableSql = "CREATE TABLE IF NOT EXISTS `melody_example_v4_currency` (" +
    "`id` VARCHAR(255) COLLATE utf8mb4_bin NOT NULL, " +
    "`code` VARCHAR(255) COLLATE utf8mb4_bin NOT NULL, " +
    "`name` VARCHAR(255) NOT NULL, " +
    "`rate` DOUBLE NOT NULL, " +
    "`rate_as_of` DATETIME(6) NOT NULL, " +
    "`provider_rate_as_of` DATETIME(6) NOT NULL, " +
    "PRIMARY KEY (`id`), " +
    "UNIQUE KEY `" + CurrencyCodeIndexName + "` (`code`))"

/* ProductTableName is the product table, whose rows name the pictures in the object store */
const ProductTableName = "melody_example_v4_product"

/* ProductPictureKeyColumnWidth is the width of the product's picture_key column, which every picture key must fit */
const ProductPictureKeyColumnWidth = "255"

/* the two instants are DATETIME(6) because the model declares them so */
const createProductTableSql = "CREATE TABLE IF NOT EXISTS `melody_example_v4_product` (" +
    "`id` VARCHAR(255) COLLATE utf8mb4_bin NOT NULL, " +
    "`name` VARCHAR(255) NOT NULL, " +
    "`description` VARCHAR(255) NOT NULL, " +
    "`category_id` VARCHAR(255) COLLATE utf8mb4_bin NOT NULL, " +
    "`price` DOUBLE NOT NULL, " +
    "`currency_id` VARCHAR(255) COLLATE utf8mb4_bin NOT NULL, " +
    "`stock` BIGINT NOT NULL, " +
    "`version` BIGINT NOT NULL, " +
    "`picture_key` VARCHAR(" + ProductPictureKeyColumnWidth + ") COLLATE utf8mb4_bin NULL, " +
    "`created_at` DATETIME(6) NOT NULL, " +
    "`updated_at` DATETIME(6) NOT NULL, " +
    "PRIMARY KEY (`id`), " +
    "CONSTRAINT `" + ProductCurrencyForeignKeyName + "` FOREIGN KEY (`currency_id`) REFERENCES `melody_example_v4_currency` (`id`) ON DELETE RESTRICT, " +
    "CONSTRAINT `" + ProductCategoryForeignKeyName + "` FOREIGN KEY (`category_id`) REFERENCES `melody_example_v4_category` (`id`) ON DELETE RESTRICT)"

/* the password column holds a bcrypt digest, never a password */
const createUserTableSql = "CREATE TABLE IF NOT EXISTS `melody_example_v4_user` (" +
    "`id` VARCHAR(255) COLLATE utf8mb4_bin NOT NULL, " +
    "`username` VARCHAR(255) NOT NULL, " +
    "`username_normalized` VARCHAR(255) COLLATE utf8mb4_bin NOT NULL, " +
    "`email` VARCHAR(254) COLLATE utf8mb4_bin NOT NULL, " +
    "`password` VARCHAR(255) NOT NULL, " +
    "`roles` VARCHAR(255) NOT NULL, " +
    "PRIMARY KEY (`id`), " +
    "UNIQUE KEY `" + UserUsernameIndexName + "` (`username_normalized`), " +
    "UNIQUE KEY `" + UserEmailIndexName + "` (`email`))"

const createIdentifierSequenceTableSql = "CREATE TABLE IF NOT EXISTS `" + IdentifierSequenceTableName + "` (" +
    "`entity` VARCHAR(64) NOT NULL, " +
    "`highest_suffix` BIGINT NOT NULL, " +
    "PRIMARY KEY (`entity`))"

/* the journal lives on mysql beside the catalogue on this major, so the identity column is written in the mysql spelling */
const createCatalogJournalTableSql = "CREATE TABLE IF NOT EXISTS `melody_example_v4_catalog_journal` (" +
    "`id` BIGINT NOT NULL AUTO_INCREMENT, " +
    "`request_id` VARCHAR(255) NOT NULL, " +
    "`actor` VARCHAR(255) NOT NULL, " +
    "`action` VARCHAR(255) NOT NULL, " +
    "`subject` VARCHAR(255) NOT NULL, " +
    "`subject_id` VARCHAR(255) NOT NULL, " +
    "`recorded_at` DATETIME(6) NOT NULL, " +
    "PRIMARY KEY (`id`))"

/* the two secret columns are VARBINARY because bunorm's EncryptedStringFor writes a sealed byte string, not text, and the widths hold the sealed spelling */
const createTwoFactorTableSql = "CREATE TABLE IF NOT EXISTS `melody_example_v4_two_factor` (" +
    "`user_identifier` VARCHAR(255) COLLATE utf8mb4_bin NOT NULL, " +
    "`secret` VARBINARY(512) NOT NULL, " +
    "`recovery_codes` VARBINARY(2048) NOT NULL, " +
    "`created_at` DATETIME NOT NULL, " +
    "PRIMARY KEY (`user_identifier`), " +
    "CONSTRAINT `melody_example_v4_two_factor_user` FOREIGN KEY (`user_identifier`) REFERENCES `melody_example_v4_user` (`id`) ON DELETE CASCADE)"

/* a pending enrollment waits beside the active one until its owner confirms a code read off the authenticator */
const createTwoFactorPendingTableSql = "CREATE TABLE IF NOT EXISTS `melody_example_v4_two_factor_pending` (" +
    "`user_identifier` VARCHAR(255) COLLATE utf8mb4_bin NOT NULL, " +
    "`secret` VARBINARY(512) NOT NULL, " +
    "`recovery_codes` VARBINARY(2048) NOT NULL, " +
    "`replaces_factor` TINYINT(1) NOT NULL, " +
    "`created_at` DATETIME NOT NULL, " +
    "PRIMARY KEY (`user_identifier`), " +
    "CONSTRAINT `melody_example_v4_two_factor_pending_user` FOREIGN KEY (`user_identifier`) REFERENCES `melody_example_v4_user` (`id`) ON DELETE CASCADE)"

/* WelcomeEmailDeliveryTableName records each welcome message sent, by the message id the outbox stamped; it names no account by key, so the record outlives the account it was sent to */
const WelcomeEmailDeliveryTableName = "melody_example_v4_welcome_email_delivery"

/* a consumer's transaction holds the row it inserts until its send has ended, so a second consumer of the same id waits on the key and reads it sent, or takes it after a rollback */
const createWelcomeEmailDeliveryTableSql = "CREATE TABLE IF NOT EXISTS `" + WelcomeEmailDeliveryTableName + "` (" +
    "`message_id` VARCHAR(255) COLLATE utf8mb4_bin NOT NULL, " +
    "`user_id` VARCHAR(255) COLLATE utf8mb4_bin NOT NULL, " +
    "`sent_at` DATETIME(6) NOT NULL, " +
    "PRIMARY KEY (`message_id`))"

var schemaUpStatementList = []string{
    createCategoryTableSql,
    createCurrencyTableSql,
    createProductTableSql,
    createUserTableSql,
    createIdentifierSequenceTableSql,
    createCatalogJournalTableSql,
    createTwoFactorTableSql,
    createTwoFactorPendingTableSql,
    createWelcomeEmailDeliveryTableSql,
    createSchemaFingerprintTableSql,
}

/* schemaTableNameList names the tables this migration owns, in the order it drops them — the reverse of the order it creates them in */
var schemaTableNameList = []string{
    SchemaFingerprintTableName,
    WelcomeEmailDeliveryTableName,
    "melody_example_v4_two_factor_pending",
    "melody_example_v4_two_factor",
    "melody_example_v4_catalog_journal",
    IdentifierSequenceTableName,
    "melody_example_v4_user",
    ProductTableName,
    "melody_example_v4_currency",
    "melody_example_v4_category",
}

var schemaDownStatementList = dropStatementList(schemaTableNameList)

func dropStatementList(tableNameList []string) []string {
    statementList := make([]string, 0, len(tableNameList))
    for _, table := range tableNameList {
        statementList = append(statementList, "DROP TABLE IF EXISTS `"+table+"`")
    }

    return statementList
}
