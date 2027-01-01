package awss3

import (
    "encoding/json"
    "errors"
    "fmt"
    "time"

    "github.com/minio/minio-go/v7"
    "github.com/minio/minio-go/v7/pkg/credentials"

    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

/* Client is the object storage client NewClient builds; Raw reaches the minio client under it, the one third-party type the module lets through. */
type Client struct {
    raw *minio.Client
}

/* Raw answers the minio client, for a call the module does not wrap. */
func (instance *Client) Raw() *minio.Client {
    return instance.raw
}

/* rawClientOf answers nil for a nil client and for a zero one, so both are refused as no client */
func rawClientOf(client *Client) *minio.Client {
    if nil == client {
        return nil
    }

    return client.raw
}

/* NewClient builds the client of endpoint, host:port without a scheme, an empty one refused naming the argument, under config's credentials. */
func NewClient(endpoint string, config Config) (*Client, error) {
    if "" == endpoint {
        return nil, exception.NewError("object storage endpoint is empty", exceptioncontract.Context{"argument": "endpoint"}, nil)
    }

    /* minio reads an empty access or secret key as anonymous access, so a missing credential would boot and fail later with a bare AccessDenied */
    if "" == config.AccessKey || "" == config.SecretKey {
        return nil, exception.NewError(
            "object storage credentials are incomplete: an empty access key or secret key would silently downgrade the client to anonymous access",
            map[string]any{"field": incompleteCredentialField(config), "endpoint": endpoint, "accessKeySet": "" != config.AccessKey, "secretKeySet": "" != config.SecretKey},
            nil,
        )
    }

    client, clientErr := minio.New(endpoint, &minio.Options{
        Creds:  credentials.NewStaticV4(config.AccessKey, config.SecretKey, ""),
        Secure: false == config.Insecure,
        Region: config.Region,
    })
    if nil != clientErr {
        return nil, exception.NewError(
            "object storage client creation failed",
            map[string]any{"endpoint": endpoint},
            clientErr,
        )
    }

    return &Client{raw: client}, nil
}

func incompleteCredentialField(config Config) string {
    if "" == config.AccessKey {
        return "Config.AccessKey"
    }

    return "Config.SecretKey"
}

/* Config declares the client's credentials and transport: AccessKey and SecretKey are required; Region is the client's default region, the server's when empty. */
type Config struct {
    AccessKey string
    SecretKey string
    /* Insecure selects plaintext http, the zero value https; a plaintext endpoint off this machine raises the boot warning aws.s3.plaintextEndpoint. */
    Insecure bool
    Region   string
}

/* String and Format reduce AccessKey and SecretKey to whether they were set; a Config inside an unexported field of another struct is walked by reflection, no method called. */
func (instance Config) String() string {
    return fmt.Sprintf(
        "aws.s3.Config{Region:%q, Insecure:%v, AccessKey:[redacted set=%v], SecretKey:[redacted set=%v]}",
        instance.Region,
        instance.Insecure,
        "" != instance.AccessKey,
        "" != instance.SecretKey,
    )
}

func (instance Config) Format(state fmt.State, verb rune) {
    _, _ = state.Write([]byte(instance.String()))
}

/* MarshalJSON writes the fields under their names with each secret reduced to whether it was set, so a Config logged or dumped as json carries no credential */
func (instance Config) MarshalJSON() ([]byte, error) {
    return json.Marshal(struct {
        AccessKey string
        SecretKey string
        Insecure  bool
        Region    string
    }{
        AccessKey: redactedSecret(instance.AccessKey),
        SecretKey: redactedSecret(instance.SecretKey),
        Insecure:  instance.Insecure,
        Region:    instance.Region,
    })
}

func redactedSecret(secret string) string {
    if "" == secret {
        return ""
    }

    return "[redacted]"
}

var ensureBucketOperationTimeoutRule = bound.Rule[time.Duration]{
    Name:              "EnsureBucketOptions.OperationTimeout",
    Default:           operationTimeoutRule.Default,
    Minimum:           operationTimeoutRule.Minimum,
    UnlimitedAdmitted: true,
}

/* EnsureBucketOptions declares how a missing bucket is created and how long the check may take; see the README. */
type EnsureBucketOptions struct {
    Region           string
    OperationTimeout bound.Duration
}

/* EnsureBucket creates the bucket when it does not exist, its calls bounded by the runtime's context; one that exists, or that a concurrent replica created first, is answered as success. A nil runtime, a nil client and an empty bucket are refused naming the argument. */
func EnsureBucket(runtimeInstance containercontract.Runtime, objectStorageClient *Client, bucket string, options EnsureBucketOptions) error {
    if runtimeErr := containercontract.RefuseNilRuntime(runtimeInstance, "awss3.EnsureBucket"); nil != runtimeErr {
        return runtimeErr
    }

    client := rawClientOf(objectStorageClient)
    if nil == client {
        return exception.NewError("object storage client is nil", exceptioncontract.Context{"argument": "client", "door": "awss3.EnsureBucket"}, nil)
    }

    if "" == bucket {
        return exception.NewError("object storage bucket is empty", exceptioncontract.Context{"argument": "bucket", "door": "awss3.EnsureBucket"}, nil)
    }

    operationTimeout, operationTimeoutErr := bound.Resolve(options.OperationTimeout, ensureBucketOperationTimeoutRule)
    if nil != operationTimeoutErr {
        return operationTimeoutErr
    }

    ctx, cancel := boundedContext(runtimeInstance.Context(), operationTimeout)
    defer cancel()

    exists, existsErr := client.BucketExists(ctx, bucket)
    if nil != existsErr {
        return exception.NewError("object storage bucket check failed", map[string]any{"bucket": bucket}, existsErr)
    }

    if true == exists {
        return nil
    }

    makeErr := client.MakeBucket(ctx, bucket, minio.MakeBucketOptions{Region: options.Region})
    if nil == makeErr {
        return nil
    }

    /* the create races other replicas, and BucketAlreadyExists also means another account owns the name, so only a fresh BucketExists proves the bucket is ours */
    switch minio.ToErrorResponse(makeErr).Code {
    case "BucketAlreadyOwnedByYou", "BucketAlreadyExists":
        existsNow, recheckErr := client.BucketExists(ctx, bucket)
        if nil == recheckErr && true == existsNow {
            return nil
        }

        /* a re-check that could not answer leaves the question open rather than answered "taken by another account": the refusal carries both, so an operator reads a network failure as one instead of chasing a name clash */
        if nil != recheckErr {
            return exception.NewError("object storage bucket creation failed and the re-check of its existence could not complete", map[string]any{"bucket": bucket}, errors.Join(makeErr, recheckErr))
        }
    }

    return exception.NewError("object storage bucket creation failed", map[string]any{"bucket": bucket}, makeErr)
}
