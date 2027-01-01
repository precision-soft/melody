package repository

import (
    "fmt"
    "strings"
    "sync"
    "time"

    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
)

const inMemoryJournalCapacity = 200

func newInMemoryCatalogJournalRepository() CatalogJournalRepository {
    return &inMemoryCatalogJournalRepository{}
}

type inMemoryCatalogJournalRepository struct {
    mutex      sync.RWMutex
    entries    []*CatalogJournalEntry
    nextId     int64
    totalCount int
}

func (instance *inMemoryCatalogJournalRepository) Append(runtimeInstance melodycontainercontract.Runtime, entry *CatalogJournalEntry) (*CatalogJournalEntry, error) {
    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.inMemoryCatalogJournalRepository.Append"); nil != refuseErr {
        return nil, refuseErr
    }

    validationErr := validateCatalogJournalEntry(entry)
    if nil != validationErr {
        return nil, validationErr
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return instance.appendLocked(entry, kernelNow(runtimeInstance)), nil
}

func (instance *inMemoryCatalogJournalRepository) AppendBatch(runtimeInstance melodycontainercontract.Runtime, entryList []*CatalogJournalEntry) error {
    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.inMemoryCatalogJournalRepository.AppendBatch"); nil != refuseErr {
        return refuseErr
    }

    if 0 == len(entryList) {
        return nil
    }

    for _, entry := range entryList {
        validationErr := validateCatalogJournalEntry(entry)
        if nil != validationErr {
            return validationErr
        }
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    for _, entry := range entryList {
        instance.appendLocked(entry, kernelNow(runtimeInstance))
    }

    return nil
}

func (instance *inMemoryCatalogJournalRepository) appendLocked(entry *CatalogJournalEntry, now time.Time) *CatalogJournalEntry {
    instance.nextId = instance.nextId + 1

    stored := &CatalogJournalEntry{
        Id:         instance.nextId,
        RequestId:  entry.RequestId,
        Actor:      entry.Actor,
        Action:     entry.Action,
        Subject:    entry.Subject,
        SubjectId:  entry.SubjectId,
        RecordedAt: entry.RecordedAt,
    }

    if "" == strings.TrimSpace(stored.Actor) {
        stored.Actor = CatalogJournalActorSystem
    }

    if true == stored.RecordedAt.IsZero() {
        stored.RecordedAt = now
    }

    instance.entries = append(instance.entries, stored)
    instance.totalCount = instance.totalCount + 1

    /* the oldest entries are dropped rather than the newest refused, so a full journal never changes what the application does */
    if inMemoryJournalCapacity < len(instance.entries) {
        instance.entries = instance.entries[len(instance.entries)-inMemoryJournalCapacity:]
    }

    return stored
}

func validateCatalogJournalEntry(entry *CatalogJournalEntry) error {
    if nil == entry {
        return fmt.Errorf("journal entry is required")
    }

    if "" == strings.TrimSpace(entry.Action) {
        return fmt.Errorf("action is required")
    }

    if "" == strings.TrimSpace(entry.Subject) {
        return fmt.Errorf("subject is required")
    }

    return nil
}

func (instance *inMemoryCatalogJournalRepository) Latest(runtimeInstance melodycontainercontract.Runtime, limit int) ([]*CatalogJournalEntry, error) {
    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.inMemoryCatalogJournalRepository.Latest"); nil != refuseErr {
        return nil, refuseErr
    }

    if 0 >= limit {
        limit = 10
    }

    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    entries := make([]*CatalogJournalEntry, 0, limit)

    for index := len(instance.entries) - 1; 0 <= index; index = index - 1 {
        if limit <= len(entries) {
            break
        }

        entries = append(entries, instance.entries[index])
    }

    return entries, nil
}

func (instance *inMemoryCatalogJournalRepository) Count(runtimeInstance melodycontainercontract.Runtime) (int, error) {
    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.inMemoryCatalogJournalRepository.Count"); nil != refuseErr {
        return 0, refuseErr
    }

    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    return instance.totalCount, nil
}

var _ CatalogJournalRepository = (*inMemoryCatalogJournalRepository)(nil)
