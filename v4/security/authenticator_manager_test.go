package security

import (
    "errors"
    nethttp "net/http"
    "testing"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal/testhelper"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

type testAuthenticator struct {
    supportsCallback     func(request httpcontract.Request) bool
    authenticateCallback func(request httpcontract.Request) (securitycontract.Token, error)
}

func (instance *testAuthenticator) Supports(request httpcontract.Request) bool {
    return instance.supportsCallback(request)
}

func (instance *testAuthenticator) Authenticate(runtimeInstance containercontract.Runtime, request httpcontract.Request) (securitycontract.Token, error) {
    return instance.authenticateCallback(request)
}

func TestAuthenticatorManager_ReturnsAnonymousWhenNoAuthenticatorSupports(t *testing.T) {
    manager := NewAuthenticatorManager([]securitycontract.Authenticator{
        &testAuthenticator{
            supportsCallback: func(request httpcontract.Request) bool { return false },
            authenticateCallback: func(request httpcontract.Request) (securitycontract.Token, error) {
                t.Fatalf("should not be called")
                return nil, nil
            },
        },
    })

    request := newSecurityTestRequest(nethttp.MethodGet, "/x", map[string]string{}, nil)

    token, _, err := manager.Authenticate(testRuntime(), request)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }
    if true == token.IsAuthenticated() {
        t.Fatalf("expected anonymous token")
    }
}

func TestAuthenticatorManager_ReturnsErrorWhenAuthenticatorErrors(t *testing.T) {
    expected := errors.New("auth error")

    manager := NewAuthenticatorManager([]securitycontract.Authenticator{
        &testAuthenticator{
            supportsCallback: func(request httpcontract.Request) bool { return true },
            authenticateCallback: func(request httpcontract.Request) (securitycontract.Token, error) {
                return nil, expected
            },
        },
    })

    request := newSecurityTestRequest(nethttp.MethodGet, "/x", map[string]string{}, nil)

    _, _, err := manager.Authenticate(testRuntime(), request)
    if nil == err {
        t.Fatalf("expected error")
    }
}

func TestAuthenticatorManager_ReturnsAnonymousWhenAuthenticatorReturnsNilToken(t *testing.T) {
    manager := NewAuthenticatorManager([]securitycontract.Authenticator{
        &testAuthenticator{
            supportsCallback: func(request httpcontract.Request) bool { return true },
            authenticateCallback: func(request httpcontract.Request) (securitycontract.Token, error) {
                return nil, nil
            },
        },
    })

    request := newSecurityTestRequest(nethttp.MethodGet, "/x", map[string]string{}, nil)

    token, _, err := manager.Authenticate(testRuntime(), request)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }
    if true == token.IsAuthenticated() {
        t.Fatalf("expected anonymous token")
    }
}

func TestAuthenticatorManager_FirstSupportingAuthenticatorWins(t *testing.T) {
    callsFirst := 0
    callsSecond := 0

    manager := NewAuthenticatorManager([]securitycontract.Authenticator{
        &testAuthenticator{
            supportsCallback: func(request httpcontract.Request) bool { return true },
            authenticateCallback: func(request httpcontract.Request) (securitycontract.Token, error) {
                callsFirst++
                return NewAuthenticatedToken("u1", []string{"ROLE_A"}, nil), nil
            },
        },
        &testAuthenticator{
            supportsCallback: func(request httpcontract.Request) bool { return true },
            authenticateCallback: func(request httpcontract.Request) (securitycontract.Token, error) {
                callsSecond++
                return NewAuthenticatedToken("u2", []string{"ROLE_B"}, nil), nil
            },
        },
    })

    request := newSecurityTestRequest(nethttp.MethodGet, "/x", map[string]string{}, nil)

    token, _, err := manager.Authenticate(testRuntime(), request)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }
    if false == token.IsAuthenticated() {
        t.Fatalf("expected authenticated token")
    }
    if "u1" != token.UserIdentifier() {
        t.Fatalf("unexpected user identifier")
    }

    if 1 != callsFirst {
        t.Fatalf("expected first authenticator to be called once")
    }
    if 0 != callsSecond {
        t.Fatalf("expected second authenticator to not be called")
    }
}

var _ securitycontract.Authenticator = (*testAuthenticator)(nil)

func TestNewAuthenticatorManager_TypedNilAuthenticatorPanics(t *testing.T) {
    var typedNilAuthenticator *ApiKeyHeaderAuthenticator

    testhelper.AssertPanicsWithError(t, func() {
        _ = NewAuthenticatorManager([]securitycontract.Authenticator{typedNilAuthenticator})
    }, "authenticator at index 0 is nil")
}

func TestNewAuthenticatorManager_ANilListAnswersTheAnonymousToken(t *testing.T) {
    token, _, err := NewAuthenticatorManager(nil).Authenticate(testRuntime(), newSecurityTestRequest(nethttp.MethodGet, "/x", map[string]string{}, nil))
    if nil != err || nil == token || true == token.IsAuthenticated() {
        t.Fatalf("expected an empty manager to answer the anonymous token, got %v, %v", token, err)
    }
}

func TestAuthenticatorManager_ANilRuntimeIsRefusedBeforeAnyAuthenticator(t *testing.T) {
    for name, runtimeInstance := range refusedRuntimes() {
        t.Run(name, func(t *testing.T) {
            calls := 0
            manager := NewAuthenticatorManager([]securitycontract.Authenticator{
                &testAuthenticator{
                    supportsCallback: func(request httpcontract.Request) bool {
                        calls = calls + 1
                        return true
                    },
                    authenticateCallback: func(request httpcontract.Request) (securitycontract.Token, error) {
                        calls = calls + 1
                        return NewAuthenticatedToken("u", nil, nil), nil
                    },
                },
            })

            token, usedAuthenticator, err := manager.Authenticate(runtimeInstance, newSecurityTestRequest(nethttp.MethodGet, "/x", map[string]string{}, nil))
            assertRefusedAsNilRuntime(t, err)

            if nil != token || true == usedAuthenticator || 0 != calls {
                t.Fatalf("expected no token, no authenticator used and no call, got %v, %v, %d", token, usedAuthenticator, calls)
            }
        })
    }
}

type runtimeRecordingAuthenticator struct {
    runtimes []containercontract.Runtime
}

func (instance *runtimeRecordingAuthenticator) Supports(request httpcontract.Request) bool {
    return true
}

func (instance *runtimeRecordingAuthenticator) Authenticate(runtimeInstance containercontract.Runtime, request httpcontract.Request) (securitycontract.Token, error) {
    instance.runtimes = append(instance.runtimes, runtimeInstance)

    return NewAuthenticatedToken("user-1", []string{"ROLE_USER"}, nil), nil
}

func TestAuthenticatorManager_HandsItsRuntimeToTheAuthenticator(t *testing.T) {
    authenticator := &runtimeRecordingAuthenticator{}
    runtimeInstance := newTestRuntime()

    if _, _, err := NewAuthenticatorManager([]securitycontract.Authenticator{authenticator}).Authenticate(runtimeInstance, newFirewallTestRequest("/x")); nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if 1 != len(authenticator.runtimes) || runtimeInstance != authenticator.runtimes[0] {
        t.Fatalf("expected the authenticator handed the manager's runtime, got %v", authenticator.runtimes)
    }
}
