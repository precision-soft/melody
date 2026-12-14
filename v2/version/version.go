package version

/* buildVersion is the release default, bumped per release; -ldflags overrides it at build time */
var buildVersion = "v2.13.5"

func BuildVersion() string {
    return buildVersion
}
