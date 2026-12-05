package pgsql

import (
    "testing"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/uptrace/bun"
)

func TestDatabaseSource_AFactoryAnsweringNoDatabaseIsRefusedNamingTheFieldAndTriedAgain(t *testing.T) {
    calls := 0
    source := &databaseSource{databaseFactory: func(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
        calls++
        if 1 == calls {
            return nil, nil
        }

        return newUndialedDatabase(), nil
    }}

    if _, resolveErr := source.resolve(testRuntime()); nil == resolveErr || "ModuleConfig.DatabaseFactory" != exception.LogContext(resolveErr, exception.LogContextOptions{})["field"] {
        t.Fatalf("expected the empty answer refused naming the field, got %v", resolveErr)
    }

    first, firstErr := source.resolve(testRuntime())
    second, secondErr := source.resolve(testRuntime())
    if nil != firstErr || nil != secondErr || first != second || 2 != calls {
        t.Fatalf("expected the success memoized after the refusal, got %v %v and %d calls", firstErr, secondErr, calls)
    }
}
