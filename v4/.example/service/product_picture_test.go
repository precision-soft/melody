package service

import (
    "bytes"
    "errors"
    "io"
    "io/fs"
    "path/filepath"
    "strconv"
    "strings"
    "sync"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/.example/event"
    "github.com/precision-soft/melody/v4/.example/migration"
    "github.com/precision-soft/melody/v4/.example/repository"
    melodycachecontract "github.com/precision-soft/melody/v4/cache/contract"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyloggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    melodystorage "github.com/precision-soft/melody/v4/storage"
    melodystoragecontract "github.com/precision-soft/melody/v4/storage/contract"
)

var (
    pngPicture  = append([]byte("\x89PNG\x0D\x0A\x1A\x0A"), bytes.Repeat([]byte{0}, 32)...)
    jpegPicture = append([]byte("\xFF\xD8\xFF\xE0"), bytes.Repeat([]byte{0}, 32)...)
    gifPicture  = append([]byte("GIF89a"), bytes.Repeat([]byte{0}, 32)...)
    webpPicture = append([]byte("RIFF\x00\x00\x00\x00WEBPVP"), bytes.Repeat([]byte{0}, 32)...)
)

type putCountingStorage struct {
    melodystoragecontract.Storage
    puts int
}

func (instance *putCountingStorage) Put(runtimeInstance melodycontainercontract.Runtime, key string, reader io.Reader, size int64, options melodystoragecontract.PutOptions) error {
    instance.puts = instance.puts + 1

    return instance.Storage.Put(runtimeInstance, key, reader, size, options)
}

/* vanishingProductRepository answers the product found and then gone at the record, a delete landing between the two */
type vanishingProductRepository struct {
    repository.ProductRepository
}

func (instance *vanishingProductRepository) ReplacePicture(runtimeInstance melodycontainercontract.Runtime, id string, createdAt time.Time, pictureKey string) (repository.PictureReplacement, bool, error) {
    return repository.PictureReplacement{}, false, nil
}

/* failingRecordProductRepository fails every record, marked as preceding the commit or not */
type failingRecordProductRepository struct {
    repository.ProductRepository
    beforeTheCommit bool
}

func (instance *failingRecordProductRepository) ReplacePicture(runtimeInstance melodycontainercontract.Runtime, id string, createdAt time.Time, pictureKey string) (repository.PictureReplacement, bool, error) {
    recordErr := errors.New("the record failed")
    if true == instance.beforeTheCommit {
        recordErr = errors.Join(repository.ErrPictureKeyNotRecorded, recordErr)
    }

    return repository.PictureReplacement{}, false, recordErr
}

/* cacheObservingStorage records, at each delete, whether the product's cache entry was still held */
type cacheObservingStorage struct {
    melodystoragecontract.Storage
    cache            melodycachecontract.Cache
    productId        string
    heldAtDeleteList []bool
}

func (instance *cacheObservingStorage) Delete(runtimeInstance melodycontainercontract.Runtime, key string, options melodystoragecontract.DeleteOptions) error {
    held, _ := instance.cache.Has(exampleTestRuntime(), CacheKeyProductById(instance.productId))
    instance.heldAtDeleteList = append(instance.heldAtDeleteList, held)

    return instance.Storage.Delete(runtimeInstance, key, options)
}

/* replacingOnFirstGetStorage lands a replacement between the read of the product and the first read of its object */
type replacingOnFirstGetStorage struct {
    melodystoragecontract.Storage
    replace func()
    gets    int
}

func (instance *replacingOnFirstGetStorage) Get(runtimeInstance melodycontainercontract.Runtime, key string, options melodystoragecontract.GetOptions) (melodystoragecontract.Object, error) {
    instance.gets = instance.gets + 1
    if 1 == instance.gets {
        instance.replace()
    }

    return instance.Storage.Get(runtimeInstance, key, options)
}

func storageSourceOf(storage melodystoragecontract.Storage) ProductPictureStorageSource {
    return func() (melodystoragecontract.Storage, error) {
        return storage, nil
    }
}

type deleteRefusingStorage struct {
    melodystoragecontract.Storage
}

func (instance *deleteRefusingStorage) Delete(runtimeInstance melodycontainercontract.Runtime, key string, options melodystoragecontract.DeleteOptions) error {
    return errors.New("the store refused the delete")
}

func pictureStorageUnderTest(t *testing.T) melodystoragecontract.Storage {
    t.Helper()

    return melodystorage.NewLocalStorage(t.TempDir(), melodystorage.LocalStorageConfig{})
}

func storedPictureKeyOf(t *testing.T, catalogue *catalogueUnderTest, productId string) string {
    t.Helper()

    product, found, findErr := catalogue.product.productRepository.FindById(catalogue.runtime, productId)
    if nil != findErr || false == found {
        t.Fatalf("expected %s stored, got %v (%v)", productId, found, findErr)
    }

    return product.PictureKey
}

func assertObjectAbsent(t *testing.T, storage melodystoragecontract.Storage, key string) {
    t.Helper()

    exists, existsErr := melodystorage.For(exampleTestRuntime(), storage).Exists(key, melodystoragecontract.StatOptions{})
    if nil != existsErr || true == exists {
        t.Fatalf("expected no object under %s, got %v (%v)", key, exists, existsErr)
    }
}

func TestProductPictureContentType_AnswersTheTypeTheBytesSniffAsAmongTheAllowedImages(t *testing.T) {
    for expected, content := range map[string][]byte{"image/png": pngPicture, "image/jpeg": jpegPicture, "image/gif": gifPicture, "image/webp": webpPicture} {
        contentType, typeErr := ProductPictureContentType(content)
        if nil != typeErr || expected != contentType {
            t.Fatalf("expected %s, got %q (%v)", expected, contentType, typeErr)
        }
    }
}

func TestProductPictureContentType_RefusesEveryOtherTypeTheBytesSniffAs(t *testing.T) {
    refused := map[string][]byte{
        "empty":      {},
        "html":       []byte("<html><script>alert(1)</script></html>"),
        "svg":        []byte(`<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg"></svg>`),
        "plain text": []byte("picture.png"),
        "pdf":        []byte("%PDF-1.7\n"),
        "zip":        []byte("PK\x03\x04"),
    }

    for name, content := range refused {
        if _, typeErr := ProductPictureContentType(content); false == errors.Is(typeErr, ErrProductPictureUnsupportedType) {
            t.Fatalf("%s: expected the unsupported type refused, got %v", name, typeErr)
        }
    }
}

func TestProductPictureContentType_RefusesAPictureOneBytePastTheBound(t *testing.T) {
    atBound := append(append([]byte{}, pngPicture...), bytes.Repeat([]byte{0}, ProductPictureMaximumBytes-len(pngPicture))...)
    if _, typeErr := ProductPictureContentType(atBound); nil != typeErr {
        t.Fatalf("expected a picture of exactly %d bytes admitted, got %v", ProductPictureMaximumBytes, typeErr)
    }

    if _, typeErr := ProductPictureContentType(append(atBound, 0)); false == errors.Is(typeErr, ErrProductPictureTooLarge) {
        t.Fatalf("expected a picture one byte past the bound refused, got %v", typeErr)
    }
}

func TestProductPictureKeyFolder_NoSpellingOfAnIdClimbsOutOrIntoAnotherProductsFolder(t *testing.T) {
    for _, productId := range []string{"../prod-1", "prod-1/../../etc", "..", `prod-1\..\x`, "/prod-1", "prod-1/"} {
        folder := ProductPictureKeyFolder(productId)
        if false == strings.HasPrefix(folder, "product/") || false == strings.HasSuffix(folder, "/") || 3 != len(strings.Split(folder, "/")) {
            t.Fatalf("%q: expected one folder under product/, got %s", productId, folder)
        }

        for _, segment := range strings.Split(strings.ReplaceAll(folder, `\`, "/"), "/") {
            if ".." == segment || "." == segment {
                t.Fatalf("%q: expected no dot segment in %s", productId, folder)
            }
        }
    }

    if true == strings.HasPrefix(ProductPictureKeyFolder("prod-10"), ProductPictureKeyFolder("prod-1")) {
        t.Fatalf("expected prod-1's folder not to hold prod-10's keys")
    }
}

func TestNewProductPictureKey_DrawsADistinctKeyInTheProductsFolderEachTime(t *testing.T) {
    first, firstErr := newProductPictureKey("prod-1")
    second, secondErr := newProductPictureKey("prod-1")
    if nil != firstErr || nil != secondErr || first == second {
        t.Fatalf("expected two distinct keys, got %s, %s (%v, %v)", first, second, firstErr, secondErr)
    }

    for _, key := range []string{first, second} {
        suffix, held := strings.CutPrefix(key, ProductPictureKeyFolder("prod-1"))
        if false == held || 32 != len(suffix) || true == strings.Contains(suffix, "/") {
            t.Fatalf("expected a 32-hex suffix under prod-1's folder, got %s", key)
        }
    }
}

func TestNewProductPictureKey_HasOneLengthWhateverTheIdAndFitsThePictureKeyColumn(t *testing.T) {
    columnWidth, widthErr := strconv.Atoi(migration.ProductPictureKeyColumnWidth)
    if nil != widthErr || columnWidth < ProductPictureKeyLength {
        t.Fatalf("expected a key of %d bytes to fit the picture_key column of %s, got %v", ProductPictureKeyLength, migration.ProductPictureKeyColumnWidth, widthErr)
    }

    for _, productId := range []string{"p", strings.Repeat("x", 60), strings.Repeat("é", 60), strings.Repeat("\U0001F600", 60)} {
        key, keyErr := newProductPictureKey(productId)
        if nil != keyErr || ProductPictureKeyLength != len(key) {
            t.Fatalf("an id of %d bytes: expected a key of %d bytes, got %d (%v)", len(productId), ProductPictureKeyLength, len(key), keyErr)
        }
    }
}

func TestProductService_ReplacePictureDropsTheProductsEntryBeforeItDeletesTheReplacedObject(t *testing.T) {
    catalogue := newCatalogueUnderTest(t, true)
    storage := &cacheObservingStorage{Storage: pictureStorageUnderTest(t), cache: catalogue.cache, productId: "prod-1"}

    if _, _, firstErr := catalogue.product.ReplacePicture(catalogue.runtime, storage, "prod-1", pngPicture); nil != firstErr {
        t.Fatalf("first: %v", firstErr)
    }

    catalogue.prime(t, CacheKeyProductById("prod-1"))

    if _, _, secondErr := catalogue.product.ReplacePicture(catalogue.runtime, storage, "prod-1", gifPicture); nil != secondErr {
        t.Fatalf("second: %v", secondErr)
    }

    if 1 != len(storage.heldAtDeleteList) || true == storage.heldAtDeleteList[0] {
        t.Fatalf("expected the product's entry dropped before the replaced object's delete, got %v", storage.heldAtDeleteList)
    }
}

func TestProductService_OpenPictureFollowsTheKeyAReplacementRecordedWhileItRead(t *testing.T) {
    catalogue := newCatalogueUnderTest(t, false)
    storage := pictureStorageUnderTest(t)

    if _, _, firstErr := catalogue.product.ReplacePicture(catalogue.runtime, storage, "prod-1", pngPicture); nil != firstErr {
        t.Fatalf("first: %v", firstErr)
    }

    replacing := &replacingOnFirstGetStorage{Storage: storage}
    replacing.replace = func() {
        if _, _, replaceErr := catalogue.product.ReplacePicture(catalogue.runtime, storage, "prod-1", gifPicture); nil != replaceErr {
            t.Errorf("replace: %v", replaceErr)
        }
    }

    object, found, openErr := catalogue.product.OpenPicture(catalogue.runtime, replacing, "prod-1")
    if nil != openErr || false == found {
        t.Fatalf("expected the replacement's picture read, got %t, %v", found, openErr)
    }
    defer object.Body.Close()

    if "image/gif" != object.Info.ContentType || 2 != replacing.gets {
        t.Fatalf("expected the new key read once the old object was gone, got %s after %d reads", object.Info.ContentType, replacing.gets)
    }
}

func TestProductService_OpenPictureNeverAnswersAProductHoldingAPictureWithoutOneDuringConcurrentReplacements(t *testing.T) {
    catalogue := newCatalogueUnderTest(t, false)
    storage := pictureStorageUnderTest(t)

    if _, _, firstErr := catalogue.product.ReplacePicture(catalogue.runtime, storage, "prod-1", pngPicture); nil != firstErr {
        t.Fatalf("first: %v", firstErr)
    }

    var waitGroup sync.WaitGroup
    failureList := make(chan error, 256)

    for replacer := 0; replacer < 2; replacer = replacer + 1 {
        waitGroup.Add(1)
        go func() {
            defer waitGroup.Done()

            for round := 0; round < 25; round = round + 1 {
                if _, _, replaceErr := catalogue.product.ReplacePicture(catalogue.runtime, storage, "prod-1", gifPicture); nil != replaceErr {
                    failureList <- replaceErr
                }
            }
        }()
    }

    for reader := 0; reader < 4; reader = reader + 1 {
        waitGroup.Add(1)
        go func() {
            defer waitGroup.Done()

            for round := 0; round < 50; round = round + 1 {
                object, found, openErr := catalogue.product.OpenPicture(catalogue.runtime, storage, "prod-1")
                if nil != openErr || false == found {
                    failureList <- errors.Join(errors.New("a read of a product holding a picture failed"), openErr)

                    continue
                }

                _ = object.Body.Close()
            }
        }()
    }

    waitGroup.Wait()
    close(failureList)

    for failure := range failureList {
        t.Fatalf("expected every read answered with a picture, got %v", failure)
    }
}

func TestProductService_ReplacePictureDeletesTheNewObjectOnlyWhenTheRecordFailedBeforeTheCommit(t *testing.T) {
    for name, beforeTheCommit := range map[string]bool{"before the commit": true, "possibly after the commit": false} {
        catalogue := newCatalogueUnderTest(t, false)
        catalogue.product.productRepository = &failingRecordProductRepository{ProductRepository: catalogue.product.productRepository, beforeTheCommit: beforeTheCommit}
        baseDirectory := t.TempDir()
        storage := melodystorage.NewLocalStorage(baseDirectory, melodystorage.LocalStorageConfig{})

        if _, found, replaceErr := catalogue.product.ReplacePicture(catalogue.runtime, storage, "prod-1", pngPicture); nil == replaceErr || true == found {
            t.Fatalf("%s: expected the failed record answered, got %t, %v", name, found, replaceErr)
        }

        fileCount := countLocalStorageFiles(t, baseDirectory)
        if true == beforeTheCommit && 0 != fileCount {
            t.Fatalf("%s: expected the new object deleted, got %d files", name, fileCount)
        }

        if false == beforeTheCommit {
            warnings := catalogue.logger.recordedWarnings()
            recordContext := melodyloggingcontract.Context{}
            if 1 == len(warnings) {
                recordContext, _ = warnings[0]["context"].(melodyloggingcontract.Context)
            }

            pictureKey, _ := recordContext["pictureKey"].(string)
            if exists, _ := melodystorage.For(exampleTestRuntime(), storage).Exists(pictureKey, melodystoragecontract.StatOptions{}); false == exists || 1 != len(warnings) {
                t.Fatalf("%s: expected the new object kept and journaled with its key, got %d files, %v", name, fileCount, warnings)
            }
        }
    }
}

func TestProductService_ReplacePictureOfAProductCreatedAgainUnderItsIdWritesNoKeyAndDeletesTheNewObject(t *testing.T) {
    catalogue := newCatalogueUnderTest(t, false)
    baseDirectory := t.TempDir()
    storage := melodystorage.NewLocalStorage(baseDirectory, melodystorage.LocalStorageConfig{})

    recreating := &recreatingOnPutStorage{Storage: storage, recreate: func() {
        original, _, _ := catalogue.product.productRepository.FindById(catalogue.runtime, "prod-1")
        if _, _, deleteErr := catalogue.product.productRepository.DeleteById(catalogue.runtime, "prod-1"); nil != deleteErr {
            t.Errorf("delete: %v", deleteErr)
        }

        recreated := *original
        recreated.CreatedAt = original.CreatedAt.Add(time.Second)
        recreated.PictureKey = ""
        if createErr := catalogue.product.productRepository.Create(catalogue.runtime, &recreated); nil != createErr {
            t.Errorf("create: %v", createErr)
        }
    }}

    product, found, replaceErr := catalogue.product.ReplacePicture(catalogue.runtime, recreating, "prod-1", pngPicture)
    if nil != replaceErr || true == found || nil != product {
        t.Fatalf("expected the product created again answered not found, got %+v, %t, %v", product, found, replaceErr)
    }

    if "" != storedPictureKeyOf(t, catalogue, "prod-1") {
        t.Fatalf("expected no key recorded on the product created again")
    }

    assertLocalStorageEmpty(t, baseDirectory)
}

func TestProductService_ReplacePictureStoresTheBytesUnderANewKeyAndDeletesTheReplacedObject(t *testing.T) {
    catalogue := newCatalogueUnderTest(t, false)
    storage := pictureStorageUnderTest(t)

    first, found, firstErr := catalogue.product.ReplacePicture(catalogue.runtime, storage, "prod-1", pngPicture)
    if nil != firstErr || false == found || "" == first.PictureKey || false == strings.HasPrefix(first.PictureKey, ProductPictureKeyFolder("prod-1")) {
        t.Fatalf("expected the picture stored under prod-1's folder, got %+v, %t, %v", first, found, firstErr)
    }

    object, getErr := melodystorage.For(catalogue.runtime, storage).Get(first.PictureKey, melodystoragecontract.GetOptions{})
    if nil != getErr {
        t.Fatalf("get: %v", getErr)
    }
    defer object.Body.Close()
    if "image/png" != object.Info.ContentType {
        t.Fatalf("expected the sniffed type stored, got %q", object.Info.ContentType)
    }

    second, _, secondErr := catalogue.product.ReplacePicture(catalogue.runtime, storage, "prod-1", gifPicture)
    if nil != secondErr || first.PictureKey == second.PictureKey || second.PictureKey != storedPictureKeyOf(t, catalogue, "prod-1") {
        t.Fatalf("expected a new key recorded on the product, got %+v (%v)", second, secondErr)
    }

    assertObjectAbsent(t, storage, first.PictureKey)
}

func TestProductService_ReplacePictureDispatchesTheUpdateAndDropsTheProductsEntriesWhenItFails(t *testing.T) {
    catalogue := newCatalogueUnderTest(t, true)
    storage := pictureStorageUnderTest(t)

    catalogue.prime(t, CacheKeyProductList, CacheKeyProductById("prod-1"))

    product, found, replaceErr := catalogue.product.ReplacePicture(catalogue.runtime, storage, "prod-1", pngPicture)
    if nil != replaceErr || false == found || "" == product.PictureKey {
        t.Fatalf("expected the replacement answered, got %+v, %t, %v", product, found, replaceErr)
    }

    catalogue.assertCommittedDispatchFailure(t, event.EventProductUpdated, "prod-1", CacheKeyProductList, CacheKeyProductById("prod-1"))
}

func TestProductService_ReplacePictureOfAnUnknownProductWritesNoObject(t *testing.T) {
    catalogue := newCatalogueUnderTest(t, false)
    baseDirectory := t.TempDir()
    storage := melodystorage.NewLocalStorage(baseDirectory, melodystorage.LocalStorageConfig{})

    counting := &putCountingStorage{Storage: storage}

    product, found, replaceErr := catalogue.product.ReplacePicture(catalogue.runtime, counting, "prod-absent", pngPicture)
    if nil != replaceErr || true == found || nil != product || 0 != counting.puts {
        t.Fatalf("expected an unknown product answered not found before any put, got %+v, %t, %v, %d puts", product, found, replaceErr, counting.puts)
    }

    assertLocalStorageEmpty(t, baseDirectory)
}

func TestProductService_ReplacePictureOfAProductDeletedBeforeTheRecordDeletesTheNewObject(t *testing.T) {
    catalogue := newCatalogueUnderTest(t, false)
    catalogue.product.productRepository = &vanishingProductRepository{ProductRepository: catalogue.product.productRepository}
    baseDirectory := t.TempDir()
    storage := &putCountingStorage{Storage: melodystorage.NewLocalStorage(baseDirectory, melodystorage.LocalStorageConfig{})}

    product, found, replaceErr := catalogue.product.ReplacePicture(catalogue.runtime, storage, "prod-1", pngPicture)
    if nil != replaceErr || true == found || nil != product || 1 != storage.puts {
        t.Fatalf("expected the vanished product answered not found after its put, got %+v, %t, %v, %d puts", product, found, replaceErr, storage.puts)
    }

    assertLocalStorageEmpty(t, baseDirectory)
}

func TestProductService_ReplacePictureRefusesAnUnsupportedTypeBeforeWriting(t *testing.T) {
    catalogue := newCatalogueUnderTest(t, false)
    baseDirectory := t.TempDir()
    storage := melodystorage.NewLocalStorage(baseDirectory, melodystorage.LocalStorageConfig{})

    if _, _, replaceErr := catalogue.product.ReplacePicture(catalogue.runtime, storage, "prod-1", []byte("<svg/>")); false == errors.Is(replaceErr, ErrProductPictureUnsupportedType) {
        t.Fatalf("expected the type refused, got %v", replaceErr)
    }

    assertLocalStorageEmpty(t, baseDirectory)

    if "" != storedPictureKeyOf(t, catalogue, "prod-1") {
        t.Fatalf("expected no key recorded")
    }
}

func TestProductService_AReplacedPictureTheStoreFailsToDeleteIsJournaledAndTheReplacementStands(t *testing.T) {
    catalogue := newCatalogueUnderTest(t, false)
    storage := pictureStorageUnderTest(t)

    first, _, firstErr := catalogue.product.ReplacePicture(catalogue.runtime, storage, "prod-1", pngPicture)
    if nil != firstErr {
        t.Fatalf("first: %v", firstErr)
    }

    second, found, secondErr := catalogue.product.ReplacePicture(catalogue.runtime, &deleteRefusingStorage{Storage: storage}, "prod-1", gifPicture)
    if nil != secondErr || false == found || second.PictureKey != storedPictureKeyOf(t, catalogue, "prod-1") {
        t.Fatalf("expected the replacement standing, got %+v, %t, %v", second, found, secondErr)
    }

    assertPictureLeftJournaled(t, catalogue, "prod-1", first.PictureKey)
}

func TestProductService_DeleteByIdDeletesThePictureOnceTheProductIsDeleted(t *testing.T) {
    catalogue := newCatalogueUnderTest(t, false)
    storage := pictureStorageUnderTest(t)

    product, _, replaceErr := catalogue.product.ReplacePicture(catalogue.runtime, storage, "prod-1", pngPicture)
    if nil != replaceErr {
        t.Fatalf("replace: %v", replaceErr)
    }

    deleted, deleteErr := catalogue.product.DeleteById(catalogue.runtime, storageSourceOf(storage), "prod-1")
    if nil != deleteErr || false == deleted {
        t.Fatalf("expected the product deleted, got %t, %v", deleted, deleteErr)
    }

    assertObjectAbsent(t, storage, product.PictureKey)
}

func TestProductService_DeleteByIdLeavesAPictureTheStoreCannotDeleteAndJournalsItsKey(t *testing.T) {
    for name, sourceOf := range map[string]func(melodystoragecontract.Storage) ProductPictureStorageSource{
        "a refused delete": func(storage melodystoragecontract.Storage) ProductPictureStorageSource {
            return storageSourceOf(&deleteRefusingStorage{Storage: storage})
        },
        "an unresolved store": func(storage melodystoragecontract.Storage) ProductPictureStorageSource {
            return func() (melodystoragecontract.Storage, error) { return nil, errors.New("the store is unreachable") }
        },
        "no store": func(storage melodystoragecontract.Storage) ProductPictureStorageSource { return nil },
    } {
        catalogue := newCatalogueUnderTest(t, false)
        storage := pictureStorageUnderTest(t)

        product, _, replaceErr := catalogue.product.ReplacePicture(catalogue.runtime, storage, "prod-1", pngPicture)
        if nil != replaceErr {
            t.Fatalf("%s: replace: %v", name, replaceErr)
        }

        deleted, deleteErr := catalogue.product.DeleteById(catalogue.runtime, sourceOf(storage), "prod-1")
        if nil != deleteErr || false == deleted {
            t.Fatalf("%s: expected the product deleted, got %t, %v", name, deleted, deleteErr)
        }

        if exists, _ := melodystorage.For(exampleTestRuntime(), storage).Exists(product.PictureKey, melodystoragecontract.StatOptions{}); false == exists {
            t.Fatalf("%s: expected the picture left in the store", name)
        }

        assertPictureLeftJournaled(t, catalogue, "prod-1", product.PictureKey)
    }
}

func TestProductService_DeleteByIdOfAProductWithoutAPictureResolvesNoStore(t *testing.T) {
    catalogue := newCatalogueUnderTest(t, false)

    resolutions := 0
    source := func() (melodystoragecontract.Storage, error) {
        resolutions = resolutions + 1

        return nil, errors.New("the store is unreachable")
    }

    deleted, deleteErr := catalogue.product.DeleteById(catalogue.runtime, source, "prod-1")
    if nil != deleteErr || false == deleted || 0 != resolutions || 0 != len(catalogue.logger.recordedWarnings()) {
        t.Fatalf("expected the delete answered without resolving the store, got %t, %v, %d resolutions, %v", deleted, deleteErr, resolutions, catalogue.logger.recordedWarnings())
    }
}

func TestProductService_DeleteByIdDropsTheProductsEntryBeforeItDeletesThePicture(t *testing.T) {
    catalogue := newCatalogueUnderTest(t, true)
    storage := &cacheObservingStorage{Storage: pictureStorageUnderTest(t), cache: catalogue.cache, productId: "prod-1"}

    if _, _, replaceErr := catalogue.product.ReplacePicture(catalogue.runtime, storage, "prod-1", pngPicture); nil != replaceErr {
        t.Fatalf("replace: %v", replaceErr)
    }

    catalogue.prime(t, CacheKeyProductById("prod-1"))

    if _, deleteErr := catalogue.product.DeleteById(catalogue.runtime, storageSourceOf(storage), "prod-1"); nil != deleteErr {
        t.Fatalf("delete: %v", deleteErr)
    }

    if 1 != len(storage.heldAtDeleteList) || true == storage.heldAtDeleteList[0] {
        t.Fatalf("expected the product's entry dropped before its picture's delete, got %v", storage.heldAtDeleteList)
    }
}

func assertPictureLeftJournaled(t *testing.T, catalogue *catalogueUnderTest, productId string, pictureKey string) {
    t.Helper()

    warnings := catalogue.logger.recordedWarnings()
    if 1 != len(warnings) {
        t.Fatalf("expected one warning of the left picture, got %v", warnings)
    }

    recordContext, _ := warnings[0]["context"].(melodyloggingcontract.Context)
    if productId != recordContext["productId"] || pictureKey != recordContext["pictureKey"] {
        t.Fatalf("expected the warning to name %s and %s, got %v", productId, pictureKey, warnings[0])
    }
}

func assertLocalStorageEmpty(t *testing.T, baseDirectory string) {
    t.Helper()

    fileList := []string{}
    walkErr := filepath.WalkDir(baseDirectory, func(path string, entry fs.DirEntry, walkErr error) error {
        if nil == walkErr && false == entry.IsDir() {
            fileList = append(fileList, path)
        }

        return walkErr
    })
    if nil != walkErr || 0 != len(fileList) {
        t.Fatalf("expected no object written, got %v (%v)", fileList, walkErr)
    }
}

/* recreatingOnPutStorage deletes the product and creates it again under its id while the picture is put */
type recreatingOnPutStorage struct {
    melodystoragecontract.Storage
    recreate func()
}

func (instance *recreatingOnPutStorage) Put(runtimeInstance melodycontainercontract.Runtime, key string, reader io.Reader, size int64, options melodystoragecontract.PutOptions) error {
    instance.recreate()

    return instance.Storage.Put(runtimeInstance, key, reader, size, options)
}

func countLocalStorageFiles(t *testing.T, baseDirectory string) int {
    t.Helper()

    count := 0
    walkErr := filepath.WalkDir(baseDirectory, func(path string, entry fs.DirEntry, walkErr error) error {
        if nil == walkErr && false == entry.IsDir() {
            count = count + 1
        }

        return walkErr
    })
    if nil != walkErr {
        t.Fatalf("walk: %v", walkErr)
    }

    return count
}
