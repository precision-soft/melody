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

/* RoleHierarchyBinder is the optional capability of a token source that decides on roles; see .documentation/package/SECURITY.md. */
type RoleHierarchyBinder interface {
    VerifyRoleHierarchies(bindings []RoleHierarchyBinding) error
    BindRoleHierarchy(firewallName string, hierarchy RoleHierarchy) error
}
