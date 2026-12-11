package config

import (
    nethttp "net/http"
    "strconv"

    handlerpackage "github.com/precision-soft/melody/v4/.example/handler"
    handleraccesstoken "github.com/precision-soft/melody/v4/.example/handler/accesstoken"
    handlercategory "github.com/precision-soft/melody/v4/.example/handler/category"
    handlercurrency "github.com/precision-soft/melody/v4/.example/handler/currency"
    handlerevent "github.com/precision-soft/melody/v4/.example/handler/event"
    handlerinternalauth "github.com/precision-soft/melody/v4/.example/handler/internalauth"
    handleroutbox "github.com/precision-soft/melody/v4/.example/handler/outbox"
    handlerproduct "github.com/precision-soft/melody/v4/.example/handler/product"
    handlerreport "github.com/precision-soft/melody/v4/.example/handler/report"
    handlersecure "github.com/precision-soft/melody/v4/.example/handler/secure"
    handlertwofactor "github.com/precision-soft/melody/v4/.example/handler/twofactor"
    handleruser "github.com/precision-soft/melody/v4/.example/handler/user"
    "github.com/precision-soft/melody/v4/.example/presenter"
    "github.com/precision-soft/melody/v4/.example/route"
    "github.com/precision-soft/melody/v4/.example/service"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyopenapi "github.com/precision-soft/melody/v4/openapi"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodysession "github.com/precision-soft/melody/v4/session"
)

/* openApiDocumentInfo is read at registration, after Configure stamped the build's version on the module */
func (instance *Module) openApiDocumentInfo() melodyopenapi.Info {
    return melodyopenapi.Info{
        Title:   "Melody Example API",
        Version: instance.applicationVersion,
    }
}

const (
    OpenApiTagProducts   = "products"
    OpenApiTagCategories = "categories"
    OpenApiTagCurrencies = "currencies"
    OpenApiTagUsers      = "users"
    OpenApiTagReports    = "reports"
    OpenApiTagTwoFactor  = "twofactor"
    OpenApiTagTokens     = "tokens"
    OpenApiTagEvents     = "events"
    OpenApiTagOutbox     = "outbox"
    OpenApiTagPlatform   = "platform"
    OpenApiTagPages      = "pages"

    OpenApiSecuritySession  = "session"
    OpenApiSecurityCsrf     = "csrf"
    OpenApiSecurityJwt      = "jwt"
    OpenApiSecurityDevice   = "deviceToken"
    OpenApiSecurityInternal = "internalSignature"
    OpenApiSecurityMetrics  = "metricsBearer"
)

/* MetricsRouteName names the exposition route the opentelemetry module registers for the example */
const MetricsRouteName = "example.metrics"

func openApiSuccess[Payload any](status int) melodyopenapi.ResponseDescription {
    return melodyopenapi.Response[presenter.ApiResponse[Payload]](status)
}

/* openApiRefusals describes each status under the refusal envelope, whose payload is null except where it names the factor to present next */
func openApiRefusals(statuses ...int) []melodyopenapi.ResponseDescription {
    responses := make([]melodyopenapi.ResponseDescription, 0, len(statuses))
    for _, status := range statuses {
        responses = append(responses, melodyopenapi.Response[presenter.ApiResponse[*presenter.RefusalPayload]](status))
    }

    return responses
}

func openApiResponses(success melodyopenapi.ResponseDescription, refusalStatuses ...int) []melodyopenapi.ResponseDescription {
    return append([]melodyopenapi.ResponseDescription{success}, openApiRefusals(refusalStatuses...)...)
}

func openApiSessionRead() []melodyopenapi.SecurityRequirement {
    return []melodyopenapi.SecurityRequirement{{OpenApiSecuritySession: {}}}
}

/* a write on the main firewall presents the session and the csrf token together */
func openApiSessionWrite() []melodyopenapi.SecurityRequirement {
    return []melodyopenapi.SecurityRequirement{{OpenApiSecuritySession: {}, OpenApiSecurityCsrf: {}}}
}

const (
    openApiStatusBadRequest       = nethttp.StatusBadRequest
    openApiStatusUnauthorized     = nethttp.StatusUnauthorized
    openApiStatusForbidden        = nethttp.StatusForbidden
    openApiStatusNotFound         = nethttp.StatusNotFound
    openApiStatusConflict         = nethttp.StatusConflict
    openApiStatusTooLarge         = nethttp.StatusRequestEntityTooLarge
    openApiStatusUnsupportedMedia = nethttp.StatusUnsupportedMediaType
    openApiStatusTooManyRequests  = nethttp.StatusTooManyRequests
)

func (instance *Module) describeOpenApiSecuritySchemes() {
    instance.openApiRegistry.DescribeSecurityScheme(OpenApiSecuritySession, melodyopenapi.SecurityScheme{
        Type:        melodyopenapi.SecuritySchemeTypeApiKey,
        Description: "The session cookie the sign-in door sets.",
        Name:        melodysession.DefaultSessionCookieName,
        In:          melodyopenapi.SecuritySchemeInCookie,
    })

    instance.openApiRegistry.DescribeSecurityScheme(OpenApiSecurityCsrf, melodyopenapi.SecurityScheme{
        Type:        melodyopenapi.SecuritySchemeTypeApiKey,
        Description: "The session's csrf token, read from " + route.CsrfTokenPattern + ", on every write of the main firewall.",
        Name:        melodyhttp.DefaultCsrfHeaderName,
        In:          melodyopenapi.SecuritySchemeInHeader,
    })

    instance.openApiRegistry.DescribeSecurityScheme(OpenApiSecurityJwt, melodyopenapi.SecurityScheme{
        Type:         melodyopenapi.SecuritySchemeTypeHttp,
        Description:  "A signed access token, under " + route.SecurePrefix + ".",
        Scheme:       "bearer",
        BearerFormat: "JWT",
    })

    instance.openApiRegistry.DescribeSecurityScheme(OpenApiSecurityDevice, melodyopenapi.SecurityScheme{
        Type:        melodyopenapi.SecuritySchemeTypeHttp,
        Description: "An opaque device token minted by " + route.AccessTokenIssuePattern + ", under " + route.DevicePrefix + ".",
        Scheme:      "bearer",
    })

    if "" != instance.metricsToken {
        instance.openApiRegistry.DescribeSecurityScheme(OpenApiSecurityMetrics, melodyopenapi.SecurityScheme{
            Type:        melodyopenapi.SecuritySchemeTypeHttp,
            Description: "The scraper's token, APP_METRICS_TOKEN, on " + metricsPath + ".",
            Scheme:      "bearer",
        })
    }

    instance.openApiRegistry.DescribeSecurityScheme(OpenApiSecurityInternal, melodyopenapi.SecurityScheme{
        Type:        melodyopenapi.SecuritySchemeTypeApiKey,
        Description: "The signed internal envelope, under " + route.InternalPrefix + ".",
        Name:        melodysecurity.DefaultHmacHeaderName,
        In:          melodyopenapi.SecuritySchemeInHeader,
    })
}

/* the descriptors bind the handler types themselves, so the document cannot drift from validation; every response is the envelope the presenter writes, except the token doors, which answer their body bare */
func (instance *Module) buildOpenApi() {
    instance.openApiRegistry = melodyopenapi.NewRegistry()

    instance.describeOpenApiSecuritySchemes()
    instance.describeOpenApiPlatform()
    instance.describeOpenApiProducts()
    instance.describeOpenApiCategories()
    instance.describeOpenApiCurrencies()
    instance.describeOpenApiUsers()
    instance.describeOpenApiReports()
    instance.describeOpenApiTokens()
    instance.describeOpenApiEvents()
    instance.describeOpenApiPages()

    if true == instance.catalogueWired {
        instance.describeOpenApiTwoFactor()
        instance.describeOpenApiOutbox()
    }
}

func (instance *Module) describeOpenApiPlatform() {
    instance.openApiRegistry.Describe(route.HealthName, melodyopenapi.Descriptor{
        Summary:   "Report the application's health and version",
        Tags:      []string{OpenApiTagPlatform},
        Responses: []melodyopenapi.ResponseDescription{openApiSuccess[handlerpackage.HealthPayload](nethttp.StatusOK)},
    })

    instance.openApiRegistry.Describe(route.OpenApiName, melodyopenapi.Descriptor{
        Summary:     "Read this document",
        Description: "Granted to an administrator alone, since it lists every path.",
        Tags:        []string{OpenApiTagPlatform},
        Security:    openApiSessionRead(),
        Responses:   openApiRefusals(openApiStatusUnauthorized, openApiStatusForbidden),
    })

    /* public only while no scraper token is configured, which the boot names as a warning */
    var metricsSecurity []melodyopenapi.SecurityRequirement
    metricsRefusals := []melodyopenapi.ResponseDescription{}
    if "" != instance.metricsToken {
        metricsSecurity = []melodyopenapi.SecurityRequirement{{OpenApiSecurityMetrics: {}}}
        metricsRefusals = openApiRefusals(openApiStatusUnauthorized, openApiStatusForbidden)
    }

    instance.openApiRegistry.Describe(MetricsRouteName, melodyopenapi.Descriptor{
        Summary:     "Expose the metrics in the prometheus text format",
        Description: "Answered in the prometheus exposition format, not the envelope.",
        Tags:        []string{OpenApiTagPlatform},
        Security:    metricsSecurity,
        Responses:   metricsRefusals,
    })

    instance.openApiRegistry.Describe(route.WebsocketName, melodyopenapi.Descriptor{
        Summary:     "Follow the catalogue notifications over a websocket",
        Description: "An editor's session upgrades the connection; the query parameter topic names the stream.",
        Tags:        []string{OpenApiTagEvents},
        Security:    openApiSessionRead(),
        Responses:   openApiRefusals(openApiStatusUnauthorized, openApiStatusForbidden, openApiStatusTooManyRequests),
    })

    instance.openApiRegistry.Describe(route.RoutesName, melodyopenapi.Descriptor{
        Summary:     "List the routes the caller may generate",
        Description: "An anonymous caller reads the public routes; a signed-in one the frontend routes too.",
        Tags:        []string{OpenApiTagPlatform},
        Responses:   []melodyopenapi.ResponseDescription{openApiSuccess[handlerpackage.RouteListing](nethttp.StatusOK)},
    })

    instance.openApiRegistry.Describe(route.PlatformCheckName, melodyopenapi.Descriptor{
        Summary:     "Check the distributed lock and the object storage",
        Description: "Answers its body bare, 409 while another check holds the lock.",
        Tags:        []string{OpenApiTagPlatform},
        Security:    openApiSessionRead(),
        Responses: append(
            []melodyopenapi.ResponseDescription{
                melodyopenapi.Response[handlerpackage.PlatformCheckResponse](nethttp.StatusOK),
                melodyopenapi.Response[handlerpackage.PlatformCheckBusyResponse](openApiStatusConflict),
            },
            openApiRefusals(openApiStatusTooManyRequests)...,
        ),
    })

    instance.openApiRegistry.Describe(route.SecureMeName, melodyopenapi.Descriptor{
        Summary:   "Read the principal of a signed access token",
        Tags:      []string{OpenApiTagTokens},
        Security:  []melodyopenapi.SecurityRequirement{{OpenApiSecurityJwt: {}}},
        Responses: openApiResponses(openApiSuccess[handlersecure.MePayload](nethttp.StatusOK), openApiStatusUnauthorized, openApiStatusForbidden),
    })

    instance.openApiRegistry.Describe(route.DeviceIdentityName, melodyopenapi.Descriptor{
        Summary:   "Read the account behind a device token",
        Tags:      []string{OpenApiTagTokens},
        Security:  []melodyopenapi.SecurityRequirement{{OpenApiSecurityDevice: {}}},
        Responses: openApiResponses(openApiSuccess[handlersecure.MePayload](nethttp.StatusOK), openApiStatusUnauthorized, openApiStatusForbidden),
    })

    instance.openApiRegistry.Describe(route.InternalWhoamiName, melodyopenapi.Descriptor{
        Summary:   "Read the calling service and the actor it signs for",
        Tags:      []string{OpenApiTagTokens},
        Security:  []melodyopenapi.SecurityRequirement{{OpenApiSecurityInternal: {}}},
        Responses: openApiResponses(openApiSuccess[handlerinternalauth.WhoamiPayload](nethttp.StatusOK), openApiStatusUnauthorized, openApiStatusForbidden),
    })
}

func (instance *Module) describeOpenApiProducts() {
    instance.openApiRegistry.Describe(route.ProductsApiCreateName, melodyopenapi.Descriptor{
        Summary:     "Create a product",
        Description: "An id already taken answers 409.",
        Tags:        []string{OpenApiTagProducts},
        RequestType: melodyopenapi.TypeOf[handlerproduct.CreateProductRequest](),
        Security:    openApiSessionWrite(),
        Responses:   openApiResponses(openApiSuccess[handlerproduct.ProductResponse](nethttp.StatusCreated), openApiStatusBadRequest, openApiStatusUnauthorized, openApiStatusForbidden, openApiStatusConflict, openApiStatusUnsupportedMedia, openApiStatusTooManyRequests),
    })

    instance.openApiRegistry.Describe(route.ProductsApiReadAllName, melodyopenapi.Descriptor{
        Summary:   "List the products",
        Tags:      []string{OpenApiTagProducts},
        Security:  openApiSessionRead(),
        Responses: openApiResponses(openApiSuccess[handlerproduct.ProductList](nethttp.StatusOK), openApiStatusUnauthorized, openApiStatusForbidden),
    })

    instance.openApiRegistry.Describe(route.ProductsApiReadName, melodyopenapi.Descriptor{
        Summary:     "Read a product with the categories and currencies its form offers",
        Description: "The query parameter currency converts the price; an unknown currency answers 400.",
        Tags:        []string{OpenApiTagProducts},
        Security:    openApiSessionRead(),
        Responses:   openApiResponses(openApiSuccess[handlerproduct.ReadResponse](nethttp.StatusOK), openApiStatusBadRequest, openApiStatusUnauthorized, openApiStatusForbidden, openApiStatusNotFound),
    })

    instance.openApiRegistry.Describe(route.ProductsApiUpdateName, melodyopenapi.Descriptor{
        Summary:     "Update a product",
        Description: "The body carries the updatedAt the editor read; a product another editor saved since answers 409 and is left as that editor saved it.",
        Tags:        []string{OpenApiTagProducts},
        RequestType: melodyopenapi.TypeOf[handlerproduct.UpdateProductRequest](),
        Security:    openApiSessionWrite(),
        Responses:   openApiResponses(openApiSuccess[handlerproduct.ProductResponse](nethttp.StatusOK), openApiStatusBadRequest, openApiStatusUnauthorized, openApiStatusForbidden, openApiStatusNotFound, openApiStatusConflict, openApiStatusUnsupportedMedia, openApiStatusTooManyRequests),
    })

    instance.openApiRegistry.Describe(route.ProductsApiDeleteName, melodyopenapi.Descriptor{
        Summary:   "Delete a product and its picture",
        Tags:      []string{OpenApiTagProducts},
        Security:  openApiSessionWrite(),
        Responses: openApiResponses(openApiSuccess[presenter.DeletionPayload](nethttp.StatusOK), openApiStatusBadRequest, openApiStatusUnauthorized, openApiStatusForbidden, openApiStatusNotFound, openApiStatusTooManyRequests),
    })

    /* a multipart body, which no json schema derives from a type */
    instance.openApiRegistry.Describe(route.ProductsApiPictureUploadName, melodyopenapi.Descriptor{
        Summary:     "Replace a product's picture",
        Description: "The multipart part named " + handlerproduct.PictureFormField + ", a gif, jpeg, png or webp image as its bytes read, at most " + strconv.Itoa(service.ProductPictureMaximumBytes) + " bytes: a larger picture or a body past the route's cap is answered 413, any other type 415, a body without the part 400, an unknown product 404.",
        Tags:        []string{OpenApiTagProducts},
        Security:    openApiSessionWrite(),
        RequestBody: &melodyopenapi.RequestBody{
            Required: true,
            Content: map[string]melodyopenapi.MediaType{
                "multipart/form-data": {Schema: &melodyopenapi.Schema{
                    Type:       "object",
                    Properties: map[string]*melodyopenapi.Schema{handlerproduct.PictureFormField: {Type: "string", Format: "binary"}},
                    Required:   []string{handlerproduct.PictureFormField},
                }},
            },
        },
        Responses: openApiResponses(openApiSuccess[handlerproduct.ProductResponse](nethttp.StatusOK), openApiStatusBadRequest, openApiStatusUnauthorized, openApiStatusForbidden, openApiStatusNotFound, openApiStatusTooLarge, openApiStatusUnsupportedMedia, openApiStatusTooManyRequests),
    })

    /* the picture's own bytes, which no json schema describes */
    instance.openApiRegistry.Describe(route.ProductsApiPictureReadName, melodyopenapi.Descriptor{
        Summary:     "Read a product's picture",
        Description: "The stored image under its own content type; a product without a picture answers 404.",
        Tags:        []string{OpenApiTagProducts},
        Security:    openApiSessionRead(),
        Responses:   openApiRefusals(openApiStatusBadRequest, openApiStatusUnauthorized, openApiStatusForbidden, openApiStatusNotFound),
    })
}

func (instance *Module) describeOpenApiCategories() {
    instance.openApiRegistry.Describe(route.CategoriesApiReadAllName, melodyopenapi.Descriptor{
        Summary:   "List the categories",
        Tags:      []string{OpenApiTagCategories},
        Security:  openApiSessionRead(),
        Responses: openApiResponses(openApiSuccess[handlercategory.CategoryList](nethttp.StatusOK), openApiStatusUnauthorized, openApiStatusForbidden),
    })

    instance.openApiRegistry.Describe(route.CategoriesApiCreateName, melodyopenapi.Descriptor{
        Summary:     "Create a category",
        Description: "An id already taken answers 409.",
        Tags:        []string{OpenApiTagCategories},
        RequestType: melodyopenapi.TypeOf[handlercategory.CreateCategoryRequest](),
        Security:    openApiSessionWrite(),
        Responses:   openApiResponses(openApiSuccess[handlercategory.CategoryResponse](nethttp.StatusCreated), openApiStatusBadRequest, openApiStatusUnauthorized, openApiStatusForbidden, openApiStatusConflict, openApiStatusUnsupportedMedia, openApiStatusTooManyRequests),
    })

    instance.openApiRegistry.Describe(route.CategoriesApiUpdateName, melodyopenapi.Descriptor{
        Summary:     "Rename a category",
        Tags:        []string{OpenApiTagCategories},
        RequestType: melodyopenapi.TypeOf[handlercategory.UpdateCategoryRequest](),
        Security:    openApiSessionWrite(),
        Responses:   openApiResponses(openApiSuccess[handlercategory.CategoryResponse](nethttp.StatusOK), openApiStatusBadRequest, openApiStatusUnauthorized, openApiStatusForbidden, openApiStatusNotFound, openApiStatusUnsupportedMedia, openApiStatusTooManyRequests),
    })

    instance.openApiRegistry.Describe(route.CategoriesApiDeleteName, melodyopenapi.Descriptor{
        Summary:     "Delete a category",
        Description: "Refused with 409 while a product sits in the category.",
        Tags:        []string{OpenApiTagCategories},
        Security:    openApiSessionWrite(),
        Responses:   openApiResponses(openApiSuccess[presenter.DeletionPayload](nethttp.StatusOK), openApiStatusBadRequest, openApiStatusUnauthorized, openApiStatusForbidden, openApiStatusNotFound, openApiStatusConflict, openApiStatusTooManyRequests),
    })
}

func (instance *Module) describeOpenApiCurrencies() {
    instance.openApiRegistry.Describe(route.CurrenciesApiReadAllName, melodyopenapi.Descriptor{
        Summary:   "List the currencies with their rates",
        Tags:      []string{OpenApiTagCurrencies},
        Security:  openApiSessionRead(),
        Responses: openApiResponses(openApiSuccess[handlercurrency.CurrencyList](nethttp.StatusOK), openApiStatusUnauthorized, openApiStatusForbidden),
    })

    instance.openApiRegistry.Describe(route.CurrenciesApiCreateName, melodyopenapi.Descriptor{
        Summary:     "Create a currency",
        Description: "An id or a code already taken answers 409.",
        Tags:        []string{OpenApiTagCurrencies},
        RequestType: melodyopenapi.TypeOf[handlercurrency.CreateCurrencyRequest](),
        Security:    openApiSessionWrite(),
        Responses:   openApiResponses(openApiSuccess[handlercurrency.CurrencyResponse](nethttp.StatusCreated), openApiStatusBadRequest, openApiStatusUnauthorized, openApiStatusForbidden, openApiStatusConflict, openApiStatusUnsupportedMedia, openApiStatusTooManyRequests),
    })

    instance.openApiRegistry.Describe(route.CurrenciesApiUpdateName, melodyopenapi.Descriptor{
        Summary:     "Rename a currency",
        Description: "A code another currency holds answers 409.",
        Tags:        []string{OpenApiTagCurrencies},
        RequestType: melodyopenapi.TypeOf[handlercurrency.UpdateCurrencyRequest](),
        Security:    openApiSessionWrite(),
        Responses:   openApiResponses(openApiSuccess[handlercurrency.CurrencyResponse](nethttp.StatusOK), openApiStatusBadRequest, openApiStatusUnauthorized, openApiStatusForbidden, openApiStatusNotFound, openApiStatusConflict, openApiStatusUnsupportedMedia, openApiStatusTooManyRequests),
    })

    instance.openApiRegistry.Describe(route.CurrenciesApiDeleteName, melodyopenapi.Descriptor{
        Summary:     "Delete a currency",
        Description: "Refused with 409 while a product is priced in the currency.",
        Tags:        []string{OpenApiTagCurrencies},
        Security:    openApiSessionWrite(),
        Responses:   openApiResponses(openApiSuccess[presenter.DeletionPayload](nethttp.StatusOK), openApiStatusBadRequest, openApiStatusUnauthorized, openApiStatusForbidden, openApiStatusNotFound, openApiStatusConflict, openApiStatusTooManyRequests),
    })
}

func (instance *Module) describeOpenApiUsers() {
    instance.openApiRegistry.Describe(route.UsersApiCreateName, melodyopenapi.Descriptor{
        Summary:     "Create an account",
        Tags:        []string{OpenApiTagUsers},
        RequestType: melodyopenapi.TypeOf[handleruser.CreateUserRequest](),
        Security:    openApiSessionWrite(),
        Responses:   openApiResponses(openApiSuccess[handleruser.UserResponse](nethttp.StatusCreated), openApiStatusBadRequest, openApiStatusUnauthorized, openApiStatusForbidden, openApiStatusUnsupportedMedia, openApiStatusTooManyRequests),
    })

    instance.openApiRegistry.Describe(route.UsersApiReadAllName, melodyopenapi.Descriptor{
        Summary:   "List the accounts",
        Tags:      []string{OpenApiTagUsers},
        Security:  openApiSessionRead(),
        Responses: openApiResponses(openApiSuccess[handleruser.UserList](nethttp.StatusOK), openApiStatusUnauthorized, openApiStatusForbidden),
    })

    instance.openApiRegistry.Describe(route.UsersApiReadName, melodyopenapi.Descriptor{
        Summary:   "Read an account",
        Tags:      []string{OpenApiTagUsers},
        Security:  openApiSessionRead(),
        Responses: openApiResponses(openApiSuccess[handleruser.UserResponse](nethttp.StatusOK), openApiStatusBadRequest, openApiStatusUnauthorized, openApiStatusForbidden, openApiStatusNotFound),
    })

    instance.openApiRegistry.Describe(route.UsersApiUpdateName, melodyopenapi.Descriptor{
        Summary:     "Update an account",
        Description: "Another administrator's account is refused with 403; a change saved whose tokens could not be revoked answers 500 saying so.",
        Tags:        []string{OpenApiTagUsers},
        RequestType: melodyopenapi.TypeOf[handleruser.UpdateUserRequest](),
        Security:    openApiSessionWrite(),
        Responses:   openApiResponses(openApiSuccess[handleruser.UserResponse](nethttp.StatusOK), openApiStatusBadRequest, openApiStatusUnauthorized, openApiStatusForbidden, openApiStatusNotFound, openApiStatusUnsupportedMedia, openApiStatusTooManyRequests, nethttp.StatusInternalServerError),
    })

    instance.openApiRegistry.Describe(route.UsersApiDeleteName, melodyopenapi.Descriptor{
        Summary:     "Delete an account",
        Description: "Another administrator's account is refused with 403; a deletion saved whose tokens could not be revoked answers 500 saying so.",
        Tags:        []string{OpenApiTagUsers},
        Security:    openApiSessionWrite(),
        Responses:   openApiResponses(openApiSuccess[presenter.DeletionPayload](nethttp.StatusOK), openApiStatusBadRequest, openApiStatusUnauthorized, openApiStatusForbidden, openApiStatusNotFound, openApiStatusTooManyRequests, nethttp.StatusInternalServerError),
    })
}

func (instance *Module) describeOpenApiReports() {
    instance.openApiRegistry.Describe(route.ReportsApiHistoryName, melodyopenapi.Descriptor{
        Summary:     "Read the current catalogue reading and the archive",
        Description: "The query parameter limit caps the readings; a limit that is not a positive number answers 400.",
        Tags:        []string{OpenApiTagReports},
        Security:    openApiSessionRead(),
        Responses:   openApiResponses(openApiSuccess[handlerreport.HistoryResponse](nethttp.StatusOK), openApiStatusBadRequest, openApiStatusUnauthorized, openApiStatusForbidden),
    })

    /* a csv attachment, which no json schema describes */
    instance.openApiRegistry.Describe(route.ReportsApiExportName, melodyopenapi.Descriptor{
        Summary:     "Export the reading archive",
        Description: "The readings of the history door, newest first under the same limit, as a text/csv attachment named catalog-readings-<date>.csv.",
        Tags:        []string{OpenApiTagReports},
        Security:    openApiSessionRead(),
        Responses:   openApiRefusals(openApiStatusBadRequest, openApiStatusUnauthorized, openApiStatusForbidden),
    })
}

func (instance *Module) describeOpenApiTokens() {
    instance.openApiRegistry.Describe(route.AccessTokenIssueName, melodyopenapi.Descriptor{
        Summary:     "Mint a device token for the signed-in account",
        Description: "Answers its body bare.",
        Tags:        []string{OpenApiTagTokens},
        Security:    openApiSessionWrite(),
        Responses:   openApiResponses(melodyopenapi.Response[handleraccesstoken.IssuedToken](nethttp.StatusCreated), openApiStatusBadRequest, openApiStatusUnauthorized, openApiStatusForbidden, openApiStatusUnsupportedMedia, openApiStatusTooManyRequests),
    })

    instance.openApiRegistry.Describe(route.AccessTokenRevokeDeviceName, melodyopenapi.Descriptor{
        Summary:     "Revoke the caller's tokens of one device",
        Description: "Answers its body bare.",
        Tags:        []string{OpenApiTagTokens},
        Security:    openApiSessionWrite(),
        Responses:   openApiResponses(melodyopenapi.Response[handleraccesstoken.Revocation](nethttp.StatusOK), openApiStatusBadRequest, openApiStatusUnauthorized, openApiStatusForbidden, openApiStatusUnsupportedMedia, openApiStatusTooManyRequests),
    })

    instance.openApiRegistry.Describe(route.AccessTokenRevokeUserName, melodyopenapi.Descriptor{
        Summary:     "Revoke every token of an account",
        Description: "Answers its body bare; an identifier no account ever held answers 400, a deleted account's tokens are revoked.",
        Tags:        []string{OpenApiTagTokens},
        Security:    openApiSessionWrite(),
        Responses:   openApiResponses(melodyopenapi.Response[handleraccesstoken.Revocation](nethttp.StatusOK), openApiStatusBadRequest, openApiStatusUnauthorized, openApiStatusForbidden, openApiStatusUnsupportedMedia, openApiStatusTooManyRequests),
    })
}

func (instance *Module) describeOpenApiEvents() {
    instance.openApiRegistry.Describe(route.EventsStreamName, melodyopenapi.Descriptor{
        Summary:     "Follow the catalogue notifications as server-sent events",
        Description: "A text/event-stream; the query parameter topic names the stream.",
        Tags:        []string{OpenApiTagEvents},
        Security:    openApiSessionRead(),
        Responses:   openApiRefusals(openApiStatusUnauthorized, openApiStatusForbidden, openApiStatusTooManyRequests),
    })

    instance.openApiRegistry.Describe(route.EventsPublishName, melodyopenapi.Descriptor{
        Summary:     "Publish a catalogue notification",
        Description: "The query parameters topic and message name the stream and the text.",
        Tags:        []string{OpenApiTagEvents},
        Security:    openApiSessionWrite(),
        Responses:   openApiResponses(openApiSuccess[handlerevent.PublishResponse](nethttp.StatusAccepted), openApiStatusUnauthorized, openApiStatusForbidden, openApiStatusTooManyRequests),
    })
}

func (instance *Module) describeOpenApiTwoFactor() {
    instance.openApiRegistry.Describe(route.TwoFactorEnrollName, melodyopenapi.Descriptor{
        Summary:     "Start a second-factor set-up",
        Description: "The body carries the current password; replacing an active factor also asks for a code of it, 401 with the factor to present.",
        Tags:        []string{OpenApiTagTwoFactor},
        RequestType: melodyopenapi.TypeOf[handlertwofactor.EnrollRequest](),
        Security:    openApiSessionWrite(),
        Responses:   openApiResponses(openApiSuccess[handlertwofactor.EnrollPayload](nethttp.StatusOK), openApiStatusBadRequest, openApiStatusUnauthorized, openApiStatusForbidden, openApiStatusTooManyRequests),
    })

    instance.openApiRegistry.Describe(route.TwoFactorConfirmName, melodyopenapi.Descriptor{
        Summary:     "Confirm the pending set-up with a code",
        Description: "The code travels in the " + melodysecurity.DefaultTotpCodeHeaderName + " header; no pending set-up answers 409.",
        Tags:        []string{OpenApiTagTwoFactor},
        Security:    openApiSessionWrite(),
        Responses:   openApiResponses(openApiSuccess[handlertwofactor.ConfirmPayload](nethttp.StatusOK), openApiStatusBadRequest, openApiStatusUnauthorized, openApiStatusForbidden, openApiStatusConflict, openApiStatusTooManyRequests),
    })

    instance.openApiRegistry.Describe(route.TwoFactorStatusName, melodyopenapi.Descriptor{
        Summary:   "Read whether the caller has a second factor",
        Tags:      []string{OpenApiTagTwoFactor},
        Security:  openApiSessionRead(),
        Responses: openApiResponses(openApiSuccess[handlertwofactor.StatusPayload](nethttp.StatusOK), openApiStatusUnauthorized),
    })

    instance.openApiRegistry.Describe(route.TwoFactorVerifyName, melodyopenapi.Descriptor{
        Summary:     "Verify a code",
        Description: "The code travels in the " + melodysecurity.DefaultTotpCodeHeaderName + " header; a recovery code in the " + melodysecurity.DefaultTotpRecoveryHeaderName + " header is refused 400, since it is redeemed at sign-in or to replace an enrollment.",
        Tags:        []string{OpenApiTagTwoFactor},
        Security:    openApiSessionWrite(),
        Responses:   openApiResponses(openApiSuccess[handlertwofactor.VerifyPayload](nethttp.StatusOK), openApiStatusBadRequest, openApiStatusUnauthorized, openApiStatusForbidden, openApiStatusTooManyRequests),
    })
}

func (instance *Module) describeOpenApiOutbox() {
    instance.openApiRegistry.Describe(route.OutboxRelayName, melodyopenapi.Descriptor{
        Summary:   "Relay the pending outbox messages once",
        Tags:      []string{OpenApiTagOutbox},
        Security:  openApiSessionWrite(),
        Responses: openApiResponses(openApiSuccess[handleroutbox.RelayResponse](nethttp.StatusOK), openApiStatusUnauthorized, openApiStatusForbidden, openApiStatusTooManyRequests),
    })

    instance.openApiRegistry.Describe(route.OutboxStatusName, melodyopenapi.Descriptor{
        Summary:   "Count the outbox messages per status",
        Tags:      []string{OpenApiTagOutbox},
        Security:  openApiSessionRead(),
        Responses: openApiResponses(openApiSuccess[handleroutbox.StatusCounts](nethttp.StatusOK), openApiStatusUnauthorized, openApiStatusForbidden),
    })
}

/* the pages answer html, which the document names in the description alone */
func (instance *Module) describeOpenApiPages() {
    pageList := []struct {
        routeName string
        summary   string
    }{
        {route.LoginPageName, "The sign-in page"},
        {route.CataloguePageName, "The catalogue page"},
        {route.CatalogueLocalizedPageName, "The catalogue page in a locale"},
        {route.ProductsListPageName, "The product list page"},
        {route.ProductsCreatePageName, "The product creation page"},
        {route.ProductsUpdatePageName, "The product edit page"},
        {route.UsersListPageName, "The account list page"},
        {route.UsersCreatePageName, "The account creation page"},
        {route.UsersUpdatePageName, "The account edit page"},
    }

    if true == instance.catalogueWired {
        pageList = append(pageList, struct {
            routeName string
            summary   string
        }{route.TwoFactorPageName, "The second-factor page"})
    }

    for _, pageEntry := range pageList {
        descriptor := melodyopenapi.Descriptor{
            Summary:     pageEntry.summary,
            Description: "An html page.",
            Tags:        []string{OpenApiTagPages},
        }
        if route.LoginPageName != pageEntry.routeName {
            descriptor.Security = openApiSessionRead()
        }

        instance.openApiRegistry.Describe(pageEntry.routeName, descriptor)
    }
}
