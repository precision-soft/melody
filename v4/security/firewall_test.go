package security

import (
    "errors"
    "testing"

    "github.com/precision-soft/melody/v4/bag"
    bagcontract "github.com/precision-soft/melody/v4/bag/contract"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal/testhelper"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

type firewallTestRule struct {
    appliesCallback func(request httpcontract.Request) bool
    checkCallback   func(request httpcontract.Request) error
}

func (instance *firewallTestRule) Applies(request httpcontract.Request) bool {
    return instance.appliesCallback(request)
}

func (instance *firewallTestRule) Check(runtimeInstance containercontract.Runtime, request httpcontract.Request) error {
    return instance.checkCallback(request)
}

var _ securitycontract.Rule = (*firewallTestRule)(nil)

func TestFirewall_NewFirewall_PanicsOnNilRule(t *testing.T) {
    defer func() {
        if nil == recover() {
            t.Fatalf("expected panic")
        }
    }()

    _ = NewFirewall([]securitycontract.Rule{nil})
}

func TestFirewall_Check_CallsOnlyApplicableRules(t *testing.T) {
    callsA := 0
    callsB := 0

    firewall := NewFirewall([]securitycontract.Rule{
        &firewallTestRule{
            appliesCallback: func(request httpcontract.Request) bool {
                return true
            },
            checkCallback: func(request httpcontract.Request) error {
                callsA++
                return nil
            },
        },
        &firewallTestRule{
            appliesCallback: func(request httpcontract.Request) bool {
                return false
            },
            checkCallback: func(request httpcontract.Request) error {
                callsB++
                return nil
            },
        },
    })

    err := firewall.Check(testRuntime(), newFirewallTestRequest("/admin"))
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if 1 != callsA {
        t.Fatalf("expected rule A to be checked once")
    }
    if 0 != callsB {
        t.Fatalf("expected rule B to not be checked")
    }
}

func TestFirewall_Check_ReturnsFirstError(t *testing.T) {
    expected := errors.New("denied")

    firewall := NewFirewall([]securitycontract.Rule{
        &firewallTestRule{
            appliesCallback: func(request httpcontract.Request) bool {
                return true
            },
            checkCallback: func(request httpcontract.Request) error {
                return expected
            },
        },
        &firewallTestRule{
            appliesCallback: func(request httpcontract.Request) bool {
                return true
            },
            checkCallback: func(request httpcontract.Request) error {
                t.Fatalf("should not reach second rule after error")
                return nil
            },
        },
    })

    err := firewall.Check(testRuntime(), newFirewallTestRequest("/admin"))
    if nil == err {
        t.Fatalf("expected error")
    }
}

var _ bagcontract.ParameterBag = bag.NewParameterBag()
var _ containercontract.Runtime = nil

func TestNewFirewall_TypedNilRulePanics(t *testing.T) {
    var typedNilRule *ApiKeyHeaderRule

    testhelper.AssertPanicsWithError(t, func() {
        _ = NewFirewall([]securitycontract.Rule{typedNilRule})
    }, "security firewall rule is nil")
}

func TestFirewall_Check_ANilRuntimeIsRefusedBeforeAnyRule(t *testing.T) {
    for name, runtimeInstance := range refusedRuntimes() {
        t.Run(name, func(t *testing.T) {
            calls := 0
            firewall := NewFirewall([]securitycontract.Rule{
                &firewallTestRule{
                    appliesCallback: func(request httpcontract.Request) bool {
                        calls = calls + 1
                        return true
                    },
                    checkCallback: func(request httpcontract.Request) error {
                        calls = calls + 1
                        return nil
                    },
                },
            })

            assertRefusedAsNilRuntime(t, firewall.Check(runtimeInstance, newFirewallTestRequest("/admin")))

            if 0 != calls {
                t.Fatalf("expected no rule to be consulted, got %d calls", calls)
            }
        })
    }
}

type runtimeRecordingRule struct {
    runtimes []containercontract.Runtime
}

func (instance *runtimeRecordingRule) Applies(request httpcontract.Request) bool {
    return true
}

func (instance *runtimeRecordingRule) Check(runtimeInstance containercontract.Runtime, request httpcontract.Request) error {
    instance.runtimes = append(instance.runtimes, runtimeInstance)

    return nil
}

func TestFirewall_Check_HandsItsRuntimeToTheRule(t *testing.T) {
    rule := &runtimeRecordingRule{}
    runtimeInstance := newTestRuntime()

    if err := NewFirewall([]securitycontract.Rule{rule}).Check(runtimeInstance, newFirewallTestRequest("/x")); nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if 1 != len(rule.runtimes) || runtimeInstance != rule.runtimes[0] {
        t.Fatalf("expected the rule handed the firewall's runtime, got %v", rule.runtimes)
    }
}
