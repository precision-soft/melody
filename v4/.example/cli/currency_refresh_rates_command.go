package cli

import (
    "errors"
    "fmt"
    "time"

    "github.com/precision-soft/melody/v4/.example/service"
    melodyclicontract "github.com/precision-soft/melody/v4/cli/contract"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
)

type CurrencyRefreshRatesCommand struct{}

func NewCurrencyRefreshRatesCommand() *CurrencyRefreshRatesCommand {
    return &CurrencyRefreshRatesCommand{}
}

func (instance *CurrencyRefreshRatesCommand) Name() string {
    return "example:currency:refresh-rates"
}

func (instance *CurrencyRefreshRatesCommand) Description() string {
    return "reads the exchange rates from the configured provider and writes the ones it quotes"
}

func (instance *CurrencyRefreshRatesCommand) Flags() []melodyclicontract.Flag {
    return nil
}

/* Run asks no --force, since a refresh is reproducible, and exits non-zero on an unread provider, so a schedule never reports stale rates as a working refresh. */
func (instance *CurrencyRefreshRatesCommand) Run(runtimeInstance melodycontainercontract.Runtime, commandContext *melodyclicontract.CommandContext) error {
    if refuseErr := refuseWithoutCatalogueDatabase(runtimeInstance, instance.Name(), "the rates"); nil != refuseErr {
        return refuseErr
    }

    refreshService := service.MustGetRateRefreshService(runtimeInstance.Context(), runtimeInstance.Scope())

    outcome, refreshErr := refreshService.Refresh(runtimeInstance)

    /* a partial sweep still wrote some rates, so its table is printed before the failure takes the exit code */
    if nil != refreshErr && 0 == outcome.Updated+outcome.Unchanged+outcome.Stale+outcome.Refused {
        return refreshErr
    }

    writer := commandContext.Writer

    if false == outcome.Configured {
        _, _ = fmt.Fprintln(writer, "no rate provider is configured, so no rate was read")

        return nil
    }

    /* the columns keep the order the live band reads them in */
    headers := []string{
        "AS_OF",
        "ATTEMPTS",
        "UPDATED",
        "SKIPPED",
        "UNCHANGED",
        "STALE",
        "REFUSED",
        "PROVIDER_CLOCK",
    }

    rows := [][]string{
        {
            outcome.AsOf.UTC().Format(time.RFC3339),
            fmt.Sprintf("%d", outcome.Attempts),
            fmt.Sprintf("%d", outcome.Updated),
            fmt.Sprintf("%d", outcome.Skipped),
            fmt.Sprintf("%d", outcome.Unchanged),
            fmt.Sprintf("%d", outcome.Stale),
            fmt.Sprintf("%d", outcome.Refused),
            providerClockColumn(outcome),
        },
    }

    tableErr := fprintTable(writer, headers, rows)

    /* the refresh writes through the service so the listeners drop the cached currencies in this process: on the shared cache the server rereads the new rate, and on the in-process fallback it keeps the rate it cached until it restarts */
    if true == cacheIsProcessLocal(runtimeInstance) {
        _, _ = fmt.Fprintln(writer, processLocalCacheNotice)
    }

    /* the refresh's own failure stays first; a table the writer refused is joined after it */
    return errors.Join(refreshErr, tableErr)
}

/* providerClockColumn renders the signed provider clock offset, "unmeasured" when the answer carried no date. */
func providerClockColumn(outcome service.RateRefreshOutcome) string {
    if false == outcome.ProviderClockMeasured {
        return "unmeasured"
    }

    if 0 <= outcome.ProviderClockOffset {
        return "+" + outcome.ProviderClockOffset.String()
    }

    return outcome.ProviderClockOffset.String()
}

var _ melodyclicontract.Command = (*CurrencyRefreshRatesCommand)(nil)
