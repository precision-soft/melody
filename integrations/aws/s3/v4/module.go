package awss3

import (
    "reflect"

    applicationcontract "github.com/precision-soft/melody/v4/application/contract"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
)

/* ModuleConfig registers the storage service over Client and Bucket, built from Storage; an empty one registers nothing, and a Bucket, a Storage or a BucketCheck with no Client fails the boot. */
type ModuleConfig struct {
    Client      *Client
    Bucket      string
    Storage     StorageConfig
    BucketCheck BucketCheckConfig
}

/* BucketCheckConfig has the storage's provider ensure the bucket before it answers the storage; see the README. */
type BucketCheckConfig struct {
    Enabled     bool
    Region      string
    BootFailure containercontract.BootFailureMode
}

func NewModule(config ModuleConfig) *Module {
    return &Module{config: config, plaintextJudge: &plaintextEndpointJudge{}}
}

/* ModuleName is the name the module registers under, the one a boot report and a module lookup carry */
const ModuleName = "aws.s3"

type Module struct {
    config         ModuleConfig
    plaintextJudge *plaintextEndpointJudge
}

/* a Module built without NewModule judges with the storages built by hand */
func (instance *Module) plaintextEndpointJudge() *plaintextEndpointJudge {
    if nil == instance.plaintextJudge {
        return processPlaintextEndpointJudge
    }

    return instance.plaintextJudge
}

func (instance *Module) Name() string {
    return ModuleName
}

func (instance *Module) Description() string {
    return "registers the object storage service backed by an s3-compatible client"
}

func (instance *Module) RegisterServices(registrar applicationcontract.ServiceRegistrar) {
    if nil == rawClientOf(instance.config.Client) {
        if "" != instance.config.Bucket {
            exception.Panic(exception.NewError(
                "the aws.s3 module is handed a bucket and has no client",
                map[string]any{"field": "ModuleConfig.Bucket", "requires": "ModuleConfig.Client"},
                nil,
            ))
        }

        if false == reflect.ValueOf(instance.config.BucketCheck).IsZero() {
            exception.Panic(exception.NewError(
                "the aws.s3 module is handed a bucket check and has no client",
                map[string]any{"field": "ModuleConfig.BucketCheck", "requires": "ModuleConfig.Client"},
                nil,
            ))
        }

        if false == reflect.ValueOf(instance.config.Storage).IsZero() {
            exception.Panic(exception.NewError(
                "the aws.s3 module is handed a storage configuration and has no client",
                map[string]any{"field": "ModuleConfig.Storage", "requires": "ModuleConfig.Client"},
                nil,
            ))
        }

        return
    }

    bucketCheck := instance.config.BucketCheck
    if false == bucketCheck.Enabled && false == reflect.ValueOf(bucketCheck).IsZero() {
        exception.Panic(exception.NewError(
            "the aws.s3 module's bucket check is configured and not enabled",
            map[string]any{"field": "ModuleConfig.BucketCheck", "requires": "ModuleConfig.BucketCheck.Enabled"},
            nil,
        ))
    }

    registerStorageService(registrar, rawClientOf(instance.config.Client), instance.config.Bucket, instance.config.Storage, bucketCheck, instance.plaintextEndpointJudge())
}

/* the code is declared whether or not a client is handed, so MELODY_BOOT_WARNINGS_IGNORED may name it in every environment the module is registered in */
func (instance *Module) RegisterBootWarnings(registrar applicationcontract.BootWarningRegistrar) {
    registrar.DeclareBootWarning(BootWarningNamePlaintextEndpoint, applicationcontract.BootWarningConfig{})

    if nil == rawClientOf(instance.config.Client) {
        return
    }

    warning := plaintextEndpointWarningOf(rawClientOf(instance.config.Client), instance.plaintextEndpointJudge())
    if nil == warning || false == warning.judge.mark(warning.endpoint) {
        return
    }

    registrar.AddBootWarning(warning.bootWarning())
}

var (
    _ applicationcontract.Module            = (*Module)(nil)
    _ applicationcontract.ServiceModule     = (*Module)(nil)
    _ applicationcontract.BootWarningModule = (*Module)(nil)
)
