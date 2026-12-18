package security

/* ValidDeviceIdentifier holds a device identifier to the grammar every access-token door and the console share. */
func ValidDeviceIdentifier(value string, maximumBytes int) bool {
    if "" == value || maximumBytes < len(value) {
        return false
    }

    for index := 0; index < len(value); index++ {
        character := value[index]

        if ('a' <= character && 'z' >= character) || ('A' <= character && 'Z' >= character) || ('0' <= character && '9' >= character) {
            continue
        }

        if '.' == character || '_' == character || '-' == character {
            continue
        }

        return false
    }

    return true
}
