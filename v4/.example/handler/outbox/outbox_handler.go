package outbox

import (
    "errors"
    nethttp "net/http"

    outboxintegration "github.com/precision-soft/melody/integrations/outbox/v4"
    "github.com/precision-soft/melody/v4/.example/message"
    "github.com/precision-soft/melody/v4/.example/presenter"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    bun "github.com/uptrace/bun"
)

func RelayHandler(relay *melodycontainer.LazyService[*outboxintegration.Relay]) melodyhttpcontract.Handler {
    return func(runtimeInstance melodycontainercontract.Runtime, writer nethttp.ResponseWriter, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
        relayInstance, resolveErr := relay.Resolve(runtimeInstance)
        if true == errors.Is(resolveErr, message.ErrTransportNotConfigured) {
            return presenter.ApiError(runtimeInstance, request, nethttp.StatusServiceUnavailable, message.ErrTransportNotConfigured.Error()), nil
        }
        if nil != resolveErr {
            return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusInternalServerError, "the outbox relay is unavailable", resolveErr), nil
        }

        published, runErr := relayInstance.RunOnce(runtimeInstance)
        if nil != runErr {
            return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusInternalServerError, "outbox relay failed", runErr), nil
        }

        return presenter.ApiSuccess(runtimeInstance, request, nethttp.StatusOK, RelayResponse{Published: published}), nil
    }
}

/* StatusCounts holds the number of outbox messages under each status. */
type StatusCounts map[string]int

type RelayResponse struct {
    Published int `json:"published"`
}

/* the lazy store resolves first, so the outbox schema exists before the count query */
func StatusHandler(database *melodycontainer.LazyService[*bun.DB], store *melodycontainer.LazyService[*outboxintegration.Store]) melodyhttpcontract.Handler {
    return func(runtimeInstance melodycontainercontract.Runtime, writer nethttp.ResponseWriter, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
        storeInstance, resolveErr := store.Resolve(runtimeInstance)
        if nil != resolveErr {
            return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusInternalServerError, "the outbox store is unavailable", resolveErr), nil
        }

        databaseInstance, databaseErr := database.Resolve(runtimeInstance)
        if nil != databaseErr {
            return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusInternalServerError, "the outbox database is unavailable", databaseErr), nil
        }

        rows, queryErr := databaseInstance.QueryContext(runtimeInstance.Context(), "SELECT status, COUNT(*) FROM ? GROUP BY status", bun.Ident(storeInstance.TableName()))
        if nil != queryErr {
            return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusInternalServerError, "could not read the outbox status", queryErr), nil
        }
        defer rows.Close()

        counts := StatusCounts{}
        for rows.Next() {
            var status string
            var count int
            if scanErr := rows.Scan(&status, &count); nil != scanErr {
                return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusInternalServerError, "could not read the outbox status", scanErr), nil
            }

            counts[status] = count
        }

        /* rows.Err: a connection dropped mid-read fails rather than serving truncated counts */
        if rowsErr := rows.Err(); nil != rowsErr {
            return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusInternalServerError, "could not read the outbox status", rowsErr), nil
        }

        return presenter.ApiSuccess(runtimeInstance, request, nethttp.StatusOK, counts), nil
    }
}
