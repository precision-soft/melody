package openapi

import (
    "encoding/json"
    "os"
    "reflect"
    "testing"
    "time"

    httpcontract "github.com/precision-soft/melody/v4/http/contract"
)

const undividedDocumentGoldenPath = "testdata/undivided-document.json"

type goldenBase struct {
    Identifier int       `json:"identifier,string" validate:"greaterThan=0"`
    CreatedAt  time.Time `json:"createdAt"`
}

type goldenNode struct {
    goldenBase
    Name     string                `json:"name,string" validate:"notBlank,min=2,max=40"`
    Children []goldenNode          `json:"children" validate:"notEmpty"`
    Parent   *goldenNode           `json:"parent"`
    ByName   map[string]goldenNode `json:"byName"`
}

type goldenTree []goldenTree

type goldenScalars struct {
    Active  bool            `json:"active,string"`
    Level   *int            `json:"level,string" validate:"notBlank"`
    Ratio   float64         `json:"ratio,string"`
    Slots   uint            `json:"slots,string" validate:"max=5"`
    Text    textCodecLevel  `json:"text"`
    Codec   jsonCodecLevel  `json:"codec"`
    Doubled **int           `json:"doubled,string"`
    Raw     json.RawMessage `json:"raw,string"`
    Inline  struct {
        Count int `json:"count,string"`
    } `json:"inline"`
}

type goldenPage[T any] struct {
    Items []T `json:"items"`
    Total int `json:"total,string"`
}

func undividedOrderTypes() (reflect.Type, reflect.Type) {
    type order struct {
        Number int `json:"number,string"`
    }

    first := reflect.TypeFor[order]()

    {
        type order struct {
            Reference string `json:"reference" validate:"notBlank"`
        }

        return first, reflect.TypeFor[order]()
    }
}

func undividedDocument(t *testing.T) *Document {
    t.Helper()

    firstOrder, secondOrder := undividedOrderTypes()

    registry := NewRegistry().
        Describe("order.create", Descriptor{RequestType: secondOrder, Responses: []ResponseDescription{{Status: 201, Type: firstOrder}, Response[goldenNode](200)}}).
        Describe("order.update", Descriptor{RequestType: reflect.PointerTo(firstOrder), Responses: []ResponseDescription{{Status: 200, Type: secondOrder}, Response[goldenTree](409)}}).
        Describe("node.save", Descriptor{RequestType: TypeOf[goldenNode](), Responses: []ResponseDescription{Response[goldenPage[goldenNode]](200), Response[[]goldenScalars](206)}}).
        Describe("scalars.save", Descriptor{RequestType: TypeOf[goldenPage[goldenScalars]](), Responses: []ResponseDescription{Response[map[string]goldenTree](200)}})

    routes := []httpcontract.RouteDefinition{
        fakeRoute{name: "order.create", pattern: "/orders", methods: []string{"POST"}},
        fakeRoute{name: "order.update", pattern: "/orders/:id", methods: []string{"PUT", "PATCH"}},
        fakeRoute{name: "node.save", pattern: "/nodes/:id?", methods: []string{"POST"}},
        fakeRoute{name: "scalars.save", pattern: "/scalars"},
        fakeRoute{name: "undescribed", pattern: "/undescribed", methods: []string{"POST"}, requestType: TypeOf[createProductRequest]()},
    }

    return mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, registry)
}

func TestGenerate_ADocumentOfNoDividedTypeIsWrittenAsBefore(t *testing.T) {
    encoded, encodeErr := json.MarshalIndent(undividedDocument(t), "", "    ")
    if nil != encodeErr {
        t.Fatalf("encode: %v", encodeErr)
    }

    golden, readErr := os.ReadFile(undividedDocumentGoldenPath)
    if nil != readErr {
        t.Fatalf("read the golden document: %v", readErr)
    }

    if string(golden) != string(encoded)+"\n" {
        t.Fatalf("expected the document of the golden file, got %s", encoded)
    }
}
