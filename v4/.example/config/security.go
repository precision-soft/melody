package config

import (
    "regexp"
    "strings"

    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/repository"
    "github.com/precision-soft/melody/v4/.example/route"
    "github.com/precision-soft/melody/v4/.example/security"
    melodyapplication "github.com/precision-soft/melody/v4/application"
    "github.com/precision-soft/melody/v4/bound"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodyhttpmiddleware "github.com/precision-soft/melody/v4/http/middleware"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodyaccesscontrol "github.com/precision-soft/melody/v4/security/accesscontrol"
    melodysecurityconfig "github.com/precision-soft/melody/v4/security/config"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
)

func (instance *Module) RegisterSecurity(builder *melodysecurityconfig.Builder) {
    accessControl := melodysecurity.NewAccessControl([]melodysecurity.AccessControlRule{
        melodyaccesscontrol.NewExactRule("/", melodyaccesscontrol.RuleConfig{
            Attributes: []string{melodysecuritycontract.AttributePublicAccess},
        }),
        melodyaccesscontrol.NewExactRule("/index.html", melodyaccesscontrol.RuleConfig{
            Attributes: []string{melodysecuritycontract.AttributePublicAccess},
        }),
        melodyaccesscontrol.NewExactRule(route.LoginPagePattern, melodyaccesscontrol.RuleConfig{
            Attributes: []string{melodysecuritycontract.AttributePublicAccess},
        }),
        /* the firewall serves the doors ahead of these rules; they keep a GET on a door's path a 404 rather than a sign-in redirect */
        melodyaccesscontrol.NewExactRule(route.LoginDoorPattern, melodyaccesscontrol.RuleConfig{
            Attributes: []string{melodysecuritycontract.AttributePublicAccess},
        }),
        melodyaccesscontrol.NewExactRule(route.LogoutPattern, melodyaccesscontrol.RuleConfig{
            Attributes: []string{melodysecuritycontract.AttributePublicAccess},
        }),
        melodyaccesscontrol.NewExactRule(route.RoutesPattern, melodyaccesscontrol.RuleConfig{
            Attributes: []string{melodysecuritycontract.AttributePublicAccess},
        }),
        melodyaccesscontrol.NewRegexRule("^/assets", melodyaccesscontrol.RuleConfig{
            Attributes: []string{melodysecuritycontract.AttributePublicAccess},
        }),
        melodyaccesscontrol.NewRegexRule("^/favicon", melodyaccesscontrol.RuleConfig{
            Attributes: []string{melodysecuritycontract.AttributePublicAccess},
        }),
        melodyaccesscontrol.NewRegexRule(i18nGreetingPublicPattern(), melodyaccesscontrol.RuleConfig{
            Attributes: []string{melodysecuritycontract.AttributePublicAccess},
        }),

        melodyaccesscontrol.NewExactRule("/health", melodyaccesscontrol.RuleConfig{
            Attributes: []string{melodysecuritycontract.AttributePublicAccess},
        }),
        melodyaccesscontrol.NewExactRule(metricsPath, melodyaccesscontrol.RuleConfig{
            Attributes: []string{instance.metricsAccessAttribute()},
        }),
        melodyaccesscontrol.NewExactRule("/openapi.json", melodyaccesscontrol.RuleConfig{
            Attributes: []string{melodysecuritycontract.AttributePublicAccess},
        }),
        /* not public: each call holds the distributed lock and spends the bucket's request budget */
        melodyaccesscontrol.NewRegexRule("^/platform/check", melodyaccesscontrol.RuleConfig{
            Attributes: []string{entity.RoleUser},
        }),
        melodyaccesscontrol.NewRegexRule("^/messagebus/dispatch", melodyaccesscontrol.RuleConfig{
            Attributes: []string{entity.RoleEditor},
        }),
        melodyaccesscontrol.NewRegexRule("^/twofactor", melodyaccesscontrol.RuleConfig{
            Attributes: []string{entity.RoleUser},
        }),
        melodyaccesscontrol.NewRegexRule("^/outbox", melodyaccesscontrol.RuleConfig{
            Attributes: []string{entity.RoleEditor},
        }),
        melodyaccesscontrol.NewRegexRule("^/storage", melodyaccesscontrol.RuleConfig{
            Attributes: []string{entity.RoleEditor},
        }),

        melodyaccesscontrol.NewSegmentPrefixRule(route.EventsPublishPattern, melodyaccesscontrol.RuleConfig{
            Attributes: []string{entity.RoleEditor},
        }),
        melodyaccesscontrol.NewSegmentPrefixRule(route.EventsStreamPattern, melodyaccesscontrol.RuleConfig{
            Attributes: []string{entity.RoleUser},
        }),

        melodyaccesscontrol.NewRegexRule("^/ws", melodyaccesscontrol.RuleConfig{
            Attributes: []string{entity.RoleEditor},
        }),

        melodyaccesscontrol.NewSegmentPrefixRule(route.ProductsPrefix, melodyaccesscontrol.RuleConfig{
            Attributes: []string{entity.RoleEditor},
        }),
        /* ahead of the listing's rule, which would otherwise claim them for any user */
        melodyaccesscontrol.NewSegmentPrefixRule(route.CategoriesApiCreatePrefix, melodyaccesscontrol.RuleConfig{
            Attributes: []string{entity.RoleEditor},
        }),
        melodyaccesscontrol.NewSegmentPrefixRule(route.CategoriesApiUpdatePrefix, melodyaccesscontrol.RuleConfig{
            Attributes: []string{entity.RoleEditor},
        }),
        melodyaccesscontrol.NewSegmentPrefixRule(route.CategoriesApiDeletePrefix, melodyaccesscontrol.RuleConfig{
            Attributes: []string{entity.RoleEditor},
        }),
        melodyaccesscontrol.NewSegmentPrefixRule(route.CategoriesPrefix, melodyaccesscontrol.RuleConfig{
            Attributes: []string{entity.RoleUser},
        }),
        /* ahead of the listing's rule, which would otherwise claim them for any user */
        melodyaccesscontrol.NewSegmentPrefixRule(route.CurrenciesApiCreatePrefix, melodyaccesscontrol.RuleConfig{
            Attributes: []string{entity.RoleEditor},
        }),
        melodyaccesscontrol.NewSegmentPrefixRule(route.CurrenciesApiUpdatePrefix, melodyaccesscontrol.RuleConfig{
            Attributes: []string{entity.RoleEditor},
        }),
        melodyaccesscontrol.NewSegmentPrefixRule(route.CurrenciesApiDeletePrefix, melodyaccesscontrol.RuleConfig{
            Attributes: []string{entity.RoleEditor},
        }),
        melodyaccesscontrol.NewSegmentPrefixRule(route.CurrenciesPrefix, melodyaccesscontrol.RuleConfig{
            Attributes: []string{entity.RoleUser},
        }),
        melodyaccesscontrol.NewSegmentPrefixRule(route.ReportsPrefix, melodyaccesscontrol.RuleConfig{
            Attributes: []string{entity.RoleUser},
        }),
        melodyaccesscontrol.NewSegmentPrefixRule(route.UsersPrefix, melodyaccesscontrol.RuleConfig{
            Attributes: []string{entity.RoleAdmin},
        }),
        melodyaccesscontrol.NewSegmentPrefixRule(route.AccessTokenRevokeUserPattern, melodyaccesscontrol.RuleConfig{
            Attributes: []string{entity.RoleAdmin},
        }),
        melodyaccesscontrol.NewSegmentPrefixRule(route.AccessTokenPrefix, melodyaccesscontrol.RuleConfig{
            Attributes: []string{entity.RoleEditor},
        }),
        melodyaccesscontrol.NewSegmentPrefixRule(route.DevicePrefix, melodyaccesscontrol.RuleConfig{
            Attributes: []string{entity.RoleUser},
        }),
        melodyaccesscontrol.NewSegmentPrefixRule(route.SecurePrefix, melodyaccesscontrol.RuleConfig{
            Attributes: []string{entity.RoleUser},
        }),
        melodyaccesscontrol.NewRegexRule("^/", melodyaccesscontrol.RuleConfig{
            Attributes: []string{entity.RoleUser},
        }),
    })

    roleHierarchy := security.NewRoleHierarchy()

    accessDecisionManager := melodysecurity.NewAccessDecisionManager(
        melodysecuritycontract.DecisionStrategyAffirmative,
        []melodysecuritycontract.Voter{melodysecurity.NewRoleVoter(melodysecurity.RoleVoterConfig{})},
        melodysecurity.AccessDecisionManagerConfig{},
    )

    entryPoint := security.NewLoginRedirectEntryPoint(route.LoginPagePattern)
    accessDeniedHandler := security.NewDefaultAccessDeniedHandler(route.CataloguePagePattern, route.LogoutPattern)

    builder.SetGlobal(
        melodysecurityconfig.GlobalConfig{
            AccessControl:         accessControl,
            RoleHierarchy:         roleHierarchy,
            AccessDecisionManager: accessDecisionManager,
            EntryPoint:            entryPoint,
            AccessDeniedHandler:   accessDeniedHandler,
        },
    )

    builder.AddFirewall(
        "internal",
        melodysecurity.NewSegmentPrefixMatcher(route.InternalPrefix),
        melodysecurity.NewHmacTokenSource(instance.hmacSecrets, instance.hmacApplications, melodysecurity.HmacTokenSourceConfig{
            MaxFutureExpiry: bound.Of(internalEnvelopeMaxFutureExpiry),
            NonceGuard:      instance.internalNonceGuard(),
        }),
        melodysecurityconfig.FirewallConfig{
            Override: melodysecurityconfig.FirewallOverride{
                MergeStrategy: melodysecurityconfig.AccessControlMergeOverrideOnly,
                AccessControl: melodysecurity.NewAccessControl([]melodysecurity.AccessControlRule{
                    melodyaccesscontrol.NewSegmentPrefixRule(route.InternalPrefix, melodyaccesscontrol.RuleConfig{
                        Attributes: []string{internalCallerRole},
                    }),
                }),
                EntryPoint:          melodysecurity.NewJsonEntryPoint(melodysecurity.JsonEntryPointConfig{}),
                AccessDeniedHandler: melodysecurity.NewJsonAccessDeniedHandler(),
            },
        },
    )

    builder.AddFirewall(
        "token",
        melodysecurity.NewSegmentPrefixMatcher(route.SecurePrefix),
        melodysecurity.NewImpersonationTokenSource(melodysecurity.NewBearerTokenSource(instance.tokenValidator, melodysecurity.BearerTokenSourceConfig{Enricher: newScopeRoleEnricher()}), instance.impersonatedUsers, melodysecurity.ImpersonationTokenSourceConfig{}),
        melodysecurityconfig.FirewallConfig{
            Override: melodysecurityconfig.FirewallOverride{
                EntryPoint:          melodysecurity.NewJsonEntryPoint(melodysecurity.JsonEntryPointConfig{}),
                AccessDeniedHandler: melodysecurity.NewJsonAccessDeniedHandler(),
            },
        },
    )

    builder.AddFirewall(
        "deviceToken",
        melodysecurity.NewSegmentPrefixMatcher(route.DevicePrefix),
        melodysecurity.NewBearerTokenSource(instance.opaqueTokenValidator, melodysecurity.BearerTokenSourceConfig{Enricher: newDeviceAccountEnricher(repositoryDeviceAccountLookup)}),
        melodysecurityconfig.FirewallConfig{
            Override: melodysecurityconfig.FirewallOverride{
                EntryPoint:          melodysecurity.NewJsonEntryPoint(melodysecurity.JsonEntryPointConfig{}),
                AccessDeniedHandler: melodysecurity.NewJsonAccessDeniedHandler(),
            },
        },
    )

    instance.registerMetricsFirewall(builder)

    builder.AddFirewall(
        "main",
        melodysecurity.NewPathPrefixMatcher("/"),
        melodysecurity.NewResolverTokenSource(security.SessionTokenResolver(sessionUserLookup), melodysecurity.ResolverTokenSourceConfig{}),
        melodysecurityconfig.FirewallConfig{
            Login: melodysecurityconfig.LoginConfig{
                Path:          route.LoginDoorPattern,
                Name:          route.LoginDoorName,
                Attributes:    melodyhttp.ExposedRouteAttributes(melodyhttp.RouteZonePublic),
                Handler:       security.NewSessionLoginHandler(sessionUserLookup),
                Authenticator: &instance.loginDoorAuthenticator,
                Limiter:       &instance.loginDoorLimiter,
                LimiterConfig: melodyhttpmiddleware.RateLimitConfig{
                    ClientIpResolver: func(request melodyhttpcontract.Request) string {
                        return instance.trustedProxyResolver.Resolve(request)
                    },
                },
            },
            Logout: melodysecurityconfig.LogoutConfig{
                Path:       route.LogoutPattern,
                Name:       route.LogoutName,
                Attributes: melodyhttp.ExposedRouteAttributes(melodyhttp.RouteZonePublic),
                Handler:    security.NewSessionLogoutHandler(),
            },
            Csrf: melodysecurityconfig.FirewallCsrfConfig{
                TokenPath: route.CsrfTokenPattern,
                TokenName: route.CsrfTokenName,
            },
        },
    )
}

var _ melodyapplication.SecurityModule = (*Module)(nil)

/* the repository, not the cache: the session's authority must not outlive a change the cache has not dropped */
func sessionUserLookup(runtimeInstance melodycontainercontract.Runtime, userId string) (*entity.User, bool, error) {
    userRepository, resolveErr := melodyruntime.FromRuntime[repository.UserRepository](runtimeInstance, repository.ServiceUserRepository)
    if nil != resolveErr {
        return nil, false, resolveErr
    }

    return userRepository.FindById(runtimeInstance, userId)
}

func i18nGreetingPublicPattern() string {
    quotedLocaleList := make([]string, 0, len(route.I18nGreetingLocaleList()))
    for _, locale := range route.I18nGreetingLocaleList() {
        quotedLocaleList = append(quotedLocaleList, regexp.QuoteMeta(locale))
    }

    return "^/(" + strings.Join(quotedLocaleList, "|") + ")" + regexp.QuoteMeta(route.I18nPrefix) + "(/|$)"
}

const (
    metricsPath = "/metrics"

    metricsScraperRole = "ROLE_MONITOR"
)

func (instance *Module) metricsAccessAttribute() string {
    if "" == instance.metricsToken {
        return melodysecuritycontract.AttributePublicAccess
    }

    return metricsScraperRole
}

const metricsBearerPrefix = "Bearer "

/* registered before "main", since matching is first-registered-wins and "main" matches every path */
func (instance *Module) registerMetricsFirewall(builder *melodysecurityconfig.Builder) {
    if "" == instance.metricsToken {
        return
    }

    builder.AddFirewall(
        "metrics",
        melodysecurity.NewSegmentPrefixMatcher(metricsPath),
        melodysecurity.NewAuthenticatorTokenSource(
            melodysecurity.NewAuthenticatorManager([]melodysecuritycontract.Authenticator{
                melodysecurity.NewApiKeyHeaderAuthenticator(metricsBearerPrefix + instance.metricsToken, melodysecurity.ApiKeyHeaderAuthenticatorConfig{
                    HeaderName:     "Authorization",
                    UserIdentifier: "prometheus",
                    Roles:          []string{metricsScraperRole},
                }),
            }),
            melodysecurity.AuthenticatorTokenSourceConfig{Stateless: true},
        ),
        melodysecurityconfig.FirewallConfig{
            Override: melodysecurityconfig.FirewallOverride{
                EntryPoint:          melodysecurity.NewJsonEntryPoint(melodysecurity.JsonEntryPointConfig{}),
                AccessDeniedHandler: melodysecurity.NewJsonAccessDeniedHandler(),
            },
        },
    )
}

func (instance *Module) internalNonceGuard() melodysecuritycontract.NonceGuard {
    if false == instance.redisConfigured() {
        return nil
    }

    return &runtimeResolvedNonceGuard{serviceName: serviceInternalNonceGuard}
}
