package event

import (
    nethttp "net/http"
    "strings"

    "github.com/precision-soft/melody/v4/.example/message"
    "github.com/precision-soft/melody/v4/.example/presenter"
    melodybag "github.com/precision-soft/melody/v4/bag"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodymessagebuscontract "github.com/precision-soft/melody/v4/messagebus/contract"
)

/* PublishTextParameter names the query parameter that carries the notice's text */
const PublishTextParameter = "text"

func PublishHandler(bus melodymessagebuscontract.Bus) melodyhttpcontract.Handler {
    return func(runtimeInstance melodycontainercontract.Runtime, writer nethttp.ResponseWriter, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
        topic := TopicOf(request)

        /* a topic's role is the role its content is written behind, so a caller who may not read it may not write onto it either */
        if false == topicIsReadableBy(runtimeInstance, topic) {
            return presenter.ApiError(runtimeInstance, request, nethttp.StatusForbidden, "not allowed to publish onto this topic"), nil
        }

        text := strings.TrimSpace(melodybag.StringOrDefault(request.Query(), PublishTextParameter, ""))
        if "" == text {
            return presenter.ApiError(runtimeInstance, request, nethttp.StatusBadRequest, "the notice's text is required"), nil
        }

        _, dispatchErr := bus.Dispatch(runtimeInstance, message.Notification{Topic: topic, Text: text}, melodymessagebuscontract.DispatchOptions{})
        if nil != dispatchErr {
            return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusInternalServerError, "could not publish notification", dispatchErr), nil
        }

        return presenter.ApiSuccess(runtimeInstance, request, nethttp.StatusAccepted, PublishResponse{Published: true, Topic: topic}), nil
    }
}

type PublishResponse struct {
    Published bool   `json:"published"`
    Topic     string `json:"topic"`
}

