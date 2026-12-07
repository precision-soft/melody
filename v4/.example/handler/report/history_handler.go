package report

import (
    "errors"
    nethttp "net/http"
    "strconv"
    "time"

    "github.com/precision-soft/melody/v4/.example/presenter"
    "github.com/precision-soft/melody/v4/.example/reporting"
    melodybag "github.com/precision-soft/melody/v4/bag"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
)

/* errInvalidLimit is the one refusal of every limit this door cannot serve: not a number, zero or negative. */
var errInvalidLimit = errors.New("limit must be a positive whole number")

const (
    historyLimitParameter = "limit"


    /* historyMaximumLimit is the door's own cap: the archive grows for the life of a volume, and a limit without a ceiling would let any signed-in caller choose how much of it this process loads at once. */
    historyMaximumLimit = 100
)

/* ApiHistoryHandler answers the archive of catalogue readings, newest first, and beside it the current reading: the one the schedule left in the cache, or one taken now on a cold cache and left there. It never writes the archive, so a caller cannot fill the archive by asking to see it. */
func ApiHistoryHandler() melodyhttpcontract.Handler {
    return func(runtimeInstance melodycontainercontract.Runtime, writer nethttp.ResponseWriter, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
        reportService, resolveErr := melodyruntime.FromRuntimeByType[*reporting.CatalogReportService](runtimeInstance)
        if nil != resolveErr {
            return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusInternalServerError, "the reading archive is unavailable", resolveErr), nil
        }

        limit, limitErr := historyLimitOf(request, reportService.PageSize())
        if nil != limitErr {
            return presenter.ApiError(runtimeInstance, request, nethttp.StatusBadRequest, limitErr.Error()), nil
        }

        /* a failure of the archive is rendered through the presenter, the envelope every sibling read door answers a repository failure in */
        readingList, readErr := reportService.RecentReadings(runtimeInstance, limit)
        if nil != readErr {
            return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusInternalServerError, "the reading archive is unavailable", readErr), nil
        }

        current, currentErr := reportService.Reading(runtimeInstance)
        if nil != currentErr {
            return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusInternalServerError, "the current reading is unavailable", currentErr), nil
        }

        readings := make([]ReadingResponse, 0, len(readingList))
        for _, reading := range readingList {
            readings = append(readings, ReadingResponse{
                TakenAt:      reading.TakenAt.UTC().Format(time.RFC3339),
                Headline:     reading.Headline,
                Payload:      reading.Payload,
                ProductCount: reading.ProductCount,
                JournalCount: reading.JournalCount,
            })
        }

        return presenter.ApiSuccess(runtimeInstance, request, nethttp.StatusOK, HistoryResponse{
            Current: CurrentReadingResponse{
                TakenAt:   current.RecordedAt.UTC().Format(time.RFC3339),
                Headline:  current.Headline,
                Payload:   current.Payload,
                FromCache: current.FromCache,
            },
            Readings: readings,
            Limit:    limit,
        }), nil
    }
}

type HistoryResponse struct {
    Current  CurrentReadingResponse `json:"current"`
    Readings []ReadingResponse      `json:"readings"`
    Limit    int                    `json:"limit"`
}

type CurrentReadingResponse struct {
    TakenAt   string `json:"taken_at"`
    Headline  string `json:"headline"`
    Payload   string `json:"payload"`
    FromCache bool   `json:"from_cache"`
}

type ReadingResponse struct {
    TakenAt      string `json:"taken_at"`
    Headline     string `json:"headline"`
    Payload      string `json:"payload"`
    ProductCount int    `json:"product_count"`
    JournalCount int    `json:"journal_count"`
}

/* historyLimitOf reads the caller's limit, capped by the report's page size and the door's own cap, and answers that cap when they gave none. It reads the first value with StringAt, so a repeated key at this door answers like a single one. */
func historyLimitOf(request melodyhttpcontract.Request, pageSize int) (int, error) {
    raw, present, indexErr := melodybag.StringAt(request.Query(), historyLimitParameter, 0)
    if nil != indexErr {
        return 0, errInvalidLimit
    }

    if false == present || "" == raw {
        return min(pageSize, historyMaximumLimit), nil
    }

    limit, parseErr := strconv.Atoi(raw)
    if nil != parseErr {
        return 0, errInvalidLimit
    }

    if 0 >= limit {
        return 0, errInvalidLimit
    }

    if ceiling := min(pageSize, historyMaximumLimit); ceiling < limit {
        return ceiling, nil
    }

    return limit, nil
}
