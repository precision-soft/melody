package security

import (
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

/* NewFirewall checks the rules in order; a nil rule is refused by its index, and the caller's slice is copied. */
func NewFirewall(rules []securitycontract.Rule) *Firewall {
    for index, rule := range rules {
        if true == internal.IsNilInterface(rule) {
            exception.Panic(
                exception.NewError(
                    "security firewall rule is nil",
                    exceptioncontract.Context{
                        "index": index,
                    },
                    nil,
                ),
            )
        }
    }

    return &Firewall{
        rules: append([]securitycontract.Rule{}, rules...),
    }
}

type Firewall struct {
    rules []securitycontract.Rule
}

/* appliesTo answers whether a rule of the firewall applies to the request, so an admitted request is known to have passed a gate of its own */
func (instance *Firewall) appliesTo(request httpcontract.Request) bool {
    for _, rule := range instance.rules {
        if true == rule.Applies(request) {
            return true
        }
    }

    return false
}

/* Check refuses a nil runtime before the first rule. */
func (instance *Firewall) Check(runtimeInstance containercontract.Runtime, request httpcontract.Request) error {
    if refuseErr := containercontract.RefuseNilRuntime(runtimeInstance, "security.Firewall.Check"); nil != refuseErr {
        return refuseErr
    }

    for _, rule := range instance.rules {
        if false == rule.Applies(request) {
            continue
        }

        err := rule.Check(runtimeInstance, request)
        if nil != err {
            return err
        }
    }

    return nil
}
