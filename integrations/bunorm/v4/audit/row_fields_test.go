package audit

import (
    "reflect"
    "strconv"
    "strings"
    "testing"

    "github.com/uptrace/bun"
)

func TestChangeSet_LeavesOutAnEmbeddedFieldAColumnNearerTheRootShadows(t *testing.T) {
    for _, row := range []struct {
        label  string
        before any
        after  any
    }{
        {
            label:  "one level down",
            before: shadowingRow{Id: 1, Name: "top"},
            after:  shadowingRow{Id: 1, Name: "top", shadowedAuditFields: shadowedAuditFields{Name: "inner", Note: "kept"}},
        },
        {
            label:  "two levels down",
            before: deeplyShadowingRow{Id: 1, Name: "top"},
            after:  deeplyShadowingRow{Id: 1, Name: "top", deeplyShadowedAuditFields: deeplyShadowedAuditFields{shadowedAuditFields{Name: "inner", Note: "kept"}}},
        },
    } {
        changes := ChangeSet(row.before, row.after)

        if _, found := findChange(changes, "name"); true == found {
            t.Fatalf("%s: expected the shadowed embedded field left out, got %+v", row.label, changes)
        }

        if noteChange, found := findChange(changes, "note"); false == found || "kept" != noteChange.New {
            t.Fatalf("%s: expected the embedded field no column shadows kept, got %+v", row.label, changes)
        }
    }

    topChanges := ChangeSet(shadowingRow{Id: 1, Name: "old"}, shadowingRow{Id: 1, Name: "new"})
    if topChange, found := findChange(topChanges, "name"); false == found || "new" != topChange.New {
        t.Fatalf("expected the shadowing column itself recorded, got %+v", topChanges)
    }
}

func TestChangeSet_RecordsAnEmbeddedFieldBunKeepsAndLeavesOutOneItDrops(t *testing.T) {
    optionFirstChanges := ChangeSet(
        optionFirstRow{Id: 1, Data: map[string]any{"a": 1}},
        optionFirstRow{Id: 1, Data: map[string]any{"a": 1}, optionFirstMeta: optionFirstMeta{Meta: map[string]any{"b": 2}}},
    )
    if 1 != len(optionFirstChanges) {
        t.Fatalf("expected the embedded column bun writes under its own name recorded, got %+v", optionFirstChanges)
    }

    emailChanges := ChangeSet(untaggedEmailRow{Id: 1}, untaggedEmailRow{Id: 1, taggedEmail: taggedEmail{Mail: "inner@example.com", PhoneNumber: "0700"}})
    if 0 != len(emailChanges) {
        t.Fatalf("expected the embedded field an untagged root column shadows left out, got %+v", emailChanges)
    }

    siblingChanges := ChangeSet(
        siblingTaggedRow{Id: 1, taggedNote: &taggedNote{}},
        siblingTaggedRow{Id: 1, untaggedNote: untaggedNote{Note: "untagged"}, taggedNote: &taggedNote{Note: "tagged"}},
    )
    if 1 != len(siblingChanges) || "tagged" != siblingChanges[0].New {
        t.Fatalf("expected only the tagged sibling recorded, got %+v", siblingChanges)
    }
}

func TestChangeSet_RecordsAnEmbedPrefixedStructInsideAnAnonymousEmbed(t *testing.T) {
    changes := ChangeSet(
        nestedPrefixedRow{Id: 1, nestedPrefixedAddress: nestedPrefixedAddress{Address: prefixedAddress{City: "old"}}},
        nestedPrefixedRow{Id: 1, nestedPrefixedAddress: nestedPrefixedAddress{Address: prefixedAddress{City: "new"}}},
    )

    if _, found := findChange(changes, "Address"); false == found {
        t.Fatalf("expected the prefixed struct inside an anonymous embed recorded, got %+v", changes)
    }
}

func TestEmbeddedRowFieldPaths_KeepTheEmbeddedFieldsBunKeeps(t *testing.T) {
    database := newTestDatabase()

    for _, model := range []any{
        optionFirstRow{},
        untaggedEmailRow{},
        siblingUntaggedRow{},
        siblingTaggedRow{},
        scanOnlyRootRow{},
        prefixedRow{},
        anonymousPrefixedRow{},
        shadowingRow{},
        deeplyShadowingRow{},
    } {
        modelType := reflect.TypeOf(model)

        expected := map[string]struct{}{}
        for _, field := range database.Table(modelType).FieldMap {
            if 1 < len(field.Index) && true == modelType.Field(field.Index[0]).Anonymous {
                expected[indexPathKey(field.Index)] = struct{}{}
            }
        }

        actual := map[string]struct{}{}
        for path := range embeddedRowFieldPaths(modelType) {
            first, _, _ := strings.Cut(path, ".")
            index, _ := strconv.Atoi(first)
            if true == modelType.Field(index).Anonymous {
                actual[path] = struct{}{}
            }
        }

        if false == reflect.DeepEqual(expected, actual) {
            t.Fatalf("%s: expected the embedded fields bun keeps %v, got %v", modelType.Name(), expected, actual)
        }
    }
}

type shadowingRow struct {
    bun.BaseModel `bun:"table:shadowing_rows"`
    shadowedAuditFields
    Id   int64  `bun:"id,pk"`
    Name string `bun:"name"`
}

type shadowedAuditFields struct {
    Name string `bun:"name"`
    Note string `bun:"note"`
}

type deeplyShadowingRow struct {
    bun.BaseModel `bun:"table:deeply_shadowing_rows"`
    deeplyShadowedAuditFields
    Id   int64  `bun:"id,pk"`
    Name string `bun:"name"`
}

type deeplyShadowedAuditFields struct {
    shadowedAuditFields
}

type optionFirstRow struct {
    bun.BaseModel `bun:"table:option_first_rows"`
    optionFirstMeta
    Id   int64          `bun:"id,pk"`
    Data map[string]any `bun:"type:jsonb"`
}

type optionFirstMeta struct {
    Meta map[string]any `bun:"type:jsonb"`
}

type untaggedEmailRow struct {
    bun.BaseModel `bun:"table:untagged_email_rows"`
    taggedEmail
    Id        int64 `bun:"id,pk"`
    Email     string
    UpdatedBy string
    Phone     string `bun:",column:phone_number"`
}

type taggedEmail struct {
    Mail        string `bun:"email"`
    UpdatedBy   string `bun:"updated_by"`
    PhoneNumber string
}

type siblingTaggedRow struct {
    bun.BaseModel `bun:"table:sibling_tagged_rows"`
    untaggedNote
    *taggedNote
    Id int64 `bun:"id,pk"`
}

type untaggedNote struct {
    Note string
}

type taggedNote struct {
    Note string `bun:"note"`
}

type nestedPrefixedRow struct {
    bun.BaseModel `bun:"table:nested_prefixed_rows"`
    nestedPrefixedAddress
    Id int64 `bun:"id,pk"`
}

type nestedPrefixedAddress struct {
    Address prefixedAddress `bun:"embed:address_"`
}

type prefixedAddress struct {
    City string `bun:"city"`
}

type siblingUntaggedRow struct {
    bun.BaseModel `bun:"table:sibling_untagged_rows"`
    untaggedNote
    otherUntaggedNote
    Id int64 `bun:"id,pk"`
}

type otherUntaggedNote struct {
    Note string
}

type scanOnlyRootRow struct {
    bun.BaseModel `bun:"table:scan_only_root_rows"`
    scanOnlyTotal
    Id     int64  `bun:"id,pk"`
    Total  int    `bun:"total,scanonly"`
    Hidden string `bun:"-"`
}

type scanOnlyTotal struct {
    Total  int    `bun:"total"`
    Hidden string `bun:"Hidden"`
}

type prefixedRow struct {
    bun.BaseModel `bun:"table:prefixed_rows"`
    prefixedCity
    Id      int64           `bun:"id,pk"`
    Address prefixedAddress `bun:"embed:address_"`
}

type prefixedCity struct {
    AddressCity string `bun:"address_city"`
}

type anonymousPrefixedRow struct {
    bun.BaseModel   `bun:"table:anonymous_prefixed_rows"`
    prefixedAddress `bun:"embed:address_"`
    Id              int64  `bun:"id,pk"`
    City            string `bun:"city"`
}

type finiteChainRoot struct {
    *finiteChainMiddle
    Name string `bun:"name"`
}

type finiteChainMiddle struct {
    *finiteChainLeaf
    Middle string `bun:"middle"`
}

type finiteChainLeaf struct {
    Leaf string `bun:"leaf"`
}
