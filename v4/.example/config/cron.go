package config

import (
    "time"

    melodycron "github.com/precision-soft/melody/integrations/cron/v4"
    outbox "github.com/precision-soft/melody/integrations/outbox/v4"
    "github.com/precision-soft/melody/v4/.example/cli"
    "github.com/precision-soft/melody/v4/bound"
    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    melodykernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
)

const (
    cronTimezoneName        = "Europe/Bucharest"
    cronRatesRefreshTimeout = 5 * time.Minute
    cronOutboxRelayLimit    = "--" + outbox.RelayLimitFlagName + "=1"
)

func (instance *Module) newCronConfiguration(_ melodykernelcontract.Kernel) *melodycron.Configuration {
    return cronConfiguration(instance.parameterValue(parameterCronProductUser), instance.catalogueWired)
}

/* cronConfiguration is the schedule itself, under the account the catalogue commands run as, evaluated on the catalogue's business day in Bucharest: the hourly reading fires on the Bucharest hour whatever zone the process runs in. The outbox relay is scheduled where the outbox exists, with the catalogue's database. */
func cronConfiguration(productUser string, relaysOutbox bool) *melodycron.Configuration {
    configuration := melodycron.NewConfiguration().
        InTimezone(cronTimezoneName).
        /* the reading is what a request would otherwise take on a cold cache, so it is taken on the hour and left warm for whoever asks next */
        Schedule(melodycron.CommandName(cli.NewCatalogReportRefreshCommand), melodycron.EntryConfig{
            Schedule: &melodycron.Schedule{Minute: "0", Hour: "*"},
            User:     productUser,
        }).
        /* the entry declares its own arguments, and both halves honour them: the generator renders them into the manifest line and the in-process runner hands them to the child command */
        Schedule(melodycron.CommandName(cli.NewProductListCommand), melodycron.EntryConfig{
            Schedule:  &melodycron.Schedule{Minute: "0", Hour: "*/6"},
            User:      productUser,
            Arguments: []string{"--limit=2"},
        }).
        /* the rates move all day, so the refresh runs on the half hour: a converted price is never a day old, and a provider refusing for a few minutes is answered by the next run rather than by a retry loop. It runs unattended, so the command exits non-zero when it cannot read the provider rather than leaving the catalogue quoting stale rates in silence. */
        /* a provider that hangs cannot hold the run's goroutine and container scope into the next half hour: the in-process runner cancels the refresh after five minutes, where every other entry runs under the runner's one hour */
        Schedule(melodycron.CommandName(cli.NewCurrencyRefreshRatesCommand), melodycron.EntryConfig{
            Schedule: &melodycron.Schedule{Minute: "*/30", Hour: "*"},
            User:     productUser,
            Timeout:  bound.Of(cronRatesRefreshTimeout),
        }).
        /* the worker's heartbeat: the process information every minute, so every evaluated minute dispatches at least one run and a worker that stopped dispatching is seen within the minute. It is the in-process runner's heartbeat. The generated crontab carries it too, appending some 0.86 MB a day to a log nothing rotates, and the manifest has its own touch heartbeat, so a deployment of the manifest drops this line or rotates its log. LogDisabled would only move the output into cron's mail, since the manifest sets no MAILTO. */
        /* a per-worker heartbeat: deduplicated across replicas, one worker would beat for all and hide a stalled one */
        Schedule(melodycron.CommandName(cli.NewApplicationInformationCommand), melodycron.EntryConfig{
            Schedule:  &melodycron.Schedule{Minute: "*", Hour: "*"},
            TickDedup: melodycron.EntryTickDedupConfig{Disabled: true},
        })

    if true == relaysOutbox {
        /* one batch every minute, the welcome mails and the product notices alike, under the relay's lock, so a mail waits about a minute beside a running consumer */
        configuration.Schedule(outbox.RelayCommandName, melodycron.EntryConfig{
            Schedule:  &melodycron.Schedule{Minute: "*", Hour: "*"},
            User:      productUser,
            Arguments: []string{cronOutboxRelayLimit},
        })
    }

    return configuration
}

/* cronRunnerCommands are the commands the cron Configuration schedules by name, handed to the in-process melody:cron:run scheduler; the one Configuration drives both the generated manifest and the runner. */
func cronRunnerCommands(relaysOutbox bool) []clicontract.Command {
    commands := []clicontract.Command{
        cli.NewCatalogReportRefreshCommand(),
        cli.NewCurrencyRefreshRatesCommand(),
        cli.NewProductListCommand(),
        cli.NewApplicationInformationCommand(),
    }

    if true == relaysOutbox {
        commands = append(commands, outbox.NewRelayCommand(outbox.RelayCommandConfig{}))
    }

    return commands
}
