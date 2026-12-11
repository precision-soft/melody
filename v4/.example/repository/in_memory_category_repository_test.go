package repository

import (
    "sync"
    "testing"

    "github.com/precision-soft/melody/v4/.example/entity"
)

func TestInMemoryCategoryRepositoryConcurrentReadAndDelete(t *testing.T) {
    runtimeInstance := exampleTestRuntime()
    repositoryInstance := newInMemoryCategoryRepository(true)

    waitGroup := sync.WaitGroup{}
    waitGroup.Add(2)

    go func() {
        defer waitGroup.Done()

        for round := 0; round < concurrentRounds; round++ {
            categories, allErr := repositoryInstance.All(runtimeInstance)
            if nil != allErr {
                t.Errorf("all: %v", allErr)
                return
            }

            for _, category := range categories {
                if nil == category {
                    continue
                }

                _ = category.Id
            }
        }
    }()

    go func() {
        defer waitGroup.Done()

        for round := 0; round < concurrentRounds; round++ {
            createErr := repositoryInstance.Create(runtimeInstance, entity.NewCategory("cat-first", "first"))
            if nil != createErr {
                t.Errorf("create first: %v", createErr)
                return
            }

            createErr = repositoryInstance.Create(runtimeInstance, entity.NewCategory("cat-second", "second"))
            if nil != createErr {
                t.Errorf("create second: %v", createErr)
                return
            }

            _, deleteErr := repositoryInstance.DeleteById(runtimeInstance, "cat-first")
            if nil != deleteErr {
                t.Errorf("delete first: %v", deleteErr)
                return
            }

            _, deleteErr = repositoryInstance.DeleteById(runtimeInstance, "cat-second")
            if nil != deleteErr {
                t.Errorf("delete second: %v", deleteErr)
                return
            }
        }
    }()

    waitGroup.Wait()

    categories, allErr := repositoryInstance.All(runtimeInstance)
    if nil != allErr {
        t.Fatalf("all: %v", allErr)
    }

    if 4 != len(categories) {
        t.Fatalf("expected the seeded categories to survive, got %d", len(categories))
    }
}
