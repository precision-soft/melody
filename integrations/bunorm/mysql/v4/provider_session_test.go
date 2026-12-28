package mysql

import (
    "context"
    "os"
    "strings"
    "testing"
    "time"

    driver "github.com/go-sql-driver/mysql"
    "github.com/uptrace/bun"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
)

func openLiveSession(t *testing.T, change func(driverConfig *driver.Config)) (*bun.DB, error) {
    t.Helper()

    dsn := os.Getenv("MYSQL_DSN")
    if "" == dsn {
        t.Skip("MYSQL_DSN not set; skipping the mysql session test")
    }

    parsed, parseErr := driver.ParseDSN(dsn)
    if nil != parseErr {
        t.Fatal(parseErr)
    }

    host, port, _ := strings.Cut(parsed.Addr, ":")
    provider := newTestProvider(ProviderConfig{PostBuildHook: func(_ containercontract.Runtime, driverConfig *driver.Config) error {
        change(driverConfig)

        return nil
    }})

    database, openErr := provider.Open(newLockRuntime(), newTestParameters(host, port, parsed.DBName, parsed.User, parsed.Passwd), nil)
    if nil != openErr {
        return nil, openErr
    }
    t.Cleanup(func() { _ = database.Close() })

    return database, nil
}

func TestProvider_LiveATimeComesBackAsTheInstantItWasWrittenInEveryLocation(t *testing.T) {
    newYork, loadErr := time.LoadLocation("America/New_York")
    if nil != loadErr {
        t.Fatal(loadErr)
    }

    for name, location := range map[string]*time.Location{"left out": nil, "utc": time.UTC, "local": time.Local, "New York": newYork} {
        t.Run(name, func(t *testing.T) {
            session, openErr := openLiveSession(t, func(driverConfig *driver.Config) {
                if nil != location {
                    driverConfig.Loc = location
                }
            })
            if nil != openErr {
                t.Fatal(openErr)
            }

            written := time.Date(2026, time.July, 14, 9, 30, 0, 0, time.UTC)
            var read time.Time
            if scanErr := session.NewRaw("SELECT CAST(? AS DATETIME(6))", written).Scan(context.Background(), &read); nil != scanErr {
                t.Fatal(scanErr)
            }

            if false == written.Equal(read) {
                t.Fatalf("expected %s back, got %s", written, read)
            }
        })
    }
}

func TestProvider_LiveASessionThatLosesDataIsRefused(t *testing.T) {
    for name, value := range map[string]string{"sql_mode": "'STRICT_TRANS_TABLES,NO_BACKSLASH_ESCAPES'", "autocommit": "0"} {
        t.Run(name, func(t *testing.T) {
            _, openErr := openLiveSession(t, func(driverConfig *driver.Config) {
                driverConfig.Params = map[string]string{name: value}
            })

            if nil == openErr || false == strings.Contains(strings.Join(exception.BuildCauseChain(openErr, 8), " "), name) {
                t.Fatalf("expected the session refused naming %s, got %v", name, openErr)
            }
        })
    }
}

func TestTimeLocationOf_RefusesALocationItsNameDoesNotGive(t *testing.T) {
    for name, location := range map[string]*time.Location{
        "a name of no zone":            time.FixedZone("shop", 7200),
        "a real name with other rules": time.FixedZone("Europe/Bucharest", 7200),
    } {
        if answered, locationErr := timeLocationOf(location); nil == locationErr {
            t.Fatalf("%s: expected a refusal, got %q", name, answered)
        }
    }

    if answered, locationErr := timeLocationOf(time.Local); nil != locationErr || "Local" != answered {
        t.Fatalf("expected the process's own zone admitted, got %q and %v", answered, locationErr)
    }

    if answered, locationErr := timeLocationOf(nil); nil != locationErr || "UTC" != answered {
        t.Fatalf("expected a location left out read as UTC, got %q and %v", answered, locationErr)
    }
}
