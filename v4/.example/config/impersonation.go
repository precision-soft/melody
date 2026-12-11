package config

import (
    "unicode/utf8"

    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/repository"
    "github.com/precision-soft/melody/v4/.example/security"
    "github.com/precision-soft/melody/v4/.example/service"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
)

func (instance *Module) buildImpersonation() {
    instance.impersonatedUsers = &directoryImpersonatedUserResolver{roleHierarchy: security.NewRoleHierarchy()}
}

type directoryImpersonatedUserResolver struct {
    roleHierarchy *melodysecurity.RoleHierarchy
}

/* an account that could administer is denied: the framework's ceiling refuses only a holder of the switch role, which is refused here too */
func (instance *directoryImpersonatedUserResolver) ResolveImpersonatedUser(
    runtimeInstance melodycontainercontract.Runtime,
    identifier string,
) (melodysecuritycontract.Token, error) {
    if false == service.CacheSafeIdentifier(identifier) || false == utf8.ValidString(identifier) {
        return nil, nil
    }

    userRepository, resolveErr := melodyruntime.FromRuntime[repository.UserRepository](runtimeInstance, repository.ServiceUserRepository)
    if nil != resolveErr {
        return nil, melodyexception.MarkInfrastructureFailure(resolveErr)
    }

    account, found, findErr := userRepository.FindById(runtimeInstance, identifier)
    if nil != findErr {
        return nil, melodyexception.MarkInfrastructureFailure(findErr)
    }

    if false == found || nil == account || "" == account.Password || 0 == len(account.Roles) {
        return nil, nil
    }

    expanded := instance.roleHierarchy.ExpandRoles(account.Roles)
    if true == security.HoldsRole(expanded, melodysecuritycontract.RoleAllowedToSwitch) || true == security.HoldsRole(expanded, entity.RoleAdmin) {
        return nil, nil
    }

    return melodysecurity.NewAuthenticatedToken(account.Id, append([]string{}, account.Roles...), nil), nil
}
