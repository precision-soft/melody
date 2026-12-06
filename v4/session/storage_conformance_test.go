package session_test

import (
    "context"
    "os"
    "path/filepath"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/clock"
    "github.com/precision-soft/melody/v4/session"
    sessioncontract "github.com/precision-soft/melody/v4/session/contract"
    "github.com/precision-soft/melody/v4/session/storagetest"
)

func conformanceClock() *clock.FrozenClock {
    return clock.NewFrozenClock(time.Date(2026, time.March, 1, 12, 0, 0, 0, time.UTC))
}

func conformanceHarness(t *testing.T, frozenClock *clock.FrozenClock, storage sessioncontract.Storage) storagetest.Harness {
    t.Cleanup(func() { _ = storage.CloseWithContext(context.Background()) })

    return storagetest.Harness{
        Storage: storage,
        Advance: frozenClock.Advance,
        Sweep:   func() { session.SweepLapsedEntries(storage) },
    }
}

func TestInMemoryStorage_PassesTheStorageConformanceTable(t *testing.T) {
    storagetest.Run(
        t,
        func(t *testing.T, options storagetest.FactoryOptions) storagetest.Harness {
            frozenClock := conformanceClock()

            return conformanceHarness(t, frozenClock, session.NewInMemoryStorage(session.InMemoryStorageConfig{Clock: frozenClock, MaxSessions: options.MaxSessions}))
        },
        storagetest.Config{MaxValueBytesUnsupported: true},
    )
}

func TestFileStorage_PassesTheStorageConformanceTable(t *testing.T) {
    forms := map[string]func(t *testing.T, config session.FileStorageConfig) *session.FileStorage{
        "path with the journal": func(t *testing.T, config session.FileStorageConfig) *session.FileStorage {
            storage, storageErr := session.NewFileStorage(filepath.Join(t.TempDir(), "sessions.json"), config)
            if nil != storageErr {
                t.Fatalf("unexpected storage error: %v", storageErr)
            }

            return storage
        },
        "path without the journal": func(t *testing.T, config session.FileStorageConfig) *session.FileStorage {
            config.JournalDisabled = true

            storage, storageErr := session.NewFileStorage(filepath.Join(t.TempDir(), "sessions.json"), config)
            if nil != storageErr {
                t.Fatalf("unexpected storage error: %v", storageErr)
            }

            return storage
        },
        "file": func(t *testing.T, config session.FileStorageConfig) *session.FileStorage {
            fileInstance, createErr := os.CreateTemp(t.TempDir(), "sessions_*.json")
            if nil != createErr {
                t.Fatalf("unexpected create temp error: %v", createErr)
            }
            t.Cleanup(func() { _ = fileInstance.Close() })

            storage, storageErr := session.NewFileStorageOverFile(fileInstance, config)
            if nil != storageErr {
                t.Fatalf("unexpected storage error: %v", storageErr)
            }

            return storage
        },
    }

    for name, form := range forms {
        t.Run(name, func(t *testing.T) {
            storagetest.Run(
                t,
                func(t *testing.T, options storagetest.FactoryOptions) storagetest.Harness {
                    frozenClock := conformanceClock()

                    return conformanceHarness(t, frozenClock, form(t, session.FileStorageConfig{Clock: frozenClock, MaxSessions: options.MaxSessions, MaxValueBytes: options.MaxValueBytes}))
                },
                storagetest.Config{},
            )
        })
    }
}
