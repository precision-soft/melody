package repository

import (
    "sort"
    "sync"
    "time"

    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
)

func newInMemoryCatalogReadingRepository() *inMemoryCatalogReadingRepository {
    return &inMemoryCatalogReadingRepository{readingByInstant: map[time.Time]*CatalogReadingRecord{}}
}

type inMemoryCatalogReadingRepository struct {
    mutex            sync.RWMutex
    readingByInstant map[time.Time]*CatalogReadingRecord
}

func (instance *inMemoryCatalogReadingRepository) Append(runtimeInstance melodycontainercontract.Runtime, reading *CatalogReadingRecord) error {
    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.inMemoryCatalogReadingRepository.Append"); nil != refuseErr {
        return refuseErr
    }

    if validateErr := validateCatalogReading(reading); nil != validateErr {
        return validateErr
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    /* keyed in UTC, which also strips the monotonic reading a time.Time map key compares */
    instant := reading.TakenAt.UTC()
    if _, recorded := instance.readingByInstant[instant]; true == recorded {
        return ErrReadingAlreadyRecorded
    }

    instance.readingByInstant[instant] = copyOfReading(reading)

    return nil
}

func copyOfReading(reading *CatalogReadingRecord) *CatalogReadingRecord {
    copied := *reading

    return &copied
}

func (instance *inMemoryCatalogReadingRepository) Recent(runtimeInstance melodycontainercontract.Runtime, limit int) ([]*CatalogReadingRecord, error) {
    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.inMemoryCatalogReadingRepository.Recent"); nil != refuseErr {
        return nil, refuseErr
    }

    if 0 >= limit {
        return []*CatalogReadingRecord{}, nil
    }

    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    orderedList := make([]*CatalogReadingRecord, 0, len(instance.readingByInstant))
    for _, reading := range instance.readingByInstant {
        orderedList = append(orderedList, copyOfReading(reading))
    }

    sort.Slice(orderedList, func(first int, second int) bool {
        return orderedList[first].TakenAt.After(orderedList[second].TakenAt)
    })

    if limit < len(orderedList) {
        orderedList = orderedList[:limit]
    }

    return orderedList, nil
}

func (instance *inMemoryCatalogReadingRepository) Count(runtimeInstance melodycontainercontract.Runtime) (int, error) {
    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.inMemoryCatalogReadingRepository.Count"); nil != refuseErr {
        return 0, refuseErr
    }

    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    return len(instance.readingByInstant), nil
}
