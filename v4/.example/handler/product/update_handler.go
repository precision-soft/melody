package product

import (
    "errors"
    nethttp "net/http"
    "strings"

    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/presenter"
    "github.com/precision-soft/melody/v4/.example/repository"
    "github.com/precision-soft/melody/v4/.example/service"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodysecurity "github.com/precision-soft/melody/v4/security"
)

func ApiUpdateHandler() melodyhttpcontract.Handler {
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

        updateProduct := melodyhttp.JsonHandler(
            func(runtimeInstance melodycontainercontract.Runtime, request melodyhttpcontract.Request, dto UpdateProductRequest) (melodyhttpcontract.Response, error) {
                dto = dto.trimmed()
                if refusal := presenter.ApiRefusalOfInvalidBody(runtimeInstance, request, dto); nil != refusal {
                    return refusal, nil
                }

                if refusal := refusePriceBeyondCents(runtimeInstance, request, dto.Price); nil != refusal {
                    return refusal, nil
                }

                productService := service.MustGetProductService(runtimeInstance.Context(), runtimeInstance.Scope())

                product, found, updateErr := productService.Update(
                    runtimeInstance,
                    id,
                    dto.Name,
                    dto.Description,
                    dto.CategoryId,
                    dto.Price,
                    dto.CurrencyId,
                    dto.Stock,
                    dto.Version,
                )
                if true == errors.Is(updateErr, repository.ErrUnknownCategory) || true == errors.Is(updateErr, repository.ErrUnknownCurrency) {
                    status, message := createRefusalStatus(updateErr)

                    return presenter.ApiError(runtimeInstance, request, status, message), nil
                }

                if true == errors.Is(updateErr, repository.ErrProductVersionConflict) {
                    return presenter.ApiError(runtimeInstance, request, nethttp.StatusConflict, ProductVersionConflictMessage), nil
                }

                if nil != updateErr {
                    return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusInternalServerError, "failed to update product", updateErr), nil
                }

                if false == found {
                    return presenter.ApiError(runtimeInstance, request, nethttp.StatusNotFound, "not found"), nil
                }

                return presenter.ApiSuccess(runtimeInstance, request, nethttp.StatusOK, mapProduct(product)), nil
            },
            melodyhttp.JsonHandlerConfig{ErrorResponder: presenter.ApiJsonErrorResponder},
        )

        return updateProduct(runtimeInstance, writer, request)
    }
}

type UpdateProductRequest struct {
    Name        string `json:"name" validate:"notBlank,min=2,max=120"`
    Description string `json:"description" validate:"notBlank,min=1,max=255"`
    CategoryId  string `json:"categoryId" validate:"notBlank"`
    /* the bound is repository.ProductPriceBound, spelled out because a tag holds no constant */
    Price      float64 `json:"price" validate:"greaterThan=0,lessThan=1000000000000"`
    CurrencyId string  `json:"currencyId" validate:"notBlank"`
    Stock      int64   `json:"stock" validate:"greaterThan=-1"`
    Version    int64   `json:"version" validate:"greaterThan=0"`
}

const ProductVersionConflictMessage = "the product was saved by another editor since you opened it; reload it"

/* trimmed answers the body as the door stores it, so it is validated in that spelling */
func (instance UpdateProductRequest) trimmed() UpdateProductRequest {
    instance.Name = strings.TrimSpace(instance.Name)
    instance.Description = strings.TrimSpace(instance.Description)
    instance.CategoryId = strings.TrimSpace(instance.CategoryId)
    instance.CurrencyId = strings.TrimSpace(instance.CurrencyId)

    return instance
}
