package version

/* buildVersion is the release default, bumped per release; -ldflags overrides it at build time */
var buildVersion = "v3.14.9"

func BuildVersion() string {
    return buildVersion
}
