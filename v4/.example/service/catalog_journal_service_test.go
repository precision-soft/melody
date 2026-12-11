package service

import (
    "context"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/.example/repository"
    melodyapplication "github.com/precision-soft/melody/v4/application"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
)

func actorTestRuntime(processId string, userIdentifier string) melodycontainercontract.Runtime {
    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    scope := containerInstance.NewScope()

    if "" != processId {
        scope.MustOverrideProtectedInstance(melodyapplication.ServiceProcessContext, melodyapplication.NewProcessContext(processId, time.Now()), melodycontainer.OverrideOptions{})
    }

    runtimeInstance := melodyruntime.NewRun(context.Background(), scope)

    if "" != userIdentifier {
        firewall := melodysecurity.NewCompiledFirewall(melodysecurity.CompiledFirewallConfig{
            TokenSource:        melodysecurity.NewResolverTokenSource(func(melodycontainercontract.Runtime, melodyhttpcontract.Request) (melodysecuritycontract.Token, error) { return melodysecurity.NewAnonymousToken(), nil }, melodysecurity.ResolverTokenSourceConfig{}),
            Name:               "main",
            Matcher:            melodysecurity.NewPathPrefixMatcher("/"),
            MatcherDescription: "prefix /",
        })

        melodysecurity.SecurityContextSetOnRuntime(
            runtimeInstance,
            melodysecurity.NewSecurityContext(firewall, melodysecurity.NewAuthenticatedToken(userIdentifier, []string{"ROLE_USER"}, nil)),
        )
    }

    return runtimeInstance
}

func TestActorFromRuntime_NamesAConsoleRunByItsProcessId(t *testing.T) {
    actor := ActorFromRuntime(actorTestRuntime("4f0c2d9a-run", ""))

    if "process:4f0c2d9a-run" != actor {
        t.Fatalf("expected the console run named by its process id, got %q", actor)
    }
}

func TestActorFromRuntime_NamesTheSystemWithoutATokenOrAProcess(t *testing.T) {
    actor := ActorFromRuntime(actorTestRuntime("", ""))

    if repository.CatalogJournalActorSystem != actor {
        t.Fatalf("expected the system, got %q", actor)
    }
}

func TestActorFromRuntime_NamesTheSignedInUserAheadOfTheProcess(t *testing.T) {
    actor := ActorFromRuntime(actorTestRuntime("4f0c2d9a-run", "editor"))

    if "editor" != actor {
        t.Fatalf("expected the signed-in user, got %q", actor)
    }
}
