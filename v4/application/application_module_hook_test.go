package application

import (
    "os"
    "path/filepath"
    "regexp"
    "slices"
    "testing"

    applicationcontract "github.com/precision-soft/melody/v4/application/contract"
    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/internal/testhelper"
    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
)

type formerSignatureCliModule struct {
    fakeModule
}

func (instance formerSignatureCliModule) RegisterCliCommands(kernelInstance kernelcontract.Kernel) []clicontract.Command {
    return nil
}

type otherBuilderSecurityModule struct {
    fakeModule
}

func (instance *otherBuilderSecurityModule) RegisterSecurity(builder string) {}

type answeringServiceModule struct {
    fakeModule
}

func (instance answeringServiceModule) RegisterServices(registrar applicationcontract.ServiceRegistrar) error {
    return nil
}

type namesProviderModule struct {
    fakeModule
}

func (instance namesProviderModule) Modules() []string {
    return nil
}

type pointerHookModule struct {
    fakeModule
}

func (instance *pointerHookModule) RegisterHttpRoutes(kernelInstance kernelcontract.Kernel) {}

type ownMethodModule struct {
    fakeModule
}

func (instance ownMethodModule) RegisterDiscounts() {}

type warningOnlyModule struct {
    fakeModule
}

func (instance *warningOnlyModule) RegisterBootWarnings(registrar applicationcontract.BootWarningRegistrar) {
}

func TestRegisterModule_RefusesAHookTheBootWouldNotCall(t *testing.T) {
    cases := map[string]struct {
        moduleInstance applicationcontract.Module
        expected       string
    }{
        "the third major's command hook": {
            formerSignatureCliModule{fakeModule{name: "shop"}},
            `the module "shop" has a method RegisterCliCommands the boot would not call: its signature is not func(contract.Kernel, contract.CliCommandRegistrar)`,
        },
        "a security hook of another builder": {
            &otherBuilderSecurityModule{fakeModule{name: "shop"}},
            `the module "shop" has a method RegisterSecurity the boot would not call: its signature is not`,
        },
        "a hook that answers an error": {
            answeringServiceModule{fakeModule{name: "shop"}},
            `the module "shop" has a method RegisterServices the boot would not call: its signature is not func(contract.ServiceRegistrar)`,
        },
        "a provider that answers something else than modules": {
            namesProviderModule{fakeModule{name: "shop"}},
            `the module "shop" has a method Modules the boot would not call: its signature is not func() []contract.Module`,
        },
        "a pointer's hook on a value": {
            pointerHookModule{fakeModule{name: "shop"}},
            `the module "shop" has a method RegisterHttpRoutes the boot would not call: it is declared on the pointer and the module is registered by value`,
        },
    }

    for name, testCase := range cases {
        t.Run(name, func(t *testing.T) {
            for doorName, register := range map[string]func(applicationInstance *Application){
                "RegisterModule": func(applicationInstance *Application) {
                    applicationInstance.RegisterModule(testCase.moduleInstance)
                },
                "RegisterModuleProvider": func(applicationInstance *Application) {
                    applicationInstance.RegisterModuleProvider(bareModuleProvider{children: []applicationcontract.Module{testCase.moduleInstance}})
                },
            } {
                t.Run(doorName, func(t *testing.T) {
                    testhelper.AssertPanicsWithError(t, func() { register(&Application{}) }, testCase.expected)
                })
            }
        })
    }
}

func TestRegisterModule_AdmitsAHookOfTheContractAndAMethodOfItsOwn(t *testing.T) {
    applicationInstance := &Application{}

    applicationInstance.RegisterModule(&pointerHookModule{fakeModule{name: "routes"}})
    applicationInstance.RegisterModule(ownMethodModule{fakeModule{name: "discounts"}})

    /* its hook is also part of HttpRouteBootWarningModule, whose other hook it leaves out */
    applicationInstance.RegisterModule(&warningOnlyModule{fakeModule{name: "warnings"}})

    if 3 != len(applicationInstance.modules) {
        t.Fatalf("expected the three modules registered, got %d", len(applicationInstance.modules))
    }
}

func TestModuleHookContracts_ListEveryModuleContract(t *testing.T) {
    listed := []string{}
    for _, hookContract := range moduleHookContracts {
        listed = append(listed, hookContract.Name())
    }

    declared := []string{"ModuleProvider", "SecurityModule"}
    paths, globErr := filepath.Glob("contract/*_module.go")
    if nil != globErr {
        t.Fatal(globErr)
    }
    for _, path := range paths {
        content, readErr := os.ReadFile(path)
        if nil != readErr {
            t.Fatal(readErr)
        }
        for _, matched := range regexp.MustCompile(`(?m)^type (\w+Module) interface`).FindAllStringSubmatch(string(content), -1) {
            declared = append(declared, matched[1])
        }
    }

    slices.Sort(listed)
    slices.Sort(declared)
    if false == slices.Equal(declared, listed) {
        t.Fatalf("the hooks checked at registration are %v, the contracts are %v", listed, declared)
    }
}
