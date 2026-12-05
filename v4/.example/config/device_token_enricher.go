package config

import (
    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/repository"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodyexceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
)

type deviceAccountLookup func(runtimeInstance containercontract.Runtime, userIdentifier string) (*entity.User, bool, error)

/* never from a cache: a cached copy would keep a deleted or demoted account's authority alive */
func repositoryDeviceAccountLookup(runtimeInstance containercontract.Runtime, userIdentifier string) (*entity.User, bool, error) {
    return repository.MustGetUserRepository(runtimeInstance.Context(), runtimeInstance.Scope()).FindById(runtimeInstance, userIdentifier)
}

type deviceAccountEnricher struct {
    lookup deviceAccountLookup
}

func newDeviceAccountEnricher(lookup deviceAccountLookup) deviceAccountEnricher {
    return deviceAccountEnricher{lookup: lookup}
}

func (instance deviceAccountEnricher) Enrich(
    runtimeInstance containercontract.Runtime,
    claims melodysecuritycontract.Claims,
) (melodysecuritycontract.Claims, error) {
    account, found, lookupErr := instance.lookup(runtimeInstance, claims.UserIdentifier)
    /* an infrastructure failure answers 503, apart from the refusal of a token whose account is gone */
    if nil != lookupErr {
        return claims, melodyexception.NewError(
            "the account a device token names could not be read",
            melodyexceptioncontract.Context{"userIdentifier": claims.UserIdentifier},
            melodyexception.MarkInfrastructureFailure(lookupErr),
        )
    }

    if false == found || nil == account {
        return claims, melodyexception.NewError(
            "the account a device token names no longer exists",
            melodyexceptioncontract.Context{"userIdentifier": claims.UserIdentifier},
            nil,
        )
    }

    claims.Roles = append([]string{}, account.Roles...)

    return claims, nil
}

var _ melodysecuritycontract.TokenEnricher = deviceAccountEnricher{}
