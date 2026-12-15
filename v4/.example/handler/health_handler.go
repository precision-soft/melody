package handler

import (
    nethttp "net/http"
    "time"

    "github.com/precision-soft/melody/v4/.example/presenter"
    melodyclock "github.com/precision-soft/melody/v4/clock"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
)

type HealthPayload struct {
    Status  string `json:"status"`
    Version string `json:"version"`
    Time    string `json:"time"`
}

func HealthHandler(applicationVersion string) melodyhttpcontract.Handler {
    return func(runtimeInstance melodycontainercontract.Runtime, writer nethttp.ResponseWriter, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
        payload := HealthPayload{
            Status:  "ok",
            Version: applicationVersion,
            Time:    melodyclock.ClockMustFromRuntime(runtimeInstance).Now().UTC().Format(time.RFC3339),
        }

        return presenter.ApiSuccess(runtimeInstance, request, nethttp.StatusOK, payload), nil
    }
}
