package migrate

import (
    "testing"
)

func TestOptions_TheDefaultsAreTheExportedConstants(t *testing.T) {
    if "service.bunorm.manager_registry" != DefaultManagerRegistryServiceName {
        t.Fatalf("unexpected default registry service id: %q", DefaultManagerRegistryServiceName)
    }

    if "manager" != DefaultManagerFlagName {
        t.Fatalf("unexpected default manager flag name: %q", DefaultManagerFlagName)
    }

    if "db" != DefaultCommandPrefix {
        t.Fatalf("unexpected default command prefix: %q", DefaultCommandPrefix)
    }
}
