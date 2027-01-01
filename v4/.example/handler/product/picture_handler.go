package product

import (
    "errors"
    "io"
    nethttp "net/http"
    "strconv"
    "strings"

    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/presenter"
    "github.com/precision-soft/melody/v4/.example/service"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodystoragecontract "github.com/precision-soft/melody/v4/storage/contract"
)

/* PictureFormField names the multipart part the upload reads */
const PictureFormField = "picture"

var (
    errPicturePartMissing = errors.New("picture: a file part named " + PictureFormField + " is required")
    errPictureTooLarge    = errors.New("picture: larger than " + strconv.Itoa(service.ProductPictureMaximumBytes) + " bytes")
)

/* ApiPictureUploadHandler stores the multipart part named picture as the product's picture, under a key the server draws, and answers the product */
func ApiPictureUploadHandler(pictureStorage *melodycontainer.LazyService[melodystoragecontract.Storage]) melodyhttpcontract.Handler {
    return func(runtimeInstance melodycontainercontract.Runtime, writer nethttp.ResponseWriter, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
        if false == melodysecurity.IsGranted(runtimeInstance, entity.RoleEditor) {
            return presenter.ApiError(runtimeInstance, request, nethttp.StatusForbidden, "forbidden"), nil
        }

        id, refusal := productIdParameter(runtimeInstance, request)
        if nil != refusal {
            return refusal, nil
        }

        content, readErr := readPicturePart(request.HttpRequest())
        if nil != readErr {
            var maxBytesErr *nethttp.MaxBytesError
            if true == errors.As(readErr, &maxBytesErr) {
                return presenter.ApiError(runtimeInstance, request, nethttp.StatusRequestEntityTooLarge, "payload too large"), nil
            }

            if true == errors.Is(readErr, errPicturePartMissing) {
                return presenter.ApiError(runtimeInstance, request, nethttp.StatusBadRequest, readErr.Error()), nil
            }

            return presenter.ApiError(runtimeInstance, request, nethttp.StatusBadRequest, "the body must be multipart/form-data carrying a "+PictureFormField+" part"), nil
        }

        storageInstance, resolveErr := pictureStorage.Resolve(runtimeInstance)
        if nil != resolveErr {
            return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusServiceUnavailable, "the object storage is unavailable", resolveErr), nil
        }

        productService := service.MustGetProductService(runtimeInstance.Context(), runtimeInstance.Scope())

        product, found, replaceErr := productService.ReplacePicture(runtimeInstance, storageInstance, id, content)
        if nil != replaceErr {
            if true == errors.Is(replaceErr, service.ErrProductPictureUnsupportedType) {
                return presenter.ApiError(runtimeInstance, request, nethttp.StatusUnsupportedMediaType, "picture: "+replaceErr.Error()), nil
            }

            if true == errors.Is(replaceErr, service.ErrProductPictureTooLarge) {
                return presenter.ApiError(runtimeInstance, request, nethttp.StatusRequestEntityTooLarge, errPictureTooLarge.Error()), nil
            }

            return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusInternalServerError, "failed to store the picture", replaceErr), nil
        }

        if false == found {
            return presenter.ApiError(runtimeInstance, request, nethttp.StatusNotFound, "not found"), nil
        }

        return presenter.ApiSuccess(runtimeInstance, request, nethttp.StatusOK, mapProduct(product)), nil
    }
}

/* ApiPictureReadHandler streams the product's picture from the object store, so the bucket and the key never reach the client */
func ApiPictureReadHandler(pictureStorage *melodycontainer.LazyService[melodystoragecontract.Storage]) melodyhttpcontract.Handler {
    return func(runtimeInstance melodycontainercontract.Runtime, writer nethttp.ResponseWriter, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
        if false == melodysecurity.IsGranted(runtimeInstance, entity.RoleEditor) {
            return presenter.ApiError(runtimeInstance, request, nethttp.StatusForbidden, "forbidden"), nil
        }

        id, refusal := productIdParameter(runtimeInstance, request)
        if nil != refusal {
            return refusal, nil
        }

        storageInstance, resolveErr := pictureStorage.Resolve(runtimeInstance)
        if nil != resolveErr {
            return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusServiceUnavailable, "the object storage is unavailable", resolveErr), nil
        }

        productService := service.MustGetProductService(runtimeInstance.Context(), runtimeInstance.Scope())

        object, found, openErr := productService.OpenPicture(runtimeInstance, storageInstance, id)
        if true == errors.Is(openErr, service.ErrProductHasNoPicture) {
            return presenter.ApiError(runtimeInstance, request, nethttp.StatusNotFound, "the product has no picture"), nil
        }

        if nil != openErr {
            return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusInternalServerError, "failed to read the picture", openErr), nil
        }

        if false == found {
            return presenter.ApiError(runtimeInstance, request, nethttp.StatusNotFound, "not found"), nil
        }

        response := melodyhttp.EmptyResponse(nethttp.StatusOK)
        response.Headers().Set("Content-Type", object.Info.ContentType)
        response.Headers().Set("Content-Length", strconv.FormatInt(object.Info.Size, 10))
        response.Headers().Set("Cache-Control", "private, no-store")
        response.Headers().Set("X-Content-Type-Options", "nosniff")
        response.SetBodyReader(object.Body)

        return response, nil
    }
}

func productIdParameter(runtimeInstance melodycontainercontract.Runtime, request melodyhttpcontract.Request) (string, melodyhttpcontract.Response) {
    id, _ := request.Parameter("id")

    id = strings.TrimSpace(id)
    if "" == id {
        return "", presenter.ApiError(runtimeInstance, request, nethttp.StatusBadRequest, "id is required")
    }

    return id, nil
}

/* readPicturePart reads the first part named picture, at most one byte past the bound, which the service refuses, skipping the parts before it */
func readPicturePart(httpRequest *nethttp.Request) ([]byte, error) {
    reader, readerErr := httpRequest.MultipartReader()
    if nil != readerErr {
        return nil, readerErr
    }

    for {
        part, partErr := reader.NextPart()
        if true == errors.Is(partErr, io.EOF) {
            return nil, errPicturePartMissing
        }
        if nil != partErr {
            return nil, partErr
        }

        if PictureFormField != part.FormName() {
            if _, discardErr := io.Copy(io.Discard, part); nil != discardErr {
                return nil, discardErr
            }

            continue
        }

        return io.ReadAll(io.LimitReader(part, service.ProductPictureMaximumBytes+1))
    }
}
