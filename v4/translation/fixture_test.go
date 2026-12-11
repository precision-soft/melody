package translation

type unvalidatedCatalog struct {
    locale  string
    message string
}

func (instance unvalidatedCatalog) Locale() string {
    return instance.locale
}

func (instance unvalidatedCatalog) Get(messageId string, domain string) (string, bool) {
    return instance.message, true
}
