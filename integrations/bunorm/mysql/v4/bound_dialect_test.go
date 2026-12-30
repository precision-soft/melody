package mysql

import (
    "bytes"
    "context"
    "fmt"
    "net"
    "os"
    "strings"
    "sync"
    "testing"

    driver "github.com/go-sql-driver/mysql"
    "github.com/precision-soft/melody/integrations/bunorm/v4/encrypt"
    applicationcontract "github.com/precision-soft/melody/v4/application/contract"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/schema"
)

func openBoundDatabase(t *testing.T, dialect func(schema.Dialect) schema.Dialect) *bun.DB {
    t.Helper()

    dsn := os.Getenv("MYSQL_DSN")
    if "" == dsn {
        t.Skip("MYSQL_DSN not set; skipping the bound dialect integration test")
    }

    dsnConfig, parseErr := driver.ParseDSN(dsn)
    if nil != parseErr {
        t.Fatal(parseErr)
    }

    host, port, splitErr := net.SplitHostPort(dsnConfig.Addr)
    if nil != splitErr {
        t.Skipf("MYSQL_DSN address %q is not host:port; skipping", dsnConfig.Addr)
    }

    database, openErr := newTestProvider(ProviderConfig{Retry: singleAttemptRetry, Dialect: dialect}).Open(
        testRuntime(),
        newTestParameters(host, port, dsnConfig.DBName, dsnConfig.User, dsnConfig.Passwd),
        nil,
    )
    if nil != openErr {
        t.Fatal(openErr)
    }
    t.Cleanup(func() { _ = database.Close() })

    return database
}

type organisationSecrets struct {
    Iban encrypt.EncryptedString `bun:"iban,type:varchar(512)"`
}

type organisationOwner struct {
    bun.BaseModel `bun:"table:melody_bound_dialect_owner"`

    Id    int64                   `bun:"id,pk"`
    Phone encrypt.EncryptedString `bun:"phone,type:varchar(512)"`
}

type organisationClient struct {
    bun.BaseModel `bun:"table:melody_bound_dialect_client,alias:client"`

    Id      int64                                `bun:"id,pk"`
    Email   encrypt.EncryptedDeterministicString `bun:"email,type:varchar(512)"`
    Note    *encrypt.EncryptedString             `bun:"note,type:varchar(512)"`
    Secrets organisationSecrets                  `bun:"embed:secret_"`
    OwnerId int64                                `bun:"owner_id"`
    Owner   *organisationOwner                   `bun:"rel:belongs-to,join:owner_id=id"`
}

type productionRegistrar struct {
    applicationcontract.ServiceRegistrar
}

func (instance productionRegistrar) Environment() string { return "prod" }

func (instance productionRegistrar) RegisterService(string, any, containercontract.RegisterOptions) {}

func organisationModule(fill byte) *encrypt.Module {
    keys := encrypt.NewStaticKeyProvider(encrypt.KeyRing{CurrentKeyId: "k1", Keys: map[string][]byte{"k1": bytes.Repeat([]byte{fill}, 32)}})
    module := encrypt.NewModule(encrypt.ModuleConfig{Cipher: encrypt.NewCipher(keys, encrypt.CipherConfig{}), BoundDialectsOnly: true})
    module.RegisterServices(productionRegistrar{})

    return module
}

/* one organisation writes and reads its own rows through every door a model and a query argument have */
func exerciseOrganisation(ctx context.Context, database *bun.DB, id int64) error {
    note := encrypt.EncryptedString(fmt.Sprintf("note-%d", id))
    owner := &organisationOwner{Id: id, Phone: encrypt.EncryptedString(fmt.Sprintf("phone-%d", id))}
    client := &organisationClient{Id: id, Email: encrypt.EncryptedDeterministicString(fmt.Sprintf("%d@example.com", id)), Note: &note, OwnerId: id}
    client.Secrets.Iban = encrypt.EncryptedString(fmt.Sprintf("iban-%d", id))

    writeErr := database.RunInTx(ctx, nil, func(ctx context.Context, transaction bun.Tx) error {
        if _, insertErr := transaction.NewInsert().Model(owner).Exec(ctx); nil != insertErr {
            return insertErr
        }

        _, insertErr := transaction.NewInsert().Model(client).Exec(ctx)

        return insertErr
    })
    if nil != writeErr {
        return writeErr
    }

    if _, updateErr := database.NewUpdate().Model((*organisationClient)(nil)).Set("note = ?", encrypt.EncryptedString("changed")).Where("id = ?", id).Exec(ctx); nil != updateErr {
        return updateErr
    }

    read := &organisationClient{}
    if selectErr := database.NewSelect().Model(read).Relation("Owner").Where("client.email IN (?)", bun.In([]encrypt.EncryptedDeterministicString{client.Email})).Scan(ctx); nil != selectErr {
        return selectErr
    }

    if id != read.Id || client.Email != read.Email || nil == read.Note || "changed" != string(*read.Note) || client.Secrets.Iban != read.Secrets.Iban || nil == read.Owner || owner.Phone != read.Owner.Phone {
        return fmt.Errorf("row %d came back changed", id)
    }

    return nil
}

func TestProviderDialect_TwoOrganisationsUnderTwoKeysShareTheProcess(t *testing.T) {
    ctx := context.Background()
    databases := []*bun.DB{openBoundDatabase(t, organisationModule(1).BindDialect), openBoundDatabase(t, organisationModule(2).BindDialect)}
    models := []any{(*organisationClient)(nil), (*organisationOwner)(nil)}
    for _, model := range models {
        if _, dropErr := databases[0].NewDropTable().Model(model).IfExists().Exec(ctx); nil != dropErr {
            t.Fatal(dropErr)
        }
        if _, createErr := databases[0].NewCreateTable().Model(model).Exec(ctx); nil != createErr {
            t.Fatal(createErr)
        }
        t.Cleanup(func() { _, _ = databases[0].NewDropTable().Model(model).IfExists().Exec(ctx) })
    }

    var group sync.WaitGroup
    for organisation, database := range databases {
        for row := range 20 {
            group.Add(1)
            go func() {
                defer group.Done()

                if exerciseErr := exerciseOrganisation(ctx, database, int64(1000*organisation+row+1)); nil != exerciseErr {
                    t.Errorf("organisation %d: %v", organisation, exerciseErr)
                }
            }()
        }
    }
    group.Wait()

    if foreignErr := databases[1].NewSelect().Model(&organisationClient{}).Where("client.id = 1").Scan(ctx); nil == foreignErr {
        t.Fatal("expected the first organisation's row unreadable under the second's key")
    }

    unbound := openBoundDatabase(t, nil)
    _, unboundErr := unbound.NewInsert().Model(&organisationOwner{Id: 5000, Phone: "phone"}).Exec(ctx)
    if nil == unboundErr {
        t.Fatal("expected a database without the bound dialect refused, not written under a key")
    }
}

func TestProviderDialect_AWrapperThatAnswersNothingFailsTheOpen(t *testing.T) {
    if _, wrapErr := (&Provider{dialect: func(schema.Dialect) schema.Dialect { return nil }}).wrappedDialect(nil); nil == wrapErr || false == strings.Contains(wrapErr.Error(), "answered no dialect") {
        t.Fatalf("expected the open refused, got %v", wrapErr)
    }
}
