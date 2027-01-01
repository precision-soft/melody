package audit

import (
    "time"

    "github.com/uptrace/bun"
)

const DefaultTable = "melody_audit"

const (
    OperationInsert = "INSERT"
    OperationUpdate = "UPDATE"
    OperationDelete = "DELETE"
)

type Entry struct {
    bun.BaseModel `bun:"table:melody_audit,alias:melody_audit"`

    Id            int64     `bun:"id,pk,autoincrement"`
    TransactionId int64     `bun:"transaction_id,nullzero"`
    Entity        string    `bun:"entity,notnull"`
    EntityId      string    `bun:"entity_id"`
    Operation     string    `bun:"operation,notnull"`
    Changes       string    `bun:"changes,type:text"`
    Actor         string    `bun:"actor"`
    CreatedAt     time.Time `bun:"created_at,notnull"`

    journalChanges string
}

/* mysqlEntrySchema is the table EnsureSchema creates for Entry on MySQL, Changes a LONGTEXT, since a TEXT holds 65,535 bytes and a change-set of a large column outgrows it: strict mode refuses the insert and the audited write with it, another mode cuts the json */
type mysqlEntrySchema struct {
    bun.BaseModel `bun:"table:melody_audit,alias:melody_audit"`

    Id            int64     `bun:"id,pk,autoincrement"`
    TransactionId int64     `bun:"transaction_id,nullzero"`
    Entity        string    `bun:"entity,notnull"`
    EntityId      string    `bun:"entity_id"`
    Operation     string    `bun:"operation,notnull"`
    Changes       string    `bun:"changes,type:longtext"`
    Actor         string    `bun:"actor"`
    CreatedAt     time.Time `bun:"created_at,notnull"`
}

/* deadLetterChanges answers the change-set a dead-letter record carries: the masked one the recorder kept beside an unmasked trail, since the door unmasks the trail and never the journal, else the stored one */
func (instance Entry) deadLetterChanges() string {
    if "" != instance.journalChanges {
        return instance.journalChanges
    }

    return instance.Changes
}
