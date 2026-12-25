package service

import (
    "context"
    "errors"
    "sort"
    "strconv"
    "strings"
    "time"

    "github.com/precision-soft/melody/v4/.example/entity"
    melodyclockcontract "github.com/precision-soft/melody/v4/clock/contract"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/httpclient"
)

const (
    ServiceRatesHttpClient        = "service.example.rates_http_client"
    ServiceReportExportHttpClient = "service.example.report_export_http_client"
)

const (
    ServiceRateRefreshService = "service.example.rate_refresh_service"
)

/* relative: by RFC 3986 a leading slash would replace the base url's path */
const ratesLatestTarget = "latest"

const (
    rateRefreshAttemptCount = 3
    rateRefreshRetryBackoff = 200 * time.Millisecond
)

const rateDocumentClockSkew = 5 * time.Minute

//melody:service ServiceRateRefreshService
func NewRateRefreshService(
    currencyService *CurrencyService,
    clockInstance melodyclockcontract.Clock,
    ratesBaseUrl string,
    ratesBaseCurrency string,
) *RateRefreshService {
    return &RateRefreshService{
        currencyService:   currencyService,
        clock:             clockInstance,
        ratesBaseUrl:      ratesBaseUrl,
        ratesBaseCurrency: foldCurrencyCode(ratesBaseCurrency),
    }
}

type RateRefreshService struct {
    currencyService   *CurrencyService
    clock             melodyclockcontract.Clock
    ratesBaseUrl      string
    ratesBaseCurrency string
}

type RateRefreshOutcome struct {
    Configured            bool
    Attempts              int
    Updated               int
    Unchanged             int
    Stale                 int
    Skipped               int
    Refused               int
    AsOf                  time.Time
    ProviderClockMeasured bool
    ProviderClockOffset   time.Duration
}

type rateDocument struct {
    Base  string             `json:"base"`
    AsOf  time.Time          `json:"asOf"`
    Rates map[string]float64 `json:"rates"`
}

func (instance *RateRefreshService) Refresh(runtimeInstance melodycontainercontract.Runtime) (RateRefreshOutcome, error) {
    if "" == instance.ratesBaseUrl {
        return RateRefreshOutcome{Configured: false}, nil
    }

    client, resolveErr := melodyruntime.FromRuntime[*httpclient.HttpClient](
        runtimeInstance,
        ServiceRatesHttpClient,
    )
    if nil != resolveErr {
        return RateRefreshOutcome{Configured: true}, resolveErr
    }

    reading, attempts, readErr := readRateDocument(httpclient.For(runtimeInstance, client), instance.clock)
    if nil != readErr {
        return RateRefreshOutcome{Configured: true, Attempts: attempts}, readErr
    }

    document := reading.document
    outcome := RateRefreshOutcome{
        Configured:            true,
        Attempts:              attempts,
        AsOf:                  document.AsOf,
        ProviderClockMeasured: reading.providerClock.Measured,
        ProviderClockOffset:   reading.providerClock.Offset,
    }

    quoteList, documentErr := instance.usableQuoteListOf(document, reading.providerClock)
    if nil != documentErr {
        return outcome, documentErr
    }

    quoteAsOf := reading.providerClock.onThisClock(document.AsOf)

    currencies, listErr := instance.currencyService.List(runtimeInstance)
    if nil != listErr {
        return outcome, listErr
    }

    var refusedCurrencyList []string
    var firstRefusal error

    for _, currency := range currencies {
        if nil == currency {
            continue
        }

        rate, quoted := quoteList[foldCurrencyCode(currency.Code)]
        if false == quoted {
            outcome.Skipped++

            continue
        }

        _, updateOutcome, updateErr := instance.currencyService.UpdateRate(runtimeInstance, currency.Id, entity.NewRateQuote(rate, quoteAsOf, document.AsOf))
        if nil != updateErr {
            if false == errors.Is(updateErr, ErrUnusableRate) {
                message := "the rate refresh stopped at " + currency.Code + ": the quote could not be written"
                switch updateOutcome {
                case RateUpdateUnchanged:
                    outcome.Unchanged++
                    message = "the rate refresh stopped at " + currency.Code + ": the cache entries of an unchanged quote could not be dropped"
                }

                return outcome, exception.NewError(
                    message,
                    exceptioncontract.Context{"currencyCode": currency.Code, "outcome": rateUpdateOutcomeName(updateOutcome)},
                    updateErr,
                )
            }

            outcome.Refused++
            refusedCurrencyList = append(refusedCurrencyList, currency.Code)
            if nil == firstRefusal {
                firstRefusal = updateErr
            }

            continue
        }

        switch updateOutcome {
        case RateUpdateWritten:
            outcome.Updated++
        case RateUpdateUnchanged:
            outcome.Unchanged++
        case RateUpdateStale:
            outcome.Stale++
        default:
            outcome.Skipped++
        }
    }

    if 0 < outcome.Refused {
        return outcome, exception.NewError(
            "the rate provider quoted currencies the catalogue refused ("+strings.Join(refusedCurrencyList, ", ")+": "+firstRefusal.Error()+"); every other quote was written",
            exceptioncontract.Context{
                "refusedCurrencyList": refusedCurrencyList,
                "updated":             outcome.Updated,
            },
            firstRefusal,
        )
    }

    return outcome, nil
}

func (instance *RateRefreshService) usableQuoteListOf(document rateDocument, providerClock providerClockReading) (map[string]float64, error) {
    if "" == instance.ratesBaseCurrency {
        return nil, exception.NewError(
            "the catalogue's base currency is not configured (RATES_BASE_CURRENCY is empty), so no rate document can be judged against it",
            nil,
            nil,
        )
    }

    documentBase := foldCurrencyCode(document.Base)
    if "" == documentBase {
        return nil, exception.NewError(
            "the rate document names no base it is quoted against (the catalogue's is "+instance.ratesBaseCurrency+")",
            exceptioncontract.Context{"catalogueBase": instance.ratesBaseCurrency},
            nil,
        )
    }

    if documentBase != instance.ratesBaseCurrency {
        return nil, exception.NewError(
            "the rate document is quoted against another base than the catalogue's (document "+consoleSpellingOf(document.Base)+", catalogue "+instance.ratesBaseCurrency+")",
            exceptioncontract.Context{
                "documentBase":  document.Base,
                "catalogueBase": instance.ratesBaseCurrency,
            },
            nil,
        )
    }

    if true == document.AsOf.IsZero() {
        return nil, exception.NewError("the rate document carries no instant the reading was taken at", nil, nil)
    }

    if true == providerClock.exceeds(rateDocumentClockSkew) {
        return nil, exception.NewError(
            "the rate provider's clock is "+providerClock.Offset.String()+" off this one, beyond the "+rateDocumentClockSkew.String()+" skew a reading is admitted under; the answer may be a replay of an old one",
            exceptioncontract.Context{
                "offset":      providerClock.Offset.String(),
                "uncertainty": providerClock.Uncertainty.String(),
                "skew":        rateDocumentClockSkew.String(),
                "date":        providerClock.Date,
                "age":         providerClock.Age,
            },
            nil,
        )
    }

    latestAcceptable := instance.clock.Now().Add(rateDocumentClockSkew)
    if true == providerClock.Measured {
        latestAcceptable = providerClock.AnsweredAt
    }

    if true == document.AsOf.After(latestAcceptable) {
        return nil, exception.NewError(
            "the rate document is stamped in the future",
            exceptioncontract.Context{
                "asOf":             document.AsOf,
                "latestAcceptable": latestAcceptable,
            },
            nil,
        )
    }

    quoteList := make(map[string]float64, len(document.Rates))
    spellingListByFolded := make(map[string][]string, len(document.Rates))
    for code, rate := range document.Rates {
        folded := foldCurrencyCode(code)
        spellingListByFolded[folded] = append(spellingListByFolded[folded], code)
        quoteList[folded] = rate
    }

    var collidingCodeList []string
    for folded, spellingList := range spellingListByFolded {
        if 1 < len(spellingList) {
            sort.Strings(spellingList)
            collidingCodeList = append(collidingCodeList, folded)
        }
    }

    if 0 < len(collidingCodeList) {
        sort.Strings(collidingCodeList)

        firstCode := collidingCodeList[0]
        spellingList := spellingListByFolded[firstCode]

        renderedSpellingList := make([]string, 0, len(spellingList))
        for _, spelling := range spellingList {
            renderedSpellingList = append(renderedSpellingList, consoleSpellingOf(spelling))
        }

        return nil, exception.NewError(
            "the rate document quotes one currency under "+strconv.Itoa(len(spellingList))+" spellings ("+strings.Join(renderedSpellingList, ", ")+")",
            exceptioncontract.Context{
                "code":              firstCode,
                "spellingList":      spellingList,
                "collidingCodeList": collidingCodeList,
            },
            nil,
        )
    }

    return quoteList, nil
}

type rateReading struct {
    document      rateDocument
    providerClock providerClockReading
}

func readRateDocument(rates httpclient.Bound, clockInstance melodyclockcontract.Clock) (rateReading, int, error) {
    ctx := rates.Runtime().Context()
    var lastErr error

    for attempt := 1; attempt <= rateRefreshAttemptCount; attempt++ {
        if 1 < attempt {
            if waitErr := waitForRetry(ctx, clockInstance); nil != waitErr {
                return rateReading{}, attempt - 1, exception.NewError(
                    "the rate reading was stopped by the cancellation of its run",
                    exceptioncontract.Context{
                        "attempts": attempt - 1,
                    },
                    waitErr,
                )
            }
        }

        sentAt := clockInstance.Now()
        response, requestErr := rates.Get(ratesLatestTarget, httpclient.RequestOptions{})
        receivedAt := clockInstance.Now()
        if nil != requestErr && nil != ctx.Err() {
            return rateReading{}, attempt, exception.NewError(
                "the rate reading was stopped by the cancellation of its run",
                exceptioncontract.Context{
                    "attempts": attempt,
                },
                requestErr,
            )
        }
        if nil != requestErr {
            lastErr = requestErr

            continue
        }

        if true == response.IsServerError() {
            lastErr = exception.NewError(
                "the rate provider refused the reading",
                exceptioncontract.Context{
                    "status":  response.StatusCode(),
                    "attempt": attempt,
                },
                nil,
            )

            continue
        }

        if false == response.IsSuccess() {
            return rateReading{}, attempt, exception.NewError(
                "the rate provider answered a status the reading cannot be taken from",
                exceptioncontract.Context{
                    "status":  response.StatusCode(),
                    "attempt": attempt,
                },
                nil,
            )
        }

        var document rateDocument
        if decodeErr := response.Json(&document); nil != decodeErr {
            return rateReading{}, attempt, exception.NewError(
                "the rate provider answered a body that is not a rate document",
                exceptioncontract.Context{
                    "status": response.StatusCode(),
                },
                decodeErr,
            )
        }

        return rateReading{
            document:      document,
            providerClock: readProviderClock(response.Headers(), sentAt, receivedAt),
        }, attempt, nil
    }

    return rateReading{}, rateRefreshAttemptCount, exception.NewError(
        "the rate provider could not be read",
        exceptioncontract.Context{
            "attempts": rateRefreshAttemptCount,
        },
        lastErr,
    )
}

/* a timer rather than time.After, so a cancelled wait releases it at once */
func waitForRetry(ctx context.Context, clockInstance melodyclockcontract.Clock) error {
    timer := clockInstance.NewTimer(rateRefreshRetryBackoff)
    defer timer.Stop()

    select {
    case <-ctx.Done():
        return ctx.Err()
    case <-timer.Channel():
        return nil
    }
}

func MustGetRateRefreshService(ctx context.Context, resolver melodycontainercontract.Resolver) *RateRefreshService {
    return melodycontainer.MustFromResolver[*RateRefreshService](
        ctx,
        resolver,
        ServiceRateRefreshService,
    )
}

func consoleSpellingOf(text string) string {
    const consoleSpellingLimit = 16

    spelling := text
    if consoleSpellingLimit < len(spelling) {
        spelling = spelling[:consoleSpellingLimit] + "…"
    }

    return strconv.Quote(spelling)
}
