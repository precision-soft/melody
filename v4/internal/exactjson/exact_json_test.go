package exactjson

import (
    "encoding/json"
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
    UserIdentifier string                     `json:"userIdentifier"`
    Shared         string                     `json:"shared"`
    Untagged       string
    Skipped        string                     `json:"-"`
    Dash           string                     `json:"-,"`
    Actors         []exactActor               `json:"actors"`
    ByName         map[string]exactActor      `json:"byName"`
    IssuedAt       time.Time                  `json:"issuedAt"`
    Raw            json.RawMessage            `json:"raw"`
    Free           any                        `json:"free"`
    hidden         string
}

func TestDecode_AKeySpelledWithAnotherCaseIsIgnoredWhereJsonUnmarshalWouldMatchIt(t *testing.T) {
    payload := []byte(`{"UserIdentifier":"intruder","userIdentifier":"user-1"}`)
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
        "byName":{"Mixed Key":{"identifier":"b","Roles":["ROLE_X"],"roles":["ROLE_USER"]}},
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

    if `{"Kept":true}` != strings.Join(strings.Fields(string(claims.Raw)), "") {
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

func TestDecode_APayloadNestedPastTheMaximumIsRefused(t *testing.T) {
    var nested []any
    within := strings.Repeat("[", MaximumDepth-1) + strings.Repeat("]", MaximumDepth-1)
    if decodeErr := Decode([]byte(within), &nested); nil != decodeErr {
        t.Fatalf("expected an interface element left to encoding/json at any depth, got %v", decodeErr)
    }

    type node struct {
        Next *node `json:"next"`
    }
    deep := strings.Repeat(`{"next":`, MaximumDepth+1) + `null` + strings.Repeat(`}`, MaximumDepth+1)
    var root node
    if decodeErr := Decode([]byte(deep), &root); nil == decodeErr || false == strings.Contains(decodeErr.Error(), "nests deeper") {
        t.Fatalf("expected a struct chain nested past the maximum refused, got %v", decodeErr)
    }

    shallow := strings.Repeat(`{"next":`, MaximumDepth-1) + `null` + strings.Repeat(`}`, MaximumDepth-1)
    if decodeErr := Decode([]byte(shallow), &root); nil != decodeErr {
        t.Fatalf("expected a chain within the maximum decoded, got %v", decodeErr)
    }
}

func TestEncodeMarked_TheMarkerComesFirstAndTheValueKeepsItsKeys(t *testing.T) {
    encoded, encodeErr := EncodeMarked(exactActor{Identifier: "a"}, "_melody", 4)
    if nil != encodeErr {
        t.Fatalf("unexpected encode error: %v", encodeErr)
    }
    if `{"_melody":4,"identifier":"a"}` != string(encoded) {
        t.Fatalf("unexpected encoding %s", encoded)
    }

    empty, emptyErr := EncodeMarked(struct{}{}, "_melody", 4)
    if nil != emptyErr || `{"_melody":4}` != string(empty) {
        t.Fatalf("expected an empty object to carry the marker alone, got %s %v", empty, emptyErr)
    }

    object, splitErr := SplitObject(encoded)
    if nil != splitErr {
        t.Fatalf("unexpected split error: %v", splitErr)
    }
    version, marked, markerErr := ReadMarker(object, "_melody")
    if nil != markerErr || false == marked || 4 != version {
        t.Fatalf("expected the marker read back, got %d %t %v", version, marked, markerErr)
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

func TestReadMarker_AnAbsentMarkerIsUnmarkedAndANonIntegerIsRefused(t *testing.T) {
    for _, testCase := range []struct {
        payload  string
        version  int
        marked   bool
        refused  bool
    }{
        {payload: `{"a":1}`, marked: false},
        {payload: `{"_MELODY":4}`, marked: false},
        {payload: `{"_melody":3}`, version: 3, marked: true},
        {payload: `{"_melody":"4"}`, marked: true, refused: true},
        {payload: `{"_melody":4.0}`, marked: true, refused: true},
        {payload: `{"_melody":null}`, marked: true, refused: true},
    } {
        object, splitErr := SplitObject([]byte(testCase.payload))
        if nil != splitErr {
            t.Fatalf("unexpected split error: %v", splitErr)
        }

        version, marked, markerErr := ReadMarker(object, "_melody")
        if testCase.marked != marked || testCase.refused != (nil != markerErr) || testCase.version != version {
            t.Fatalf("%s: expected %d %t refused=%t, got %d %t %v", testCase.payload, testCase.version, testCase.marked, testCase.refused, version, marked, markerErr)
        }
    }
}

func TestSplitObject_APayloadThatIsNotAnObjectIsRefused(t *testing.T) {
    for _, payload := range []string{`[]`, `"x"`, `null`, ``, `{`} {
        if _, splitErr := SplitObject([]byte(payload)); nil == splitErr {
            t.Fatalf("expected %q refused", payload)
        }
    }
}

func TestDecodeObject_DecodesTheSplitKeysUnderTheExactRule(t *testing.T) {
    object, _ := SplitObject([]byte(`{"identifier":"a","Identifier":"b"}`))

    var actor exactActor
    if decodeErr := DecodeObject(object, &actor); nil != decodeErr || "a" != actor.Identifier {
        t.Fatalf("expected the exact key decoded, got %+v %v", actor, decodeErr)
    }

    if decodeErr := DecodeObject(object, actor); nil == decodeErr {
        t.Fatalf("expected a non-pointer target refused")
    }
}
