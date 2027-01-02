package audit

import (
    "context"
    "encoding/json"
    "errors"
    "os"
    "os/exec"
    "reflect"
    "strconv"
    "strings"
    "testing"
    "time"

    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect/mysqldialect"

    "github.com/precision-soft/melody/integrations/bunorm/v4/encrypt"
)

func TestAuditFieldName_SkipsManyToManyRelationField(t *testing.T) {
    field := reflect.StructField{
        Name: "Items",
        Type: reflect.TypeOf([]int{}),
        Tag:  `bun:"m2m:order_to_items,join:Order=Item"`,
    }

    _, skip := auditFieldName(field)
    if false == skip {
        t.Fatalf("expected an m2m relation field to be skipped like rel: fields, so a loaded relation is not diffed into the audit row")
    }
}

const redactedValueLiteral = "<redacted>"

func findChange(changes []Change, field string) (Change, bool) {
    for _, change := range changes {
        if field == change.Field {
            return change, true
        }
    }
    return Change{}, false
}

func TestChangeSet_UpdateCapturesOnlyChangedFields(t *testing.T) {
    before := product{Id: 1, Name: "old", Price: 10}
    after := product{Id: 1, Name: "new", Price: 10}

    changes := ChangeSet(before, after)

    if 1 != len(changes) {
        t.Fatalf("expected exactly one change, got %d (%+v)", len(changes), changes)
    }

    nameChange, found := findChange(changes, "name")
    if false == found {
        t.Fatalf("expected a name change")
    }

    if "old" != nameChange.Old || "new" != nameChange.New {
        t.Fatalf("unexpected name change: %+v", nameChange)
    }
}

func TestChangeSet_EmptyResultAlwaysSerialisesAsAnEmptyArray(t *testing.T) {
    identical := product{Id: 1, Name: "same", Price: 10}

    cases := map[string][]Change{
        "idempotent update": ChangeSet(identical, identical),
        "no models at all":  ChangeSet(nil, nil),
        "non-struct insert": ChangeSet(nil, "not-a-model"),
        "non-struct delete": ChangeSet(map[string]string{"a": "b"}, nil),
        "typed nil pointer": ChangeSet(nil, (*product)(nil)),
    }

    for name, changes := range cases {
        if 0 != len(changes) {
            t.Fatalf("%s: expected an empty change-set, got %+v", name, changes)
        }

        payload, marshalErr := json.Marshal(changes)
        if nil != marshalErr {
            t.Fatalf("%s: marshal changes: %v", name, marshalErr)
        }

        if "[]" != string(payload) {
            t.Fatalf("%s: expected an empty change-set to serialise as [], got %s", name, payload)
        }
    }
}

func TestChangeSet_InsertHasNewOnly(t *testing.T) {
    changes := ChangeSet(nil, product{Id: 1, Name: "fresh", Price: 5})

    nameChange, found := findChange(changes, "name")
    if false == found || nil != nameChange.Old || "fresh" != nameChange.New {
        t.Fatalf("unexpected insert change: %+v", nameChange)
    }
}

func TestChangeSet_DeleteHasOldOnly(t *testing.T) {
    changes := ChangeSet(product{Id: 1, Name: "gone", Price: 5}, nil)

    nameChange, found := findChange(changes, "name")
    if false == found || "gone" != nameChange.Old || nil != nameChange.New {
        t.Fatalf("unexpected delete change: %+v", nameChange)
    }
}

type nullableSecretAccount struct {
    Id       int64                                 `bun:"id,pk"`
    Password *encrypt.EncryptedString              `bun:"password"`
    Lookup   *encrypt.EncryptedDeterministicString `bun:"lookup"`
}

func TestChangeSet_RedactsPointerEncryptedFields(t *testing.T) {
    oldPassword := encrypt.EncryptedString("old-secret")
    newPassword := encrypt.EncryptedString("new-secret")
    oldLookup := encrypt.EncryptedDeterministicString("old@example.com")
    newLookup := encrypt.EncryptedDeterministicString("new@example.com")

    before := nullableSecretAccount{Id: 1, Password: &oldPassword, Lookup: &oldLookup}
    after := nullableSecretAccount{Id: 1, Password: &newPassword, Lookup: &newLookup}

    changes := ChangeSet(before, after)

    passwordChange, found := findChange(changes, "password")
    if false == found {
        t.Fatalf("expected the pointer encrypted field to still be recorded as changed")
    }
    if "<redacted>" != passwordChange.Old || "<redacted>" != passwordChange.New {
        t.Fatalf("expected the pointer encrypted field value to be redacted: %+v", passwordChange)
    }

    lookupChange, found := findChange(changes, "lookup")
    if false == found {
        t.Fatalf("expected the pointer deterministic-encrypted field to still be recorded as changed")
    }
    if "<redacted>" != lookupChange.Old || "<redacted>" != lookupChange.New {
        t.Fatalf("expected the pointer deterministic-encrypted field value to be redacted: %+v", lookupChange)
    }

    serialized, marshalErr := json.Marshal(changes)
    if nil != marshalErr {
        t.Fatalf("could not marshal changes: %v", marshalErr)
    }
    for _, secret := range []string{"old-secret", "new-secret", "old@example.com", "new@example.com"} {
        if true == strings.Contains(string(serialized), secret) {
            t.Fatalf("plaintext secret %q leaked into the serialized audit changes: %s", secret, serialized)
        }
    }
}

type EmbeddedAuditFields struct {
    Status    string `bun:"status"`
    UpdatedBy string `bun:"updated_by"`
}

type orderRow struct {
    bun.BaseModel `bun:"table:orders"`
    EmbeddedAuditFields
    Id    int64 `bun:"id,pk"`
    Total int   `bun:"total"`
}

func TestChangeSet_CapturesPromotedEmbeddedStructFields(t *testing.T) {
    before := orderRow{EmbeddedAuditFields: EmbeddedAuditFields{Status: "open", UpdatedBy: "alice"}, Id: 1, Total: 100}
    after := orderRow{EmbeddedAuditFields: EmbeddedAuditFields{Status: "closed", UpdatedBy: "alice"}, Id: 1, Total: 150}

    changes := ChangeSet(before, after)

    statusChange, found := findChange(changes, "status")
    if false == found || "open" != statusChange.Old || "closed" != statusChange.New {
        t.Fatalf("expected the embedded status field to be captured: %+v", changes)
    }

    if _, found := findChange(changes, "total"); false == found {
        t.Fatalf("expected the top-level total field to be captured: %+v", changes)
    }

    if _, found := findChange(changes, "updated_by"); true == found {
        t.Fatalf("did not expect the unchanged embedded updated_by field: %+v", changes)
    }
}

type unexportedEmbed struct {
    Status string `bun:"status"`
    Secret string `audit:"redact" bun:"secret"`
}

type unexportedEmbedRow struct {
    bun.BaseModel `bun:"table:unexported_embed_rows"`
    unexportedEmbed
    Id int64 `bun:"id,pk"`
}

func TestChangeSet_CapturesFieldsPromotedFromUnexportedTypedEmbed(t *testing.T) {
    before := unexportedEmbedRow{unexportedEmbed: unexportedEmbed{Status: "open", Secret: "old-secret"}, Id: 1}
    after := unexportedEmbedRow{unexportedEmbed: unexportedEmbed{Status: "closed", Secret: "new-secret"}, Id: 1}

    changes := ChangeSet(before, after)

    statusChange, found := findChange(changes, "status")
    if false == found || "open" != statusChange.Old || "closed" != statusChange.New {
        t.Fatalf("expected the status field promoted from an unexported-typed embed to be captured: %+v", changes)
    }

    secretChange, found := findChange(changes, "secret")
    if false == found {
        t.Fatalf("expected the redacted secret field promoted from an unexported-typed embed to be captured: %+v", changes)
    }
    if "old-secret" == secretChange.Old || "new-secret" == secretChange.New {
        t.Fatalf("expected the redact-tagged embedded field value to be redacted: %+v", secretChange)
    }
}

func TestChangeSet_RedactsTaggedAndEncryptedFields(t *testing.T) {
    before := account{Id: 1, Email: "a@example.com", ApiKey: "old-key", Password: "old-secret", LookupEmail: "old@example.com"}
    after := account{Id: 1, Email: "b@example.com", ApiKey: "new-key", Password: "new-secret", LookupEmail: "new@example.com"}

    changes := ChangeSet(before, after)

    emailChange, found := findChange(changes, "email")
    if false == found || "a@example.com" != emailChange.Old || "b@example.com" != emailChange.New {
        t.Fatalf("expected the plain email change to pass through: %+v", emailChange)
    }

    apiKeyChange, found := findChange(changes, "api_key")
    if false == found {
        t.Fatalf("expected the tagged field to still be recorded as changed")
    }
    if "old-key" == apiKeyChange.Old || "new-key" == apiKeyChange.New {
        t.Fatalf("expected the tagged field value to be redacted: %+v", apiKeyChange)
    }

    passwordChange, found := findChange(changes, "password")
    if false == found {
        t.Fatalf("expected the encrypted field to still be recorded as changed")
    }
    if "old-secret" == passwordChange.Old || "new-secret" == passwordChange.New {
        t.Fatalf("expected the encrypted field value to be redacted: %+v", passwordChange)
    }

    lookupChange, found := findChange(changes, "lookup_email")
    if false == found {
        t.Fatalf("expected the deterministic-encrypted field to still be recorded as changed")
    }
    if "old@example.com" == lookupChange.Old || "new@example.com" == lookupChange.New {
        t.Fatalf("expected the deterministic-encrypted field value to be redacted: %+v", lookupChange)
    }
}

func TestChangeSet_NestedEncryptedValueRedactedInChangesJson(t *testing.T) {
    type contactDetails struct {
        Email encrypt.EncryptedString `bun:"email"`
        City  string                  `bun:"city"`
    }
    type customer struct {
        Id      int64          `bun:"id,pk"`
        Contact contactDetails `bun:"contact"`
    }

    before := customer{Id: 1, Contact: contactDetails{Email: "old-secret@example.com", City: "Bucharest"}}
    after := customer{Id: 1, Contact: contactDetails{Email: "new-secret@example.com", City: "Bucharest"}}

    changes := ChangeSet(before, after)

    payload, marshalErr := json.Marshal(changes)
    if nil != marshalErr {
        t.Fatalf("marshal changes: %v", marshalErr)
    }

    if true == strings.Contains(string(payload), "example.com") {
        t.Fatalf("encrypted plaintext leaked into audit changes json: %s", payload)
    }
    if false == strings.Contains(string(payload), "redacted") {
        t.Fatalf("expected the redacted marker in changes json: %s", payload)
    }
}

func TestChangeSet_RedactTagHonoredInsideNamedStructField(t *testing.T) {
    type credentials struct {
        Token string `bun:"token" audit:"redact"`
        Label string `bun:"label"`
    }
    type account struct {
        Id    int64       `bun:"id,pk"`
        Creds credentials `bun:"creds"`
    }

    before := account{Id: 1, Creds: credentials{Token: "super-secret-old", Label: "primary"}}
    after := account{Id: 1, Creds: credentials{Token: "super-secret-new", Label: "primary"}}

    changes := ChangeSet(before, after)

    payload, marshalErr := json.Marshal(changes)
    if nil != marshalErr {
        t.Fatalf("marshal changes: %v", marshalErr)
    }

    if true == strings.Contains(string(payload), "super-secret") {
        t.Fatalf("redact-tagged plaintext leaked into audit changes json: %s", payload)
    }
    if false == strings.Contains(string(payload), "redacted") {
        t.Fatalf("expected the redacted marker in changes json: %s", payload)
    }
}

func TestChangeSet_RedactTagHonoredInsideSliceOfStructs(t *testing.T) {
    type lineItem struct {
        Secret string `bun:"secret" audit:"redact"`
        Sku    string `bun:"sku"`
    }
    type order struct {
        Id    int64      `bun:"id,pk"`
        Lines []lineItem `bun:"lines"`
    }

    before := order{Id: 1, Lines: []lineItem{{Secret: "alpha-old", Sku: "A1"}}}
    after := order{Id: 1, Lines: []lineItem{{Secret: "alpha-new", Sku: "A1"}}}

    changes := ChangeSet(before, after)

    payload, marshalErr := json.Marshal(changes)
    if nil != marshalErr {
        t.Fatalf("marshal changes: %v", marshalErr)
    }

    if true == strings.Contains(string(payload), "alpha-") {
        t.Fatalf("redact-tagged plaintext leaked into audit changes json from a slice element: %s", payload)
    }
    if false == strings.Contains(string(payload), "redacted") {
        t.Fatalf("expected the redacted marker in changes json: %s", payload)
    }
}

func TestChangeSet_RedactTagHonoredInsideInterfaceField(t *testing.T) {
    type credentials struct {
        Token string `bun:"token" audit:"redact"`
        Label string `bun:"label"`
    }
    type document struct {
        Id   int64 `bun:"id,pk"`
        Data any   `bun:"data"`
    }

    before := document{Id: 1, Data: credentials{Token: "iface-secret-old", Label: "primary"}}
    after := document{Id: 1, Data: credentials{Token: "iface-secret-new", Label: "primary"}}

    changes := ChangeSet(before, after)

    payload, marshalErr := json.Marshal(changes)
    if nil != marshalErr {
        t.Fatalf("marshal changes: %v", marshalErr)
    }

    if true == strings.Contains(string(payload), "iface-secret") {
        t.Fatalf("redact-tagged plaintext leaked into audit changes json through an interface field: %s", payload)
    }
    if false == strings.Contains(string(payload), "redacted") {
        t.Fatalf("expected the redacted marker in changes json: %s", payload)
    }
}

func TestChangeSet_RedactTagHonoredWhenInterfaceIsNestedInsideStructField(t *testing.T) {
    type credentials struct {
        Token string `bun:"token" audit:"redact"`
        Label string `bun:"label"`
    }
    type wrapper struct {
        Inner any `bun:"inner"`
    }
    type document struct {
        Id   int64   `bun:"id,pk"`
        Wrap wrapper `bun:"wrap"`
    }

    before := document{Id: 1, Wrap: wrapper{Inner: credentials{Token: "deep-secret-old", Label: "primary"}}}
    after := document{Id: 1, Wrap: wrapper{Inner: credentials{Token: "deep-secret-new", Label: "primary"}}}

    changes := ChangeSet(before, after)

    payload, marshalErr := json.Marshal(changes)
    if nil != marshalErr {
        t.Fatalf("marshal changes: %v", marshalErr)
    }

    if true == strings.Contains(string(payload), "deep-secret") {
        t.Fatalf("redact-tagged plaintext leaked through an interface nested one level inside a struct field: %s", payload)
    }
    if false == strings.Contains(string(payload), "redacted") {
        t.Fatalf("expected the redacted marker in changes json: %s", payload)
    }
}

func TestChangeSet_RedactTagHonoredInSecondSiblingOfSameTypeReachedViaInterface(t *testing.T) {
    type credentials struct {
        Token string `bun:"token" audit:"redact"`
        Label string `bun:"label"`
    }
    type holder struct {
        Data any `bun:"data"`
    }
    type pair struct {
        First  holder `bun:"first"`
        Second holder `bun:"second"`
    }
    type document struct {
        Id   int64 `bun:"id,pk"`
        Pair pair  `bun:"pair"`
    }

    before := document{Id: 1, Pair: pair{
        First:  holder{Data: "plain-old"},
        Second: holder{Data: credentials{Token: "sibling-secret-old", Label: "primary"}},
    }}
    after := document{Id: 1, Pair: pair{
        First:  holder{Data: "plain-new"},
        Second: holder{Data: credentials{Token: "sibling-secret-new", Label: "primary"}},
    }}

    changes := ChangeSet(before, after)

    payload, marshalErr := json.Marshal(changes)
    if nil != marshalErr {
        t.Fatalf("marshal changes: %v", marshalErr)
    }

    if true == strings.Contains(string(payload), "sibling-secret") {
        t.Fatalf("redact-tagged plaintext leaked through a same-typed sibling whose redact content was only reachable via an interface field: %s", payload)
    }
    if false == strings.Contains(string(payload), "redacted") {
        t.Fatalf("expected the redacted marker in changes json: %s", payload)
    }
}

func TestChangeSet_RedactsEncryptedMapKeyPlaintext(t *testing.T) {
    type document struct {
        Id   int64                              `bun:"id,pk"`
        Meta map[encrypt.EncryptedString]string `bun:"meta"`
    }

    before := document{Id: 1, Meta: map[encrypt.EncryptedString]string{encrypt.EncryptedString("key-secret-old"): "primary"}}
    after := document{Id: 1, Meta: map[encrypt.EncryptedString]string{encrypt.EncryptedString("key-secret-new"): "primary"}}

    changes := ChangeSet(before, after)

    payload, marshalErr := json.Marshal(changes)
    if nil != marshalErr {
        t.Fatalf("marshal changes: %v", marshalErr)
    }

    if true == strings.Contains(string(payload), "key-secret") {
        t.Fatalf("encrypted map-key plaintext leaked into changes json (json serializes string-kind keys directly, bypassing MarshalJSON): %s", payload)
    }
    if false == strings.Contains(string(payload), "redacted") {
        t.Fatalf("expected the redacted marker in changes json: %s", payload)
    }
}

func TestChangeSet_RedactTagHonoredInsideMapOfInterfaceValues(t *testing.T) {
    type credentials struct {
        Token string `bun:"token" audit:"redact"`
        Label string `bun:"label"`
    }
    type document struct {
        Id   int64          `bun:"id,pk"`
        Meta map[string]any `bun:"meta"`
    }

    before := document{Id: 1, Meta: map[string]any{"k": credentials{Token: "map-secret-old", Label: "primary"}}}
    after := document{Id: 1, Meta: map[string]any{"k": credentials{Token: "map-secret-new", Label: "primary"}}}

    changes := ChangeSet(before, after)

    payload, marshalErr := json.Marshal(changes)
    if nil != marshalErr {
        t.Fatalf("marshal changes: %v", marshalErr)
    }

    if true == strings.Contains(string(payload), "map-secret") {
        t.Fatalf("redact-tagged plaintext leaked through an interface value inside a map: %s", payload)
    }
    if false == strings.Contains(string(payload), "redacted") {
        t.Fatalf("expected the redacted marker in changes json: %s", payload)
    }
}

type EmbeddedSecret struct {
    Token string `bun:"token"`
}

type accountWithRedactedEmbed struct {
    EmbeddedSecret `audit:"redact"`
    Id             int64 `bun:"id,pk"`
}

func TestChangeSet_RedactTagOnEmbeddedStructRedactsPromotedFields(t *testing.T) {
    before := accountWithRedactedEmbed{EmbeddedSecret: EmbeddedSecret{Token: "secret-old"}, Id: 1}
    after := accountWithRedactedEmbed{EmbeddedSecret: EmbeddedSecret{Token: "secret-new"}, Id: 1}

    changes := ChangeSet(before, after)

    encoded, marshalErr := json.Marshal(changes)
    if nil != marshalErr {
        t.Fatalf("marshal changes: %v", marshalErr)
    }

    if true == strings.Contains(string(encoded), "secret-old") || true == strings.Contains(string(encoded), "secret-new") {
        t.Fatalf("an audit:\"redact\" tag on the embedded field must mask the promoted field plaintext, got %s", encoded)
    }

    found := false
    for _, change := range changes {
        if "token" == change.Field {
            found = true
            if redactedValueLiteral != change.Old || redactedValueLiteral != change.New {
                t.Fatalf("promoted token must be redacted, got old=%v new=%v", change.Old, change.New)
            }
        }
    }
    if false == found {
        t.Fatalf("expected a redacted token change, got %s", encoded)
    }
}

type docWithMap struct {
    Id   int64          `bun:"id,pk"`
    Meta map[string]any `bun:"meta"`
}

func TestChangeSet_SelfReferentialMapDoesNotStackOverflow(t *testing.T) {
    cyclic := map[string]any{}
    cyclic["self"] = cyclic

    before := docWithMap{Id: 1}
    after := docWithMap{Id: 1, Meta: cyclic}

    changes := ChangeSet(before, after)
    if 0 == len(changes) {
        t.Fatalf("expected a change for the meta field")
    }
}

type docWithSlice struct {
    Id   int64 `bun:"id,pk"`
    Data []any `bun:"data"`
}

func TestChangeSet_SelfReferentialSliceDoesNotStackOverflow(t *testing.T) {
    cyclic := make([]any, 1)
    cyclic[0] = cyclic

    before := docWithSlice{Id: 1}
    after := docWithSlice{Id: 1, Data: cyclic}

    changes := ChangeSet(before, after)
    if 0 == len(changes) {
        t.Fatalf("expected a change for the data field")
    }
}

func TestValueContainsRedactTag_SharedBackingArraySliceNotFalseDeduped(t *testing.T) {
    type secretHolder struct {
        Secret string `audit:"redact"`
    }
    type carrier struct {
        Head []any
        Full []any
    }

    /* Head and Full share one backing array, so a pointer-only visit key would dedup Full against Head */
    backing := []any{"benign", secretHolder{Secret: "leak-me"}}
    value := carrier{Head: backing[:1], Full: backing}

    if false == valueContainsRedactTag(value) {
        t.Fatalf("expected the redact-tagged secretHolder at Full[1] to be detected; the longer slice shares a backing array with the shorter Head[:1] and was falsely deduped, skipping the secret")
    }
}

/* run in a child process: a stack overflow is a fatal error no recover contains */
const changeProbeEnvironmentVariable = "MELODY_AUDIT_CHANGE_PROBE"

func TestMain(mainInstance *testing.M) {
    probeName := os.Getenv(changeProbeEnvironmentVariable)
    if "" != probeName {
        runChangeProbe(probeName)

        os.Exit(0)
    }

    os.Exit(mainInstance.Run())
}

type cyclicAttributes map[string]cyclicAttributes

type cyclicMapModel struct {
    Id         int64            `bun:"id,pk"`
    Attributes cyclicAttributes `bun:"attributes"`
}

type cyclicSlice []cyclicSlice

type cyclicSliceModel struct {
    Id   int64       `bun:"id,pk"`
    Data cyclicSlice `bun:"data"`
}

type cyclicPointer *cyclicPointer

type cyclicPointerModel struct {
    Id     int64         `bun:"id,pk"`
    Cursor cyclicPointer `bun:"cursor"`
}

type cyclicPointerCarrier struct {
    Cursor cyclicPointer
}

type cyclicPointerNestedModel struct {
    Id      int64                `bun:"id,pk"`
    Carrier cyclicPointerCarrier `bun:"carrier"`
}

type CyclicEmbeddedNode struct {
    *CyclicEmbeddedNode
    Name string `bun:"name"`
}

func runChangeProbe(probeName string) {
    switch probeName {
    case "cyclicMapType":
        ChangeSet(cyclicMapModel{Id: 1}, cyclicMapModel{Id: 2})

    case "cyclicSliceType":
        ChangeSet(cyclicSliceModel{Id: 1}, cyclicSliceModel{Id: 2})

    case "cyclicPointerType":
        ChangeSet(cyclicPointerModel{Id: 1}, cyclicPointerModel{Id: 2})

    case "cyclicPointerNestedType":
        ChangeSet(cyclicPointerNestedModel{Id: 1}, cyclicPointerNestedModel{Id: 2})

    case "cyclicEmbeddedPointer":
        before := &CyclicEmbeddedNode{Name: "before"}
        before.CyclicEmbeddedNode = before

        after := &CyclicEmbeddedNode{Name: "after"}
        after.CyclicEmbeddedNode = after

        ChangeSet(before, after)

    case "mutuallyCyclicEmbeddedPointer":
        before := &CyclicEmbeddedNode{Name: "before"}
        beforeNext := &CyclicEmbeddedNode{Name: "before-next"}
        before.CyclicEmbeddedNode = beforeNext
        beforeNext.CyclicEmbeddedNode = before

        after := &CyclicEmbeddedNode{Name: "after"}
        afterNext := &CyclicEmbeddedNode{Name: "after-next"}
        after.CyclicEmbeddedNode = afterNext
        afterNext.CyclicEmbeddedNode = after

        ChangeSet(before, after)

    default:
        os.Exit(97)
    }
}

func assertChangeProbeExitsCleanly(t *testing.T, probeName string, budget time.Duration) {
    t.Helper()

    binaryPath, executableErr := os.Executable()
    if nil != executableErr {
        t.Fatalf("could not locate the test binary to re-execute: %v", executableErr)
    }

    ctx, cancel := context.WithTimeout(context.Background(), budget)
    defer cancel()

    command := exec.CommandContext(ctx, binaryPath)
    command.Env = append(os.Environ(), changeProbeEnvironmentVariable+"="+probeName)

    combinedOutput, runErr := command.CombinedOutput()

    if nil != ctx.Err() {
        t.Fatalf("the %s probe was still running after %s and had to be killed, so the walk does not terminate; output: %s", probeName, budget, combinedOutput)
    }

    if nil == runErr {
        return
    }

    exitErr := (*exec.ExitError)(nil)
    if true == errors.As(runErr, &exitErr) {
        t.Fatalf("the %s probe died with exit status %d instead of returning; output: %s", probeName, exitErr.ExitCode(), combinedOutput)
    }

    t.Fatalf("could not run the %s probe: %v; output: %s", probeName, runErr, combinedOutput)
}

func TestIsRedactedField_SelfReferentialMapTypeTerminates(t *testing.T) {
    assertChangeProbeExitsCleanly(t, "cyclicMapType", 30*time.Second)
}

func TestIsRedactedField_SelfReferentialSliceTypeTerminates(t *testing.T) {
    assertChangeProbeExitsCleanly(t, "cyclicSliceType", 30*time.Second)
}

func TestIsRedactedField_SelfReferentialPointerTypeTerminates(t *testing.T) {
    assertChangeProbeExitsCleanly(t, "cyclicPointerType", 30*time.Second)
}

func TestValueContainsRedactTag_SelfReferentialPointerSubFieldTypeTerminates(t *testing.T) {
    assertChangeProbeExitsCleanly(t, "cyclicPointerNestedType", 30*time.Second)
}

/* Go rejects `type Node struct { Node }` but permits `type Node struct { *Node }` */
func TestChangeSet_SelfEmbeddedPointerCycleTerminates(t *testing.T) {
    assertChangeProbeExitsCleanly(t, "cyclicEmbeddedPointer", 30*time.Second)
}

func TestChangeSet_MutuallyEmbeddedPointerCycleTerminates(t *testing.T) {
    assertChangeProbeExitsCleanly(t, "mutuallyCyclicEmbeddedPointer", 30*time.Second)
}

func TestChangeSet_FiniteEmbeddedPointerChainIsStillWalked(t *testing.T) {
    before := &finiteChainRoot{Name: "root", finiteChainMiddle: &finiteChainMiddle{Middle: "middle", finiteChainLeaf: &finiteChainLeaf{Leaf: "leaf-before"}}}
    after := &finiteChainRoot{Name: "root", finiteChainMiddle: &finiteChainMiddle{Middle: "middle", finiteChainLeaf: &finiteChainLeaf{Leaf: "leaf-after"}}}

    changes := ChangeSet(before, after)

    leafChange, found := findChange(changes, "leaf")
    if false == found {
        t.Fatalf("expected the deepest embed of a finite chain to still be diffed, got %+v", changes)
    }
    if "leaf-before" != leafChange.Old || "leaf-after" != leafChange.New {
        t.Fatalf("expected the change from the third node of the chain, got %+v", leafChange)
    }
}

func TestIsRedactedField_CyclicTypeStillReportsAReachableRedactTag(t *testing.T) {
    type taggedNode struct {
        Secret   string `audit:"redact"`
        Children []any
    }
    type cyclicHolder struct {
        Attributes cyclicAttributes
        Tagged     taggedNode
    }

    holderType := reflect.TypeOf(cyclicHolder{})

    if true == isRedactedField(holderType.Field(0)) {
        t.Fatalf("a cyclic map type that reaches no redact tag must not be reported as redacted, or every self-referential shape is replaced by a placeholder")
    }
    if false == isRedactedField(holderType.Field(1)) {
        t.Fatalf("a redact tag reachable from the field type must still be found once the cycle guard is in place")
    }
}

type changeTestCompartmentRef struct{}

func (instance changeTestCompartmentRef) CipherName() string {
    return "change-test-compartment"
}

func TestChangeSet_RedactsTheCompartmentBoundEncryptedTypes(t *testing.T) {
    type compartmentAccount struct {
        Id            int64                                                             `bun:"id,pk"`
        Iban          encrypt.EncryptedStringFor[changeTestCompartmentRef]              `bun:"iban"`
        SearchableTin encrypt.EncryptedDeterministicStringFor[changeTestCompartmentRef] `bun:"tin"`
    }

    before := compartmentAccount{Id: 1, Iban: "DE89370400440532013000", SearchableTin: "123"}
    after := compartmentAccount{Id: 1, Iban: "FR7630006000011234567890189", SearchableTin: "456"}

    changes := ChangeSet(before, after)
    if 2 != len(changes) {
        t.Fatalf("expected both encrypted fields to be recorded as changed, got %d: %v", len(changes), changes)
    }

    for _, change := range changes {
        if "<redacted>" != change.Old || "<redacted>" != change.New {
            t.Fatalf("expected the compartment-bound field %q to be redacted, got old=%v new=%v", change.Field, change.Old, change.New)
        }
    }
}

func TestChangeSet_RedactsAStructWhoseTypeNestsAnEncryptedColumn(t *testing.T) {
    type paymentDetails struct {
        Iban encrypt.EncryptedString
    }

    type customer struct {
        Id      int64          `bun:"id,pk"`
        Payment paymentDetails `bun:"payment"`
    }

    before := customer{Id: 1, Payment: paymentDetails{Iban: "DE89"}}
    after := customer{Id: 1, Payment: paymentDetails{Iban: "FR76"}}

    changes := ChangeSet(before, after)
    if 1 != len(changes) {
        t.Fatalf("expected one change, got %d: %v", len(changes), changes)
    }

    if "<redacted>" != changes[0].Old || "<redacted>" != changes[0].New {
        t.Fatalf("expected the nested encrypted column to redact the whole field, got old=%v new=%v", changes[0].Old, changes[0].New)
    }
}

func TestChange_MarshalsAPresentZeroValue(t *testing.T) {
    type flagRow struct {
        Id     int64 `bun:"id,pk"`
        Active bool  `bun:"active"`
    }

    updateChanges := ChangeSet(flagRow{Id: 1, Active: true}, flagRow{Id: 1, Active: false})

    updatePayload, updateErr := json.Marshal(updateChanges)
    if nil != updateErr {
        t.Fatalf("marshal update: %v", updateErr)
    }

    if false == strings.Contains(string(updatePayload), `"new":false`) {
        t.Fatalf("expected the present zero to render, got %s", updatePayload)
    }

    deleteChanges := changeSetWithIgnore(flagRow{Id: 1, Active: true}, nil, nil, false, nil)

    deletePayload, deleteErr := json.Marshal(deleteChanges)
    if nil != deleteErr {
        t.Fatalf("marshal delete: %v", deleteErr)
    }

    if true == strings.Contains(string(deletePayload), `"new"`) {
        t.Fatalf("expected the absent side to stay out of a delete's before-image, got %s", deletePayload)
    }

    if false == strings.Contains(string(deletePayload), `"old":true`) {
        t.Fatalf("expected the delete's before-image to keep its old side, got %s", deletePayload)
    }

    type attributeRow struct {
        Id    int64 `bun:"id,pk"`
        Extra any   `bun:"extra"`
    }

    nilChanges := ChangeSet(attributeRow{Id: 1, Extra: "x"}, attributeRow{Id: 1, Extra: nil})

    nilPayload, nilErr := json.Marshal(nilChanges)
    if nil != nilErr {
        t.Fatalf("marshal nil transition: %v", nilErr)
    }

    if false == strings.Contains(string(nilPayload), `"new":null`) {
        t.Fatalf("expected the present nil to render as null, got %s", nilPayload)
    }
}

func TestChangeSet_RedactsAnEmptyContainerOfAnEncryptedCarryingType(t *testing.T) {
    type paymentDetails struct {
        Iban encrypt.EncryptedString
    }

    type customer struct {
        Id       int64            `bun:"id,pk"`
        Payments []paymentDetails `bun:"payments"`
    }

    before := customer{Id: 1, Payments: []paymentDetails{}}
    after := customer{Id: 1, Payments: nil}

    changes := ChangeSet(before, after)
    if 1 != len(changes) {
        t.Fatalf("expected the container transition to be recorded, got %d: %v", len(changes), changes)
    }

    if "<redacted>" != changes[0].Old {
        t.Fatalf("expected the encrypted-carrying container to be redacted by its type alone, got old=%v", changes[0].Old)
    }
}

func TestChangeSet_LeavesAScanOnlyFieldOut(t *testing.T) {
    type bareOption struct {
        Id    int64  `bun:"id,pk"`
        Name  string `bun:"name"`
        Total int64  `bun:",scanonly"`
    }

    type namedOption struct {
        Id    int64  `bun:"id,pk"`
        Name  string `bun:"name"`
        Total int64  `bun:"total,scanonly"`
    }

    type optionAfterAnother struct {
        Id    int64  `bun:"id,pk"`
        Name  string `bun:"name"`
        Total int64  `bun:"total,nullzero,scanonly"`
    }

    type optionBeforeAnother struct {
        Id    int64  `bun:"id,pk"`
        Name  string `bun:"name"`
        Total int64  `bun:"total,scanonly,nullzero"`
    }

    for _, row := range []struct {
        label  string
        before any
        after  any
    }{
        {label: "bare option", before: bareOption{Id: 1, Name: "old"}, after: bareOption{Id: 1, Name: "new", Total: 7}},
        {label: "option after a column name", before: namedOption{Id: 1, Name: "old"}, after: namedOption{Id: 1, Name: "new", Total: 7}},
        {label: "option after another option", before: optionAfterAnother{Id: 1, Name: "old"}, after: optionAfterAnother{Id: 1, Name: "new", Total: 7}},
        {label: "option before another option", before: optionBeforeAnother{Id: 1, Name: "old"}, after: optionBeforeAnother{Id: 1, Name: "new", Total: 7}},
    } {
        changes := ChangeSet(row.before, row.after)

        if _, found := findChange(changes, "Total"); true == found {
            t.Fatalf("%s: expected the scan-only field left out, got %+v", row.label, changes)
        }

        if _, found := findChange(changes, "total"); true == found {
            t.Fatalf("%s: expected the scan-only field left out, got %+v", row.label, changes)
        }

        if _, found := findChange(changes, "name"); false == found {
            t.Fatalf("%s: expected the column change kept, got %+v", row.label, changes)
        }
    }
}

func TestChangeSet_KeepsAColumnNamedLikeAnOptionAndReadsQuotedValuesWhole(t *testing.T) {
    type namedScanOnly struct {
        Id       int64  `bun:"id,pk"`
        ScanOnly string `bun:"scanonly"`
    }

    type namedScanOnlyWithOption struct {
        Id       int64  `bun:"id,pk"`
        ScanOnly string `bun:"scanonly,nullzero"`
    }

    type parenthesisedDefault struct {
        Id     int64  `bun:"id,pk"`
        Status string `bun:"status,default:coalesce(a,scanonly,b)"`
    }

    type namedRelation struct {
        Id     int64    `bun:"id,pk"`
        Name   string   `bun:"name"`
        Orders []string `bun:"orders,rel:has-many,join:id=user_id"`
    }

    for _, row := range []struct {
        label  string
        before any
        after  any
        field  string
        kept   bool
    }{
        {label: "a column named scanonly", before: namedScanOnly{Id: 1, ScanOnly: "a"}, after: namedScanOnly{Id: 1, ScanOnly: "b"}, field: "scanonly", kept: true},
        {label: "a column named scanonly beside an option", before: namedScanOnlyWithOption{Id: 1, ScanOnly: "a"}, after: namedScanOnlyWithOption{Id: 1, ScanOnly: "b"}, field: "scanonly", kept: true},
        {label: "a parenthesised default holding the word", before: parenthesisedDefault{Id: 1, Status: "a"}, after: parenthesisedDefault{Id: 1, Status: "b"}, field: "status", kept: true},
        {label: "a relation named before its rel option", before: namedRelation{Id: 1, Name: "a", Orders: []string{"x"}}, after: namedRelation{Id: 1, Name: "b", Orders: []string{"y"}}, field: "orders", kept: false},
    } {
        if _, found := findChange(ChangeSet(row.before, row.after), row.field); row.kept != found {
            t.Fatalf("%s: expected %s kept %v", row.label, row.field, row.kept)
        }
    }
}

func TestChangeSet_UnmaskedRecordsAPointerEncryptedColumnAndANilOne(t *testing.T) {
    oldPassword := encrypt.EncryptedString("old-secret")
    newLookup := encrypt.EncryptedDeterministicString("new@example.com")

    before := nullableSecretAccount{Id: 1, Password: &oldPassword}
    after := nullableSecretAccount{Id: 1, Lookup: &newLookup}

    changes := changeSetWithIgnore(before, after, nil, true, nil)

    passwordChange, found := findChange(changes, "password")
    if false == found || "old-secret" != passwordChange.Old || nil != passwordChange.New {
        t.Fatalf("expected the pointer column's plaintext and a nil side, got %+v", passwordChange)
    }

    lookupChange, found := findChange(changes, "lookup")
    if false == found || nil != lookupChange.Old || "new@example.com" != lookupChange.New {
        t.Fatalf("expected a nil side and the pointer column's plaintext, got %+v", lookupChange)
    }
}

func TestChangeSet_UnmaskedRecordsTheCompartmentBoundTypesAndKeepsANestedOneMasked(t *testing.T) {
    type holder struct {
        Email encrypt.EncryptedString `bun:"email"`
    }
    type document struct {
        Id     int64                                                `bun:"id,pk"`
        Iban   encrypt.EncryptedStringFor[changeTestCompartmentRef] `bun:"iban"`
        Holder holder                                               `bun:"holder"`
    }

    before := document{Id: 1, Iban: "iban-old", Holder: holder{Email: "nested-old"}}
    after := document{Id: 1, Iban: "iban-new", Holder: holder{Email: "nested-new"}}

    changes := changeSetWithIgnore(before, after, nil, true, nil)

    ibanChange, found := findChange(changes, "iban")
    if false == found || "iban-old" != ibanChange.Old || "iban-new" != ibanChange.New {
        t.Fatalf("expected the compartment-bound column's plaintext, got %+v", ibanChange)
    }

    holderChange, found := findChange(changes, "holder")
    if false == found || redactedValue != holderChange.Old || redactedValue != holderChange.New {
        t.Fatalf("expected a field holding an encrypted value inside its own masked whole, got %+v", holderChange)
    }
}

func TestChangeSet_UnmaskedKeepsAnEmbedTaggedRedactMasked(t *testing.T) {
    type Credential struct {
        Password encrypt.EncryptedString `bun:"password"`
    }
    type user struct {
        Id         int64 `bun:"id,pk"`
        Credential `audit:"redact"`
    }

    changes := changeSetWithIgnore(user{Id: 1, Credential: Credential{Password: "old-secret"}}, user{Id: 1, Credential: Credential{Password: "new-secret"}}, nil, true, nil)

    passwordChange, found := findChange(changes, "password")
    if false == found || redactedValue != passwordChange.Old || redactedValue != passwordChange.New {
        t.Fatalf("expected the redact-tagged embed to keep its encrypted column masked, got %+v", passwordChange)
    }
}

func TestChangeSet_UnmaskedKeepsAnEncryptedColumnTaggedRedactMasked(t *testing.T) {
    type card struct {
        Id     int64                   `bun:"id,pk"`
        Number encrypt.EncryptedString `bun:"number" audit:"redact"`
    }

    changes := changeSetWithIgnore(card{Id: 1, Number: "4111-old"}, card{Id: 1, Number: "4111-new"}, nil, true, nil)

    numberChange, found := findChange(changes, "number")
    if false == found || redactedValue != numberChange.Old || redactedValue != numberChange.New {
        t.Fatalf("expected the redact-tagged encrypted column masked under the unmasked registry, got %+v", numberChange)
    }
}

func TestChangeSet_AnOptionFirstTagRecordsTheGoNameAndHonoursItsIgnore(t *testing.T) {
    type optionFirst struct {
        Id       int64  `bun:"id,pk"`
        Document string `bun:"type:jsonb"`
        Counter  int64  `bun:"default:0"`
    }

    before := optionFirst{Id: 1, Document: "{\"a\":1}", Counter: 1}
    after := optionFirst{Id: 1, Document: "{\"a\":2}", Counter: 2}

    changes := changeSetWithIgnore(before, after, nil, false, nil)
    if 2 != len(changes) {
        t.Fatalf("expected two changes, got %+v", changes)
    }
    for _, name := range []string{"Document", "Counter"} {
        if _, found := findChange(changes, name); false == found {
            t.Fatalf("expected a change recorded under %s, got %+v", name, changes)
        }
    }

    ignored := changeSetWithIgnore(before, after, map[string]struct{}{"Document": {}}, false, nil)
    if _, found := findChange(ignored, "Document"); true == found {
        t.Fatalf("expected Document ignored by its Go name, got %+v", ignored)
    }
    for _, change := range ignored {
        if "{\"a\":2}" == change.New {
            t.Fatalf("expected the ignored value absent from the trail, got %+v", ignored)
        }
    }
}

func TestChangeSet_ATaggedColumnIsNotIgnoredByItsGoName(t *testing.T) {
    type taggedColumn struct {
        Id     int64  `bun:"id,pk"`
        Status string `bun:"state"`
    }

    changes := changeSetWithIgnore(taggedColumn{Id: 1, Status: "a"}, taggedColumn{Id: 1, Status: "b"}, map[string]struct{}{"Status": {}}, false, nil)
    if _, found := findChange(changes, "state"); false == found {
        t.Fatalf("expected the column ignored only by its recorded name, got %+v", changes)
    }
}

func TestChangeSet_AFieldWithoutAColumnTokenIsIgnoredByTheColumnBunDerives(t *testing.T) {
    type derivedColumns struct {
        Id          int64 `bun:"id,pk"`
        LastLogin   string
        UpdatedAt   string `bun:",nullzero"`
        Document    string `bun:"type:jsonb"`
        PhoneNumber string `bun:",notnull"`
        Status      string `bun:"state"`
    }

    before := derivedColumns{Id: 1, LastLogin: "a", UpdatedAt: "a", Document: "a", PhoneNumber: "a", Status: "a"}
    after := derivedColumns{Id: 1, LastLogin: "b", UpdatedAt: "b", Document: "b", PhoneNumber: "b", Status: "b"}

    ignoredFields := map[string]string{"last_login": "LastLogin", "updated_at": "UpdatedAt", "document": "Document", "phone_number": "PhoneNumber", "LastLogin": "LastLogin", "UpdatedAt": "UpdatedAt", "Document": "Document", "PhoneNumber": "PhoneNumber"}
    for ignoreName, recordedName := range ignoredFields {
        changes := changeSetWithIgnore(before, after, map[string]struct{}{ignoreName: {}}, false, nil)
        if _, found := findChange(changes, recordedName); 4 != len(changes) || true == found {
            t.Fatalf("expected %s ignored as %s, got %+v", recordedName, ignoreName, changes)
        }
    }

    changes := changeSetWithIgnore(before, after, map[string]struct{}{"status": {}}, false, nil)
    if _, found := findChange(changes, "state"); false == found {
        t.Fatalf("expected a tagged column not ignored by a derived name, got %+v", changes)
    }
}

func TestBunColumnName_AnswersTheColumnBunDerives(t *testing.T) {
    type namedFields struct {
        LastLogin   string
        UpdatedAt   string
        ID          int64
        UserID      int64
        HTTPServer  string
        APIKey      string
        A           string
        AB          string
        ABc         string
        X1Y         string
        Version2    string
        S3Bucket    string
        OAuthToken  string
        IPv4Address string
        Foo_Bar     string
        FooB        string
        URL         string
        AAa         string
        Über        string
        StraßeNr    string
    }

    table := mysqldialect.New().Tables().Get(reflect.TypeFor[namedFields]())
    for _, field := range table.Fields {
        if field.Name != bunColumnName(field.GoName) {
            t.Fatalf("expected %s to derive %s as bun does, got %s", field.GoName, field.Name, bunColumnName(field.GoName))
        }
    }
    if 20 != len(table.Fields) {
        t.Fatalf("expected 20 fields read from bun, got %d", len(table.Fields))
    }
}

func TestChangeSet_AColumnOptionIsIgnoredByThatColumnAloneAndAnEmbedByNoDerivedName(t *testing.T) {
    type address struct {
        City string
    }
    type renamedColumns struct {
        Id        int64   `bun:"id,pk"`
        LastLogin string  `bun:"column:login_at"`
        PrevLogin string  `bun:"last_login"`
        Address   address `bun:"embed:addr_"`
        Home      string  `bun:"address"`
    }

    before := renamedColumns{Id: 1, LastLogin: "a", PrevLogin: "a", Address: address{City: "a"}, Home: "a"}
    after := renamedColumns{Id: 1, LastLogin: "b", PrevLogin: "b", Address: address{City: "b"}, Home: "b"}

    for ignoreName, recordedName := range map[string]string{"login_at": "LastLogin", "last_login": "last_login", "address": "address"} {
        changes := changeSetWithIgnore(before, after, map[string]struct{}{ignoreName: {}}, false, nil)
        if _, found := findChange(changes, recordedName); true == found {
            t.Fatalf("expected %s ignored as %s, got %+v", recordedName, ignoreName, changes)
        }
        if 3 != len(changes) {
            t.Fatalf("expected only %s ignored as %s, got %+v", recordedName, ignoreName, changes)
        }
    }
}

func TestBunColumnOf_ReadsTheTagAsBunDoes(t *testing.T) {
    tags := []string{
        `id,pk`,
        `"quoted_name"`,
        `"quoted_name_beside",notnull`,
        `column:"comma,inside"`,
        `named,column:renamed`,
        `,nullzero`,
        `type:"varchar(10)",notnull`,
        `default:coalesce(a,b)`,
        `"escaped\"quote"`,
        `back\slash`,
        `column:first,column:second`,
    }

    fields := make([]reflect.StructField, 0, len(tags))
    for index, tag := range tags {
        fields = append(fields, reflect.StructField{
            Name: "Field" + strconv.Itoa(index),
            Type: reflect.TypeFor[string](),
            Tag:  reflect.StructTag(`bun:"` + strings.ReplaceAll(strings.ReplaceAll(tag, `\`, `\\`), `"`, `\"`) + `"`),
        })
    }

    structType := reflect.StructOf(fields)
    table := mysqldialect.New().Tables().Get(structType)

    if len(tags) != len(table.Fields) {
        t.Fatalf("expected %d fields read from bun, got %d", len(tags), len(table.Fields))
    }

    for _, bunField := range table.Fields {
        structField, _ := structType.FieldByName(bunField.GoName)

        column, named := bunColumnOf(structField)
        if false == named || bunField.Name != column {
            t.Fatalf("tag %q: expected the column %q bun reads, got %q", structField.Tag.Get("bun"), bunField.Name, column)
        }
    }
}

func TestChangeSet_RecordsAQuotedColumnNameWithoutItsQuotes(t *testing.T) {
    type quotedColumn struct {
        Id    int64  `bun:"id,pk"`
        Title string `bun:"\"title\",notnull"`
    }

    if _, found := findChange(ChangeSet(quotedColumn{Id: 1, Title: "a"}, quotedColumn{Id: 1, Title: "b"}), "title"); false == found {
        t.Fatalf("expected the change recorded under the column title, got %#v", ChangeSet(quotedColumn{Id: 1, Title: "a"}, quotedColumn{Id: 1, Title: "b"}))
    }
}

func TestValuesEqual_APointerToATimeComparesItsInstant(t *testing.T) {
    instant := time.Date(2026, 12, 14, 17, 0, 0, 0, time.UTC)
    sameInstantElsewhere := instant.In(time.FixedZone("plus two", 2*60*60))
    later := instant.Add(time.Second)
    var unset *time.Time

    for name, row := range map[string]struct {
        left  any
        right any
        equal bool
    }{
        "the same instant in two zones":        {left: &instant, right: &sameInstantElsewhere, equal: true},
        "a value and a pointer to its instant": {left: instant, right: &sameInstantElsewhere, equal: true},
        "two instants":                         {left: &instant, right: &later, equal: false},
        "an unset pointer and a set one":       {left: unset, right: &instant, equal: false},
        "a set pointer and an unset one":       {left: &instant, right: unset, equal: false},
        "two unset pointers":                   {left: unset, right: (*time.Time)(nil), equal: true},
    } {
        if row.equal != valuesEqual(row.left, row.right) {
            t.Fatalf("%s: expected equal %v", name, row.equal)
        }
    }
}

func TestAuditFieldName_SkipsARelationWhoseOptionFollowsTheName(t *testing.T) {
    for _, tag := range []reflect.StructTag{
        `bun:"author,rel:belongs-to,join:author_id=id"`,
        `bun:"items,m2m:order_to_items,join:Order=Item"`,
        `bun:"rel:has-one,join:id=owner_id"`,
    } {
        if _, skip := auditFieldName(reflect.StructField{Name: "Author", Type: reflect.TypeOf(struct{}{}), Tag: tag}); false == skip {
            t.Fatalf("expected %s skipped as a relation", tag)
        }
    }

    if name, skip := auditFieldName(reflect.StructField{Name: "Meta", Type: reflect.TypeOf(""), Tag: `bun:"type:jsonb"`}); true == skip || "Meta" != name {
        t.Fatalf("expected an option-first column kept under its Go name, got %q %v", name, skip)
    }
}

type embeddedCredentials struct {
    Password string `json:"password" audit:"redact"`
}

type settingsWithEmbed struct {
    embeddedCredentials
    Name string `json:"name"`
}

type settingsWithPointerEmbed struct {
    *embeddedCredentials
    Name string `json:"name"`
}

func TestRedactTag_HonoredInsideAnUnexportedEmbed(t *testing.T) {
    credentials := embeddedCredentials{Password: "plain-secret"}

    for _, value := range []any{
        settingsWithEmbed{embeddedCredentials: credentials},
        settingsWithPointerEmbed{embeddedCredentials: &credentials},
    } {
        encoded, encodeErr := json.Marshal(value)
        if nil != encodeErr || false == strings.Contains(string(encoded), "plain-secret") {
            t.Fatalf("expected json to write the promoted field, got %s, %v", encoded, encodeErr)
        }

        if false == valueContainsRedactTag(value) {
            t.Fatalf("expected the value walk to find the tag in %T", value)
        }

        if false == typeContainsRedactTag(reflect.TypeOf(value), false, map[redactTypeKey]struct{}{}) {
            t.Fatalf("expected the type walk to find the tag in %T", value)
        }
    }
}

type unexportedLines []embeddedCredentials

type settingsWithSliceEmbed struct {
    unexportedLines
    Name string `json:"name"`
}

func TestRedactTag_AnUnexportedEmbedThatIsNoStructIsNotWritten(t *testing.T) {
    value := settingsWithSliceEmbed{unexportedLines: unexportedLines{{Password: "plain-secret"}}, Name: "shown"}

    encoded, encodeErr := json.Marshal(value)
    if nil != encodeErr || true == strings.Contains(string(encoded), "plain-secret") {
        t.Fatalf("expected json to leave the embed out, got %s, %v", encoded, encodeErr)
    }

    if true == valueContainsRedactTag(value) || true == typeContainsRedactTag(reflect.TypeOf(value), false, map[redactTypeKey]struct{}{}) {
        t.Fatalf("expected the value kept, since json writes no tagged field of it")
    }
}

type ownFirstFieldHolder struct {
    first embeddedCredentials
    Ref   *embeddedCredentials
}

func TestRedactTag_HonoredThroughAPointerToTheFirstFieldOfAVisitedStruct(t *testing.T) {
    holder := &ownFirstFieldHolder{first: embeddedCredentials{Password: "plain-secret"}}
    holder.Ref = &holder.first

    if false == valueContainsRedactTag(holder) {
        t.Fatalf("expected the tag found through the pointer")
    }
}

type ownFormSecret struct {
    Label string `json:"label"`
    Token string `json:"token" audit:"redact"`
}

type ownFormOption[T any] struct {
    value T
    isSet bool
}

func (instance ownFormOption[T]) MarshalJSON() ([]byte, error) {
    return json.Marshal(instance.value)
}

type ownFormText struct {
    token string `audit:"redact"`
}

func (instance *ownFormText) MarshalText() ([]byte, error) {
    return []byte(instance.token), nil
}

type ownFormInner struct {
    token string `audit:"redact"`
}

type ownFormHolder struct {
    inner ownFormInner
}

func (instance ownFormHolder) MarshalJSON() ([]byte, error) {
    return json.Marshal(instance.inner.token)
}

type ownFormExportedHolder struct {
    Inner ownFormInner
}

func (instance ownFormExportedHolder) MarshalJSON() ([]byte, error) {
    return json.Marshal(instance.Inner.token)
}

type ownFormEmbedHolder struct {
    ownFormInner
}

func (instance ownFormEmbedHolder) MarshalJSON() ([]byte, error) {
    return json.Marshal(instance.token)
}

type ownFormList []ownFormInner

func (instance ownFormList) MarshalJSON() ([]byte, error) {
    return json.Marshal(instance[0].token)
}

type ownFormMap map[string]ownFormInner

func (instance ownFormMap) MarshalJSON() ([]byte, error) {
    return json.Marshal(instance["key"].token)
}

type ownFormAnyHolder struct {
    Inner any
}

func (instance ownFormAnyHolder) MarshalJSON() ([]byte, error) {
    return json.Marshal(instance.Inner.(ownFormInner).token)
}

type ownFormAnyMap map[string]any

func (instance ownFormAnyMap) MarshalJSON() ([]byte, error) {
    return json.Marshal(instance["key"].(ownFormInner).token)
}

type ownFormNone struct {
    Label string `json:"label"`
    token string `audit:"redact"`
}

func TestRedactTag_HonoredInTheUnexportedFieldsOfATypeThatWritesItsOwnForm(t *testing.T) {
    type optionRow struct {
        Value ownFormOption[ownFormSecret] `bun:"value"`
    }
    type pointerRow struct {
        Value *ownFormText `bun:"value"`
    }
    type anyRow struct {
        Value any `bun:"value"`
    }
    type listRow struct {
        Value ownFormList `bun:"value"`
    }

    for name, changes := range map[string][]Change{
        "a generic option":                ChangeSet(optionRow{}, optionRow{Value: ownFormOption[ownFormSecret]{value: ownFormSecret{Token: "plain-secret"}}}),
        "a text form on a pointer":        ChangeSet(pointerRow{}, pointerRow{Value: &ownFormText{token: "plain-secret"}}),
        "an option held in an interface":  ChangeSet(anyRow{}, anyRow{Value: ownFormOption[ownFormSecret]{value: ownFormSecret{Token: "plain-secret"}}}),
        "a plain struct inside":           ChangeSet(anyRow{}, anyRow{Value: ownFormHolder{inner: ownFormInner{token: "plain-secret"}}}),
        "a plain struct inside, exported": ChangeSet(anyRow{}, anyRow{Value: ownFormExportedHolder{Inner: ownFormInner{token: "plain-secret"}}}),
        "a plain struct embedded":         ChangeSet(anyRow{}, anyRow{Value: ownFormEmbedHolder{ownFormInner{token: "plain-secret"}}}),
        "an any inside, exported":         ChangeSet(anyRow{}, anyRow{Value: ownFormAnyHolder{Inner: ownFormInner{token: "plain-secret"}}}),
        "a map type of any":               ChangeSet(anyRow{}, anyRow{Value: ownFormAnyMap{"key": ownFormInner{token: "plain-secret"}}}),
        "a list type":                     ChangeSet(anyRow{}, anyRow{Value: ownFormList{{token: "plain-secret"}}}),
        "a map type":                      ChangeSet(anyRow{}, anyRow{Value: ownFormMap{"key": {token: "plain-secret"}}}),
        "a list type of a column":         ChangeSet(listRow{}, listRow{Value: ownFormList{{token: "plain-secret"}}}),
        "options in a list, in interface": ChangeSet(anyRow{}, anyRow{Value: []ownFormOption[*ownFormSecret]{{value: &ownFormSecret{Token: "plain-secret"}}}}),
    } {
        encoded, encodeErr := json.Marshal(changes)
        if nil != encodeErr {
            t.Fatalf("%s: %v", name, encodeErr)
        }
        if 1 != len(changes) || true == strings.Contains(string(encoded), "plain-secret") {
            t.Fatalf("%s: expected one masked change, got %s", name, encoded)
        }
    }
}

func TestRedactTag_AnUnexportedFieldEncodingJsonLeavesOutMasksNothing(t *testing.T) {
    type plainRow struct {
        Value ownFormNone                `bun:"value"`
        At    time.Time                  `bun:"at"`
        Name  ownFormOption[ownFormName] `bun:"name"`
    }

    changes := ChangeSet(plainRow{}, plainRow{
        Value: ownFormNone{Label: "shown", token: "left out"},
        At:    time.Unix(1, 0),
        Name:  ownFormOption[ownFormName]{value: "shown too", isSet: true},
    })
    if 3 != len(changes) {
        t.Fatalf("expected three changes, got %+v", changes)
    }
    for _, change := range changes {
        if redactedValue == change.New {
            t.Fatalf("expected %s shown, got %+v", change.Field, change)
        }
    }
}

type ownFormName string
