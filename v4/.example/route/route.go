package route

const (
    LoginPageName    = "example.login.page"
    LoginPagePattern = "/login/"

    /* the firewall serves the two doors; no route may claim their paths */
    LoginDoorName    = "example.login.check"
    LoginDoorPattern = "/login/check/"

    LogoutName    = "example.logout"
    LogoutPattern = "/logout/"

    /* the main firewall answers its session's csrf token here, to GET, for a client that renders no page to carry it */
    CsrfTokenName    = "example.csrf.token"
    CsrfTokenPattern = "/csrf/token/"

    HealthName    = "example.health"
    HealthPattern = "/health"

    OpenApiName    = "example.openapi"
    OpenApiPattern = "/openapi.json"

    PlatformCheckName    = "example.platform.check"
    PlatformCheckPattern = "/platform/check"

    OutboxRelayName    = "example.outbox.relay"
    OutboxRelayPattern = "/outbox/relay"

    OutboxStatusName    = "example.outbox.status"
    OutboxStatusPattern = "/outbox/status"

    RoutesName    = "example.routes"
    RoutesPattern = "/routes/"

    /* the websocket module serves the catalogue notification hub under this name; a page reaches it through the generated path */
    WebsocketName    = "example.websocket"
    WebsocketPattern = "/ws"

    /* the landing of an account whose role opens none of the editing pages */
    CataloguePageName    = "example.catalogue.page"
    CataloguePagePattern = "/catalogue/"

    CatalogueLocalizedPageName = "example.catalogue.page.localized"
    /* the locale is the path's first segment, which the router validates against CatalogueLocaleList: a locale the list does not name matches no route */
    CatalogueLocalizedPagePattern = "/:_locale" + CataloguePagePattern

    /* the caller's own second factor: the page and its three doors share the /twofactor prefix and its access rule */
    TwoFactorPageName       = "example.twofactor.page"
    TwoFactorPagePattern    = "/twofactor/"
    TwoFactorEnrollName     = "example.twofactor.enroll"
    TwoFactorEnrollPattern  = "/twofactor/enroll"
    TwoFactorConfirmName    = "example.twofactor.confirm"
    TwoFactorConfirmPattern = "/twofactor/enroll/confirm"
    TwoFactorStatusName     = "example.twofactor.status"
    TwoFactorStatusPattern  = "/twofactor/status"
    TwoFactorVerifyName     = "example.twofactor.verify"
    TwoFactorVerifyPattern  = "/twofactor/verify"

    ProductsPrefix = "/products"

    ProductsListPageName    = "example.products.list.page"
    ProductsListPagePattern = ProductsPrefix + "/"

    ProductsUpdatePageName    = "example.products.update.page"
    ProductsUpdatePagePattern = ProductsPrefix + "/update/:id/"

    ProductsCreatePageName    = "example.products.create.page"
    ProductsCreatePagePattern = ProductsPrefix + "/create/"

    ProductsApiCreateName    = "example.products.api.create"
    ProductsApiCreatePattern = ProductsPrefix + "/api/create/"

    ProductsApiReadAllName    = "example.products.api.read.all"
    ProductsApiReadAllPattern = ProductsPrefix + "/api/read/"

    ProductsApiReadName    = "example.products.api.read"
    ProductsApiReadPattern = ProductsPrefix + "/api/read/:id/"

    ProductsApiUpdateName    = "example.products.api.update"
    ProductsApiUpdatePattern = ProductsPrefix + "/api/update/:id/"

    ProductsApiDeleteName    = "example.products.api.delete"
    ProductsApiDeletePattern = ProductsPrefix + "/api/delete/:id/"

    ProductsApiPictureUploadName = "example.products.api.picture.upload"
    ProductsApiPictureReadName   = "example.products.api.picture.read"
    ProductsApiPicturePattern    = ProductsPrefix + "/api/picture/:id/"

    CategoriesPrefix = "/categories"

    CategoriesApiGroupPrefix     = CategoriesPrefix + "/api"
    CategoriesApiGroupNamePrefix = "example.categories.api."

    CategoriesApiReadAllRelativeName    = "read.all"
    CategoriesApiReadAllRelativePattern = "/read/"
    CategoriesApiReadAllName            = CategoriesApiGroupNamePrefix + CategoriesApiReadAllRelativeName
    CategoriesApiReadAllPattern         = CategoriesApiGroupPrefix + CategoriesApiReadAllRelativePattern

    CategoriesApiCreateRelativeName    = "create"
    CategoriesApiCreateRelativePattern = "/create/"
    CategoriesApiCreatePrefix          = CategoriesApiGroupPrefix + "/create"
    CategoriesApiCreateName            = CategoriesApiGroupNamePrefix + CategoriesApiCreateRelativeName
    CategoriesApiCreatePattern         = CategoriesApiGroupPrefix + CategoriesApiCreateRelativePattern

    CategoriesApiUpdateRelativeName    = "update"
    CategoriesApiUpdateRelativePattern = "/update/:id/"
    CategoriesApiUpdatePrefix          = CategoriesApiGroupPrefix + "/update"
    CategoriesApiUpdateName            = CategoriesApiGroupNamePrefix + CategoriesApiUpdateRelativeName
    CategoriesApiUpdatePattern         = CategoriesApiGroupPrefix + CategoriesApiUpdateRelativePattern

    CategoriesApiDeleteRelativeName    = "delete"
    CategoriesApiDeleteRelativePattern = "/delete/:id/"
    CategoriesApiDeletePrefix          = CategoriesApiGroupPrefix + "/delete"
    CategoriesApiDeleteName            = CategoriesApiGroupNamePrefix + CategoriesApiDeleteRelativeName
    CategoriesApiDeletePattern         = CategoriesApiGroupPrefix + CategoriesApiDeleteRelativePattern

    CurrenciesPrefix = "/currencies"

    /* the full patterns and names the access control and the manifest read are spelled from the same parts */
    CurrenciesApiGroupPrefix     = CurrenciesPrefix + "/api"
    CurrenciesApiGroupNamePrefix = "example.currencies.api."

    CurrenciesApiReadAllRelativeName    = "read.all"
    CurrenciesApiReadAllRelativePattern = "/read/"
    CurrenciesApiReadAllName            = CurrenciesApiGroupNamePrefix + CurrenciesApiReadAllRelativeName
    CurrenciesApiReadAllPattern         = CurrenciesApiGroupPrefix + CurrenciesApiReadAllRelativePattern

    CurrenciesApiCreateRelativeName    = "create"
    CurrenciesApiCreateRelativePattern = "/create/"
    CurrenciesApiCreatePrefix          = CurrenciesApiGroupPrefix + "/create"
    CurrenciesApiCreateName            = CurrenciesApiGroupNamePrefix + CurrenciesApiCreateRelativeName
    CurrenciesApiCreatePattern         = CurrenciesApiGroupPrefix + CurrenciesApiCreateRelativePattern

    CurrenciesApiUpdateRelativeName    = "update"
    CurrenciesApiUpdateRelativePattern = "/update/:id/"
    CurrenciesApiUpdatePrefix          = CurrenciesApiGroupPrefix + "/update"
    CurrenciesApiUpdateName            = CurrenciesApiGroupNamePrefix + CurrenciesApiUpdateRelativeName
    CurrenciesApiUpdatePattern         = CurrenciesApiGroupPrefix + CurrenciesApiUpdateRelativePattern

    CurrenciesApiDeleteRelativeName    = "delete"
    CurrenciesApiDeleteRelativePattern = "/delete/:id/"
    CurrenciesApiDeletePrefix          = CurrenciesApiGroupPrefix + "/delete"
    CurrenciesApiDeleteName            = CurrenciesApiGroupNamePrefix + CurrenciesApiDeleteRelativeName
    CurrenciesApiDeletePattern         = CurrenciesApiGroupPrefix + CurrenciesApiDeleteRelativePattern

    UsersPrefix = "/users"

    UsersListPageName    = "example.users.list.page"
    UsersListPagePattern = UsersPrefix + "/"

    UsersUpdatePageName    = "example.users.update.page"
    UsersUpdatePagePattern = UsersPrefix + "/update/:id/"

    UsersCreatePageName    = "example.users.create.page"
    UsersCreatePagePattern = UsersPrefix + "/create/"

    UsersApiCreateName    = "example.users.api.create"
    UsersApiCreatePattern = UsersPrefix + "/api/create/"

    UsersApiReadAllName    = "example.users.api.read.all"
    UsersApiReadAllPattern = UsersPrefix + "/api/read/"

    UsersApiReadName    = "example.users.api.read"
    UsersApiReadPattern = UsersPrefix + "/api/read/:id/"

    UsersApiUpdateName    = "example.users.api.update"
    UsersApiUpdatePattern = UsersPrefix + "/api/update/:id/"

    UsersApiDeleteName    = "example.users.api.delete"
    UsersApiDeletePattern = UsersPrefix + "/api/delete/:id/"

    SecurePrefix = "/secure"

    SecureMeName    = "example.secure.me"
    SecureMePattern = SecurePrefix + "/me/"

    InternalPrefix = "/internal"

    InternalWhoamiName    = "example.internal.whoami"
    InternalWhoamiPattern = InternalPrefix + "/whoami/"

    EventsPrefix = "/events"

    EventsStreamName    = "example.events.stream"
    EventsStreamPattern = EventsPrefix + "/stream/"

    EventsPublishName    = "example.events.publish"
    EventsPublishPattern = EventsPrefix + "/publish/"
)

const (
    ReportsPrefix = "/reports"

    ReportsApiHistoryName    = "example.reports.api.history"
    ReportsApiHistoryPattern = ReportsPrefix + "/api/history/"

    ReportsApiExportName    = "example.reports.api.export"
    ReportsApiExportPattern = ReportsPrefix + "/api/export/"
)

const (
    AccessTokenPrefix = "/access-token"

    AccessTokenIssueName    = "example.access_token.issue"
    AccessTokenIssuePattern = AccessTokenPrefix + "/issue/"

    AccessTokenRevokeDeviceName    = "example.access_token.revoke.device"
    AccessTokenRevokeDevicePattern = AccessTokenPrefix + "/revoke/device/"

    AccessTokenRevokeUserName    = "example.access_token.revoke.user"
    AccessTokenRevokeUserPattern = AccessTokenPrefix + "/revoke/user/"
    DevicePrefix                 = "/device"

    DeviceIdentityName    = "example.device.identity"
    DeviceIdentityPattern = DevicePrefix + "/identity/"
)

/* ro-RO is answered from the ro catalogue */
func CatalogueLocaleList() []string {
    return []string{"en", "ro", "ro-RO"}
}
