package config

import (
    "sort"
    "strings"
    "testing"
    "time"

    melodycron "github.com/precision-soft/melody/integrations/cron/v4"
    outbox "github.com/precision-soft/melody/integrations/outbox/v4"
    "github.com/precision-soft/melody/v4/.example/cli"
    "github.com/precision-soft/melody/v4/bound"
)

func TestCronConfiguration_SchedulesEachCommandAtItsOwnCadenceUnderTheCatalogueAccount(t *testing.T) {
    expected := map[string]string{
        melodycron.CommandName(cli.NewCatalogReportRefreshCommand):   "0 * user=catalogue args=",
        melodycron.CommandName(cli.NewProductListCommand):            "0 */6 user=catalogue args=--limit=2",
        melodycron.CommandName(cli.NewCurrencyRefreshRatesCommand):   "*/30 * user=catalogue args=",
        melodycron.CommandName(cli.NewApplicationInformationCommand): "* * user= args=",
        outbox.RelayCommandName:                                      "* * user=catalogue args=--limit=1",
    }

    entryList := cronConfiguration("catalogue", true).Entries()
    if len(expected) != len(entryList) {
        t.Fatalf("expected %d scheduled commands, got %d", len(expected), len(entryList))
    }

    for _, entry := range entryList {
        want, known := expected[entry.CommandName]
        if false == known {
            t.Fatalf("expected no schedule for %q", entry.CommandName)
        }

        schedule := entry.Config.Schedule
        got := schedule.Minute + " " + schedule.Hour + " user=" + entry.Config.User + " args=" + strings.Join(entry.Config.Arguments, ",")
        if want != got || "" != schedule.DayOfMonth+schedule.Month+schedule.DayOfWeek {
            t.Fatalf("expected %q scheduled as %q, got %q (day %q month %q weekday %q)", entry.CommandName, want, got, schedule.DayOfMonth, schedule.Month, schedule.DayOfWeek)
        }
    }
}

func TestCronRunnerCommands_AreTheCommandsTheConfigurationSchedules(t *testing.T) {
    scheduled := []string{}
    for _, entry := range cronConfiguration("catalogue", true).Entries() {
        scheduled = append(scheduled, entry.CommandName)
    }

    handed := []string{}
    for _, command := range cronRunnerCommands(true) {
        handed = append(handed, command.Name())
    }

    sort.Strings(scheduled)
    sort.Strings(handed)

    if strings.Join(scheduled, ",") != strings.Join(handed, ",") {
        t.Fatalf("expected the runner handed exactly the scheduled commands, scheduled %v and handed %v", scheduled, handed)
    }
}

func TestCronConfiguration_SchedulesTheOutboxRelayOnlyWithTheCatalogueDatabase(t *testing.T) {
    for _, relaysOutbox := range []bool{true, false} {
        scheduled := false
        for _, entry := range cronConfiguration("catalogue", relaysOutbox).Entries() {
            if outbox.RelayCommandName == entry.CommandName {
                scheduled = true
            }
        }

        handed := false
        for _, command := range cronRunnerCommands(relaysOutbox) {
            if outbox.RelayCommandName == command.Name() {
                handed = true
            }
        }

        if relaysOutbox != scheduled || relaysOutbox != handed {
            t.Fatalf("expected the relay scheduled and handed %t, got scheduled %t and handed %t", relaysOutbox, scheduled, handed)
        }
    }
}

func TestNewCronConfiguration_SchedulesTheRelayExactlyWhereTheCatalogueIsWired(t *testing.T) {
    for _, wired := range []bool{true, false} {
        moduleInstance := moduleWithEnvironment(t, map[string]string{environmentKeyCronProductUser: "catalogue"})
        moduleInstance.catalogueWired = wired

        scheduled := false
        for _, entry := range moduleInstance.newCronConfiguration(nil).Entries() {
            if outbox.RelayCommandName == entry.CommandName {
                scheduled = true
            }

            if melodycron.CommandName(cli.NewProductListCommand) == entry.CommandName && "catalogue" != entry.Config.User {
                t.Fatalf("expected the catalogue entries under APP_CRON_PRODUCT_USER, got %q", entry.Config.User)
            }
        }

        if wired != scheduled {
            t.Fatalf("expected the relay scheduled %t with the catalogue wired %t", wired, scheduled)
        }
    }
}

func TestCronConfiguration_EvaluatesOnTheBucharestDayAndBoundsTheRatesRefresh(t *testing.T) {
    configuration := cronConfiguration("catalogue", true)
    if "Europe/Bucharest" != configuration.TimezoneName() {
        t.Fatalf("expected the schedules evaluated in Europe/Bucharest, got %q", configuration.TimezoneName())
    }

    for _, entry := range configuration.Entries() {
        expected := bound.Duration{}
        if melodycron.CommandName(cli.NewCurrencyRefreshRatesCommand) == entry.CommandName {
            expected = bound.Of(5 * time.Minute)
        }

        if expected != entry.Config.Timeout {
            t.Fatalf("expected %q bounded by %s, got %s", entry.CommandName, expected, entry.Config.Timeout)
        }
    }
}

func TestCronConfiguration_OnlyTheHeartbeatRunsOnEveryReplica(t *testing.T) {
    for _, entry := range cronConfiguration("catalogue", true).Entries() {
        heartbeat := melodycron.CommandName(cli.NewApplicationInformationCommand) == entry.CommandName
        if heartbeat != entry.Config.TickDedup.Disabled {
            t.Fatalf("expected only the heartbeat to disable the tick dedup, %q has %v", entry.CommandName, entry.Config.TickDedup.Disabled)
        }
    }
}
