package route

const (
    LoginPageName    = "example.login.page"
    LoginPagePattern = "/login/"

    /* the firewall serves the two doors on kernel.request: a door's name resolves through the manifest, and no route may claim its path (see config/security.go) */
    LoginDoorName    = "example.login.check"
    LoginDoorPattern = "/login/check/"

    LogoutName    = "example.logout"
    LogoutPattern = "/logout/"

    /* the main firewall answers its session's csrf token here, to GET, for a client that renders no page to carry it */
    CsrfTokenName    = "example.csrf.token"
    CsrfTokenPattern = "/csrf/token/"

    RoutesName    = "example.routes"
    RoutesPattern = "/routes/"

    /* the websocket module serves the catalogue notification hub under this name; a page reaches it through the generated path */
    WebsocketName    = "example.websocket"
    WebsocketPattern = "/ws"

    /* the page every account holding ROLE_USER opens, the editor and the admin through the hierarchy: the landing of an account whose role opens none of the editing pages */
    CataloguePageName    = "example.catalogue.page"
    CataloguePagePattern = "/catalogue/"

    /* the caller's own second factor: the page and its three doors share the /twofactor prefix and its access rule */
    TwoFactorPageName      = "example.twofactor.page"
    TwoFactorPagePattern   = "/twofactor/"
    TwoFactorEnrollName    = "example.twofactor.enroll"
    TwoFactorEnrollPattern = "/twofactor/enroll"
    TwoFactorConfirmName    = "example.twofactor.confirm"
    TwoFactorConfirmPattern = "/twofactor/enroll/confirm"
    TwoFactorStatusName    = "example.twofactor.status"
    TwoFactorStatusPattern = "/twofactor/status"
    TwoFactorVerifyName    = "example.twofactor.verify"
    TwoFactorVerifyPattern = "/twofactor/verify"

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

    CategoriesPrefix = "/categories"

    /* the category api doors are registered through one route group, as the currency doors are */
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

    /* the currency api doors are registered through one route group, which joins its prefix onto the relative patterns and its name prefix onto the relative names; the full patterns and names the access control and the route manifest read are spelled from the same parts */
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

    I18nPrefix = "/i18n"

    I18nGreetingName = "example.i18n.greeting"
    /* the locale is the path's first segment, which the router validates against I18nGreetingLocaleList: a locale the list does not name matches no route */
    I18nGreetingPattern = "/:_locale" + I18nPrefix + "/greeting/"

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

/* I18nGreetingLocaleList names the locales the greeting is served in: the two catalogues and the Romanian of Romania, which the translator answers from the ro catalogue */
func I18nGreetingLocaleList() []string {
    return []string{"en", "ro", "ro-RO"}
}
