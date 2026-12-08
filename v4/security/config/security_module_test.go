package config

import (
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal/testhelper"
    "github.com/precision-soft/melody/v4/security"
    "github.com/precision-soft/melody/v4/security/accesscontrol"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

type noopLoginHandler struct{}

func (instance *noopLoginHandler) Login(
    _ containercontract.Runtime,
    _ httpcontract.Request,
    _ securitycontract.LoginInput,
) (*securitycontract.LoginResult, error) {
    return &securitycontract.LoginResult{Token: security.NewAnonymousToken(), Response: nil}, nil
}

var _ securitycontract.LoginHandler = (*noopLoginHandler)(nil)

type noopLogoutHandler struct{}

func (instance *noopLogoutHandler) Logout(
    _ containercontract.Runtime,
    _ httpcontract.Request,
    _ securitycontract.LogoutInput,
) (*securitycontract.LogoutResult, error) {
    return &securitycontract.LogoutResult{Response: nil}, nil
}

var _ securitycontract.LogoutHandler = (*noopLogoutHandler)(nil)

func TestBuilder_AddFirewall_WithoutADoorCompilesWithoutOne(t *testing.T) {
    builder := NewBuilder()

    builder.AddFirewall(
        "api",
        security.NewPathPrefixMatcher("/api"),
        &anonymousTokenSource{},
        openFirewallConfig(),
    )

    compiledConfiguration := builder.BuildAndCompile()
    if nil == compiledConfiguration {
        t.Fatalf("expected compiled configuration")
    }

    firewalls := compiledConfiguration.Firewalls()
    if 1 != len(firewalls) {
        t.Fatalf("expected 1 firewall, got %d", len(firewalls))
    }

    if "" != firewalls[0].LoginPath() {
        t.Fatalf("expected empty login path")
    }

    if "" != firewalls[0].LogoutPath() {
        t.Fatalf("expected empty logout path")
    }
}

func TestBuilder_AddFirewall_CarriesItsDoors(t *testing.T) {
    builder := NewBuilder()

    builder.AddFirewall(
        "main",
        security.NewPathPrefixMatcher("/"),
        &anonymousTokenSource{},
        FirewallConfig{
            Login:  LoginConfig{Path: "/login", Handler: &noopLoginHandler{}, LimiterDisabled: true},
            Logout: LogoutConfig{Path: "/logout", Handler: &noopLogoutHandler{}},
            Override:      openFirewallConfig().Override,
        },
    )

    firewall := builder.BuildAndCompile().Firewalls()[0]
    if "/login" != firewall.LoginPath() || "/logout" != firewall.LogoutPath() {
        t.Fatalf("expected the login configuration carried, got %q and %q", firewall.LoginPath(), firewall.LogoutPath())
    }
}

func TestBuilder_RoleHierarchy_AutoUpgradesRoleVoterToRoleHierarchyVoter(t *testing.T) {
    builder := NewBuilder()

    roleHierarchy := security.NewRoleHierarchy(map[string][]string{
        "ROLE_ADMIN": {"ROLE_USER"},
    })

    builder.SetGlobal(
        GlobalConfig{
            RoleHierarchy: roleHierarchy,
            AccessDecisionManager: security.NewAccessDecisionManager(
                securitycontract.DecisionStrategyAffirmative,
                []securitycontract.Voter{security.NewRoleVoter(security.RoleVoterConfig{})}, security.AccessDecisionManagerConfig{}),
        },
    )

    builder.AddFirewall(
        "api",
        security.NewPathPrefixMatcher("/api"),
        &anonymousTokenSource{},
        openFirewallConfig(),
    )

    compiled := builder.BuildAndCompile()
    if nil == compiled {
        t.Fatalf("expected compiled configuration")
    }

    firewalls := compiled.Firewalls()
    if 1 != len(firewalls) {
        t.Fatalf("expected 1 firewall, got %d", len(firewalls))
    }

    dm := firewalls[0].AccessDecisionManager()
    if nil == dm {
        t.Fatalf("expected access decision manager")
    }

    adminToken := &testRoleToken{roles: []string{"ROLE_ADMIN"}}

    err := dm.DecideAll(testRuntime(), adminToken, []string{"ROLE_USER"}, nil)
    if nil != err {
        t.Fatalf("expected ROLE_ADMIN to be granted ROLE_USER via hierarchy, got: %v", err)
    }

    userToken := &testRoleToken{roles: []string{"ROLE_USER"}}

    err = dm.DecideAll(testRuntime(), userToken, []string{"ROLE_ADMIN"}, nil)
    if nil == err {
        t.Fatalf("expected ROLE_USER to be denied ROLE_ADMIN")
    }
}

type testRoleToken struct {
    roles []string
}

func (instance *testRoleToken) UserIdentifier() string { return "test" }

func (instance *testRoleToken) Roles() []string { return instance.roles }

func (instance *testRoleToken) Scope() map[string]any { return map[string]any{} }

func (instance *testRoleToken) Attributes() map[string]any { return map[string]any{} }

func (instance *testRoleToken) IsAuthenticated() bool { return true }

func TestBuilder_ZeroValueOverrideInheritsGlobalAccessControl(t *testing.T) {
    builder := NewBuilder()

    globalAccessControl := security.NewAccessControl([]security.AccessControlRule{
        accesscontrol.NewRawPrefixRule("/admin", accesscontrol.RuleConfig{Attributes: []string{"ROLE_ADMIN"}}),
        accesscontrol.NewSegmentPrefixRule("/", accesscontrol.RuleConfig{Attributes: []string{securitycontract.AttributePublicAccess}}),
    })
    builder.SetGlobal(
        GlobalConfig{
            AccessControl:         globalAccessControl,
            AccessDecisionManager: security.NewAccessDecisionManager(securitycontract.DecisionStrategyAffirmative, []securitycontract.Voter{security.NewRoleVoter(security.RoleVoterConfig{})}, security.AccessDecisionManagerConfig{}),
        },
    )

    builder.AddFirewall(
        "api",
        security.NewPathPrefixMatcher("/"),
        &anonymousTokenSource{},
        openFirewallConfig(),
    )

    compiled := builder.BuildAndCompile()
    if nil == compiled {
        t.Fatalf("expected a compiled configuration")
    }

    firewall := compiled.Firewalls()[0]
    if _, matched := firewall.AccessControl().Match("/admin"); false == matched {
        t.Fatalf("expected the zero-value override to inherit the global /admin rule, but the firewall access control was empty")
    }
}
func TestBuilder_SetGlobalRefusesASecondCall(t *testing.T) {
    builder := NewBuilder().SetGlobal(GlobalConfig{})

    testhelper.AssertPanicsWithError(t, func() {
        builder.SetGlobal(GlobalConfig{})
    }, "security global configuration may only be defined once")
}

func TestBuilder_SetGlobalRefusesATypedNilDecisionManager(t *testing.T) {
    builder := NewBuilder()

    var typedNilDecisionManager securitycontract.AccessDecisionManager = (*security.AccessDecisionManager)(nil)

    expectRefusalNamingField(t, "security global access decision manager is a typed nil", "GlobalConfig.AccessDecisionManager", func() {
        builder.SetGlobal(GlobalConfig{AccessDecisionManager: typedNilDecisionManager})
    })
}

func TestBuilder_AddFirewallRefusesTheRetiredOverrideOnlyStrategyNamingItsReplacement(t *testing.T) {
    defer func() {
        refusal, isRefusal := recover().(*exception.Error)
        if false == isRefusal {
            t.Fatalf("expected overrideOnly refused, got no refusal")
        }

        if "FirewallConfig.Override.MergeStrategy" != refusal.Context()["field"] || "FirewallConfig.Override.GlobalAccessControlDisabled" != refusal.Context()["replacement"] || "api" != refusal.Context()["firewallName"] {
            t.Fatalf("expected the refusal to name the field, the firewall and the replacement, got %q with %v", refusal.Message(), refusal.Context())
        }
    }()

    NewBuilder().AddFirewall(
        "api",
        security.NewPathPrefixMatcher("/"),
        &anonymousTokenSource{},
        FirewallConfig{Override: FirewallOverride{MergeStrategy: "overrideOnly", AccessControl: openAccessControl()}},
    )
}

func TestBuilder_AddFirewallRefusesAnUnknownMergeStrategyNamingTheField(t *testing.T) {
    expectRefusalNamingField(t, "unknown security access control merge strategy", "FirewallConfig.Override.MergeStrategy", func() {
        NewBuilder().AddFirewall(
            "api",
            security.NewPathPrefixMatcher("/"),
            &anonymousTokenSource{},
            FirewallConfig{Override: FirewallOverride{MergeStrategy: "neitherOfTheThree"}},
        )
    })
}

func TestBuilder_AddFirewallRefusesATypedNilOverrideDependencyNamingTheField(t *testing.T) {
    var typedNilDecisionManager securitycontract.AccessDecisionManager = (*security.AccessDecisionManager)(nil)
    var typedNilEntryPoint securitycontract.EntryPoint = (*typedNilEntryPointProbe)(nil)
    var typedNilDeniedHandler securitycontract.AccessDeniedHandler = (*typedNilDeniedHandlerProbe)(nil)

    for field, override := range map[string]FirewallOverride{
        "FirewallConfig.Override.AccessDecisionManager": {AccessDecisionManager: typedNilDecisionManager},
        "FirewallConfig.Override.EntryPoint":            {EntryPoint: typedNilEntryPoint},
        "FirewallConfig.Override.AccessDeniedHandler":   {AccessDeniedHandler: typedNilDeniedHandler},
    } {
        t.Run(field, func(t *testing.T) {
            defer func() {
                refusal, isRefusal := recover().(*exception.Error)
                if false == isRefusal || field != refusal.Context()["field"] || "api" != refusal.Context()["firewallName"] {
                    t.Fatalf("expected a refusal naming %s on firewall api, got %v", field, refusal)
                }
            }()

            NewBuilder().AddFirewall("api", security.NewPathPrefixMatcher("/"), &anonymousTokenSource{}, FirewallConfig{Override: override})
        })
    }
}

func TestBuilder_AddFirewallRefusesATypedNilMatcherAndTokenSource(t *testing.T) {
    var typedNilMatcher securitycontract.Matcher = (*security.PathPrefixMatcher)(nil)
    var typedNilTokenSource securitycontract.TokenSource = (*typedNilTokenSourceProbe)(nil)

    t.Run("matcher", func(t *testing.T) {
        builder := NewBuilder()

        testhelper.AssertPanicsWithError(t, func() {
            builder.AddFirewall(
                "api",
                typedNilMatcher,
                &anonymousTokenSource{},
                openFirewallConfig(),
            )
        }, "security firewall matcher is nil")
    })

    t.Run("token source", func(t *testing.T) {
        builder := NewBuilder()

        testhelper.AssertPanicsWithError(t, func() {
            builder.AddFirewall(
                "api",
                security.NewPathPrefixMatcher("/"),
                typedNilTokenSource,
                openFirewallConfig(),
            )
        }, "security firewall token source is nil")
    })
}

type typedNilTokenSourceProbe struct {
}

func (instance *typedNilTokenSourceProbe) Name() string {
    return "typed-nil-probe"
}

func (instance *typedNilTokenSourceProbe) Stateless() bool {
    return false
}

func (instance *typedNilTokenSourceProbe) Resolve(
    runtimeInstance containercontract.Runtime,
    request httpcontract.Request,
) (securitycontract.Token, error) {
    return nil, nil
}

func TestFirewallOverride_GlobalAccessControlDisabledEnforcesOnlyTheFirewallsOwnRules(t *testing.T) {
    builder := NewBuilder()
    builder.SetGlobal(
        GlobalConfig{
            AccessControl:         security.NewAccessControl([]security.AccessControlRule{accesscontrol.NewRawPrefixRule("/admin", accesscontrol.RuleConfig{Attributes: []string{"ROLE_ADMIN"}}), accesscontrol.NewSegmentPrefixRule("/", accesscontrol.RuleConfig{Attributes: []string{securitycontract.AttributePublicAccess}})}),
            AccessDecisionManager: security.NewAccessDecisionManager(securitycontract.DecisionStrategyAffirmative, []securitycontract.Voter{security.NewRoleVoter(security.RoleVoterConfig{})}, security.AccessDecisionManagerConfig{}),
        },
    )

    builder.AddFirewall(
        "api",
        security.NewPathPrefixMatcher("/"),
        &anonymousTokenSource{},
        FirewallConfig{
            Override: FirewallOverride{
                GlobalAccessControlDisabled: true,
                AccessControl:               security.NewAccessControl([]security.AccessControlRule{accesscontrol.NewRawPrefixRule("/local", accesscontrol.RuleConfig{Attributes: []string{"ROLE_USER"}}), accesscontrol.NewSegmentPrefixRule("/", accesscontrol.RuleConfig{Attributes: []string{securitycontract.AttributePublicAccess}})}),
            },
        },
    )

    firewall := builder.BuildAndCompile().Firewalls()[0]
    if attributes, _ := firewall.AccessControl().Match("/admin"); 1 != len(attributes) || securitycontract.AttributePublicAccess != attributes[0] {
        t.Fatalf("expected the firewall to leave the global /admin rule out, but it inherited it: %v", attributes)
    }

    if _, matched := firewall.AccessControl().Match("/local"); false == matched {
        t.Fatalf("expected the firewall to enforce its own /local rule")
    }
}

func TestBuilder_AddFirewallRefusesANilRule(t *testing.T) {
    var typedNilRule securitycontract.Rule = (*security.ApiKeyHeaderRule)(nil)

    for _, testCase := range []struct {
        name string
        rule securitycontract.Rule
    }{
        {"nil", nil},
        {"typed nil", typedNilRule},
    } {
        t.Run(testCase.name, func(t *testing.T) {
            testhelper.AssertPanicsWithError(t, func() {
                NewBuilder().AddFirewall(
                    "api",
                    security.NewPathPrefixMatcher("/api"),
                    &anonymousTokenSource{},
                    FirewallConfig{
                        Rules: []securitycontract.Rule{testCase.rule},
                    },
                )
            }, "security firewall rule is nil")
        })
    }
}

func TestBuilder_AddFirewallRefusesANameAlreadyDeclared(t *testing.T) {
    builder := NewBuilder().AddFirewall(
        "api",
        security.NewPathPrefixMatcher("/api"),
        &anonymousTokenSource{},
        openFirewallConfig(),
    )

    testhelper.AssertPanicsWithError(t, func() {
        builder.AddFirewall(
            "api",
            security.NewPathPrefixMatcher("/admin"),
            &anonymousTokenSource{},
            openFirewallConfig(),
        )
    }, "security firewall name is already declared")
}

func TestBuilder_RefusesAnUnavailableRetryAfterOutsideItsRule(t *testing.T) {
    for name, value := range unavailableRetryAfterRefusedValues() {
        t.Run(name, func(t *testing.T) {
            expectRefusalField(t, "GlobalConfig.UnavailableRetryAfter", "", func() {
                NewBuilder().SetGlobal(GlobalConfig{UnavailableRetryAfter: value})
            })

            override := openFirewallConfig().Override
            override.UnavailableRetryAfter = value
            expectRefusalField(t, "FirewallConfig.Override.UnavailableRetryAfter", "api", func() {
                NewBuilder().AddFirewall("api", security.NewPathPrefixMatcher("/"), &anonymousTokenSource{}, FirewallConfig{Override: override})
            })

            _, globalErr := Compile(Configuration{global: GlobalConfig{UnavailableRetryAfter: value}})
            expectErrorField(t, globalErr, "GlobalConfig.UnavailableRetryAfter", "")

            _, overrideErr := Compile(Configuration{
                firewalls: []firewallDeclaration{
                    {name: "api", matcher: security.NewPathPrefixMatcher("/"), tokenSource: &anonymousTokenSource{}, config: FirewallConfig{Override: override}},
                },
            })
            expectErrorField(t, overrideErr, "FirewallConfig.Override.UnavailableRetryAfter", "api")
        })
    }

    for _, admitted := range []time.Duration{time.Second, time.Hour} {
        override := openFirewallConfig().Override
        override.UnavailableRetryAfter = bound.Of(admitted)

        NewBuilder().
            SetGlobal(GlobalConfig{UnavailableRetryAfter: bound.Of(admitted)}).
            AddFirewall("api", security.NewPathPrefixMatcher("/"), &anonymousTokenSource{}, FirewallConfig{Override: override}).
            BuildAndCompile()
    }
}

func TestSetGlobal_Csrf_UnknownMode_Refused(t *testing.T) {
    expectRefusalNamingField(t, "unknown security csrf mode", "GlobalConfig.Csrf.Mode", func() {
        NewBuilder().SetGlobal(GlobalConfig{Csrf: security.CsrfConfig{Mode: "strict"}})
    })
}

func TestAddFirewall_Csrf_UnknownMode_Refused(t *testing.T) {
    expectRefusalField(t, "FirewallConfig.Csrf.Mode", "main", func() {
        NewBuilder().AddFirewall("main", security.NewPathPrefixMatcher("/"), &anonymousTokenSource{}, FirewallConfig{Csrf: FirewallCsrfConfig{Mode: "Origin"}})
    })
}

func TestAddFirewall_Csrf_MalformedTrustedOrigin_Refused(t *testing.T) {
    for _, origin := range []string{"https://app.example/", "https://app.example?x", "https://*.example", " ", "app.example", "https://user@app.example"} {
        expectRefusalField(t, "FirewallConfig.Csrf.TrustedOrigins", "main", func() {
            NewBuilder().AddFirewall("main", security.NewPathPrefixMatcher("/"), &anonymousTokenSource{}, FirewallConfig{Csrf: FirewallCsrfConfig{TrustedOrigins: []string{"https://ok.example", origin}}})
        })
    }
}

func TestAddFirewall_Csrf_InvalidHeaderName_Refused(t *testing.T) {
    expectRefusalField(t, "FirewallConfig.Csrf.HeaderName", "main", func() {
        NewBuilder().AddFirewall("main", security.NewPathPrefixMatcher("/"), &anonymousTokenSource{}, FirewallConfig{Csrf: FirewallCsrfConfig{HeaderName: "X Csrf"}})
    })

    expectRefusalField(t, "FirewallConfig.Csrf.FieldName", "main", func() {
        NewBuilder().AddFirewall("main", security.NewPathPrefixMatcher("/"), &anonymousTokenSource{}, FirewallConfig{Csrf: FirewallCsrfConfig{FieldName: "token\t"}})
    })
}

func TestAddFirewall_Csrf_TokenPathNotLiteral_Refused(t *testing.T) {
    for _, path := range []string{"csrf", "/csrf/:id", "/csrf/{id}", "/csrf?x", "/a/../csrf"} {
        expectRefusalField(t, "FirewallConfig.Csrf.TokenPath", "main", func() {
            NewBuilder().AddFirewall("main", security.NewPathPrefixMatcher("/"), &anonymousTokenSource{}, FirewallConfig{Csrf: FirewallCsrfConfig{TokenPath: path, TokenUnmetered: true}})
        })
    }
}

func TestAddFirewall_Csrf_TokenPathOnADoorPath_Refused(t *testing.T) {
    expectRefusalNamingField(t, "the csrf token path of a firewall may not coincide with a door's", "FirewallConfig.Csrf.TokenPath", func() {
        NewBuilder().AddFirewall("main", security.NewPathPrefixMatcher("/"), &anonymousTokenSource{}, csrfLoginFirewallConfig(FirewallCsrfConfig{TokenPath: "/login/"}))
    })

    expectRefusalNamingField(t, "the csrf token path of a firewall may not coincide with a door's", "FirewallConfig.Csrf.TokenPath", func() {
        config := openFirewallConfig()
        config.Logout = LogoutConfig{Path: "/logout", Handler: &noopLogoutHandler{}}
        config.Csrf = FirewallCsrfConfig{TokenPath: "/logout"}
        NewBuilder().AddFirewall("main", security.NewPathPrefixMatcher("/"), &anonymousTokenSource{}, config)
    })
}

func TestAddFirewall_Csrf_TokenPathWithoutAMeteredLoginDoor_Refused(t *testing.T) {
    expectRefusalNamingField(t, "a security firewall csrf token door mints a session per cookie-less request, so it spends from the login door's limiter; declare FirewallConfig.Login with its Limiter, or FirewallConfig.Csrf.TokenUnmetered when a limiter in front of the application meters it", "FirewallConfig.Csrf.TokenPath", func() {
        config := openFirewallConfig()
        config.Csrf = FirewallCsrfConfig{TokenPath: "/csrf-token"}
        NewBuilder().AddFirewall("main", security.NewPathPrefixMatcher("/"), &anonymousTokenSource{}, config)
    })
}

func TestAddFirewall_Csrf_TokenUnmeteredMisplaced_Refused(t *testing.T) {
    expectRefusalNamingField(t, "a security firewall csrf token door declared unmetered needs a token path", "FirewallConfig.Csrf.TokenUnmetered", func() {
        config := openFirewallConfig()
        config.Csrf = FirewallCsrfConfig{TokenUnmetered: true}
        NewBuilder().AddFirewall("main", security.NewPathPrefixMatcher("/"), &anonymousTokenSource{}, config)
    })

    expectRefusalNamingField(t, "a security firewall csrf token door declared unmetered may not stand next to a login door that declares a limiter, which meters it", "FirewallConfig.Csrf.TokenUnmetered", func() {
        config := openFirewallConfig()
        config.Login = LoginConfig{Path: "/login", Handler: &noopLoginHandler{}, Limiter: &allowingRateLimiter{}}
        config.Csrf = FirewallCsrfConfig{TokenPath: "/csrf-token", TokenUnmetered: true}
        NewBuilder().AddFirewall("main", security.NewPathPrefixMatcher("/"), &anonymousTokenSource{}, config)
    })
}

func TestAddFirewall_Csrf_TokenPathMeteredOrDeclaredUnmetered_Accepted(t *testing.T) {
    for name, mutate := range map[string]func(*FirewallConfig){
        "login door with a limiter": func(config *FirewallConfig) {
            config.Login = LoginConfig{Path: "/login", Handler: &noopLoginHandler{}, Limiter: &allowingRateLimiter{}}
        },
        "login door declared unmetered": func(config *FirewallConfig) {
            config.Login = LoginConfig{Path: "/login", Handler: &noopLoginHandler{}, LimiterDisabled: true}
        },
        "login door declared unmetered, token declared unmetered": func(config *FirewallConfig) {
            config.Login = LoginConfig{Path: "/login", Handler: &noopLoginHandler{}, LimiterDisabled: true}
            config.Csrf.TokenUnmetered = true
        },
        "no login door, token declared unmetered": func(config *FirewallConfig) {
            config.Csrf.TokenUnmetered = true
        },
    } {
        t.Run(name, func(t *testing.T) {
            config := openFirewallConfig()
            config.Csrf = FirewallCsrfConfig{TokenPath: "/csrf-token"}
            mutate(&config)

            builder := NewBuilder()
            builder.AddFirewall("main", security.NewPathPrefixMatcher("/"), &anonymousTokenSource{}, config)

            doors := builder.BuildAndCompile().Firewalls()[0].Doors()
            if 0 == len(doors) || "/csrf-token" != doors[len(doors)-1].Path {
                t.Fatalf("expected the firewall compiled with its token door, got %+v", doors)
            }
        })
    }
}
