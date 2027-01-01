package security

import (
    "github.com/precision-soft/melody/v4/exception"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
)

type firewallRegistry struct {
    compiledConfiguration *CompiledConfiguration
}

func newFirewallRegistry(compiledConfiguration *CompiledConfiguration) *firewallRegistry {
    if nil == compiledConfiguration {
        exception.Panic(exception.NewError("compiled security configuration is nil", nil, nil))
    }

    return &firewallRegistry{compiledConfiguration: compiledConfiguration}
}

func (instance *firewallRegistry) Match(request httpcontract.Request) (*CompiledFirewall, bool) {
    /* IsNil: a request that cannot be read selects no firewall rather than crashing the walk */
    if true == exception.IsNil(request) {
        return nil, false
    }

    for _, firewall := range instance.compiledConfiguration.firewalls {
        /* IsNil: a zero CompiledFirewall carries no matcher, and Matches below dereferences it on every request */
        if nil == firewall || true == exception.IsNil(firewall.Matcher()) {
            continue
        }

        if true == firewall.Matcher().Matches(request) {
            return firewall, true
        }
    }

    return nil, false
}

func (instance *firewallRegistry) GlobalAccessControl() *AccessControl {
    return instance.compiledConfiguration.GlobalAccessControl()
}
