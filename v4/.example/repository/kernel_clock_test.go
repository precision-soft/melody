package repository

import (
    "context"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/persistence"
    melodyclock "github.com/precision-soft/melody/v4/clock"
    melodyclockcontract "github.com/precision-soft/melody/v4/clock/contract"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
)

func frozenClockRuntime(t *testing.T, instant time.Time) melodycontainercontract.Runtime {
    t.Helper()

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    melodycontainer.MustRegister(
        containerInstance,
        melodyclock.ServiceClock,
        func(resolver melodycontainercontract.Resolver) (melodyclockcontract.Clock, error) {
            return melodyclock.NewFrozenClock(instant), nil
        },
        melodycontainer.RegisterOptions{},
    )
    t.Cleanup(func() { _ = containerInstance.CloseWithContext(context.Background()) })

    return melodyruntime.NewRun(context.Background(), containerInstance.NewScope())
}

func TestRepositories_DateTheirRowsOnTheKernelClock(t *testing.T) {
    instant := time.Date(2031, time.March, 4, 5, 6, 7, 0, time.UTC)
    runtimeInstance := frozenClockRuntime(t, instant)

    productRepository, productErr := NewProductRepository(persistence.NewCatalogStorage(nil), &persistence.CatalogSchema{})
    if nil != productErr {
        t.Fatalf("product repository: %v", productErr)
    }

    product := &entity.Product{Id: "product-clock", Name: "Clocked", Description: "Dated on the kernel clock", CategoryId: "cat-1", CurrencyId: "cur-eur", Price: 1, Stock: 1}
    if createErr := productRepository.Create(runtimeInstance, product); nil != createErr {
        t.Fatalf("create: %v", createErr)
    }

    if false == product.CreatedAt.Equal(instant) || false == product.UpdatedAt.Equal(instant) {
        t.Fatalf("expected the product dated on the kernel clock %v, got %v and %v", instant, product.CreatedAt, product.UpdatedAt)
    }

    journalRepository, journalErr := NewCatalogJournalRepository(persistence.NewCatalogStorage(nil), &persistence.CatalogSchema{})
    if nil != journalErr {
        t.Fatalf("journal repository: %v", journalErr)
    }

    stored, appendErr := journalRepository.Append(runtimeInstance, &CatalogJournalEntry{Subject: "product", SubjectId: "product-clock", Action: "created"})
    if nil != appendErr {
        t.Fatalf("append: %v", appendErr)
    }

    if false == stored.RecordedAt.Equal(instant) {
        t.Fatalf("expected the journal entry dated on the kernel clock %v, got %v", instant, stored.RecordedAt)
    }
}
