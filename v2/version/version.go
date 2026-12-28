package version

/* buildVersion is the release default, bumped per release; -ldflags overrides it at build time */
var buildVersion = "v2.13.7"

func BuildVersion() string {
    return buildVersion
}
