package audit

/* bunTag is a bun struct tag read as bun's own tag parser reads it: a leading token names the column, every key:value or later token is an option, a quoted name or value is read whole with its escapes undone */
type bunTag struct {
    name    string
    options map[string][]string
}

func (instance bunTag) hasOption(name string) bool {
    _, has := instance.options[name]

    return has
}

/* option answers the last value an option was given, as bun reads a repeated option */
func (instance bunTag) option(name string) (string, bool) {
    values, has := instance.options[name]
    if false == has {
        return "", false
    }

    return values[len(values)-1], true
}
