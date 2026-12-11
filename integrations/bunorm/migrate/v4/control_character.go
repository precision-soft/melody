package migrate

import (
    "fmt"
    "strings"
    "unicode/utf8"
)

/* escapeControlCharacters escapes control, line separator, bidirectional and zero-width runes, so server text cannot repaint a terminal. */
func escapeControlCharacters(value string, keepNewline bool) string {
    if false == containsControlCharacter(value, keepNewline) {
        return value
    }

    var builder strings.Builder
    builder.Grow(len(value) + 8)

    for index := 0; index < len(value); {
        currentRune, width := utf8.DecodeRuneInString(value[index:])

        if true == isInvalidByte(currentRune, width) {
            builder.WriteString(invalidByteSpelling(value[index]))
            index++

            continue
        }

        index += width

        if false == isEscapedControlRune(currentRune, keepNewline) {
            builder.WriteRune(currentRune)

            continue
        }

        builder.WriteString(controlRuneSpelling(currentRune))
    }

    return builder.String()
}

func containsControlCharacter(value string, keepNewline bool) bool {
    for index := 0; index < len(value); {
        currentRune, width := utf8.DecodeRuneInString(value[index:])

        if true == isInvalidByte(currentRune, width) || true == isEscapedControlRune(currentRune, keepNewline) {
            return true
        }

        index += width
    }

    return false
}

/* isInvalidByte reads the decoder's answer for a byte that starts no valid sequence: the replacement rune over a width of one. A genuine U+FFFD in the text decodes from its three bytes and is ordinary text. */
func isInvalidByte(currentRune rune, width int) bool {
    return utf8.RuneError == currentRune && 1 == width
}

func invalidByteSpelling(invalidByte byte) string {
    return fmt.Sprintf(`\x%02x`, invalidByte)
}

const lineSeparatorRune rune = 0x2028

const paragraphSeparatorRune rune = 0x2029

func isEscapedControlRune(currentRune rune, keepNewline bool) bool {
    if '\n' == currentRune {
        return false == keepNewline
    }

    if 0x20 > currentRune || 0x7f == currentRune {
        return true
    }

    /* a terminal acts on a C1 rune as on the ESC sequence it abbreviates, and U+0085 ends a record */
    if 0x80 <= currentRune && 0x9f >= currentRune {
        return true
    }

    /* the only runes outside the control blocks a Unicode line splitter reads as a record boundary */
    if lineSeparatorRune == currentRune || paragraphSeparatorRune == currentRune {
        return true
    }

    /* invisible runes that reorder or hide what a reader sees: the zero-width space, joiners and marks, the bidirectional embeddings and overrides, and the isolates */
    return (0x200b <= currentRune && 0x200f >= currentRune) || (0x202a <= currentRune && 0x202e >= currentRune) || (0x2066 <= currentRune && 0x2069 >= currentRune)
}

func controlRuneSpelling(currentRune rune) string {
    switch currentRune {
    case '\n':
        return `\n`
    case '\r':
        return `\r`
    case '\t':
        return `\t`
    }

    /* the \xNN spelling holds one byte, so a rune above it takes the four-digit \uNNNN form instead: \x2028 would read as \x20 followed by the digits 28, which is a space and not a separator. */
    if 0xff < currentRune {
        return fmt.Sprintf(`\u%04x`, currentRune)
    }

    return fmt.Sprintf(`\x%02x`, currentRune)
}
