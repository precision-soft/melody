package cli

import (
    "bytes"
    "context"
    "database/sql"
    "errors"
    "strings"
    "testing"

    "github.com/precision-soft/melody/v4/.example/persistence"
    "github.com/precision-soft/melody/v4/.example/twofactor"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    bun "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect/mysqldialect"
)

func TestTwoFactorResetCommand_RefusesWithoutTheCatalogueDatabase(t *testing.T) {
    fixture := newCommandFixtureOver(t, nil, persistence.NewCatalogStorage(nil))
    connector := &recordingResetConnector{}
    store := twofactor.NewStore(bun.NewDB(sql.OpenDB(connector), mysqldialect.New()), twofactor.StoreConfig{})

    command := NewTwoFactorResetCommand(fixture.lazyUserService(), func(runtimeInstance melodycontainercontract.Runtime) (*twofactor.Store, error) {
        return store, nil
    }, discardedTwoFactorRemovalAudit)

    runErr := command.Run(fixture.runtime, parsedContextValues{ArgumentValues: []string{"editor"}, WriterValue: &bytes.Buffer{}}.parse())
    if nil == runErr || false == strings.Contains(runErr.Error(), "needs the catalogue database") {
        t.Fatalf("expected the refusal naming the database, got %v", runErr)
    }

    for _, statement := range connector.recorded() {
        if true == strings.HasPrefix(statement, "DELETE ") {
            t.Fatalf("a refused reset deleted an enrollment: %q", connector.recorded())
        }
    }
}

func TestTwoFactorResetCommand_DeletesTheEnrollmentOfTheNamedAccount(t *testing.T) {
    fixture := newCommandFixture(t)
    connector := &recordingResetConnector{}
    store := twofactor.NewStore(bun.NewDB(sql.OpenDB(connector), mysqldialect.New()), twofactor.StoreConfig{})

    account, known, findErr := fixture.userService.FindByUsername(exampleTestRuntime(), "editor")
    if nil != findErr || false == known {
        t.Fatalf("expected the seeded editor, got %v %v", known, findErr)
    }

    output := &bytes.Buffer{}
    command := NewTwoFactorResetCommand(fixture.lazyUserService(), func(runtimeInstance melodycontainercontract.Runtime) (*twofactor.Store, error) {
        return store, nil
    }, discardedTwoFactorRemovalAudit)

    runErr := command.Run(fixture.runtime, parsedContextValues{ArgumentValues: []string{"editor"}, WriterValue: output}.parse())
    if nil != runErr {
        t.Fatalf("expected the reset to succeed, got %v", runErr)
    }

    deleteList := make([]string, 0)
    for _, statement := range connector.recorded() {
        if true == strings.HasPrefix(statement, "DELETE ") {
            deleteList = append(deleteList, statement)
        }
    }

    if 2 != len(deleteList) || false == strings.Contains(deleteList[0], "melody_example_v4_two_factor` WHERE (user_identifier = '"+account.Id+"')") || false == strings.Contains(deleteList[1], "melody_example_v4_two_factor_pending` WHERE (user_identifier = '"+account.Id+"')") {
        t.Fatalf("expected the editor's active then pending enrollments deleted (%s), got %q", account.Id, connector.recorded())
    }

    if false == strings.Contains(output.String(), "removed the second factor") {
        t.Fatalf("expected the reset reported, got %q", output.String())
    }
}

func TestTwoFactorResetCommand_RefusesAnUnknownAccountBeforeTheStore(t *testing.T) {
    fixture := newCommandFixture(t)
    command := NewTwoFactorResetCommand(fixture.lazyUserService(), func(runtimeInstance melodycontainercontract.Runtime) (*twofactor.Store, error) {
        t.Fatal("expected the store never asked for an unknown account")

        return nil, nil
    }, discardedTwoFactorRemovalAudit)

    runErr := command.Run(fixture.runtime, parsedContextValues{ArgumentValues: []string{"nobody"}}.parse())
    if nil == runErr || false == strings.Contains(runErr.Error(), "does not exist") {
        t.Fatalf("expected an unknown account refused, got %v", runErr)
    }
}

func TestTwoFactorResetCommandReadsThroughItsContext(t *testing.T) {
    fixture := newInterruptedCommandFixture(t)
    command := NewTwoFactorResetCommand(fixture.lazyUserService(), func(runtimeInstance melodycontainercontract.Runtime) (*twofactor.Store, error) {
        t.Fatal("the interrupted reset reached the enrollment store")

        return nil, nil
    }, discardedTwoFactorRemovalAudit)

    if runErr := command.Run(fixture.runtime, parsedContextValues{ArgumentValues: []string{"editor"}}.parse()); false == errors.Is(runErr, context.Canceled) {
        t.Fatalf("expected the interrupted reset to end on its context, got %v", runErr)
    }
}

func TestTwoFactorResetCommand_ReadsTheDirectoryPastTheCache(t *testing.T) {
    fixture := newCommandFixture(t)
    connector := &recordingResetConnector{}
    store := twofactor.NewStore(bun.NewDB(sql.OpenDB(connector), mysqldialect.New()), twofactor.StoreConfig{})

    account, known, findErr := fixture.userService.FindByUsername(exampleTestRuntime(), "editor")
    if nil != findErr || false == known {
        t.Fatalf("expected the seeded editor cached, got %v %v", known, findErr)
    }

    if _, deleteErr := fixture.userRepository.DeleteById(exampleTestRuntime(), account.Id, nil); nil != deleteErr {
        t.Fatalf("delete behind the cache: %v", deleteErr)
    }

    command := NewTwoFactorResetCommand(fixture.lazyUserService(), func(runtimeInstance melodycontainercontract.Runtime) (*twofactor.Store, error) {
        return store, nil
    }, discardedTwoFactorRemovalAudit)

    runErr := command.Run(fixture.runtime, parsedContextValues{ArgumentValues: []string{"editor"}, WriterValue: &bytes.Buffer{}}.parse())
    if nil == runErr || false == strings.Contains(runErr.Error(), "does not exist") {
        t.Fatalf("expected the deleted account answered unknown, got %v", runErr)
    }
}

func discardedTwoFactorRemovalAudit(transactionRuntime melodycontainercontract.Runtime, actor string, userId string) error {
    return nil
}

func TestTwoFactorResetCommand_AuditsTheRemovalUnderTheOperatorInsideItsTransactionAndJournalsAWarning(t *testing.T) {
    fixture := newCommandFixture(t)
    connector := &recordingResetConnector{}
    store := twofactor.NewStore(bun.NewDB(sql.OpenDB(connector), mysqldialect.New()), twofactor.StoreConfig{})

    account, _, _ := fixture.userService.FindByUsername(exampleTestRuntime(), "editor")

    auditedActor, auditedUserId, statementsBeforeAudit := "", "", 0
    command := NewTwoFactorResetCommand(fixture.lazyUserService(), func(runtimeInstance melodycontainercontract.Runtime) (*twofactor.Store, error) {
        return store, nil
    }, func(transactionRuntime melodycontainercontract.Runtime, actor string, userId string) error {
        auditedActor, auditedUserId, statementsBeforeAudit = actor, userId, len(connector.recorded())

        return nil
    })

    if runErr := command.Run(fixture.runtime, parsedContextValues{ArgumentValues: []string{"editor"}, WriterValue: &bytes.Buffer{}}.parse()); nil != runErr {
        t.Fatalf("expected the reset to succeed, got %v", runErr)
    }

    if account.Id != auditedUserId || false == strings.HasPrefix(auditedActor, TwoFactorResetActorPrefix) {
        t.Fatalf("expected the removal audited for %s under an operator, got %q for %q", account.Id, auditedActor, auditedUserId)
    }

    if committed := connector.recorded()[statementsBeforeAudit:]; 0 == len(committed) || "COMMIT" != committed[len(committed)-1] {
        t.Fatalf("expected the audit written before the removal's commit, got %q after it", committed)
    }

    journal := fixture.journal.String()
    if false == strings.Contains(journal, `"level":"warning"`) || false == strings.Contains(journal, "the second factor of an account was removed from the console") || false == strings.Contains(journal, auditedActor) {
        t.Fatalf("expected a warning naming the removal and its actor, got %s", journal)
    }
}

func TestTwoFactorResetCommand_AFailedAuditRollsTheRemovalBack(t *testing.T) {
    fixture := newCommandFixture(t)
    connector := &recordingResetConnector{}
    store := twofactor.NewStore(bun.NewDB(sql.OpenDB(connector), mysqldialect.New()), twofactor.StoreConfig{})

    command := NewTwoFactorResetCommand(fixture.lazyUserService(), func(runtimeInstance melodycontainercontract.Runtime) (*twofactor.Store, error) {
        return store, nil
    }, func(transactionRuntime melodycontainercontract.Runtime, actor string, userId string) error {
        return errors.New("the audit trail refused the entry")
    })

    runErr := command.Run(fixture.runtime, parsedContextValues{ArgumentValues: []string{"editor"}, WriterValue: &bytes.Buffer{}}.parse())
    if nil == runErr || false == strings.Contains(runErr.Error(), "the audit trail refused the entry") {
        t.Fatalf("expected the refused audit to fail the reset, got %v", runErr)
    }

    recorded := connector.recorded()
    if "ROLLBACK" != recorded[len(recorded)-1] {
        t.Fatalf("expected the removal rolled back, got %q", recorded)
    }
}
