# Files

Let users upload a document and download it again, first with the files on the disk of the server, then in an S3 bucket.

Start from the application of [Installation and first application](INSTALLATION.md).

## Choose where the files live

Your handlers use a [`Storage`](../../storage/contract/storage.go): a place that keeps a file under a key. The code that uses it stays the same when the place changes.

Create `document/storage.go`:

```go
package document

import (
	melodyconfigcontract "github.com/precision-soft/melody/v4/config/contract"
	melodystorage "github.com/precision-soft/melody/v4/storage"
	melodystoragecontract "github.com/precision-soft/melody/v4/storage/contract"
)

func newStorage(configuration melodyconfigcontract.Configuration) (melodystoragecontract.Storage, error) {
	directory := configuration.Kernel().ProjectDirectory() + "/var/documents"

	return melodystorage.NewLocalStorage(directory, melodystorage.LocalStorageConfig{}), nil
}
```

The folder `var/documents` is made at the first use. Add `var` and `.env*.local` to `.gitignore`.

## Register the storage and the routes

Create `document/module.go`:

```go
package document

import (
	nethttp "net/http"

	melodyapplicationcontract "github.com/precision-soft/melody/v4/application/contract"
	melodybound "github.com/precision-soft/melody/v4/bound"
	melodyconfigcontract "github.com/precision-soft/melody/v4/config/contract"
	melodycontainer "github.com/precision-soft/melody/v4/container"
	melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
	melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
	melodykernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
	melodystorage "github.com/precision-soft/melody/v4/storage"
	melodystoragecontract "github.com/precision-soft/melody/v4/storage/contract"
)

type Module struct {
	configuration melodyconfigcontract.Configuration
}

func NewModule(configuration melodyconfigcontract.Configuration) *Module {
	return &Module{configuration: configuration}
}

func (instance *Module) Name() string {
	return "document"
}

func (instance *Module) Description() string {
	return "the documents of the shop"
}

func (instance *Module) RegisterServices(registrar melodyapplicationcontract.ServiceRegistrar) {
	registrar.RegisterService(
		melodystorage.ServiceStorage,
		func(resolver melodycontainercontract.Resolver) (melodystoragecontract.Storage, error) {
			return newStorage(instance.configuration)
		},
		melodycontainer.RegisterOptions{},
	)
}

func (instance *Module) RegisterHttpRoutes(kernelInstance melodykernelcontract.Kernel) {
	router := kernelInstance.HttpRouter()
	router.Handle("/documents", uploadDocument, melodyhttpcontract.RouteOptions{
		Name:       "document.upload",
		Methods:    []string{nethttp.MethodPost},
		Protection: melodyhttpcontract.RouteProtectionConfig{MaxBodyBytes: melodybound.Of(maxUploadBytes)},
	})
	router.Handle("/documents/:id", downloadDocument, melodyhttpcontract.RouteOptions{
		Name:         "document.download",
		Methods:      []string{nethttp.MethodGet},
		Requirements: map[string]string{"id": "[A-Z2-7]{26}"},
	})
}
```

- A request body is at most 1 MiB in the whole application. `Protection.MaxBodyBytes` raises the limit for the upload alone.
- `Requirements` admits only an id in the form this application gives. Any other path answers `404` before the handler runs.

## Receive a file

Create `document/upload.go`:

```go
package document

import (
	"crypto/rand"
	"errors"
	"io"
	nethttp "net/http"
	"os"
	"slices"

	melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
	melodyexception "github.com/precision-soft/melody/v4/exception"
	melodyhttp "github.com/precision-soft/melody/v4/http"
	melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
	melodystorage "github.com/precision-soft/melody/v4/storage"
	melodystoragecontract "github.com/precision-soft/melody/v4/storage/contract"
)

const (
	maxUploadBytes = 10 * 1024 * 1024
	maxMemoryBytes = 1024 * 1024
)

var acceptedTypes = []string{"application/pdf", "image/jpeg", "image/png"}

func uploadDocument(runtimeInstance melodycontainercontract.Runtime, writer nethttp.ResponseWriter, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
	if formErr := request.HttpRequest().ParseMultipartForm(maxMemoryBytes); nil != formErr {
		return nil, refuseForm(formErr)
	}

	file, header, fileErr := request.HttpRequest().FormFile("file")
	if nil != fileErr {
		return nil, melodyexception.BadRequest("send the document in the field named file")
	}
	defer file.Close()

	start := make([]byte, 512)
	count, readErr := file.ReadAt(start, 0)
	if nil != readErr && io.EOF != readErr {
		return nil, readErr
	}

	contentType := nethttp.DetectContentType(start[:count])
	if false == slices.Contains(acceptedTypes, contentType) {
		return nil, melodyexception.NewHttpException(nethttp.StatusUnsupportedMediaType, "send a PDF, a JPEG or a PNG")
	}

	id := rand.Text()
	documents := melodystorage.MustFromRuntime(runtimeInstance)
	if putErr := documents.Put(documentKey(id), file, header.Size, melodystoragecontract.PutOptions{ContentType: contentType}); nil != putErr {
		return nil, putErr
	}

	return melodyhttp.JsonResponse(nethttp.StatusCreated, map[string]string{"id": id, "contentType": contentType})
}

func refuseForm(formErr error) error {
	switch {
	case errors.Is(formErr, nethttp.ErrNotMultipart):
		return melodyexception.NewHttpException(nethttp.StatusUnsupportedMediaType, "send multipart/form-data")
	case errors.Is(formErr, io.EOF), errors.Is(formErr, io.ErrUnexpectedEOF), errors.Is(formErr, nethttp.ErrMissingBoundary):
		return melodyexception.BadRequest("the form is not complete")
	case errors.Is(formErr, os.ErrDeadlineExceeded):
		return melodyexception.RequestTimeout("the upload takes too long")
	}

	return formErr
}

func documentKey(id string) string {
	return "documents/" + id
}
```

- The first bytes of the file decide its type. The name and the type the client sends can say anything, so the handler reads neither.
- The key is random. A name chosen by the client could replace the file of somebody else.
- `ParseMultipartForm` keeps 1 MiB in memory and the rest in temporary files, which Melody removes at the end of the request.
- `refuseForm` turns the usual broken forms into a `4xx`. A form over the limit is not in the list: Melody answers `413` for it.

## Send it back

Create `document/download.go`:

```go
package document

import (
	nethttp "net/http"
	"strconv"

	melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
	melodyexception "github.com/precision-soft/melody/v4/exception"
	melodyhttp "github.com/precision-soft/melody/v4/http"
	melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
	melodystorage "github.com/precision-soft/melody/v4/storage"
	melodystoragecontract "github.com/precision-soft/melody/v4/storage/contract"
)

func downloadDocument(runtimeInstance melodycontainercontract.Runtime, writer nethttp.ResponseWriter, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
	id, _ := request.Parameter("id")

	object, getErr := melodystorage.MustFromRuntime(runtimeInstance).Get(documentKey(id), melodystoragecontract.GetOptions{})
	if true == melodyexception.ChainIs(getErr, melodystoragecontract.ErrObjectNotFound) {
		return nil, melodyexception.NotFound("no document has this id")
	}
	if nil != getErr {
		return nil, getErr
	}

	response := melodyhttp.EmptyResponse(nethttp.StatusOK)
	response.Headers().Set("Content-Type", object.Info.ContentType)
	response.Headers().Set("Content-Length", strconv.FormatInt(object.Info.Size, 10))
	response.Headers().Set("Content-Disposition", melodyhttp.BuildContentDisposition("attachment", id))
	response.SetBodyReader(object.Body)

	return response, nil
}
```

Melody streams the body and closes it. `attachment` makes the browser save the file instead of opening it on your site.

The module is registered right after `application.NewApplication`. Replace `main.go`:

```go
package main

import (
	"context"
	nethttp "net/http"

	"example.com/shop/document"
	"github.com/precision-soft/melody/v4/application"
	melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
	melodyhttp "github.com/precision-soft/melody/v4/http"
	melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
)

func main() {
	ctx, stop := application.NewSignalContext()
	defer stop()

	newApplication(ctx, application.ApplicationConfig{}).Run()
}

func newApplication(ctx context.Context, applicationConfig application.ApplicationConfig) *application.Application {
	app := application.NewApplication(ctx, applicationConfig)

	app.RegisterModule(document.NewModule(app.Configuration()))

	app.RegisterHttpRoute(
		"/health",
		healthHandler,
		melodyhttpcontract.RouteOptions{Name: "health", Methods: []string{nethttp.MethodGet}},
	)

	return app
}

func healthHandler(
	runtimeInstance melodycontainercontract.Runtime,
	writer nethttp.ResponseWriter,
	request melodyhttpcontract.Request,
) (melodyhttpcontract.Response, error) {
	return melodyhttp.JsonResponse(nethttp.StatusOK, map[string]string{"status": "ok"})
}
```

## Try it

Run `go run .`. In a second terminal, upload a document:

```bash
printf '%%PDF-1.7 a small invoice' > invoice.pdf
curl -F file=@invoice.pdf http://localhost:8080/documents
```

```json
{"contentType":"application/pdf","id":"JTZUFSFTJWFGQI6OQU2WT7XYZ2"}
```

Open `http://localhost:8080/documents/` followed by the id you received: the browser saves the document.

Try what the application refuses: a web page answers `415`, a form without the field `file` `400`, a file over 10 MiB `413`, and an upload that takes more than 15 seconds `408`.

The 15 seconds are `MELODY_HTTP_READ_TIMEOUT`, and a download has the 30 seconds of `MELODY_HTTP_WRITE_TIMEOUT`. Raise them in `.env` when your users have slow connections. A proxy in front of the application has a limit of its own for the size of a body.

Everyone who has an id can download the document. To open it only to its owner, keep the id and the owner in your [database](DATABASE.md), and compare the owner with [the user who is signed in](SECURITY.md).

## Move the files to S3

Files on a disk belong to one server. With several instances, or with a container that is replaced at every deployment, keep them in a bucket. MinIO and other services that speak S3 work too. The documents already in `var/documents` are not copied: upload them under the same keys, `documents/` followed by the id, with their content type.

```bash
go get github.com/precision-soft/melody/integrations/aws/s3/v4@v4.0.0-rc.2
```

Replace `document/storage.go`:

```go
package document

import (
	melodyawss3 "github.com/precision-soft/melody/integrations/aws/s3/v4"
	melodyconfigcontract "github.com/precision-soft/melody/v4/config/contract"
	melodystorage "github.com/precision-soft/melody/v4/storage"
	melodystoragecontract "github.com/precision-soft/melody/v4/storage/contract"
)

func EnvironmentKeys() []melodyconfigcontract.EnvironmentKey {
	return []melodyconfigcontract.EnvironmentKey{
		{Key: "APP_S3_ENDPOINT", Parameter: "shop.s3.endpoint", Field: "document.APP_S3_ENDPOINT"},
		{Key: "APP_S3_REGION", Parameter: "shop.s3.region", Field: "document.APP_S3_REGION"},
		{Key: "APP_S3_BUCKET", Parameter: "shop.s3.bucket", Field: "document.APP_S3_BUCKET"},
		{Key: "APP_S3_ACCESS_KEY", Parameter: "shop.s3.access_key", Field: "document.APP_S3_ACCESS_KEY", Secret: true},
		{Key: "APP_S3_SECRET_KEY", Parameter: "shop.s3.secret_key", Field: "document.APP_S3_SECRET_KEY", Secret: true},
	}
}

func newStorage(configuration melodyconfigcontract.Configuration) (melodystoragecontract.Storage, error) {
	setting := func(name string) string {
		return configuration.MustGet(name).MustString()
	}

	endpoint := setting("shop.s3.endpoint")
	if "" == endpoint {
		return melodystorage.NewLocalStorage(configuration.Kernel().ProjectDirectory()+"/var/documents", melodystorage.LocalStorageConfig{}), nil
	}

	client, clientErr := melodyawss3.NewClient(endpoint, melodyawss3.Config{
		AccessKey: setting("shop.s3.access_key"),
		SecretKey: setting("shop.s3.secret_key"),
		Region:    setting("shop.s3.region"),
	})
	if nil != clientErr {
		return nil, clientErr
	}

	return melodyawss3.NewStorage(client, setting("shop.s3.bucket"), melodyawss3.StorageConfig{}), nil
}
```

The application declares the keys before it starts. Replace `main.go`:

```go
package main

import (
	"context"
	nethttp "net/http"

	"example.com/shop/document"
	"github.com/precision-soft/melody/v4/application"
	melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
	melodyhttp "github.com/precision-soft/melody/v4/http"
	melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
)

func main() {
	ctx, stop := application.NewSignalContext()
	defer stop()

	newApplication(ctx, application.ApplicationConfig{}).Run()
}

func newApplication(ctx context.Context, applicationConfig application.ApplicationConfig) *application.Application {
	applicationConfig.EnvironmentKeys = document.EnvironmentKeys()
	app := application.NewApplication(ctx, applicationConfig)

	app.RegisterModule(document.NewModule(app.Configuration()))

	app.RegisterHttpRoute(
		"/health",
		healthHandler,
		melodyhttpcontract.RouteOptions{Name: "health", Methods: []string{nethttp.MethodGet}},
	)

	return app
}

func healthHandler(
	runtimeInstance melodycontainercontract.Runtime,
	writer nethttp.ResponseWriter,
	request melodyhttpcontract.Request,
) (melodyhttpcontract.Response, error) {
	return melodyhttp.JsonResponse(nethttp.StatusOK, map[string]string{"status": "ok"})
}
```

Create the bucket, keep it private, and put its settings in `.env.local`:

```dotenv
APP_S3_ENDPOINT=s3.eu-central-1.amazonaws.com
APP_S3_REGION=eu-central-1
APP_S3_BUCKET=shop-documents
APP_S3_ACCESS_KEY=
APP_S3_SECRET_KEY=
```

Fill in the two keys, then run `go mod tidy` and `go run .`. The endpoint has no `https://`, and the connection uses TLS; for a local MinIO over http, set `Insecure: true` in `melodyawss3.Config`. Without `APP_S3_ENDPOINT` the files stay on the disk, which is enough for development.

## Next

- [STORAGE.md](../package/STORAGE.md) covers keys, ranges and file modes, and the signed links that let a browser read from the bucket without passing through your application.
- The [S3 module](../../../integrations/aws/s3/v4/README.md) describes its limits, and how it creates a bucket.
- [HTTP.md](../package/HTTP.md) covers files that every visitor may read.
