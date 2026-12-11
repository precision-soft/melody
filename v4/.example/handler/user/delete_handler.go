package user

import (
    "errors"
    nethttp "net/http"
    "strings"

    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/presenter"
    examplesecurity "github.com/precision-soft/melody/v4/.example/security"
    "github.com/precision-soft/melody/v4/.example/service"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodysecurity "github.com/precision-soft/melody/v4/security"
)

func ApiDeleteHandler() melodyhttpcontract.Handler {
    return func(runtimeInstance melodycontainercontract.Runtime, writer nethttp.ResponseWriter, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
        if false == melodysecurity.IsGranted(runtimeInstance, entity.RoleAdmin) {
            return presenter.ApiError(runtimeInstance, request, nethttp.StatusForbidden, "forbidden"), nil
        }

        id, exists := request.Parameter("id")
        if false == exists {
            return presenter.ApiError(runtimeInstance, request, nethttp.StatusBadRequest, "id is required"), nil
        }

        id = strings.TrimSpace(id)
        if "" == id {
            return presenter.ApiError(runtimeInstance, request, nethttp.StatusBadRequest, "id is required"), nil
        }

        actorUserId, _ := Actor(runtimeInstance)

        deleted, deleteErr := service.MustGetUserService(runtimeInstance.Context(), runtimeInstance.Scope()).DeleteById(runtimeInstance, id, refusingAnotherAdmin(actorUserId))
        if nil != deleteErr {
            /* the change committed and the tokens it should have ended are still honoured: the same answer in every environment, naming both, so the admin acts */
            if true == errors.Is(deleteErr, examplesecurity.ErrAccessTokensNotRevoked) {
                return presenter.ApiError(runtimeInstance, request, nethttp.StatusInternalServerError, examplesecurity.AccessTokensNotRevokedMessage), nil
            }

            if true == errors.Is(deleteErr, errAnotherAdmin) {
                return presenter.ApiError(runtimeInstance, request, nethttp.StatusForbidden, "cannot delete another admin"), nil
            }

            return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusInternalServerError, "failed to delete user", deleteErr), nil
        }

        if false == deleted {
            return presenter.ApiError(runtimeInstance, request, nethttp.StatusNotFound, "not found"), nil
        }

        return presenter.ApiSuccess(runtimeInstance, request, nethttp.StatusOK, presenter.DeletionPayload{Deleted: true}), nil
    }
}
