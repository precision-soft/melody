package product

import (
    "errors"
    nethttp "net/http"
    "strconv"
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

func ApiCreateHandler() melodyhttpcontract.Handler {
    createProduct := melodyhttp.JsonHandler(
        func(runtimeInstance melodycontainercontract.Runtime, request melodyhttpcontract.Request, dto CreateProductRequest) (melodyhttpcontract.Response, error) {
            dto = dto.trimmed()
            if refusal := presenter.ApiRefusalOfInvalidBody(runtimeInstance, request, dto); nil != refusal {
                return refusal, nil
            }

            if refusal := refusePriceBeyondCents(runtimeInstance, request, dto.Price); nil != refusal {
                return refusal, nil
            }

            productService := service.MustGetProductService(runtimeInstance.Context(), runtimeInstance.Scope())

            product, createErr := productService.Create(
                runtimeInstance,
                dto.Id,
                dto.Name,
                dto.Description,
                dto.CategoryId,
                dto.Price,
                dto.CurrencyId,
                dto.Stock,
            )
            if nil != createErr {
                status, message := createRefusalStatus(createErr)
                if nethttp.StatusInternalServerError != status {
                    return presenter.ApiError(runtimeInstance, request, status, message), nil
                }

                return presenter.ApiErrorWithErr(runtimeInstance, request, status, message, createErr), nil
            }

            return presenter.ApiSuccess(runtimeInstance, request, nethttp.StatusCreated, mapProduct(product)), nil
        },
        melodyhttp.JsonHandlerConfig{ErrorResponder: presenter.ApiJsonErrorResponder},
    )

    return func(runtimeInstance melodycontainercontract.Runtime, writer nethttp.ResponseWriter, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
        if false == melodysecurity.IsGranted(runtimeInstance, entity.RoleEditor) {
            return presenter.ApiError(runtimeInstance, request, nethttp.StatusForbidden, "forbidden"), nil
        }

        return createProduct(runtimeInstance, writer, request)
    }
}

type CreateProductRequest struct {
    /* the id becomes a cache key component, whose grammar refuses spaces and newlines, so such a spelling is turned away here. The pattern reaches the published document as an OpenAPI 3.0 pattern facet (ECMA-262, no POSIX class), so \S is written. */
    Id          string `json:"id" validate:"max=60,regex=^\\S+$"`
    Name        string `json:"name" validate:"notBlank,min=2,max=120"`
    Description string `json:"description" validate:"notBlank,min=1,max=255"`
    CategoryId  string `json:"categoryId" validate:"notBlank"`
    /* the bound is repository.ProductPriceBound, spelled out because a tag holds no constant */
    Price      float64 `json:"price" validate:"greaterThan=0,lessThan=1000000000000"`
    CurrencyId string  `json:"currencyId" validate:"notBlank"`
    Stock      int64   `json:"stock" validate:"greaterThan=-1"`
}

/* refusePriceBeyondCents refuses a price written past its cents, a price under one cent among them: it would be stored unrounded and shown rounded, and converted from the unrounded value */
func refusePriceBeyondCents(runtimeInstance melodycontainercontract.Runtime, request melodyhttpcontract.Request, price float64) melodyhttpcontract.Response {
    written := strconv.FormatFloat(price, 'f', -1, 64)
    if dot := strings.IndexByte(written, '.'); -1 == dot || 2 >= len(written)-dot-1 {
        return nil
    }

    return presenter.ApiError(runtimeInstance, request, nethttp.StatusBadRequest, "price: at most two decimals")
}

/* createRefusalStatus answers the status and the public message of a refused write: a supplied identifier another product holds is a conflict, one whose number is at the ceiling, a category or a currency that names nothing is the caller's 400, any other failure is the catalogue's */
func createRefusalStatus(createErr error) (int, string) {
    if true == errors.Is(createErr, repository.ErrIdAlreadyExists) {
        return nethttp.StatusConflict, "id already exists"
    }

    if true == errors.Is(createErr, repository.ErrIdentifierAtCeiling) {
        return nethttp.StatusBadRequest, "id: " + repository.ErrIdentifierAtCeiling.Error()
    }

    if true == errors.Is(createErr, repository.ErrUnknownCategory) {
        return nethttp.StatusBadRequest, "categoryId: the category does not exist"
    }

    if true == errors.Is(createErr, repository.ErrUnknownCurrency) {
        return nethttp.StatusBadRequest, "currencyId: the currency does not exist"
    }

    return nethttp.StatusInternalServerError, "failed to create product"
}

/* trimmed answers the body as the door stores it, so it is validated in that spelling */
func (instance CreateProductRequest) trimmed() CreateProductRequest {
    instance.Id = strings.TrimSpace(instance.Id)
    instance.Name = strings.TrimSpace(instance.Name)
    instance.Description = strings.TrimSpace(instance.Description)
    instance.CategoryId = strings.TrimSpace(instance.CategoryId)
    instance.CurrencyId = strings.TrimSpace(instance.CurrencyId)

    return instance
}
