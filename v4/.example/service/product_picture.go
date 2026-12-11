package service

import (
    "bytes"
    "crypto/rand"
    "crypto/sha256"
    "encoding/hex"
    "errors"
    nethttp "net/http"
    "strconv"

    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/event"
    examplejournal "github.com/precision-soft/melody/v4/.example/journal"
    "github.com/precision-soft/melody/v4/.example/repository"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodyexceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    melodylogging "github.com/precision-soft/melody/v4/logging"
    melodystorage "github.com/precision-soft/melody/v4/storage"
    melodystoragecontract "github.com/precision-soft/melody/v4/storage/contract"
)

/* ProductPictureMaximumBytes bounds a stored picture */
const ProductPictureMaximumBytes = 1 << 20

/* productPictureKeyPrefix holds every picture; a product's own keys sit under the hex sha-256 of its id, so no spelling of an id climbs out of its folder or into another product's, and every key has one length whatever the id */
const productPictureKeyPrefix = "product/"

const productPictureKeySuffixBytes = 16

/* ProductPictureKeyLength is the length of every picture key: the prefix, the hex sha-256 folder, its slash and the hex random suffix */
const ProductPictureKeyLength = len(productPictureKeyPrefix) + 2*sha256.Size + 1 + 2*productPictureKeySuffixBytes

var (
    ErrProductPictureTooLarge        = errors.New("the picture is larger than " + strconv.Itoa(ProductPictureMaximumBytes) + " bytes")
    ErrProductPictureUnsupportedType = errors.New("the picture must be a gif, jpeg, png or webp image")
)

/* productPictureContentTypeList is read against the type the bytes declare, never the file name or the client's header */
var productPictureContentTypeList = []string{"image/gif", "image/jpeg", "image/png", "image/webp"}

/* ProductPictureContentType answers the allowed image type the content's bytes sniff as, or refuses the content */
func ProductPictureContentType(content []byte) (string, error) {
    if ProductPictureMaximumBytes < len(content) {
        return "", ErrProductPictureTooLarge
    }

    detected := nethttp.DetectContentType(content)
    for _, allowed := range productPictureContentTypeList {
        if allowed == detected {
            return detected, nil
        }
    }

    return "", ErrProductPictureUnsupportedType
}

/* ProductPictureKeyFolder is the folder every picture key of the product sits in */
func ProductPictureKeyFolder(productId string) string {
    folder := sha256.Sum256([]byte(productId))

    return productPictureKeyPrefix + hex.EncodeToString(folder[:]) + "/"
}

func newProductPictureKey(productId string) (string, error) {
    suffix := make([]byte, productPictureKeySuffixBytes)
    if _, readErr := rand.Read(suffix); nil != readErr {
        return "", readErr
    }

    return ProductPictureKeyFolder(productId) + hex.EncodeToString(suffix), nil
}

/* ProductPictureStorageSource resolves the object store the pictures live in, asked only when a picture is to be touched */
type ProductPictureStorageSource func() (melodystoragecontract.Storage, error)

/* productPictureReadAttempts bounds the keys a read follows while concurrent replacements delete the objects it reaches */
const productPictureReadAttempts = 16

/* ErrProductHasNoPicture answers a read of a product that holds no picture */
var ErrProductHasNoPicture = errors.New("the product has no picture")

/* ReplacePicture stores the content under a new key of the product, records the key on the product, drops the product's cache entries and then deletes the picture it replaced. A product that does not exist, or one deleted or created again under its id before the key is recorded, is answered not found and its new object deleted. A record that fails before its commit deletes the new object; one that may have committed leaves it, journaled with its key. */
func (instance *ProductService) ReplacePicture(
    runtimeInstance melodycontainercontract.Runtime,
    pictureStorage melodystoragecontract.Storage,
    productId string,
    content []byte,
) (*entity.Product, bool, error) {
    contentType, contentErr := ProductPictureContentType(content)
    if nil != contentErr {
        return nil, false, contentErr
    }

    writeRuntime := WriteRuntime(runtimeInstance)

    product, found, findErr := instance.productRepository.FindById(writeRuntime, productId)
    if nil != findErr || false == found {
        return nil, false, findErr
    }

    pictureKey, keyErr := newProductPictureKey(productId)
    if nil != keyErr {
        return nil, false, keyErr
    }

    putErr := melodystorage.For(runtimeInstance, pictureStorage).Put(pictureKey, bytes.NewReader(content), int64(len(content)), melodystoragecontract.PutOptions{ContentType: contentType})
    if nil != putErr {
        return nil, false, putErr
    }

    replacement, replaced, replaceErr := instance.productRepository.ReplacePicture(writeRuntime, productId, product.CreatedAt, pictureKey)
    if nil != replaceErr {
        if true == errors.Is(replaceErr, repository.ErrPictureKeyNotRecorded) {
            deleteProductPicture(runtimeInstance, pictureStorage, productId, pictureKey)
        } else {
            examplejournal.LoggerOr(runtimeInstance, melodylogging.EmergencyLogger()).Warning(
                "the product picture was kept in the object store, since its key may have been recorded",
                melodyexception.LogContext(replaceErr, melodyexception.LogContextOptions{Extra: melodyexceptioncontract.Context{"productId": productId, "pictureKey": pictureKey}}),
            )
        }

        return nil, false, replaceErr
    }

    if false == replaced {
        deleteProductPicture(runtimeInstance, pictureStorage, productId, pictureKey)

        return nil, false, nil
    }

    /* the cache entries go before the replaced object, so no read follows a cached key to a deleted object */
    dispatchCommitted(runtimeInstance, instance.eventDispatcher, instance.cache, event.EventProductUpdated, event.NewProductUpdatedEvent(replacement.Product), productId, CacheKeyProductList, CacheKeyProductById(productId))

    if "" != replacement.PreviousPictureKey {
        deleteProductPicture(runtimeInstance, pictureStorage, productId, replacement.PreviousPictureKey)
    }

    return replacement.Product, true, nil
}

/* OpenPicture answers the product's picture, whether the product was found, or ErrProductHasNoPicture. An object a concurrent replacement deleted is read again under the key the product's row names now, so a product holding a picture is not answered without one. */
func (instance *ProductService) OpenPicture(
    runtimeInstance melodycontainercontract.Runtime,
    pictureStorage melodystoragecontract.Storage,
    productId string,
) (melodystoragecontract.Object, bool, error) {
    product, found, findErr := instance.FindById(runtimeInstance, productId)
    if nil != findErr || false == found {
        return melodystoragecontract.Object{}, false, findErr
    }

    pictureKey := product.PictureKey
    for attempt := 1; ; attempt = attempt + 1 {
        if "" == pictureKey {
            return melodystoragecontract.Object{}, true, ErrProductHasNoPicture
        }

        object, getErr := melodystorage.For(runtimeInstance, pictureStorage).Get(pictureKey, melodystoragecontract.GetOptions{})
        if nil == getErr {
            return object, true, nil
        }

        if false == melodyexception.ChainIs(getErr, melodystoragecontract.ErrObjectNotFound) {
            return melodystoragecontract.Object{}, true, getErr
        }

        if productPictureReadAttempts == attempt {
            return melodystoragecontract.Object{}, true, ErrProductHasNoPicture
        }

        current, currentFound, currentErr := instance.productRepository.FindById(runtimeInstance, productId)
        if nil != currentErr {
            return melodystoragecontract.Object{}, true, currentErr
        }

        if false == currentFound || productId != current.Id || pictureKey == current.PictureKey {
            return melodystoragecontract.Object{}, true, ErrProductHasNoPicture
        }

        pictureKey = current.PictureKey
    }
}

/* deleteProductPictureFrom resolves the store and deletes the picture from it; a store that cannot be resolved leaves the picture, journaled at warning with its key */
func deleteProductPictureFrom(runtimeInstance melodycontainercontract.Runtime, pictureStorageSource ProductPictureStorageSource, productId string, pictureKey string) {
    if nil == pictureStorageSource {
        deleteProductPicture(runtimeInstance, nil, productId, pictureKey)

        return
    }

    pictureStorage, resolveErr := pictureStorageSource()
    if nil != resolveErr {
        examplejournal.LoggerOr(runtimeInstance, melodylogging.EmergencyLogger()).Warning(
            "the product picture was left in the object store, which could not be resolved",
            melodyexception.LogContext(resolveErr, melodyexception.LogContextOptions{Extra: melodyexceptioncontract.Context{"productId": productId, "pictureKey": pictureKey}}),
        )

        return
    }

    deleteProductPicture(runtimeInstance, pictureStorage, productId, pictureKey)
}

/* deleteProductPicture deletes an object no product names, under a runtime the caller's cancellation does not reach; a failure leaves the object behind and is journaled at warning with its key */
func deleteProductPicture(runtimeInstance melodycontainercontract.Runtime, pictureStorage melodystoragecontract.Storage, productId string, pictureKey string) {
    if nil == pictureStorage {
        examplejournal.LoggerOr(runtimeInstance, melodylogging.EmergencyLogger()).Warning(
            "the product picture was left in the object store, which could not be resolved",
            melodyexceptioncontract.Context{"productId": productId, "pictureKey": pictureKey},
        )

        return
    }

    deleteErr := melodystorage.For(detachedRuntime(runtimeInstance, runtimeInstance.Context()), pictureStorage).Delete(pictureKey, melodystoragecontract.DeleteOptions{})
    if nil != deleteErr {
        examplejournal.LoggerOr(runtimeInstance, melodylogging.EmergencyLogger()).Warning(
            "the product picture could not be deleted from the object store and was left there",
            melodyexception.LogContext(deleteErr, melodyexception.LogContextOptions{Extra: melodyexceptioncontract.Context{"productId": productId, "pictureKey": pictureKey}}),
        )
    }
}
