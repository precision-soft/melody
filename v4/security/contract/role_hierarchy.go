package contract

/* RoleHierarchy expands a list of roles with the roles they inherit. */
type RoleHierarchy interface {
    ExpandRoles(roles []string) []string
}

/* RoleHierarchyBinding is one firewall's effective hierarchy, nil when the firewall has none. */
type RoleHierarchyBinding struct {
    FirewallName string
    Hierarchy    RoleHierarchy
}

/* RoleHierarchyBinder is the optional capability of a token source that decides on roles while it resolves a token. Compile first hands VerifyRoleHierarchies every firewall holding the source, in declaration order, and only once every source admitted its own calls BindRoleHierarchy once per firewall; a source that cannot serve the hierarchies it is handed answers the error from VerifyRoleHierarchies, binding nothing, so the refused compile leaves every source unbound. A decorator around such a source forwards both calls. */
type RoleHierarchyBinder interface {
    VerifyRoleHierarchies(bindings []RoleHierarchyBinding) error
    BindRoleHierarchy(firewallName string, hierarchy RoleHierarchy) error
}
