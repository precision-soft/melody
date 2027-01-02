package contract

import (
    "sort"
    "testing"

    "github.com/precision-soft/melody/v4/internal"
)

func TestBootWarningNames_EveryFrameworkCodeIsExportedUnderItsName(t *testing.T) {
    exported := []string{
        BootWarningNameFirewallDoorReachUnknown,
        BootWarningNameSessionUnboundedTtlOnBoundedDefaultStorage,
        BootWarningNameProcessEnvironmentVariableIgnored,
        BootWarningNameStaticCacheMaxAgeIgnored,
        BootWarningNameRetryPolicyServiceIgnored,
        BootWarningNameServiceBuiltAtBootFailed,
        BootWarningNameCsrfDisabledOnLoginFirewall,
        BootWarningNameMessageBusConfigIgnored,
        BootWarningNameRoleHierarchyNotApplied,
        BootWarningNameSessionInMemoryStorage,
        BootWarningNameCacheInMemoryBackend,
        BootWarningNameAttributeOutsideRolePrefix,
        BootWarningNameMailerLogTransportOutsideDevelopment,
        BootWarningNameTotpInMemoryReplayGuard,
        BootWarningNameHmacInMemoryNonceGuard,
        BootWarningNameStaticCompressedCacheUnavailable,
        BootWarningNameKernelSecretGenerated,
        BootWarningNameTeardownCollaboratorFiledAfterBoot,
        BootWarningNameOpenApiUnreadableStringOption,
        BootWarningNameEnvironmentFilesIgnored,
        BootWarningNameHttpContextNeverCancelled,
    }

    frameworkCodes := internal.NewBootWarningRegistry().Names()

    sort.Strings(exported)
    sort.Strings(frameworkCodes)

    if len(frameworkCodes) != len(exported) {
        t.Fatalf("expected the %d framework codes exported, got %d", len(frameworkCodes), len(exported))
    }

    for index := range exported {
        if frameworkCodes[index] != exported[index] {
            t.Fatalf("expected the framework code %q exported, got %q", frameworkCodes[index], exported[index])
        }
    }
}
