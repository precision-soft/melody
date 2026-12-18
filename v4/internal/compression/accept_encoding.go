package compression

import (
    "strings"

    "github.com/precision-soft/melody/v4/internal"
)

/* AcceptedCodingQuality answers the weight an Accept-Encoding value gives a content coding: its own entry's q, the higher one when the coding is listed twice, then the q of "*", then 0. A header the member cap cut answers 0, since a member past the cap may carry the refusal coding;q=0, and an entry whose q is outside the qvalue grammar is dropped. It is the one Accept-Encoding reader of the compression middleware and the static file server. */
func AcceptedCodingQuality(acceptEncoding string, coding string) float64 {
    if "" == acceptEncoding {
        return 0
    }

    coding = strings.ToLower(coding)
    codingQuality := -1.0
    starQuality := -1.0

    entries, cut := internal.SplitOutsideQuotes(acceptEncoding, ',')
    if true == cut {
        return 0
    }

    for _, rawEntry := range entries {
        entry := strings.TrimSpace(rawEntry)
        if "" == entry {
            continue
        }

        parts, partsCut := internal.SplitOutsideQuotes(entry, ';')
        if true == partsCut {
            return 0
        }

        codingName := strings.ToLower(strings.TrimSpace(parts[0]))
        if "" == codingName {
            continue
        }

        quality, valid := entryQuality(parts[1:])
        if false == valid {
            continue
        }

        if coding == codingName && quality > codingQuality {
            codingQuality = quality
        } else if "*" == codingName && quality > starQuality {
            starQuality = quality
        }
    }

    if 0 <= codingQuality {
        return codingQuality
    }

    if 0 <= starQuality {
        return starQuality
    }

    return 0
}

/* AcceptsCoding reports a coding the client weighs above 0. */
func AcceptsCoding(acceptEncoding string, coding string) bool {
    return 0 < AcceptedCodingQuality(acceptEncoding, coding)
}

/* entryQuality reads the q parameter, its name without case, so a refusal spelled "Q=0" weighs as "q=0" */
func entryQuality(parameters []string) (float64, bool) {
    quality := 1.0

    for _, rawParameter := range parameters {
        parameter := strings.ToLower(strings.TrimSpace(rawParameter))
        if false == strings.HasPrefix(parameter, "q=") {
            continue
        }

        parsedQuality, valid := internal.ParseQualityValue(strings.TrimSpace(parameter[2:]))
        if false == valid {
            return 0, false
        }

        quality = parsedQuality
    }

    return quality, true
}
