# Logs, metrics and traces

See what the application does in production: find the request that failed, count what matters, and learn where the time goes.

Start from the application of [Installation and first application](INSTALLATION.md). The log says what happened in one request. A metric says how often it happens and how long it takes. A trace shows the steps of one request, one under the other.

## Write to the log

This handler places an order. `pay` stands for a call to a payment provider, and fails for a large amount.

```bash
go get github.com/precision-soft/melody/integrations/opentelemetry/v4@v4.0.0-rc.2
```

Create `order/module.go`:

```go
package order

import (
	"context"
	nethttp "net/http"
	"time"

	melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
	melodyexception "github.com/precision-soft/melody/v4/exception"
	melodyexceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
	melodyhttp "github.com/precision-soft/melody/v4/http"
	melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
	melodykernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
	melodylogging "github.com/precision-soft/melody/v4/logging"
	melodyloggingcontract "github.com/precision-soft/melody/v4/logging/contract"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

type Module struct {
	placed metric.Int64Counter
}

func NewModule(meter metric.Meter) (*Module, error) {
	placed, placedErr := meter.Int64Counter("shop.orders.placed", metric.WithDescription("Orders the shop accepted."))
	if nil != placedErr {
		return nil, placedErr
	}

	return &Module{placed: placed}, nil
}

func (instance *Module) Name() string {
	return "order"
}

func (instance *Module) Description() string {
	return "the orders of the shop"
}

func (instance *Module) RegisterHttpRoutes(kernelInstance melodykernelcontract.Kernel) {
	options := melodyhttpcontract.RouteOptions{Name: "order.place", Methods: []string{nethttp.MethodPost}}
	melodyhttp.HandleJson(kernelInstance.HttpRouter(), "/orders", instance.placeOrder, options, melodyhttp.JsonHandlerConfig{})
}

type placeOrderBody struct {
	Number int64 `json:"number" validate:"greaterThan=0"`
	Amount int64 `json:"amount" validate:"greaterThan=0"`
}

func (instance *Module) placeOrder(runtimeInstance melodycontainercontract.Runtime, request melodyhttpcontract.Request, body placeOrderBody) (melodyhttpcontract.Response, error) {
	ctx := runtimeInstance.Context()

	if payErr := pay(ctx, body.Amount); nil != payErr {
		return nil, payErr
	}

	instance.placed.Add(ctx, 1)
	melodylogging.LoggerMustFromRuntime(runtimeInstance).Info("order placed", melodyloggingcontract.Context{
		"order":   body.Number,
		"traceId": trace.SpanContextFromContext(ctx).TraceID().String(),
	})

	return melodyhttp.JsonResponse(nethttp.StatusCreated, map[string]int64{"number": body.Number})
}

func pay(ctx context.Context, amount int64) error {
	_, span := trace.SpanFromContext(ctx).TracerProvider().Tracer("shop").Start(ctx, "pay")
	defer span.End()

	/* stands for the call to a payment provider, which refuses large amounts */
	time.Sleep(20 * time.Millisecond)
	if 100000 < amount {
		return melodyexception.NewError("the payment provider did not answer", melodyexceptioncontract.Context{"provider": "example-pay", "amount": amount}, nil)
	}

	return nil
}
```

- The logger comes from the runtime, so each record carries the `requestId`. The context holds values under names, which a log tool can search; do not write a password or a card number there.
- Return an error, and do not log it yourself: Melody writes one record for it, with the context of the error.
- The counter is a metric of your own, and `pay` a step of the trace. Without a place to send traces, the span costs nothing and the `traceId` is all zeros.

## Collect metrics and traces

Create `monitoring/module.go`:

```go
package monitoring

import (
	melodyopentelemetry "github.com/precision-soft/melody/integrations/opentelemetry/v4"
	melodyotlp "github.com/precision-soft/melody/integrations/opentelemetry/v4/otlp"
	melodyapplicationcontract "github.com/precision-soft/melody/v4/application/contract"
	melodyconfigcontract "github.com/precision-soft/melody/v4/config/contract"
	melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
	melodysecurity "github.com/precision-soft/melody/v4/security"
	melodysecurityconfig "github.com/precision-soft/melody/v4/security/config"
	melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
	"go.opentelemetry.io/otel/metric"
)

const (
	metricsPath = "/metrics"
	metricsRole = "ROLE_METRICS"
)

func EnvironmentKeys() []melodyconfigcontract.EnvironmentKey {
	return []melodyconfigcontract.EnvironmentKey{
		{Key: "APP_METRICS_TOKEN", Parameter: "shop.metrics.token", Field: "monitoring.APP_METRICS_TOKEN", Secret: true},
		{Key: "APP_TRACES_ENDPOINT", Parameter: "shop.traces.endpoint", Field: "monitoring.APP_TRACES_ENDPOINT"},
	}
}

type Module struct {
	metrics        *melodyopentelemetry.PrometheusMetrics
	measure        melodyhttpcontract.Middleware
	metricsToken   string
	tracesEndpoint string
}

func NewModule(configuration melodyconfigcontract.Configuration) (*Module, error) {
	metrics, metricsErr := melodyopentelemetry.NewPrometheusMetrics(melodyopentelemetry.PrometheusConfig{MeterName: "shop"})
	if nil != metricsErr {
		return nil, metricsErr
	}

	measure, measureErr := melodyopentelemetry.NewMetricsMiddleware(metrics.Meter(), melodyopentelemetry.MetricsMiddlewareConfig{})
	if nil != measureErr {
		return nil, measureErr
	}

	return &Module{
		metrics:        metrics,
		measure:        measure,
		metricsToken:   configuration.MustGet("shop.metrics.token").MustString(),
		tracesEndpoint: configuration.MustGet("shop.traces.endpoint").MustString(),
	}, nil
}

func (instance *Module) Name() string {
	return "monitoring"
}

func (instance *Module) Description() string {
	return "the metrics and the traces of the shop"
}

func (instance *Module) Meter() metric.Meter {
	return instance.metrics.Meter()
}

func (instance *Module) Modules() []melodyapplicationcontract.Module {
	metricsConfig := melodyopentelemetry.ModuleConfig{Middlewares: []melodyhttpcontract.Middleware{instance.measure}}
	if "" != instance.metricsToken {
		metricsConfig.Prometheus = instance.metrics
		metricsConfig.MetricsPath = metricsPath
	}

	modules := []melodyapplicationcontract.Module{melodyopentelemetry.NewModule(metricsConfig)}
	if "" != instance.tracesEndpoint {
		modules = append(modules, melodyotlp.NewModule(melodyotlp.ModuleConfig{
			Endpoint: instance.tracesEndpoint,
			Config:   melodyotlp.Config{Protocol: melodyotlp.ProtocolHttp, ServiceName: "shop", Insecure: true},
		}))
	}

	return modules
}

func (instance *Module) RegisterSecurity(builder *melodysecurityconfig.Builder) {
	if "" == instance.metricsToken {
		return
	}

	scraper := melodysecurity.NewApiKeyHeaderAuthenticator(
		"Bearer "+instance.metricsToken,
		melodysecurity.ApiKeyHeaderAuthenticatorConfig{HeaderName: "Authorization", UserIdentifier: "prometheus", Roles: []string{metricsRole}},
	)

	builder.AddFirewall(
		"metrics",
		melodysecurity.NewSegmentPrefixMatcher(metricsPath),
		melodysecurity.NewAuthenticatorTokenSource(melodysecurity.NewAuthenticatorManager([]melodysecuritycontract.Authenticator{scraper}), melodysecurity.AuthenticatorTokenSourceConfig{Stateless: true}),
		melodysecurityconfig.FirewallConfig{Override: melodysecurityconfig.FirewallOverride{
			AccessControl: melodysecurityconfig.NewAccessControlBuilder().Require(metricsPath, []string{metricsRole}).Build(),
			AccessDecisionManager: melodysecurity.NewAccessDecisionManager(
				melodysecuritycontract.DecisionStrategyAffirmative,
				[]melodysecuritycontract.Voter{melodysecurity.NewRoleVoter(melodysecurity.RoleVoterConfig{})},
				melodysecurity.AccessDecisionManagerConfig{},
			),
		}},
	)
}
```

- `NewMetricsMiddleware` measures every request that reaches a handler; one the firewall refuses is not counted. The module of the traces adds its own middleware.
- `/metrics` tells every route and its traffic, so it asks for a token. Without `APP_METRICS_TOKEN` the page does not exist.
- The first firewall that matches a path decides. If you also use the [Sign in and permissions](SECURITY.md) guide, register this module before `account`.
- `Insecure` sends the traces without TLS. It is for a collector on the same machine; leave it out for any other.

`newApplication` builds the two modules first, since the orders count with the meter of the monitoring. Replace `main.go`:

```go
package main

import (
	"context"
	nethttp "net/http"

	"example.com/shop/monitoring"
	"example.com/shop/order"
	"github.com/precision-soft/melody/v4/application"
	melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
	melodyexception "github.com/precision-soft/melody/v4/exception"
	melodyhttp "github.com/precision-soft/melody/v4/http"
	melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
)

func main() {
	ctx, stop := application.NewSignalContext()
	defer stop()

	newApplication(ctx, application.ApplicationConfig{}).Run()
}

func newApplication(ctx context.Context, applicationConfig application.ApplicationConfig) *application.Application {
	applicationConfig.EnvironmentKeys = monitoring.EnvironmentKeys()
	app := application.NewApplication(ctx, applicationConfig)

	monitoringModule, monitoringErr := monitoring.NewModule(app.Configuration())
	if nil != monitoringErr {
		melodyexception.Panic(melodyexception.FromError(monitoringErr))
	}

	orderModule, orderErr := order.NewModule(monitoringModule.Meter())
	if nil != orderErr {
		melodyexception.Panic(melodyexception.FromError(orderErr))
	}

	app.RegisterModule(monitoringModule)
	app.RegisterModule(orderModule)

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

Put the settings in `.env.local`, and list `.env*.local` in `.gitignore`. The token has at least 32 characters; `openssl rand -hex 32` makes one:

```dotenv
APP_METRICS_TOKEN=0123456789abcdef0123456789abcdef
```

## Find the request that failed

Run `go mod tidy` and `go run .`. In a second terminal, place an order that works and one that fails:

```bash
curl -H 'Content-Type: application/json' -d '{"number":7,"amount":1250}' http://localhost:8080/orders
curl -H 'Content-Type: application/json' -d '{"number":8,"amount":900000}' http://localhost:8080/orders
```

In production the second answer says only `internal server error`; on your machine it also carries the message and the context. Every answer has the id of its request, in the body of an error and in the header `X-Request-Id`, so a user can send it to you. Look for it in the log:

```bash
grep a8e4ff9a-6c40-486c-ae9e-78382e73ef8f var/log/dev.log | grep '"level":"error"'
```

```json
{"message":"controller handler error","level":"error","time":"2026-12-30T14:39:41.687575561Z","context":{"amount":900000,"error":"the payment provider did not answer","method":"POST","path":"/orders","provider":"example-pay","requestId":"a8e4ff9a-6c40-486c-ae9e-78382e73ef8f"}}
```

Each request also leaves a record `request completed`, with its route, status and duration. `MELODY_LOG_LEVEL=info` leaves out the `debug` records, and an empty `MELODY_LOG_PATH` sends the log to the terminal.

## Read the metrics

```bash
curl -H 'Authorization: Bearer 0123456789abcdef0123456789abcdef' http://localhost:8080/metrics
```

Among the lines, shortened here:

```text
http_server_request_duration_seconds_count{http_request_method="POST",http_response_status_code="201",http_route="/orders"} 1
http_server_request_duration_seconds_count{http_request_method="POST",http_response_status_code="500",http_route="/orders"} 1
shop_orders_placed_total 1
```

In the `scrape_configs` of Prometheus, the token goes in `authorization.credentials`.

## Follow a trace

Any collector that speaks OTLP receives the traces. Jaeger shows them in the browser:

```bash
docker run -d --name shop-jaeger -p 127.0.0.1:4318:4318 -p 127.0.0.1:16686:16686 jaegertracing/jaeger:2.23.0
echo 'APP_TRACES_ENDPOINT=127.0.0.1:4318' >> .env.local
go run .
```

Place an order again and open `http://localhost:16686`. After about 5 seconds the service `shop` shows the trace `POST /orders`, with `pay` under it. The record `order placed` holds the same `traceId`, so you can go from the log to the trace. When the collector does not answer, requests go on and the traces are lost. A stop that comes while traces still wait to be sent takes up to 5 seconds, and the log then names the tracer provider.

## Next

- [LOGGING.md](../package/LOGGING.md) covers levels, rotation and what is kept out of the log.
- The [OpenTelemetry module](../../../integrations/opentelemetry/v4/README.md) covers sampling, headers for a hosted collector, and traces that come from a proxy.
- [Deployment](DEPLOYMENT.md) says how to collect the log of a container.
