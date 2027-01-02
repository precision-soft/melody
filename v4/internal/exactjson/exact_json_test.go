package exactjson

import (
    "encoding/json"
    "reflect"
    "strings"
    "testing"
    "time"
)

type exactActor struct {
    Identifier   string            `json:"identifier"`
    Roles        []string          `json:"roles,omitempty"`
    Attributes   map[string]string `json:"attributes,omitempty"`
    Impersonator *exactActor       `json:"impersonator,omitempty"`
}

type exactEmbedded struct {
    Shared   string `json:"shared"`
    Promoted string `json:"promoted"`
}

type exactClaims struct {
    exactEmbedded
    UserIdentifier string `json:"userIdentifier"`
    Shared         string `json:"shared"`
    Untagged       string
    Skipped        string                `json:"-"`
    Dash           string                `json:"-,"`
    Actors         []exactActor          `json:"actors"`
    ByName         map[string]exactActor `json:"byName"`
    IssuedAt       time.Time             `json:"issuedAt"`
    Raw            json.RawMessage       `json:"raw"`
    Free           any                   `json:"free"`
    hidden         string
}

func TestDecode_AKeySpelledWithAnotherCaseIsIgnoredWhereJsonUnmarshalWouldMatchIt(t *testing.T) {
    payload := []byte(`{"userIdentifier":"user-1","UserIdentifier":"intruder"}`)
    var claims exactClaims
    if decodeErr := Decode(payload, &claims); nil != decodeErr {
        t.Fatalf("unexpected decode error: %v", decodeErr)
    }
    if "user-1" != claims.UserIdentifier {
        t.Fatalf("expected the exact key to decide, got %q", claims.UserIdentifier)
    }

    var onlyOtherCase exactClaims
    if decodeErr := Decode([]byte(`{"USERIDENTIFIER":"intruder"}`), &onlyOtherCase); nil != decodeErr {
        t.Fatalf("unexpected decode error: %v", decodeErr)
    }
    if "" != onlyOtherCase.UserIdentifier {
        t.Fatalf("expected a key in another case ignored, got %q", onlyOtherCase.UserIdentifier)
    }

    var plain exactClaims
    if unmarshalErr := json.Unmarshal([]byte(`{"USERIDENTIFIER":"intruder"}`), &plain); nil != unmarshalErr || "intruder" != plain.UserIdentifier {
        t.Fatalf("expected encoding/json to match the key in another case, the reason the exact decoding exists, got %q %v", plain.UserIdentifier, unmarshalErr)
    }
}

func TestDecode_NestedStructsSlicesAndMapValuesAreJudgedByTheirOwnFieldNames(t *testing.T) {
    payload := []byte(`{
        "actors":[{"identifier":"a","Identifier":"x"},{"IDENTIFIER":"y"}],
        "byName":{"Mixed Key":{"identifier":"b","roles":["ROLE_USER"],"Roles":["ROLE_X"]}},
        "free":{"Anything":"kept"},
        "raw":{"Kept":true}
    }`)

    var claims exactClaims
    if decodeErr := Decode(payload, &claims); nil != decodeErr {
        t.Fatalf("unexpected decode error: %v", decodeErr)
    }

    if 2 != len(claims.Actors) || "a" != claims.Actors[0].Identifier || "" != claims.Actors[1].Identifier {
        t.Fatalf("expected the slice elements decoded by their exact keys, got %+v", claims.Actors)
    }

    actor, found := claims.ByName["Mixed Key"]
    if false == found || "b" != actor.Identifier || 1 != len(actor.Roles) || "ROLE_USER" != actor.Roles[0] {
        t.Fatalf("expected the map key kept and its value decoded by exact keys, got %+v", claims.ByName)
    }

    free, isMap := claims.Free.(map[string]any)
    if false == isMap || "kept" != free["Anything"] {
        t.Fatalf("expected an interface value untouched, got %#v", claims.Free)
    }

    if `{"Kept":true}` != string(claims.Raw) {
        t.Fatalf("expected a raw message untouched, got %s", claims.Raw)
    }
}

func TestDecode_AnImpersonationChainIsJudgedAtEveryLevel(t *testing.T) {
    payload := []byte(`{"identifier":"a","impersonator":{"identifier":"b","Impersonator":{"identifier":"c"},"impersonator":{"Identifier":"d"}}}`)

    var actor exactActor
    if decodeErr := Decode(payload, &actor); nil != decodeErr {
        t.Fatalf("unexpected decode error: %v", decodeErr)
    }

    if nil == actor.Impersonator || "b" != actor.Impersonator.Identifier || nil == actor.Impersonator.Impersonator || "" != actor.Impersonator.Impersonator.Identifier {
        t.Fatalf("expected the exact keys judged at every level, got %+v", actor.Impersonator)
    }
}

func TestDecode_FieldNamesFollowEncodingJson(t *testing.T) {
    payload := []byte(`{"shared":"outer","promoted":"inner","Untagged":"u","untagged":"lower","Skipped":"s","-":"dash","issuedAt":"2026-12-03T10:00:00Z","hidden":"h"}`)

    var claims exactClaims
    if decodeErr := Decode(payload, &claims); nil != decodeErr {
        t.Fatalf("unexpected decode error: %v", decodeErr)
    }

    if "outer" != claims.Shared || "" != claims.exactEmbedded.Shared {
        t.Fatalf("expected the shallower field to take the name, got %q / %q", claims.Shared, claims.exactEmbedded.Shared)
    }
    if "inner" != claims.Promoted {
        t.Fatalf("expected the embedded field promoted, got %q", claims.Promoted)
    }
    if "u" != claims.Untagged {
        t.Fatalf("expected an untagged field under its Go name only, got %q", claims.Untagged)
    }
    if "" != claims.Skipped || "dash" != claims.Dash || "" != claims.hidden {
        t.Fatalf("expected json:\"-\" skipped, json:\"-,\" named -, an unexported field ignored, got %q %q %q", claims.Skipped, claims.Dash, claims.hidden)
    }
    if 2026 != claims.IssuedAt.Year() {
        t.Fatalf("expected a type that decodes itself to receive its value, got %v", claims.IssuedAt)
    }
}

func TestDecode_ANameTwoUntaggedFieldsShareAtOneDepthIsDropped(t *testing.T) {
    type left struct{ Name string }
    type right struct{ Name string }
    type both struct {
        left
        right
    }

    var value both
    if decodeErr := Decode([]byte(`{"Name":"x"}`), &value); nil != decodeErr {
        t.Fatalf("unexpected decode error: %v", decodeErr)
    }

    var reference both
    _ = json.Unmarshal([]byte(`{"Name":"x"}`), &reference)
    if reference != value || "" != value.left.Name {
        t.Fatalf("expected the ambiguous name dropped as encoding/json drops it, got %+v", value)
    }
}

func TestDecode_ATaggedFieldWinsOverAnUntaggedOneAtTheSameDepthAndALoneUntaggedOneIsPromoted(t *testing.T) {
    type taggedTitle struct {
        Title string `json:"Title"`
    }
    type untaggedTitle struct {
        Title string
        Lone  string
    }
    type both struct {
        taggedTitle
        untaggedTitle
    }

    payload := []byte(`{"Title":"t","Lone":"l"}`)

    var value both
    if decodeErr := Decode(payload, &value); nil != decodeErr {
        t.Fatalf("unexpected decode error: %v", decodeErr)
    }

    var reference both
    if unmarshalErr := json.Unmarshal(payload, &reference); nil != unmarshalErr {
        t.Fatalf("unexpected unmarshal error: %v", unmarshalErr)
    }

    if reference != value || "t" != value.taggedTitle.Title || "" != value.untaggedTitle.Title || "l" != value.Lone {
        t.Fatalf("expected the tagged field to take the name and the lone untagged one promoted, as encoding/json decodes them, got %+v, encoding/json %+v", value, reference)
    }
}

type selfDecoding struct {
    received string
}

func (instance *selfDecoding) UnmarshalJSON(payload []byte) error {
    instance.received = string(payload)

    return nil
}

func TestDecode_ATypeThatDecodesItselfThroughAPointerReceivesItsObjectWhole(t *testing.T) {
    type holder struct {
        Self    selfDecoding  `json:"self"`
        Pointer *selfDecoding `json:"pointer"`
    }

    var value holder
    if decodeErr := Decode([]byte(`{"self":{"Anything":1},"pointer":{"Other":2}}`), &value); nil != decodeErr {
        t.Fatalf("unexpected decode error: %v", decodeErr)
    }

    if false == strings.Contains(value.Self.received, "Anything") || nil == value.Pointer || false == strings.Contains(value.Pointer.received, "Other") {
        t.Fatalf("expected the object handed whole to the type's own decoding, got %q %+v", value.Self.received, value.Pointer)
    }
}

func TestDecode_ATargetThatIsNotANonNilPointerIsRefused(t *testing.T) {
    var claims *exactClaims

    for _, target := range []any{nil, exactClaims{}, claims} {
        if decodeErr := Decode([]byte(`{}`), target); nil == decodeErr {
            t.Fatalf("expected the target %#v refused", target)
        }
    }
}

func TestDecode_AMismatchedOrMalformedPayloadFailsAsJsonUnmarshalDoes(t *testing.T) {
    var claims exactClaims

    if decodeErr := Decode([]byte(`{"userIdentifier":`), &claims); nil == decodeErr {
        t.Fatalf("expected a malformed payload refused")
    }

    if decodeErr := Decode([]byte(`{"actors":{"identifier":"a"}}`), &claims); nil == decodeErr {
        t.Fatalf("expected an object where an array is decoded refused as json.Unmarshal refuses it")
    }

    if decodeErr := Decode([]byte(`null`), &claims); nil != decodeErr {
        t.Fatalf("expected null decoded as json.Unmarshal decodes it, got %v", decodeErr)
    }
}

func TestEncodeMarked_AValueThatIsNotAnObjectOrCarriesTheKeyIsRefused(t *testing.T) {
    for _, value := range []any{"text", 4, []string{"a"}, nil} {
        if _, encodeErr := EncodeMarked(value, "_melody", 4); nil == encodeErr {
            t.Fatalf("expected %#v refused", value)
        }
    }

    if _, encodeErr := EncodeMarked(map[string]int{"_melody": 3}, "_melody", 4); nil == encodeErr || false == strings.Contains(encodeErr.Error(), "marker key") {
        t.Fatalf("expected a value carrying the marker key refused, got %v", encodeErr)
    }

    if _, encodeErr := EncodeMarked(map[string]int{"_Melody": 3}, "_melody", 4); nil != encodeErr {
        t.Fatalf("expected a key in another case left to the value, got %v", encodeErr)
    }
}

func TestDecode_ADeepImpersonationChainCostsTheLengthOfThePayload(t *testing.T) {
    depth := 9000
    payload := []byte(strings.Repeat(`{"identifier":"x","impersonator":`, depth) + `null` + strings.Repeat(`}`, depth))

    started := time.Now()
    var actor exactActor
    if decodeErr := Decode(payload, &actor); nil != decodeErr {
        t.Fatalf("unexpected decode error: %v", decodeErr)
    }
    elapsed := time.Since(started)

    reference := time.Now()
    var plain exactActor
    _ = json.Unmarshal(payload, &plain)
    plainElapsed := time.Since(reference)

    /* a walk that reparsed each level would cost thousands of json.Unmarshal calls here */
    if elapsed > 50*plainElapsed+50*time.Millisecond {
        t.Fatalf("expected the exact decoding within a small multiple of json.Unmarshal, got %v against %v", elapsed, plainElapsed)
    }

    if "x" != actor.Identifier || nil == actor.Impersonator {
        t.Fatalf("expected the chain decoded, got %+v", actor)
    }
}

func TestDecode_APayloadNestedPastEncodingJsonsLimitAnswersItsError(t *testing.T) {
    payload := []byte(strings.Repeat(`{"impersonator":`, 10001) + `null` + strings.Repeat(`}`, 10001))

    var actor exactActor
    decodeErr := Decode(payload, &actor)
    plainErr := json.Unmarshal(payload, &exactActor{})
    if nil == decodeErr || nil == plainErr || plainErr.Error() != decodeErr.Error() {
        t.Fatalf("expected json.Unmarshal's own error, got %v against %v", decodeErr, plainErr)
    }
}

type exactInner struct {
    Name string `json:"name"`
}

func TestDecode_AnInterfaceHoldingAPointerIsFollowedAsJsonUnmarshalFollowsIt(t *testing.T) {
    held := &exactInner{}
    var target any = held
    if decodeErr := Decode([]byte(`{"NAME":"smuggled","name":"kept"}`), &target); nil != decodeErr {
        t.Fatalf("unexpected decode error: %v", decodeErr)
    }
    if "kept" != held.Name {
        t.Fatalf("expected the held pointer decoded by its exact key, got %q", held.Name)
    }

    otherCase := &exactInner{}
    var otherCaseTarget any = otherCase
    _ = Decode([]byte(`{"NAME":"smuggled"}`), &otherCaseTarget)
    if "" != otherCase.Name {
        t.Fatalf("expected a key in another case left out under a held pointer, got %q", otherCase.Name)
    }

    type holder struct {
        Free any `json:"free"`
    }
    fieldHeld := &exactInner{}
    value := holder{Free: fieldHeld}
    _ = Decode([]byte(`{"free":{"NAME":"smuggled"}}`), &value)
    if "" != fieldHeld.Name {
        t.Fatalf("expected a key in another case left out under a field holding a pointer, got %q", fieldHeld.Name)
    }

    slice := []any{&exactInner{}}
    _ = Decode([]byte(`[{"NAME":"smuggled"}]`), &slice)
    if pointer, isPointer := slice[0].(*exactInner); false == isPointer || "" != pointer.Name {
        t.Fatalf("expected a key in another case left out under a slice element holding a pointer, got %#v", slice[0])
    }
}

func TestDecode_ARawValueReceivesItsOriginalBytes(t *testing.T) {
    type holder struct {
        Raw  json.RawMessage `json:"raw"`
        Self selfDecoding    `json:"self"`
    }

    payload := []byte(`{"raw": {"k" : "<a> & b", "n": 1.0}, "self": {"k" : "<a>"}}`)

    var exact holder
    if decodeErr := Decode(payload, &exact); nil != decodeErr {
        t.Fatalf("unexpected decode error: %v", decodeErr)
    }

    var plain holder
    _ = json.Unmarshal(payload, &plain)

    if string(plain.Raw) != string(exact.Raw) || plain.Self.received != exact.Self.received || `{"k" : "<a> & b", "n": 1.0}` != string(exact.Raw) {
        t.Fatalf("expected the original bytes, got %s / %s against %s / %s", exact.Raw, exact.Self.received, plain.Raw, plain.Self.received)
    }
}

func TestDecode_ARepeatedKeyIsReadAsJsonUnmarshalReadsIt(t *testing.T) {
    type nested struct {
        X int `json:"x"`
        Y int `json:"y"`
    }
    type holder struct {
        A nested         `json:"a"`
        M map[string]int `json:"m"`
        N int            `json:"n"`
    }

    for _, payload := range []string{
        `{"a":{"x":1},"a":{"y":2},"m":{"p":1},"m":{"q":2}}`,
        `{"n":"bad","n":2}`,
    } {
        var exact holder
        exactErr := Decode([]byte(payload), &exact)

        var plain holder
        plainErr := json.Unmarshal([]byte(payload), &plain)

        if (nil == exactErr) != (nil == plainErr) || exact.A != plain.A || exact.N != plain.N || len(exact.M) != len(plain.M) {
            t.Fatalf("%s: expected %+v %v, got %+v %v", payload, plain, plainErr, exact, exactErr)
        }
    }
}

func TestDecode_AnEscapedKeyIsComparedResolved(t *testing.T) {
    var inner exactInner
    if decodeErr := Decode([]byte(`{"n\u0061me":"escaped"}`), &inner); nil != decodeErr || "escaped" != inner.Name {
        t.Fatalf("expected the escaped key resolved to its exact name, got %+v %v", inner, decodeErr)
    }

    var otherCase exactInner
    _ = Decode([]byte(`{"N\u0061ME":"smuggled"}`), &otherCase)
    if "" != otherCase.Name {
        t.Fatalf("expected an escaped key in another case left out, got %q", otherCase.Name)
    }
}

func TestDecode_AnInvalidTagNameAndATaggedUnexportedEmbeddedStructFollowEncodingJson(t *testing.T) {
    type invalidTag struct {
        Field string `json:"na\"me"`
    }

    var exactInvalid, plainInvalid invalidTag
    _ = Decode([]byte(`{"Field":"v"}`), &exactInvalid)
    _ = json.Unmarshal([]byte(`{"Field":"v"}`), &plainInvalid)
    if plainInvalid != exactInvalid {
        t.Fatalf("expected an invalid tag name read as encoding/json reads it, got %+v against %+v", exactInvalid, plainInvalid)
    }

    type refusedByOneVersion struct {
        Quoted     string `json:"na\"me,omitempty"`
        Symbol     string `json:"prix€"`
        Apostrophe string `json:"it's"`
        Escaped    string `json:"a\\b,string"`
        Plain      string `json:"plain name"`
    }

    written := refusedByOneVersion{Quoted: "q", Symbol: "s", Apostrophe: "a", Escaped: "e", Plain: "p"}
    encoded, encodeErr := json.Marshal(written)
    if nil != encodeErr {
        t.Fatalf("unexpected encode error: %v", encodeErr)
    }

    var read refusedByOneVersion
    if decodeErr := Decode(encoded, &read); nil != decodeErr || written != read {
        t.Fatalf("expected what encoding/json wrote read back whole, got %+v %v of %s", read, decodeErr, encoded)
    }

    type hidden struct {
        X int `json:"x"`
    }
    type taggedEmbedded struct {
        hidden `json:"inner"`
    }

    var exactEmbedded, plainEmbedded taggedEmbedded
    exactErr := Decode([]byte(`{"inner":{"x":7}}`), &exactEmbedded)
    plainErr := json.Unmarshal([]byte(`{"inner":{"x":7}}`), &plainEmbedded)
    if plainEmbedded != exactEmbedded || (nil == exactErr) != (nil == plainErr) {
        t.Fatalf("expected a tagged unexported embedded struct read as encoding/json reads it, got %+v %v against %+v %v", exactEmbedded, exactErr, plainEmbedded, plainErr)
    }
}

func TestDecode_AMalformedPayloadAnswersJsonUnmarshalsError(t *testing.T) {
    for _, payload := range []string{`{"name":`, ``, `{"name":"a"} trailing`, `[1,]`} {
        var exact, plain exactInner
        exactErr := Decode([]byte(payload), &exact)
        plainErr := json.Unmarshal([]byte(payload), &plain)
        if nil == exactErr || plainErr.Error() != exactErr.Error() {
            t.Fatalf("%q: expected %v, got %v", payload, plainErr, exactErr)
        }
    }
}

func TestEncodeMarked_TheMarkerComesFirstAndTheValueKeepsItsKeys(t *testing.T) {
    encoded, encodeErr := EncodeMarked(exactActor{Identifier: "a"}, "_melody", 4)
    if nil != encodeErr || `{"_melody":4,"identifier":"a"}` != string(encoded) {
        t.Fatalf("unexpected encoding %s %v", encoded, encodeErr)
    }

    empty, emptyErr := EncodeMarked(struct{}{}, "_melody", 4)
    if nil != emptyErr || `{"_melody":4}` != string(empty) {
        t.Fatalf("expected an empty object to carry the marker alone, got %s %v", empty, emptyErr)
    }

    version, marked, markerErr := ReadMarker(encoded, "_melody")
    if nil != markerErr || false == marked || 4 != version {
        t.Fatalf("expected the marker read back, got %d %t %v", version, marked, markerErr)
    }
}

func TestReadMarker_AnAbsentMarkerIsUnmarkedAndAnUnreadableOneIsRefused(t *testing.T) {
    for _, testCase := range []struct {
        payload string
        version int
        marked  bool
        refused bool
    }{
        {payload: `{"a":1}`, marked: false},
        {payload: `{"_MELODY":4}`, marked: false},
        {payload: `{"_melody":3}`, version: 3, marked: true},
        {payload: `{"_melody":"4"}`, marked: true, refused: true},
        {payload: `{"_melody":4.0}`, marked: true, refused: true},
        {payload: `{"_melody":null}`, marked: true, refused: true},
        {payload: `{"_melody":4,"_melody":4}`, marked: true, refused: true},
        {payload: `{"_melody":3,"_melody":4}`, marked: true, refused: true},
        {payload: `{"a":{"_melody":4}}`, marked: false},
    } {
        version, marked, markerErr := ReadMarker([]byte(testCase.payload), "_melody")
        if testCase.marked != marked || testCase.refused != (nil != markerErr) || (false == testCase.refused && testCase.version != version) {
            t.Fatalf("%s: expected %d %t refused=%t, got %d %t %v", testCase.payload, testCase.version, testCase.marked, testCase.refused, version, marked, markerErr)
        }
    }

    for _, payload := range []string{`[]`, `"x"`, `null`, ``, `{`} {
        if _, _, markerErr := ReadMarker([]byte(payload), "_melody"); nil == markerErr {
            t.Fatalf("%q: expected a payload that is not an object refused", payload)
        }
    }
}

func TestDecode_ASliceElementPastItsLengthIsJudgedByTheValueItHolds(t *testing.T) {
    held := &exactInner{}
    slice := []any{held}[:0]
    if decodeErr := Decode([]byte(`[{"name":"kept","NAME":"smuggled"}]`), &slice); nil != decodeErr {
        t.Fatalf("unexpected decode error: %v", decodeErr)
    }

    if "kept" != held.Name {
        t.Fatalf("expected the element reused within the capacity decoded by its exact key, got %q", held.Name)
    }
}

type exactEmbedsATime struct {
    time.Time
    Name string `json:"name"`
}

func TestDecode_AnUnnamedStructEmbeddingASelfDecodingTypeIsReadFieldByField(t *testing.T) {
    type holder struct {
        Inline struct {
            time.Time
            Name string `json:"name"`
        } `json:"inline"`
    }

    var exact, plain holder
    payload := []byte(`{"inline":{"NAME":"smuggled"}}`)
    exactErr := Decode(payload, &exact)
    plainErr := json.Unmarshal(payload, &plain)
    if "" != exact.Inline.Name || (nil == exactErr) != (nil == plainErr) {
        t.Fatalf("expected a key in another case left out of an unnamed struct, got %+v %v against %v", exact, exactErr, plainErr)
    }

    var named, namedPlain exactEmbedsATime
    namedPayload := []byte(`"2026-12-03T10:00:00Z"`)
    namedErr := Decode(namedPayload, &named)
    namedPlainErr := json.Unmarshal(namedPayload, &namedPlain)
    if (nil == namedErr) != (nil == namedPlainErr) || false == named.Time.Equal(namedPlain.Time) {
        t.Fatalf("expected a named type decoding itself through its pointer handed its bytes, got %v %v against %v %v", named, namedErr, namedPlain, namedPlainErr)
    }
}

func TestDecode_AnUnnamedTargetWhosePointerDecodesItselfReceivesItsOriginalBytes(t *testing.T) {
    var target struct {
        selfDecoding
    }

    payload := `{"NAME":"kept as written"}`
    if decodeErr := Decode([]byte(payload), &target); nil != decodeErr || payload != target.received {
        t.Fatalf("expected the promoted decoder handed the original bytes, got %q %v", target.received, decodeErr)
    }
}

func TestDecode_AFieldUnderTheEmbedOptionIsReadAsTheEncodingJsonOfTheBuildReadsIt(t *testing.T) {
    type holder struct {
        Name  string `json:"name"`
        Inner struct {
            Member int `json:"member"`
        } `json:",embed"`
        Extra map[string]int `json:",embed"`
    }

    for _, payload := range []string{
        `{"name":"a","member":1,"other":2}`,
        `{"name":"a","Inner":{"member":1},"Extra":{"other":2}}`,
    } {
        var exact, plain holder
        exactErr := Decode([]byte(payload), &exact)
        plainErr := json.Unmarshal([]byte(payload), &plain)
        if (nil == exactErr) != (nil == plainErr) || false == reflect.DeepEqual(plain, exact) {
            t.Fatalf("%s: expected %+v %v as encoding/json answers, got %+v %v", payload, plain, plainErr, exact, exactErr)
        }
    }
}

func TestDecode_ATargetThatHoldsItselfIsRefusedAtAnyDepth(t *testing.T) {
    type holder struct {
        Inner any `json:"inner"`
    }

    var cycle any
    cycle = &cycle

    decodeErr := Decode([]byte(`{"inner":{"a":1}}`), &holder{Inner: &cycle})
    if nil == decodeErr || false == strings.Contains(decodeErr.Error(), "must not hold itself") {
        t.Fatalf("expected a target that holds itself refused, got %v", decodeErr)
    }

    held := "before"
    var target any = &held
    if keptErr := Decode([]byte(`"after"`), &target); nil != keptErr || "after" != held {
        t.Fatalf("expected a pointer an interface holds decoded into, got %q %v", held, keptErr)
    }
}

func TestDecode_ASelfReferentialInterfaceEnds(t *testing.T) {
    var cycle any
    cycle = &cycle

    done := make(chan error, 1)
    go func() {
        done <- Decode([]byte(`{"a":1}`), &cycle)
    }()

    select {
    case <-done:
    case <-time.After(5 * time.Second):
        t.Fatalf("expected the decoding of a self-referential interface to end")
    }
}

type exactLeaf struct {
    X int `json:"x"`
}

type exactMiddle struct {
    exactLeaf
}

type exactLeft struct {
    exactMiddle
}

type exactRight struct {
    exactMiddle
}

func TestDecode_AStructEmbeddedTwiceAtOneDepthKeepsTheFieldsEncodingJsonKeeps(t *testing.T) {
    type twice struct {
        exactLeft
        exactRight
    }

    var exact, plain twice
    payload := []byte(`{"x":7}`)
    _ = Decode(payload, &exact)
    _ = json.Unmarshal(payload, &plain)
    if plain != exact {
        t.Fatalf("expected encoding/json's field set, got %+v against %+v", exact, plain)
    }
}

type exactShared struct {
    Y int `json:"y"`
}

type exactFirstHolder struct {
    exactShared
}

type exactSecondHolder struct {
    exactShared
}

func TestDecode_AFieldOfAStructEmbeddedTwiceAtOneDepthCancelsAsInEncodingJson(t *testing.T) {
    type twice struct {
        exactFirstHolder
        exactSecondHolder
    }

    var exact, plain twice
    payload := []byte(`{"y":7}`)
    _ = Decode(payload, &exact)
    _ = json.Unmarshal(payload, &plain)
    if plain != exact || 0 != exact.exactFirstHolder.Y {
        t.Fatalf("expected the ambiguous field left out as encoding/json leaves it, got %+v against %+v", exact, plain)
    }
}

type ExactPromotedDecoder struct {
    Name     string `json:"name"`
    received string
}

func (instance *ExactPromotedDecoder) UnmarshalJSON(payload []byte) error {
    instance.received = string(payload)

    return nil
}

func TestDecode_AnUnnamedFieldThatPromotesADecoderIsDecodedAsJsonUnmarshalDecodesIt(t *testing.T) {
    type holder struct {
        Field struct {
            ExactPromotedDecoder
        } `json:"field"`
    }

    for _, member := range []string{`{"name":"exact"}`, `{"NAME":"other case"}`} {
        var exact, plain holder
        payload := []byte(`{"field":` + member + `}`)
        exactErr := Decode(payload, &exact)
        plainErr := json.Unmarshal(payload, &plain)
        if nil != exactErr || nil != plainErr {
            t.Fatalf("%s: unexpected errors %v and %v", member, exactErr, plainErr)
        }

        if plain.Field.received != exact.Field.received {
            t.Fatalf("%s: expected the promoted decoder handed %q, as json.Unmarshal hands it, got %q", member, plain.Field.received, exact.Field.received)
        }

        if "other case" == exact.Field.Name {
            t.Fatalf("%s: expected the key in another case ignored", member)
        }
    }
}

func TestDecode_AnUnnamedFieldThatPromotesADecoderThroughAPointerIsDecodedFieldByField(t *testing.T) {
    if true == unnamedStructDecodesItself() {
        t.Skip("this encoding/json hands the field to the promoted decoder, whose pointer is nil")
    }

    type holder struct {
        Field struct {
            *ExactPromotedDecoder
        } `json:"field"`
    }

    var exact holder
    var plain holder
    payload := []byte(`{"field":{"name":"exact"}}`)
    if decodeErr := Decode(payload, &exact); nil != decodeErr {
        t.Fatalf("unexpected decode error: %v", decodeErr)
    }

    if unmarshalErr := json.Unmarshal(payload, &plain); nil != unmarshalErr {
        t.Fatalf("unexpected unmarshal error: %v", unmarshalErr)
    }

    if nil == exact.Field.ExactPromotedDecoder || "exact" != exact.Field.Name || "" != exact.Field.received || plain.Field.Name != exact.Field.Name {
        t.Fatalf("expected the field decoded by its promoted fields as json.Unmarshal decodes it, got %+v against %+v", exact.Field.ExactPromotedDecoder, plain.Field.ExactPromotedDecoder)
    }

    var otherCase holder
    if decodeErr := Decode([]byte(`{"field":{"NAME":"other case"}}`), &otherCase); nil != decodeErr {
        t.Fatalf("unexpected decode error: %v", decodeErr)
    }

    if nil != otherCase.Field.ExactPromotedDecoder && ("" != otherCase.Field.Name || "" != otherCase.Field.received) {
        t.Fatalf("expected the key in another case ignored, got %+v", otherCase.Field.ExactPromotedDecoder)
    }
}
