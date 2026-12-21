package version

/* buildVersion is the release default, bumped per release; -ldflags overrides it at build time */
var buildVersion = "v1.19.6"

func BuildVersion() string {
    return buildVersion
}
