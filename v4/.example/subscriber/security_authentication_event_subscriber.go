package subscriber

import (
    "time"

    examplesecurity "github.com/precision-soft/melody/v4/.example/security"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyevent "github.com/precision-soft/melody/v4/event"
    melodyeventcontract "github.com/precision-soft/melody/v4/event/contract"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodymiddleware "github.com/precision-soft/melody/v4/http/middleware"
    melodylogging "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
)

/* NewSecurityAuthenticationEventSubscriber names the client of a success and a failure through clientAddress, the resolver the login door's limiter charges, nil reading melodymiddleware.KernelAttestedClientIp */
func NewSecurityAuthenticationEventSubscriber(clientAddress func(request melodyhttpcontract.Request) string) *SecurityAuthenticationEventSubscriber {
    if nil == clientAddress {
        clientAddress = melodymiddleware.KernelAttestedClientIp
    }

    return &SecurityAuthenticationEventSubscriber{clientAddress: clientAddress}
}

type SecurityAuthenticationEventSubscriber struct {
    clientAddress func(request melodyhttpcontract.Request) string
}

func (instance *SecurityAuthenticationEventSubscriber) SubscribedEvents() map[string][]melodyeventcontract.SubscribedEvent {
    return map[string][]melodyeventcontract.SubscribedEvent{
        melodysecuritycontract.EventSecurityLoginSuccess: {
            melodyevent.NewSubscribedEvent(instance.onLoginSuccess(), melodyeventcontract.ListenerConfig{}),
        },
        melodysecuritycontract.EventSecurityLoginFailure: {
            melodyevent.NewSubscribedEvent(instance.onLoginFailure(), melodyeventcontract.ListenerConfig{}),
        },
    }
}

func (instance *SecurityAuthenticationEventSubscriber) onLoginSuccess() melodyeventcontract.EventListener {
    return func(runtimeInstance melodycontainercontract.Runtime, eventValue melodyeventcontract.Event) error {
        payloadValue := eventValue.Payload()
        payloadInstance, ok := payloadValue.(*melodysecurity.LoginSuccessEvent)
        if false == ok {
            return nil
        }
        if nil == payloadInstance {
            return nil
        }

        requestInstance := payloadInstance.Request()
        path := ""
        method := ""
        clientAddress := ""
        if nil != requestInstance && nil != requestInstance.HttpRequest() && nil != requestInstance.HttpRequest().URL {
            path = requestInstance.HttpRequest().URL.Path
            method = requestInstance.HttpRequest().Method
            clientAddress = instance.clientAddress(requestInstance)
        }

        token := payloadInstance.Token()
        userIdentifier := ""
        roles := []string{}
        if nil != token {
            userIdentifier = token.UserIdentifier()
            roles = token.Roles()
        }

        logger := melodylogging.LoggerMustFromRuntime(runtimeInstance)
        logger.Info(
            "security login success",
            loggingcontract.Context{
                "method":         method,
                "path":           path,
                "userIdentifier": userIdentifier,
                "roles":          roles,
                "clientAddress":  clientAddress,
                "occurredAt":     eventValue.Timestamp().UTC().Format(time.RFC3339),
            },
        )

        return nil
    }
}

func (instance *SecurityAuthenticationEventSubscriber) onLoginFailure() melodyeventcontract.EventListener {
    return func(runtimeInstance melodycontainercontract.Runtime, eventValue melodyeventcontract.Event) error {
        payloadValue := eventValue.Payload()
        payloadInstance, ok := payloadValue.(*melodysecurity.LoginFailureEvent)
        if false == ok {
            return nil
        }
        if nil == payloadInstance {
            return nil
        }

        requestInstance := payloadInstance.Request()
        path := ""
        method := ""
        clientAddress := ""
        if nil != requestInstance && nil != requestInstance.HttpRequest() && nil != requestInstance.HttpRequest().URL {
            path = requestInstance.HttpRequest().URL.Path
            method = requestInstance.HttpRequest().Method
            clientAddress = instance.clientAddress(requestInstance)
        }

        payloadErr := payloadInstance.Err()
        errString := ""
        if nil != payloadErr {
            errString = payloadErr.Error()
        }

        logger := melodylogging.LoggerMustFromRuntime(runtimeInstance)
        logger.Warning(
            "security login failure",
            loggingcontract.Context{
                "method":        method,
                "path":          path,
                "error":         errString,
                "account":       accountDigestOf(requestInstance),
                "clientAddress": clientAddress,
                "occurredAt":    eventValue.Timestamp().UTC().Format(time.RFC3339),
            },
        )

        return nil
    }
}

/* accountDigestOf answers the digest the sign-in budget keyed the attempt on, empty for a door that named no account */
func accountDigestOf(requestInstance melodyhttpcontract.Request) string {
    if nil == requestInstance || nil == requestInstance.Attributes() {
        return ""
    }

    value, exists := requestInstance.Attributes().Get(examplesecurity.RequestAttributeLoginAccountDigest)
    if false == exists {
        return ""
    }

    digest, isText := value.(string)
    if false == isText {
        return ""
    }

    return digest
}

var _ melodyeventcontract.EventSubscriber = (*SecurityAuthenticationEventSubscriber)(nil)
