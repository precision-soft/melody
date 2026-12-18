package product

import (
    "bytes"
    "context"
    "io/fs"
    "mime/multipart"
    nethttp "net/http"
    "net/http/httptest"
    "os"
    "path/filepath"
    "strings"
    "testing"

    melodyawss3 "github.com/precision-soft/melody/integrations/aws/s3/v4"
    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/service"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodystorage "github.com/precision-soft/melody/v4/storage"
    melodystoragecontract "github.com/precision-soft/melody/v4/storage/contract"
)

var pictureBytes = append([]byte("\x89PNG\x0D\x0A\x1A\x0A"), bytes.Repeat([]byte{7}, 64)...)

func pictureUploadRequest(t *testing.T, fieldName string, fileName string, partContentType string, content []byte) *nethttp.Request {
    t.Helper()

    body := &bytes.Buffer{}
    writer := multipart.NewWriter(body)

    if writeErr := writer.WriteField("label", "a field ahead of the picture"); nil != writeErr {
        t.Fatalf("field: %v", writeErr)
    }

    header := make(map[string][]string)
    header["Content-Disposition"] = []string{`form-data; name="` + fieldName + `"; filename="` + fileName + `"`}
    header["Content-Type"] = []string{partContentType}
    part, partErr := writer.CreatePart(header)
    if nil != partErr {
        t.Fatalf("part: %v", partErr)
    }
    _, _ = part.Write(content)
    _ = writer.Close()

    httpRequest := httptest.NewRequest(nethttp.MethodPost, "/products/api/picture/prod-1/", body)
    httpRequest.Header.Set("Content-Type", writer.FormDataContentType())
    httpRequest.Header.Set("Accept", "application/json")

    return httpRequest
}

func pictureReadRequest() *nethttp.Request {
    return httptest.NewRequest(nethttp.MethodGet, "/products/api/picture/prod-1/", nil)
}

var editorRoleList = []string{entity.RoleUser, entity.RoleEditor}

func (instance *productDoorFixture) objectList(t *testing.T) []string {
    t.Helper()

    keyList := []string{}
    walkErr := filepath.WalkDir(instance.pictureDirectory, func(path string, entry fs.DirEntry, walkErr error) error {
        if nil == walkErr && false == entry.IsDir() && false == strings.HasPrefix(entry.Name(), ".melody-storage-") {
            relative, _ := filepath.Rel(instance.pictureDirectory, path)
            keyList = append(keyList, filepath.ToSlash(relative))
        }

        return walkErr
    })
    if nil != walkErr {
        t.Fatalf("walk: %v", walkErr)
    }

    return keyList
}

func (instance *productDoorFixture) upload(t *testing.T, productId string, httpRequest *nethttp.Request) (int, string) {
    t.Helper()

    status, _, body := instance.serve(t, ApiPictureUploadHandler(instance.pictureStorageHandle), httpRequest, editorRoleList, map[string]string{"id": productId})

    return status, body
}

func TestApiPictureUploadHandler_StoresThePictureUnderAKeyTheServerDrawsAndTheReadStreamsIt(t *testing.T) {
    fixture := newProductDoorFixture(t)

    status, body := fixture.upload(t, "prod-1", pictureUploadRequest(t, PictureFormField, "../../prod-2/stolen.png", "text/plain", pictureBytes))
    if nethttp.StatusOK != status || false == strings.Contains(body, `"hasPicture":true`) || true == strings.Contains(body, "product/") {
        t.Fatalf("expected 200 with the product holding a picture and no key, got %d %s", status, body)
    }

    stored, _ := fixture.stored(t, "prod-1")
    if false == strings.HasPrefix(stored.PictureKey, service.ProductPictureKeyFolder("prod-1")) || true == strings.Contains(stored.PictureKey, "stolen") || true == strings.Contains(stored.PictureKey, "..") {
        t.Fatalf("expected a drawn key under prod-1's folder, got %s", stored.PictureKey)
    }

    if objects := fixture.objectList(t); 1 != len(objects) || stored.PictureKey != objects[0] {
        t.Fatalf("expected the one object under the recorded key, got %v", objects)
    }

    readStatus, headers, readBody := fixture.serve(t, ApiPictureReadHandler(fixture.pictureStorageHandle), pictureReadRequest(), editorRoleList, map[string]string{"id": "prod-1"})
    if nethttp.StatusOK != readStatus || false == bytes.Equal(pictureBytes, []byte(readBody)) {
        t.Fatalf("expected the stored bytes streamed, got %d %q", readStatus, readBody)
    }

    if "image/png" != headers.Get("Content-Type") || "private, no-store" != headers.Get("Cache-Control") || "nosniff" != headers.Get("X-Content-Type-Options") {
        t.Fatalf("expected the sniffed type, no-store and nosniff, got %v", headers)
    }
}

func TestApiPictureUploadHandler_AReplacedPicturesObjectIsDeleted(t *testing.T) {
    fixture := newProductDoorFixture(t)

    if status, body := fixture.upload(t, "prod-1", pictureUploadRequest(t, PictureFormField, "a.png", "image/png", pictureBytes)); nethttp.StatusOK != status {
        t.Fatalf("first upload: %d %s", status, body)
    }
    first, _ := fixture.stored(t, "prod-1")

    if status, body := fixture.upload(t, "prod-1", pictureUploadRequest(t, PictureFormField, "b.gif", "image/gif", append([]byte("GIF89a"), 1, 2, 3))); nethttp.StatusOK != status {
        t.Fatalf("second upload: %d %s", status, body)
    }
    second, _ := fixture.stored(t, "prod-1")

    if objects := fixture.objectList(t); first.PictureKey == second.PictureKey || 1 != len(objects) || second.PictureKey != objects[0] {
        t.Fatalf("expected only the new object left, got %v (first %s, second %s)", objects, first.PictureKey, second.PictureKey)
    }
}

func TestApiPictureUploadHandler_RefusesWhatTheBytesDoNotSniffAsAnAllowedImageWhateverTheirName(t *testing.T) {
    fixture := newProductDoorFixture(t)

    for name, content := range map[string][]byte{
        "html": []byte("<html><script>alert(1)</script></html>"),
        "svg":  []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`),
        "text": []byte("just text"),
    } {
        status, body := fixture.upload(t, "prod-1", pictureUploadRequest(t, PictureFormField, "picture.png", "image/png", content))
        if nethttp.StatusUnsupportedMediaType != status {
            t.Fatalf("%s: expected 415, got %d %s", name, status, body)
        }
    }

    if objects := fixture.objectList(t); 0 != len(objects) {
        t.Fatalf("expected no object written, got %v", objects)
    }
}

func TestApiPictureUploadHandler_RefusesAPictureOneBytePastTheBoundBeforeTheStore(t *testing.T) {
    fixture := newProductDoorFixture(t)

    atBound := append(append([]byte{}, pictureBytes...), bytes.Repeat([]byte{7}, service.ProductPictureMaximumBytes-len(pictureBytes))...)

    if status, body := fixture.upload(t, "prod-1", pictureUploadRequest(t, PictureFormField, "a.png", "image/png", append(atBound, 7))); nethttp.StatusRequestEntityTooLarge != status {
        t.Fatalf("expected 413 one byte past the bound, got %d %s", status, body)
    }

    if objects := fixture.objectList(t); 0 != len(objects) {
        t.Fatalf("expected no object written, got %v", objects)
    }

    if status, body := fixture.upload(t, "prod-1", pictureUploadRequest(t, PictureFormField, "a.png", "image/png", atBound)); nethttp.StatusOK != status {
        t.Fatalf("expected a picture at the bound stored, got %d %s", status, body)
    }
}

func TestApiPictureUploadHandler_RefusesABodyWithoutThePicturePart(t *testing.T) {
    fixture := newProductDoorFixture(t)

    if status, body := fixture.upload(t, "prod-1", pictureUploadRequest(t, "file", "a.png", "image/png", pictureBytes)); nethttp.StatusBadRequest != status || false == strings.Contains(body, "picture") {
        t.Fatalf("expected 400 naming the picture part, got %d %s", status, body)
    }

    jsonRequest := httptest.NewRequest(nethttp.MethodPost, "/products/api/picture/prod-1/", strings.NewReader(`{"key":"product/x"}`))
    jsonRequest.Header.Set("Content-Type", "application/json")
    if status, body := fixture.upload(t, "prod-1", jsonRequest); nethttp.StatusBadRequest != status {
        t.Fatalf("expected a json body refused 400, got %d %s", status, body)
    }

    if objects := fixture.objectList(t); 0 != len(objects) {
        t.Fatalf("expected no object written, got %v", objects)
    }
}

func TestApiPictureUploadHandler_AnUnknownIdWritesNoObjectAndATraversingIdStaysInItsOwnFolder(t *testing.T) {
    fixture := newProductDoorFixture(t)

    for _, productId := range []string{"prod-absent", "../prod-absent", "prod-absent/../prod-2"} {
        if status, body := fixture.upload(t, productId, pictureUploadRequest(t, PictureFormField, "a.png", "image/png", pictureBytes)); nethttp.StatusNotFound != status {
            t.Fatalf("%s: expected 404, got %d %s", productId, status, body)
        }
    }

    if objects := fixture.objectList(t); 0 != len(objects) {
        t.Fatalf("expected no object written for an unknown id, got %v", objects)
    }

    seeded, _ := fixture.stored(t, "prod-1")
    traversingIdList := []string{"../prod-1", "prod-1/../prod-2", `..\prod-2`}
    for _, productId := range traversingIdList {
        traversing := *seeded
        traversing.Id = productId
        traversing.PictureKey = ""
        if createErr := fixture.productRepository.Create(exampleTestRuntime(), &traversing); nil != createErr {
            t.Fatalf("create %s: %v", productId, createErr)
        }

        if status, body := fixture.upload(t, productId, pictureUploadRequest(t, PictureFormField, "a.png", "image/png", pictureBytes)); nethttp.StatusOK != status {
            t.Fatalf("%s: expected the product's own picture stored, got %d %s", productId, status, body)
        }

        stored, _ := fixture.stored(t, productId)
        if false == strings.HasPrefix(stored.PictureKey, service.ProductPictureKeyFolder(productId)) || true == strings.Contains(stored.PictureKey, "..") || true == strings.Contains(stored.PictureKey, `\`) {
            t.Fatalf("%s: expected a key under the product's own folder, got %s", productId, stored.PictureKey)
        }
    }

    objects := fixture.objectList(t)
    if len(traversingIdList) != len(objects) {
        t.Fatalf("expected one object per traversing product, got %v", objects)
    }

    for _, key := range objects {
        if false == strings.HasPrefix(key, "product/") || 3 != len(strings.Split(key, "/")) || true == strings.HasPrefix(key, service.ProductPictureKeyFolder("prod-1")) || true == strings.HasPrefix(key, service.ProductPictureKeyFolder("prod-2")) {
            t.Fatalf("expected every object in its own product's folder under product/, got %s", key)
        }
    }
}

func TestApiPictureReadHandler_RefusesAProductWithoutAPictureAndReadsNoOtherProductsKey(t *testing.T) {
    fixture := newProductDoorFixture(t)

    if status, body := fixture.upload(t, "prod-1", pictureUploadRequest(t, PictureFormField, "a.png", "image/png", pictureBytes)); nethttp.StatusOK != status {
        t.Fatalf("upload: %d %s", status, body)
    }

    status, _, body := fixture.serve(t, ApiPictureReadHandler(fixture.pictureStorageHandle), pictureReadRequest(), editorRoleList, map[string]string{"id": "prod-2"})
    if nethttp.StatusNotFound != status || false == strings.Contains(body, "the product has no picture") {
        t.Fatalf("expected prod-2 answered without a picture, got %d %s", status, body)
    }

    status, _, body = fixture.serve(t, ApiPictureReadHandler(fixture.pictureStorageHandle), pictureReadRequest(), editorRoleList, map[string]string{"id": "prod-absent"})
    if nethttp.StatusNotFound != status || false == strings.Contains(body, "not found") {
        t.Fatalf("expected an unknown product 404, got %d %s", status, body)
    }
}

func TestApiPictureDoors_RefuseAViewerWithoutTheEditorRole(t *testing.T) {
    fixture := newProductDoorFixture(t)

    if status, body := fixture.upload(t, "prod-1", pictureUploadRequest(t, PictureFormField, "a.png", "image/png", pictureBytes)); nethttp.StatusOK != status {
        t.Fatalf("upload: %d %s", status, body)
    }

    viewerRoleList := []string{entity.RoleUser}

    if status, _, body := fixture.serve(t, ApiPictureReadHandler(fixture.pictureStorageHandle), pictureReadRequest(), viewerRoleList, map[string]string{"id": "prod-1"}); nethttp.StatusForbidden != status {
        t.Fatalf("expected the read refused 403, got %d %s", status, body)
    }

    before, _ := fixture.stored(t, "prod-1")
    if status, _, body := fixture.serve(t, ApiPictureUploadHandler(fixture.pictureStorageHandle), pictureUploadRequest(t, PictureFormField, "b.png", "image/png", pictureBytes), viewerRoleList, map[string]string{"id": "prod-1"}); nethttp.StatusForbidden != status {
        t.Fatalf("expected the upload refused 403, got %d %s", status, body)
    }

    after, _ := fixture.stored(t, "prod-1")
    if before.PictureKey != after.PictureKey || 1 != len(fixture.objectList(t)) {
        t.Fatalf("expected nothing written by the refused upload")
    }
}

func TestApiDeleteHandler_DeletesTheProductsPicture(t *testing.T) {
    fixture := newProductDoorFixture(t)

    if status, body := fixture.upload(t, "prod-1", pictureUploadRequest(t, PictureFormField, "a.png", "image/png", pictureBytes)); nethttp.StatusOK != status {
        t.Fatalf("upload: %d %s", status, body)
    }

    status, body := fixture.callAt(t, ApiDeleteHandler(fixture.pictureStorageHandle), nethttp.MethodDelete, "/products/api/delete/prod-1/", "", map[string]string{"id": "prod-1"})
    if nethttp.StatusOK != status {
        t.Fatalf("expected the delete answered 200, got %d %s", status, body)
    }

    if objects := fixture.objectList(t); 0 != len(objects) {
        t.Fatalf("expected the picture deleted with the product, got %v", objects)
    }
}

func TestProductPictureDoors_UploadReadReplaceAndDeleteAgainstTheObjectStoreOnLocalstack(t *testing.T) {
    endpoint := os.Getenv("MINIO_ENDPOINT")
    if "" == endpoint {
        t.Skip("MINIO_ENDPOINT not set; skipping the object store live test")
    }

    client, clientErr := melodyawss3.NewClient(endpoint, melodyawss3.Config{AccessKey: os.Getenv("MINIO_ACCESS_KEY"), SecretKey: os.Getenv("MINIO_SECRET_KEY"), Insecure: true})
    if nil != clientErr {
        t.Fatalf("client: %v", clientErr)
    }

    if ensureErr := melodyawss3.EnsureBucket(exampleTestRuntime(), client, "melody-example-test", melodyawss3.EnsureBucketOptions{}); nil != ensureErr {
        t.Fatalf("ensure bucket: %v", ensureErr)
    }

    objectStore := melodyawss3.NewStorage(client, "melody-example-test", melodyawss3.StorageConfig{})

    storageContainer := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    t.Cleanup(func() { _ = storageContainer.CloseWithContext(context.Background()) })
    melodycontainer.MustRegister(
        storageContainer,
        melodystorage.ServiceStorage,
        func(resolver melodycontainercontract.Resolver) (melodystoragecontract.Storage, error) {
            return objectStore, nil
        },
        melodycontainer.RegisterOptions{},
    )

    fixture := newProductDoorFixture(t)
    fixture.pictureStorageHandle = melodycontainer.Lazy[melodystoragecontract.Storage](storageContainer, melodystorage.ServiceStorage)
    bound := melodystorage.For(exampleTestRuntime(), objectStore)

    if status, body := fixture.upload(t, "prod-1", pictureUploadRequest(t, PictureFormField, "../prod-2/a.png", "image/png", pictureBytes)); nethttp.StatusOK != status {
        t.Fatalf("upload: %d %s", status, body)
    }
    first, _ := fixture.stored(t, "prod-1")

    info, statErr := bound.Stat(first.PictureKey, melodystoragecontract.StatOptions{})
    if nil != statErr || int64(len(pictureBytes)) != info.Size || "image/png" != info.ContentType || false == strings.HasPrefix(first.PictureKey, service.ProductPictureKeyFolder("prod-1")) {
        t.Fatalf("expected the picture in the bucket under prod-1's folder, got %+v at %s (%v)", info, first.PictureKey, statErr)
    }

    status, headers, body := fixture.serve(t, ApiPictureReadHandler(fixture.pictureStorageHandle), pictureReadRequest(), editorRoleList, map[string]string{"id": "prod-1"})
    if nethttp.StatusOK != status || false == bytes.Equal(pictureBytes, []byte(body)) || "image/png" != headers.Get("Content-Type") {
        t.Fatalf("expected the bucket's bytes streamed, got %d %v %q", status, headers, body)
    }

    replacement := append([]byte("GIF89a"), bytes.Repeat([]byte{9}, 40)...)
    if status, body := fixture.upload(t, "prod-1", pictureUploadRequest(t, PictureFormField, "b.gif", "image/gif", replacement)); nethttp.StatusOK != status {
        t.Fatalf("replace: %d %s", status, body)
    }
    second, _ := fixture.stored(t, "prod-1")

    if exists, _ := bound.Exists(first.PictureKey, melodystoragecontract.StatOptions{}); true == exists {
        t.Fatalf("expected the replaced object %s deleted from the bucket", first.PictureKey)
    }

    if status, body := fixture.callAt(t, ApiDeleteHandler(fixture.pictureStorageHandle), nethttp.MethodDelete, "/products/api/delete/prod-1/", "", map[string]string{"id": "prod-1"}); nethttp.StatusOK != status {
        t.Fatalf("delete: %d %s", status, body)
    }

    if exists, existsErr := bound.Exists(second.PictureKey, melodystoragecontract.StatOptions{}); nil != existsErr || true == exists {
        t.Fatalf("expected the picture %s deleted from the bucket with its product, got %v (%v)", second.PictureKey, exists, existsErr)
    }
}
