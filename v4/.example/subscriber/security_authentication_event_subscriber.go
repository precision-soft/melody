package subscriber

import (
    "time"

    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyevent "github.com/precision-soft/melody/v4/event"
    melodyeventcontract "github.com/precision-soft/melody/v4/event/contract"
    melodymiddleware "github.com/precision-soft/melody/v4/http/middleware"
    melodylogging "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
)

func NewSecurityAuthenticationEventSubscriber() *SecurityAuthenticationEventSubscriber {
    return &SecurityAuthenticationEventSubscriber{}
}

type SecurityAuthenticationEventSubscriber struct{}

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
        if nil != requestInstance && nil != requestInstance.HttpRequest() && nil != requestInstance.HttpRequest().URL {
            path = requestInstance.HttpRequest().URL.Path
            method = requestInstance.HttpRequest().Method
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
            clientAddress = melodymiddleware.KernelAttestedClientIp(requestInstance)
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
                "clientAddress": clientAddress,
                "occurredAt":    eventValue.Timestamp().UTC().Format(time.RFC3339),
            },
        )

        return nil
    }
}

var _ melodyeventcontract.EventSubscriber = (*SecurityAuthenticationEventSubscriber)(nil)
