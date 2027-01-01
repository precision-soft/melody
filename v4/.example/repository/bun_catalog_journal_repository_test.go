package repository

import (
    "strings"
    "testing"
    "time"
)

func TestBunCatalogJournalRepository_AppendInsertsTheEntryUnderTheSystemActorAndTheKernelsTime(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    t.Cleanup(func() { _ = database.Close() })

    instant := time.Date(2031, time.March, 4, 5, 6, 7, 0, time.UTC)

    stored, appendErr := newBunCatalogJournalRepository(database, nil).Append(frozenClockRuntime(t, instant), &CatalogJournalEntry{RequestId: "request-1", Action: CatalogJournalActionCreated, Subject: "product", SubjectId: "product-7"})
    if nil != appendErr {
        t.Fatalf("append: %v", appendErr)
    }

    if CatalogJournalActorSystem != stored.Actor || false == stored.RecordedAt.Equal(instant) || "product-7" != stored.SubjectId || CatalogJournalActionCreated != stored.Action {
        t.Fatalf("expected the entry under the system actor at the kernel's time %v, got %+v", instant, stored)
    }

    queryList := recorder.recordedQueries()
    if 1 != len(queryList) || false == strings.HasPrefix(queryList[0], "INSERT INTO ") || false == strings.Contains(queryList[0], "melody_example_v4_catalog_journal") || false == strings.Contains(queryList[0], "'product-7'") || false == strings.Contains(queryList[0], "'"+CatalogJournalActorSystem+"'") {
        t.Fatalf("expected one insert of the entry into the journal, got %v", queryList)
    }
}

func TestBunCatalogJournalRepository_AppendRefusesAnEntryWithoutItsActionBeforeTheDatabase(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    t.Cleanup(func() { _ = database.Close() })

    if _, appendErr := newBunCatalogJournalRepository(database, nil).Append(exampleTestRuntime(), &CatalogJournalEntry{Subject: "product", SubjectId: "product-7"}); nil == appendErr || false == strings.Contains(appendErr.Error(), "action is required") {
        t.Fatalf("expected the entry without its action refused, got %v", appendErr)
    }

    if queryList := recorder.recordedQueries(); 0 != len(queryList) {
        t.Fatalf("expected nothing sent to the database, got %v", queryList)
    }
}
