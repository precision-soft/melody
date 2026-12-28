package audit

import (
    "reflect"
    "strconv"
    "strings"
)

type bunRowField struct {
    index  []int
    column string
    tagged bool
}

func embeddedRowFieldPaths(structType reflect.Type) map[string]struct{} {
    paths := map[string]struct{}{}

    for _, field := range bunRowFields(structType, map[reflect.Type]struct{}{}) {
        if 1 < len(field.index) {
            paths[indexPathKey(field.index)] = struct{}{}
        }
    }

    return paths
}

func bunRowFields(structType reflect.Type, visiting map[reflect.Type]struct{}) []bunRowField {
    if _, inside := visiting[structType]; true == inside {
        return nil
    }
    visiting[structType] = struct{}{}
    defer delete(visiting, structType)

    levelColumns := map[string]struct{}{}
    var own []bunRowField
    var embedded []bunRowField

    for index := 0; index < structType.NumField(); index++ {
        field := structType.Field(index)
        tag := field.Tag.Get("bun")

        if "-" == tag {
            levelColumns[field.Name] = struct{}{}

            continue
        }

        if false == field.IsExported() && false == field.Anonymous {
            continue
        }

        parsedTag := parseBunTag(tag)

        prefix, hasPrefix := parsedTag.option("embed")
        if true == field.Anonymous {
            prefix = ""
        }

        if true == field.Anonymous || true == hasPrefix {
            embeddedType := dereferencePointerType(field.Type)
            if reflect.Struct != embeddedType.Kind() {
                continue
            }

            for _, subfield := range bunRowFields(embeddedType, visiting) {
                embedded = append(embedded, bunRowField{
                    index:  append([]int{index}, subfield.index...),
                    column: prefix + subfield.column,
                    tagged: subfield.tagged,
                })
            }

            continue
        }

        column, _ := bunColumnOf(field)

        levelColumns[column] = struct{}{}
        own = append(own, bunRowField{index: []int{index}, column: column, tagged: "" != parsedTag.name || 0 < len(parsedTag.options)})
    }

    holders := map[string]int{}
    taggedHolders := map[string]int{}
    for column := range levelColumns {
        holders[column]++
        taggedHolders[column]++
    }
    for _, field := range embedded {
        holders[field.column]++
        if true == field.tagged {
            taggedHolders[field.column]++
        }
    }

    for _, field := range embedded {
        if 1 < holders[field.column] && false == (true == field.tagged && 1 == taggedHolders[field.column]) {
            continue
        }

        own = append(own, field)
    }

    return own
}

func appendIndex(path []int, index int) []int {
    extended := make([]int, len(path), len(path)+1)
    copy(extended, path)

    return append(extended, index)
}

func indexPathKey(index []int) string {
    parts := make([]string, len(index))
    for position, value := range index {
        parts[position] = strconv.Itoa(value)
    }

    return strings.Join(parts, ".")
}
