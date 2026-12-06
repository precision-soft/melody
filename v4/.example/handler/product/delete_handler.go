package product

import (
    nethttp "net/http"
    "strings"

    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/presenter"
    "github.com/precision-soft/melody/v4/.example/service"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodystoragecontract "github.com/precision-soft/melody/v4/storage/contract"
)

func ApiDeleteHandler(pictureStorage *melodycontainer.LazyService[melodystoragecontract.Storage]) melodyhttpcontract.Handler {
    return func(runtimeInstance melodycontainercontract.Runtime, writer nethttp.ResponseWriter, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
        if false == melodysecurity.IsGranted(runtimeInstance, entity.RoleEditor) {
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

        productService := service.MustGetProductService(runtimeInstance.Context(), runtimeInstance.Scope())

        /* the store is resolved only when the deleted product held a picture; one it cannot reach is left and journaled */
        deleted, deleteErr := productService.DeleteById(
            runtimeInstance,
            func() (melodystoragecontract.Storage, error) {
                return pictureStorage.Resolve(runtimeInstance)
            },
            id,
        )
        if nil != deleteErr {
            return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusInternalServerError, "failed to delete product", deleteErr), nil
        }

        if false == deleted {
            return presenter.ApiError(runtimeInstance, request, nethttp.StatusNotFound, "not found"), nil
        }

        return presenter.ApiSuccess(runtimeInstance, request, nethttp.StatusOK, map[string]any{
            "deleted": true,
        }), nil
    }
}
