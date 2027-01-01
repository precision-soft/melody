# Deployment

Build one binary, give it its production settings, run it in a container or as a service, and stop it without losing requests.

Start from the application of [Installation and first application](INSTALLATION.md).

## Know which version runs

Let the build write the version in the binary, and show it in the health answer.

Replace `main.go`:

```go
package main

import (
	"context"
	nethttp "net/http"

	"github.com/precision-soft/melody/v4/application"
	melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
	melodyhttp "github.com/precision-soft/melody/v4/http"
	melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
)

var version = "dev"

func main() {
	ctx, stop := application.NewSignalContext()
	defer stop()

	newApplication(ctx, application.ApplicationConfig{}).Run()
}

func newApplication(ctx context.Context, applicationConfig application.ApplicationConfig) *application.Application {
	applicationConfig.Version = version
	app := application.NewApplication(ctx, applicationConfig)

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
	return melodyhttp.JsonResponse(nethttp.StatusOK, map[string]string{"status": "ok", "version": version})
}
```

```bash
CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=1.0.0" -o app .
./app --version
```

## Write the production settings

Melody does not read the environment variables of the process, so a container or a service receives a file. Create `production.env` on the server, not in version control. The application reads it under the name `.env.local`, beside the binary:

```dotenv
MELODY_ENV=prod
MELODY_SECRET=
MELODY_LOG_PATH=
MELODY_LOG_LEVEL=info
MELODY_HTTP_PUBLIC_URL=https://shop.example.com
MELODY_HTTP_SESSION_COOKIE_SECURE=always
```

- `MELODY_SECRET` signs what the application hands out. In production the application does not start without one of at least 32 bytes. It is left empty above, so a file you forgot to fill is refused: put there the output of `openssl rand -hex 32`, the same on every instance.
- An empty `MELODY_LOG_PATH` sends the log to the terminal, where Docker and systemd collect it. Without `MELODY_LOG_LEVEL` everything is written, down to `debug`.
- Behind a proxy, every client seems to have the address of the proxy. From rc.2 on, set `applicationConfig.HttpKernel.ForwardedHeadersPolicy.TrustForwardedHeaders = true` in `newApplication`, then add `MELODY_HTTP_TRUSTED_PROXIES` with the addresses of your own proxy, for example `10.0.0.0/8`. The application refuses to start with the key and without the Go switch. rc.1 does not know this key and refuses to start with it.

## Run it in a container

Create `Dockerfile`:

```dockerfile
FROM golang:1.26 AS build
WORKDIR /source
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN sed -i 's/^MELODY_ENV=.*/MELODY_ENV=prod/' .env
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=$VERSION" -o /shop/app .
RUN cp .env /shop/.env

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build --chown=nonroot:nonroot /shop /shop
WORKDIR /shop
EXPOSE 8080
ENTRYPOINT ["/shop/app"]
```

Create `.dockerignore`, so that the settings of your machine do not reach the image:

```text
.env*.local
production.env
var
```

`golang:1.26` has to be at least the version on the `go` line of your `go.mod`, or `go mod download` refuses it. A newer Go writes its own version there: use its image, or run `go mod edit -go=1.26.0`, which is all melody needs.

```bash
docker build --build-arg VERSION=1.0.0 -t shop:1.0.0 .
docker run -d --name shop -p 8080:8080 -v "$PWD/production.env:/shop/.env.local:ro" shop:1.0.0
curl http://localhost:8080/health
```

The image runs in production even if you forget the file: it then refuses to start, because `MELODY_SECRET` is missing. Try it once, without `-v`.

Without a container, copy `production.env` beside the binary as `.env.local`.

The file you mount must be readable by the user of the image, whose number is 65532.

## Deploy a new version

1. Run the migrations: `./app db:migrate`, if you use the [Database](DATABASE.md) guide. The old version still runs, so a migration only adds; remove a column one version later.
2. Start the new version and wait until `/health` answers `200`. Both versions are connected to the database now, and each opens at most 50 connections; PostgreSQL admits 100 by default, so raise its limit or lower `MaxOpenConnections` before you run more instances.
3. Stop the old one with `SIGTERM`, as `docker stop` and systemd do. It refuses new connections, finishes the requests it has, and closes the services. Before you kill it, give it more time than `MELODY_HTTP_SHUTDOWN_TIMEOUT` (5 seconds) and `MELODY_TEARDOWN_TIMEOUT` (10 seconds) together, for example `docker stop -t 20 shop`: the 10 seconds `docker stop` waits by default are not enough.

Workers, such as `melody:messagebus:consume` and `melody:outbox:relay`, are the same image with another command. Stop and start them in the same way, but give them longer, for example `docker stop -t 45`: a message the consumer has in hand gets 30 seconds to finish before the services close. The relay cuts the send in hand and gives its row back.

## Check before you open the site

Read the warnings the start writes in the log. Each one names a setting that is risky in production, such as a cache that every instance keeps for itself, and says what to do.

```bash
docker logs shop 2>&1 | grep '"level":"warning"'
```

Of the `debug:` commands, only `debug:router` exists in production. Run the others on your own machine.

## Test it

Create `version_test.go`:

```go
package main

import (
	nethttp "net/http"
	"strings"
	"testing"
)

func TestHealth_SaysWhichVersionRuns(t *testing.T) {
	answer := send(newTestHandler(t), nethttp.MethodGet, "/health", "")

	if false == strings.Contains(answer.Body.String(), `"version":"dev"`) {
		t.Fatalf("expected the version, got %s", answer.Body.String())
	}
}
```

## Next

[APPLICATION.md](../package/APPLICATION.md) describes the start and the stop of the application. The [OpenTelemetry module](../../../integrations/opentelemetry/v4/README.md) sends metrics and traces.
