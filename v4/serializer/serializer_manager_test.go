package serializer

import (
    "errors"
    "strconv"
    "strings"
    "testing"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
)

type serializerTestSerializer struct {
    name string
}

func (instance *serializerTestSerializer) ContentType() string {
    return MimeApplicationJson + "; charset=utf-8"
}

func (instance *serializerTestSerializer) Serialize(value any) ([]byte, error) {
    return []byte(instance.name), nil
}

func (instance *serializerTestSerializer) Deserialize(payload []byte, target any) error {
    return nil
}

var _ serializercontract.Serializer = (*serializerTestSerializer)(nil)

func TestNewSerializerManager_PanicsOnEmptyMimeKey(t *testing.T) {
    _, err := NewSerializerManager(
        map[string]serializercontract.Serializer{
            "   ": &serializerTestSerializer{name: "x"},
        },
        SerializerManagerConfig{},
    )

    if nil == err {
        t.Fatalf("expected error")
    }
}

func TestSerializerManager_Get_NormalizesMime(t *testing.T) {
    manager, err := NewSerializerManager(
        map[string]serializercontract.Serializer{
            "application/json": &serializerTestSerializer{name: "json"},
        },
        SerializerManagerConfig{},
    )
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    serializerInstance, exists := manager.Get("application/json; charset=utf-8")
    if false == exists {
        t.Fatalf("expected serializer")
    }
    if nil == serializerInstance {
        t.Fatalf("expected non-nil serializer")
    }
}

func TestSerializerManager_ResolveByAcceptHeader_DefaultsToApplicationJson(t *testing.T) {
    manager, err := NewSerializerManager(
        map[string]serializercontract.Serializer{
            MimeApplicationJson: &serializerTestSerializer{name: "json"},
        },
        SerializerManagerConfig{},
    )
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    serializerInstance, err := manager.ResolveByAcceptHeader("")
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }
    if nil == serializerInstance {
        t.Fatalf("expected serializer")
    }

    if MimeApplicationJson != normalizeMime(serializerInstance.ContentType()) {
        t.Fatalf("unexpected serializer content type: %s", serializerInstance.ContentType())
    }
}

type testSerializerPlain struct{}

func (instance *testSerializerPlain) ContentType() string {
    return "text/plain"
}

func (instance *testSerializerPlain) Serialize(payload any) ([]byte, error) {
    return []byte("plain"), nil
}

func (instance *testSerializerPlain) Deserialize(data []byte, target any) error {
    return nil
}

var _ serializercontract.Serializer = (*testSerializerPlain)(nil)

type testSerializerHtml struct{}

func (instance *testSerializerHtml) ContentType() string {
    return "text/html"
}

func (instance *testSerializerHtml) Serialize(payload any) ([]byte, error) {
    return []byte("html"), nil
}

func (instance *testSerializerHtml) Deserialize(data []byte, target any) error {
    return nil
}

var _ serializercontract.Serializer = (*testSerializerHtml)(nil)

func TestSerializerManager_ResolveByAcceptHeader_WildcardSubtype_SelectsLexicalFirst(t *testing.T) {
    manager, err := NewSerializerManager(
        map[string]serializercontract.Serializer{
            "text/plain": &testSerializerPlain{},
            "text/html":  &testSerializerHtml{},
        },
        SerializerManagerConfig{},
    )
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    resolved, err := manager.ResolveByAcceptHeader("text/*")
    if nil != err {
        t.Fatalf("unexpected error")
    }

    if "text/html" != normalizeMime(resolved.ContentType()) {
        t.Fatalf("expected lexical first content type to win for wildcard subtype")
    }
}

func TestResolveByAcceptHeader_MostSpecificRangeWins(t *testing.T) {
    manager, managerErr := NewSerializerManager(map[string]serializercontract.Serializer{
        MimeApplicationJson: NewJsonSerializer(),
        MimeTextPlain:       NewPlainTextSerializer(PlainTextSerializerConfig{}),
    }, SerializerManagerConfig{})
    if nil != managerErr {
        t.Fatalf("unexpected manager error: %v", managerErr)
    }

    for _, testCase := range []struct {
        acceptHeader string
        expectedMime string
    }{
        {"*/*, text/plain", MimeTextPlain},
        {"text/plain, */*", MimeTextPlain},
        {"*/*", MimeApplicationJson},
        {"text/*", MimeTextPlain},
        {"application/json;q=0.2, text/plain;q=0.8", MimeTextPlain},
        {"*/*;q=0.9, text/plain;q=0.1", MimeApplicationJson},
    } {
        resolved, resolveErr := manager.ResolveByAcceptHeader(testCase.acceptHeader)
        if nil != resolveErr {
            t.Fatalf("accept %q: unexpected error %v", testCase.acceptHeader, resolveErr)
        }

        if false == strings.HasPrefix(resolved.ContentType(), testCase.expectedMime) {
            t.Fatalf("accept %q: expected %s, got %s", testCase.acceptHeader, testCase.expectedMime, resolved.ContentType())
        }
    }
}

func TestResolveByAcceptHeader_ExplicitRefusalIsNotAcceptable(t *testing.T) {
    manager, managerErr := NewSerializerManager(map[string]serializercontract.Serializer{
        MimeApplicationJson: NewJsonSerializer(),
    }, SerializerManagerConfig{})
    if nil != managerErr {
        t.Fatalf("unexpected manager error: %v", managerErr)
    }

    for _, acceptHeader := range []string{
        "application/xml, application/json;q=0",
        "application/json;q=0",
        "*/*;q=0",
    } {
        _, resolveErr := manager.ResolveByAcceptHeader(acceptHeader)
        if false == errors.Is(resolveErr, ErrNotAcceptable) {
            t.Fatalf("accept %q: expected a not-acceptable error, got %v", acceptHeader, resolveErr)
        }
    }
}

func TestNewSerializerManager_RefusesATypedNilSerializer(t *testing.T) {
    var typedNil *JsonSerializer

    _, err := NewSerializerManager(
        map[string]serializercontract.Serializer{
            MimeApplicationJson: typedNil,
        },
        SerializerManagerConfig{},
    )

    if nil == err {
        t.Fatalf("expected the typed-nil serializer to be refused")
    }

    if false == strings.Contains(err.Error(), "serializer instance is nil") {
        t.Fatalf("expected the nil-instance refusal, got: %v", err)
    }
}

func TestNewSerializerManager_RefusesCollidingMimeKeys(t *testing.T) {
    _, err := NewSerializerManager(
        map[string]serializercontract.Serializer{
            "application/json":                &serializerTestSerializer{name: "bare"},
            "Application/JSON; charset=utf-8": &serializerTestSerializer{name: "spelled"},
        },
        SerializerManagerConfig{},
    )

    if nil == err {
        t.Fatalf("expected the colliding mime keys to be refused")
    }

    if false == strings.Contains(err.Error(), "collide") {
        t.Fatalf("expected the collision refusal, got: %v", err)
    }
}

func TestResolveByAcceptHeader_WithoutJsonFallsBackToTheFirstConfiguredSerializer(t *testing.T) {
    manager, managerErr := NewSerializerManager(map[string]serializercontract.Serializer{
        "text/plain": &testSerializerPlain{},
        "text/html":  &testSerializerHtml{},
    }, SerializerManagerConfig{})
    if nil != managerErr {
        t.Fatalf("unexpected manager error: %v", managerErr)
    }

    for _, acceptHeader := range []string{"", "application/xml"} {
        resolved, resolveErr := manager.ResolveByAcceptHeader(acceptHeader)
        if nil != resolveErr {
            t.Fatalf("accept %q: unexpected error: %v", acceptHeader, resolveErr)
        }

        if "text/html" != normalizeMime(resolved.ContentType()) {
            t.Fatalf("accept %q: expected the lexically first configured serializer, got %s", acceptHeader, resolved.ContentType())
        }
    }
}

func TestResolveByAcceptHeader_MalformedQualityDropsTheMember(t *testing.T) {
    manager, managerErr := NewSerializerManager(map[string]serializercontract.Serializer{
        MimeApplicationJson: NewJsonSerializer(),
        MimeTextPlain:       NewPlainTextSerializer(PlainTextSerializerConfig{}),
    }, SerializerManagerConfig{})
    if nil != managerErr {
        t.Fatalf("unexpected manager error: %v", managerErr)
    }

    resolved, resolveErr := manager.ResolveByAcceptHeader("application/json;q=abc, text/plain")
    if nil != resolveErr {
        t.Fatalf("unexpected error: %v", resolveErr)
    }

    if false == strings.HasPrefix(resolved.ContentType(), MimeTextPlain) {
        t.Fatalf("expected the malformed member to be dropped and text/plain served, got %s", resolved.ContentType())
    }

}

func TestResolveByAcceptHeader_AHeaderWithNoReadableMemberServesTheDefault(t *testing.T) {
    manager, managerErr := NewSerializerManager(map[string]serializercontract.Serializer{
        MimeApplicationJson: NewJsonSerializer(),
        MimeTextPlain:       NewPlainTextSerializer(PlainTextSerializerConfig{}),
    }, SerializerManagerConfig{})
    if nil != managerErr {
        t.Fatalf("unexpected manager error: %v", managerErr)
    }

    for _, acceptHeader := range []string{",", ",,,", "text/plain;q=NaN", "text/html;q=abc"} {
        resolved, resolveErr := manager.ResolveByAcceptHeader(acceptHeader)
        if nil != resolveErr {
            t.Fatalf("accept %q: expected the default served, got %v", acceptHeader, resolveErr)
        }

        if false == strings.HasPrefix(resolved.ContentType(), MimeApplicationJson) {
            t.Fatalf("accept %q: expected the json default, got %s", acceptHeader, resolved.ContentType())
        }
    }
}

func TestResolveByAcceptHeader_QuotedCommaKeepsTheRefusal(t *testing.T) {
    manager, managerErr := NewSerializerManager(map[string]serializercontract.Serializer{
        MimeTextPlain: NewPlainTextSerializer(PlainTextSerializerConfig{}),
    }, SerializerManagerConfig{})
    if nil != managerErr {
        t.Fatalf("unexpected manager error: %v", managerErr)
    }

    _, resolveErr := manager.ResolveByAcceptHeader(`text/plain;version="1,2";q=0`)
    if false == errors.Is(resolveErr, ErrNotAcceptable) {
        t.Fatalf("expected the quoted refusal to be honoured as not acceptable, got %v", resolveErr)
    }
}

func TestResolveByAcceptHeader_UnmatchedHeaderStillFallsBackToJson(t *testing.T) {
    manager, managerErr := NewSerializerManager(map[string]serializercontract.Serializer{
        MimeApplicationJson: NewJsonSerializer(),
    }, SerializerManagerConfig{})
    if nil != managerErr {
        t.Fatalf("unexpected manager error: %v", managerErr)
    }

    resolved, resolveErr := manager.ResolveByAcceptHeader("application/xml")
    if nil != resolveErr {
        t.Fatalf("unexpected error: %v", resolveErr)
    }

    if false == strings.HasPrefix(resolved.ContentType(), MimeApplicationJson) {
        t.Fatalf("expected the default representation, got %s", resolved.ContentType())
    }
}

func TestResolveByAcceptHeader_ARefusedTypeLeavesTheUnrefusedOneServable(t *testing.T) {
    manager, managerErr := NewSerializerManager(map[string]serializercontract.Serializer{
        MimeApplicationJson: NewJsonSerializer(),
        MimeTextPlain:       NewPlainTextSerializer(PlainTextSerializerConfig{}),
    }, SerializerManagerConfig{})
    if nil != managerErr {
        t.Fatalf("unexpected manager error: %v", managerErr)
    }

    for _, acceptHeader := range []string{"application/json;q=0", "application/*;q=0"} {
        resolved, resolveErr := manager.ResolveByAcceptHeader(acceptHeader)
        if nil != resolveErr {
            t.Fatalf("accept %q: expected the unrefused type to be served, got %v", acceptHeader, resolveErr)
        }

        if false == strings.HasPrefix(resolved.ContentType(), MimeTextPlain) {
            t.Fatalf("accept %q: expected %s, got %s", acceptHeader, MimeTextPlain, resolved.ContentType())
        }
    }

    _, everyTypeRefusedErr := manager.ResolveByAcceptHeader("*/*;q=0")
    if false == errors.Is(everyTypeRefusedErr, ErrNotAcceptable) {
        t.Fatalf("expected a header refusing every registered type to stay not acceptable, got %v", everyTypeRefusedErr)
    }
}

func TestSerializerManager_Get_RefusesAMimeThatNormalizesToNothing(t *testing.T) {
    manager, managerErr := NewSerializerManager(map[string]serializercontract.Serializer{
        MimeApplicationJson: NewJsonSerializer(),
    }, SerializerManagerConfig{})
    if nil != managerErr {
        t.Fatalf("unexpected manager error: %v", managerErr)
    }

    for _, emptyMime := range []string{"", "   ", "\t", ";charset=utf-8", "  ; charset=utf-8"} {
        resolved, exists := manager.Get(emptyMime)
        if true == exists || nil != resolved {
            t.Fatalf("expected %q to be refused as a mime, got %#v", emptyMime, resolved)
        }
    }
}

func TestSerializerManager_Get_AnswersTheRegisteredSerializerAndMissesTheOthers(t *testing.T) {
    registered := NewJsonSerializer()

    manager, managerErr := NewSerializerManager(map[string]serializercontract.Serializer{
        MimeApplicationJson: registered,
    }, SerializerManagerConfig{})
    if nil != managerErr {
        t.Fatalf("unexpected manager error: %v", managerErr)
    }

    resolved, exists := manager.Get("Application/JSON; charset=utf-8")
    if false == exists || registered != resolved {
        t.Fatalf("expected the registered serializer for a spelled-out mime, got %#v, %t", resolved, exists)
    }

    resolved, exists = manager.Get(MimeTextPlain)
    if true == exists || nil != resolved {
        t.Fatalf("expected an unregistered mime to miss, got %#v, %t", resolved, exists)
    }
}

func TestResolveByAcceptHeader_AnEmptyManagerRefusesBothWays(t *testing.T) {
    manager, managerErr := NewSerializerManager(nil, SerializerManagerConfig{})
    if nil != managerErr {
        t.Fatalf("unexpected manager error: %v", managerErr)
    }

    resolved, resolveErr := manager.ResolveByAcceptHeader("")
    if nil == resolveErr || nil != resolved {
        t.Fatalf("expected an empty manager to refuse an empty accept header, got %#v, %v", resolved, resolveErr)
    }

    if "no default serializer configured" != resolveErr.Error() {
        t.Fatalf("unexpected refusal for the empty header: %q", resolveErr.Error())
    }

    resolved, resolveErr = manager.ResolveByAcceptHeader("application/json")
    if nil == resolveErr || nil != resolved {
        t.Fatalf("expected an empty manager to refuse a named accept header, got %#v, %v", resolved, resolveErr)
    }

    if "no serializer found for accept header" != resolveErr.Error() {
        t.Fatalf("unexpected refusal for the named header: %q", resolveErr.Error())
    }

    contextualErr, isContextual := resolveErr.(interface {
        error
        Context() exceptioncontract.Context
    })
    if false == isContextual {
        t.Fatalf("expected the refusal to carry a context, got %T", resolveErr)
    }

    if "application/json" != contextualErr.Context()["accept"] {
        t.Fatalf("expected the refusal to name the header it could not satisfy, got %v", contextualErr.Context()["accept"])
    }
}

func TestSerializerManager_DefaultSerializer_AnEmptyManagerHasNoDefault(t *testing.T) {
    manager, managerErr := NewSerializerManager(map[string]serializercontract.Serializer{}, SerializerManagerConfig{})
    if nil != managerErr {
        t.Fatalf("unexpected manager error: %v", managerErr)
    }

    resolved, exists := manager.defaultSerializer()
    if true == exists || nil != resolved {
        t.Fatalf("expected an empty manager to have no default, got %#v, %t", resolved, exists)
    }
}

func TestNewSerializerManager_ANilMapBuildsAnEmptyManager(t *testing.T) {
    manager, managerErr := NewSerializerManager(nil, SerializerManagerConfig{})
    if nil != managerErr {
        t.Fatalf("unexpected manager error: %v", managerErr)
    }

    if nil == manager.serializersByMime {
        t.Fatalf("expected the nil map to be substituted rather than carried")
    }

    if 0 != len(manager.serializersByMime) {
        t.Fatalf("expected an empty manager, got %d entries", len(manager.serializersByMime))
    }
}

func TestNormalizeMime_IsIdempotent(t *testing.T) {
    for _, rawMime := range []string{
        "Application/JSON; charset=utf-8",
        "  TEXT/plain ",
        "application/json",
        "*/*",
        "text/*",
    } {
        once := normalizeMime(rawMime)
        twice := normalizeMime(once)

        if once != twice {
            t.Fatalf("expected normalizeMime to be idempotent on %q, got %q then %q", rawMime, once, twice)
        }
    }
}

func TestResolveByAcceptHeader_CatchAllHonoursTheJsonFirstDefault(t *testing.T) {
    jsonSerializer := NewJsonSerializer()
    halSerializer := NewJsonSerializer()

    manager, managerErr := NewSerializerManager(map[string]serializercontract.Serializer{
        "application/json":     jsonSerializer,
        "application/hal+json": halSerializer,
    }, SerializerManagerConfig{})
    if nil != managerErr {
        t.Fatalf("manager construction failed: %v", managerErr)
    }

    emptyResolved, emptyErr := manager.ResolveByAcceptHeader("")
    if nil != emptyErr {
        t.Fatalf("empty header resolution failed: %v", emptyErr)
    }
    if serializercontract.Serializer(jsonSerializer) != emptyResolved {
        t.Fatalf("expected the empty header to resolve json-first")
    }

    wildcardResolved, wildcardErr := manager.ResolveByAcceptHeader("*/*")
    if nil != wildcardErr {
        t.Fatalf("wildcard resolution failed: %v", wildcardErr)
    }
    if serializercontract.Serializer(jsonSerializer) != wildcardResolved {
        t.Fatalf("expected the catch-all range to resolve json-first the way the empty header does")
    }
}

func TestResolveByAcceptHeader_AJsonTieWithoutJsonStaysLexicallyFirst(t *testing.T) {
    halSerializer := NewJsonSerializer()
    xmlSerializer := NewJsonSerializer()

    manager, managerErr := NewSerializerManager(map[string]serializercontract.Serializer{
        "application/hal+json": halSerializer,
        "application/xml":      xmlSerializer,
    }, SerializerManagerConfig{})
    if nil != managerErr {
        t.Fatalf("manager construction failed: %v", managerErr)
    }

    resolved, resolveErr := manager.ResolveByAcceptHeader("*/*")
    if nil != resolveErr {
        t.Fatalf("wildcard resolution failed: %v", resolveErr)
    }
    if serializercontract.Serializer(halSerializer) != resolved {
        t.Fatalf("expected a tie without json to keep the lexically first candidate")
    }
}

func acceptListWithTailPast(head string, fillers int, tail string) string {
    members := []string{head}
    for index := 0; index < fillers; index++ {
        members = append(members, "x/"+strconv.Itoa(index))
    }

    return strings.Join(append(members, tail), ", ")
}

func TestResolveByAcceptHeader_AHeaderCutAtTheCapIsRefused(t *testing.T) {
    manager, managerErr := NewSerializerManager(map[string]serializercontract.Serializer{
        MimeApplicationJson: NewJsonSerializer(),
        MimeTextPlain:       NewPlainTextSerializer(PlainTextSerializerConfig{}),
    }, SerializerManagerConfig{})
    if nil != managerErr {
        t.Fatalf("unexpected manager error: %v", managerErr)
    }

    _, resolveErr := manager.ResolveByAcceptHeader(acceptListWithTailPast("*/*;q=1", 63, "application/json;q=0"))
    if false == errors.Is(resolveErr, ErrNotAcceptable) {
        t.Fatalf("expected a header cut at the member cap to be refused, got %v", resolveErr)
    }

    within, resolveErr := manager.ResolveByAcceptHeader(acceptListWithTailPast("*/*;q=1", 62, "application/json;q=0"))
    if nil != resolveErr || false == strings.HasPrefix(within.ContentType(), MimeTextPlain) {
        t.Fatalf("expected the refusal within the cap to fall to the plain serializer, got %v / %v", within, resolveErr)
    }
}

func TestResolveByAcceptHeader_TheMemberCapFollowsMaxAcceptMembers(t *testing.T) {
    serializers := map[string]serializercontract.Serializer{
        MimeApplicationJson: NewJsonSerializer(),
        MimeTextPlain:       NewPlainTextSerializer(PlainTextSerializerConfig{}),
    }

    raised, raisedErr := NewSerializerManager(serializers, SerializerManagerConfig{MaxAcceptMembers: bound.Of(200)})
    if nil != raisedErr {
        t.Fatalf("unexpected manager error: %v", raisedErr)
    }

    within, resolveErr := raised.ResolveByAcceptHeader(acceptListWithTailPast("*/*;q=1", 150, "application/json;q=0"))
    if nil != resolveErr || false == strings.HasPrefix(within.ContentType(), MimeTextPlain) {
        t.Fatalf("expected a raised cap to read a 152-member header whole, got %v / %v", within, resolveErr)
    }

    lowered, loweredErr := NewSerializerManager(serializers, SerializerManagerConfig{MaxAcceptMembers: bound.Of(2)})
    if nil != loweredErr {
        t.Fatalf("unexpected manager error: %v", loweredErr)
    }

    if _, resolveErr := lowered.ResolveByAcceptHeader("text/plain, application/json, */*"); false == errors.Is(resolveErr, ErrNotAcceptable) {
        t.Fatalf("expected a cap of 2 to refuse a three-member header, got %v", resolveErr)
    }

    for name, configured := range map[string]bound.Count{"below its minimum": bound.Of(0), "unlimited": bound.UnlimitedCount()} {
        t.Run(name, func(t *testing.T) {
            _, refusal := NewSerializerManager(serializers, SerializerManagerConfig{MaxAcceptMembers: configured})
            if nil == refusal || "SerializerManagerConfig.MaxAcceptMembers" != exception.LogContext(refusal, exception.LogContextOptions{})["field"] {
                t.Fatalf("expected the refusal naming SerializerManagerConfig.MaxAcceptMembers, got %v", refusal)
            }
        })
    }
}

func TestResolveByAcceptHeader_TheParametersOfAMemberFollowMaxAcceptMembers(t *testing.T) {
    serializers := map[string]serializercontract.Serializer{
        MimeApplicationJson: NewJsonSerializer(),
        MimeTextPlain:       NewPlainTextSerializer(PlainTextSerializerConfig{}),
    }

    parameters := make([]string, 0, 100)
    for index := 0; index < 100; index++ {
        parameters = append(parameters, "p"+strconv.Itoa(index)+"=1")
    }
    header := "text/plain;" + strings.Join(parameters, ";")

    raised, raisedErr := NewSerializerManager(serializers, SerializerManagerConfig{MaxAcceptMembers: bound.Of(200)})
    if nil != raisedErr {
        t.Fatalf("unexpected manager error: %v", raisedErr)
    }

    if within, resolveErr := raised.ResolveByAcceptHeader(header); nil != resolveErr || false == strings.HasPrefix(within.ContentType(), MimeTextPlain) {
        t.Fatalf("expected a raised bound to read a member of 100 parameters, got %v / %v", within, resolveErr)
    }

    lowered, loweredErr := NewSerializerManager(serializers, SerializerManagerConfig{MaxAcceptMembers: bound.Of(2)})
    if nil != loweredErr {
        t.Fatalf("unexpected manager error: %v", loweredErr)
    }

    if _, resolveErr := lowered.ResolveByAcceptHeader("text/plain;a=1;b=2;q=1"); false == errors.Is(resolveErr, ErrNotAcceptable) {
        t.Fatalf("expected a bound of 2 to refuse a member of three parameters, got %v", resolveErr)
    }
}

func TestResolveByAcceptHeader_ARefusedHeaderIsBoundedInTheRefusalContext(t *testing.T) {
    serializers := map[string]serializercontract.Serializer{
        MimeApplicationJson: NewJsonSerializer(),
    }

    manager, managerErr := NewSerializerManager(serializers, SerializerManagerConfig{MaxAcceptMembers: bound.Of(2)})
    if nil != managerErr {
        t.Fatalf("unexpected manager error: %v", managerErr)
    }

    for _, header := range []string{"a/a, b/b, " + strings.Repeat("x", 10000), "application/json;q=0, " + strings.Repeat("y", 10000) + "/z"} {
        _, resolveErr := manager.ResolveByAcceptHeader(header)
        accept, _ := exception.LogContext(resolveErr, exception.LogContextOptions{})["accept"].(string)
        if nil == resolveErr || 1024 < len(accept) || false == strings.Contains(accept, "truncated") {
            t.Fatalf("expected the refused header bounded in the context, got %d bytes: %v", len(accept), resolveErr)
        }
    }
}
