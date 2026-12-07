package repository

import (
    "database/sql/driver"
    "errors"
    "fmt"
    "strings"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/migration"
    "github.com/precision-soft/melody/v4/.example/persistence"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/uptrace/bun"
)

func TestNewCurrencyRow_CarriesTheInstantInUtc(t *testing.T) {
    quotedAt := time.Date(2026, time.September, 7, 12, 0, 0, 0, time.FixedZone("EEST", 3*60*60))

    row := newCurrencyRow(entity.NewCurrency("cur-usd", "USD", "US Dollar", 1.0842, quotedAt))

    if time.UTC != row.RateAsOf.Location() {
        t.Errorf("the row carries the instant in %s, wanted UTC", row.RateAsOf.Location())
    }

    if false == row.RateAsOf.Equal(quotedAt) || 9 != row.RateAsOf.Hour() {
        t.Errorf("the row carries %s, wanted the same instant as 09:00:00Z", row.RateAsOf)
    }
}

func TestUpdateQuoteQuery_WritesOverTheRowOnlyUnderTheContract(t *testing.T) {
    repositoryInstance := &bunCurrencyRepository{database: newRenderingDatabase()}

    stamped := time.Date(2026, time.September, 8, 9, 4, 0, 0, time.UTC)
    rendered := updateQuoteQuery(repositoryInstance.database, "cur-usd", entity.NewRateQuote(1.2, stamped.Add(-4*time.Minute), stamped)).String()

    for _, wanted := range []string{
        "SET rate = 1.2, rate_as_of = '2026-09-08 09:00:00+00:00', provider_rate_as_of = '2026-09-08 09:04:00+00:00' ",
        "WHERE (id = 'cur-usd') AND ((rate_as_of <= '2026-09-08 09:00:00+00:00' OR provider_rate_as_of = '2026-09-08 09:04:00+00:00')) AND (NOT (rate = 1.2 AND provider_rate_as_of = '2026-09-08 09:04:00+00:00'))",
    } {
        if false == strings.Contains(rendered, wanted) {
            t.Errorf("the statement lacks %q:\n%s", wanted, rendered)
        }
    }
}

func TestRenameQuery_WritesTheCodeAndTheNameAlone(t *testing.T) {
    repositoryInstance := &bunCurrencyRepository{database: newRenderingDatabase()}

    rendered := renameQuery(repositoryInstance.database, newCurrencyRow(entity.NewCurrency("cur-usd", "USD", "Dollar", 1.1, time.Date(2026, time.September, 7, 9, 0, 0, 0, time.UTC)))).String()

    if "UPDATE `melody_example_v4_currency` SET `code` = 'USD', `name` = 'Dollar' WHERE (`id` = 'cur-usd')" != rendered {
        t.Fatalf("expected the rename to set the code and the name alone, got:\n%s", rendered)
    }
}

func TestAsCurrencyCodeAlreadyExists_MapsTheCodeKeysRefusalAndNothingElse(t *testing.T) {
    codeRefusal := fmt.Errorf("Error 1062 (23000): Duplicate entry 'EUR' for key 'melody_example_v4_currency.%s'", migration.CurrencyCodeIndexName)
    if translated := asCurrencyCodeAlreadyExists(fmt.Errorf("insert: %w", codeRefusal)); false == errors.Is(translated, ErrCurrencyCodeAlreadyExists) {
        t.Errorf("the code key's refusal came back as %v", translated)
    }

    primaryKeyRefusal := errors.New("Error 1062 (23000): Duplicate entry 'cur-eur' for key 'melody_example_v4_currency.PRIMARY'")
    if translated := asCurrencyCodeAlreadyExists(primaryKeyRefusal); primaryKeyRefusal != translated {
        t.Errorf("the primary key's refusal came back as %v", translated)
    }
}

var currencyAuditRowInstant = time.Date(2026, time.September, 7, 9, 0, 0, 0, time.UTC)

func currencyRowAnswering(query string) ([]string, [][]driver.Value, error) {
    if true == strings.Contains(query, "FOR UPDATE") {
        return []string{"id", "code", "name", "rate", "rate_as_of", "provider_rate_as_of"}, [][]driver.Value{{"cur-usd", "USD", "Dollar", 1.1, currencyAuditRowInstant, currencyAuditRowInstant}}, nil
    }

    return []string{}, nil, nil
}

func TestBunCurrencyRepository_EveryWriteLeavesAnAuditEntryNamingTheActor(t *testing.T) {
    laterInstant := currencyAuditRowInstant.Add(time.Hour)

    for name, testCase := range map[string]struct {
        write        func(repositoryInstance *bunCurrencyRepository, runtimeInstance melodycontainercontract.Runtime) (bool, error)
        fragmentList []string
    }{
        "rename": {
            write: func(repositoryInstance *bunCurrencyRepository, runtimeInstance melodycontainercontract.Runtime) (bool, error) {
                return repositoryInstance.Update(runtimeInstance, entity.NewCurrency("cur-usd", "USD", "US Dollar", 9, laterInstant))
            },
            fragmentList: []string{"'currency', 'cur-usd', 'UPDATE'", `"old":"Dollar","new":"US Dollar"`},
        },
        "quote": {
            write: func(repositoryInstance *bunCurrencyRepository, runtimeInstance melodycontainercontract.Runtime) (bool, error) {
                return repositoryInstance.UpdateQuote(runtimeInstance, "cur-usd", entity.NewRateQuote(1.2, laterInstant, laterInstant))
            },
            fragmentList: []string{"'currency', 'cur-usd', 'UPDATE'", `"old":1.1,"new":1.2`},
        },
        "delete": {
            write: func(repositoryInstance *bunCurrencyRepository, runtimeInstance melodycontainercontract.Runtime) (bool, error) {
                return repositoryInstance.DeleteById(runtimeInstance, "cur-usd")
            },
            fragmentList: []string{"'currency', 'cur-usd', 'DELETE'", `"old":"Dollar"`},
        },
    } {
        t.Run(name, func(t *testing.T) {
            runAloneAndJoined(
                t,
                func(recorder *queryRecorder) {
                    recorder.rowsAffected = func(query string) int64 {
                        return 1
                    }
                    recorder.queryHook = currencyRowAnswering
                },
                func(database *bun.DB, runtimeInstance melodycontainercontract.Runtime) error {
                    written, writeErr := testCase.write(newBunCurrencyRepository(persistence.NewCatalogStorage(database)), runtimeInstance)
                    if nil == writeErr && false == written {
                        return errors.New("the currency was not written")
                    }

                    return writeErr
                },
                func(t *testing.T, recorder *queryRecorder) {
                    assertAuditInsertsNameTheActor(t, recorder, 1)
                    assertAuditEntryRecords(t, recorder, testCase.fragmentList...)
                },
            )
        })
    }
}

func TestBunCurrencyRepository_AQuoteTheRowAlreadyHoldsRecordsNothing(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.rowsAffected = func(query string) int64 {
        return 0
    }
    recorder.queryHook = currencyRowAnswering

    written, quoteErr := newBunCurrencyRepository(persistence.NewCatalogStorage(database)).UpdateQuote(exampleTestRuntime(), "cur-usd", entity.NewRateQuote(1.1, currencyAuditRowInstant, currencyAuditRowInstant))
    if nil != quoteErr || true == written {
        t.Fatalf("expected a quote that changed nothing answered unwritten, got %v %v", written, quoteErr)
    }

    if 0 != recorder.countMatching(isAuditInsert) {
        t.Fatalf("expected no audit entry for an unchanged quote, got %q", recorder.recordedQueries())
    }
}

func TestBunCurrencyRepository_ASaveOfTheSameValuesLeavesNoAuditEntry(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.rowsAffected = func(query string) int64 {
        return 1
    }
    recorder.queryHook = currencyRowAnswering

    written, updateErr := newBunCurrencyRepository(persistence.NewCatalogStorage(database)).Update(exampleTestRuntime(), entity.NewCurrency("cur-usd", "USD", "Dollar", 1.1, currencyAuditRowInstant))
    if nil != updateErr || false == written {
        t.Fatalf("expected the unchanged save answered as written, got written=%v err=%v", written, updateErr)
    }

    assertAuditInsertsNameTheActor(t, recorder, 0)
}
