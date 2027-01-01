package repository

import (
    "github.com/precision-soft/melody/v4/.example/migration"
    "github.com/precision-soft/melody/v4/.example/persistence"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
)

func PrepareCatalog(runtimeInstance melodycontainercontract.Runtime, storage *persistence.CatalogStorage) (resultErr error) {
    defer outageMarking(storage.MarkOutage).of(&resultErr)

    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.PrepareCatalog"); nil != refuseErr {
        return refuseErr
    }

    if false == storage.IsPersistent() {
        return nil
    }

    if migrateErr := migration.EnsureMigrated(runtimeInstance.Context(), storage.Database()); nil != migrateErr {
        return migrateErr
    }

    if schemaErr := storage.EnsureAuditSchema(runtimeInstance); nil != schemaErr {
        return schemaErr
    }

    for _, seeder := range []Seeder{newCategorySeeder(storage), newCurrencySeeder(storage), newProductSeeder(storage), newUserSeeder(storage)} {
        if seedErr := seeder.SeedIfEmpty(runtimeInstance); nil != seedErr {
            return seedErr
        }
    }

    return nil
}
