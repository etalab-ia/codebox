package codebox

import "sort"

// agentGitName and agentGitEmail are the fixed identity for every guest
// commit: the agent commits under its own identity, never the host's saved
// one (#614). The email stays on the noreply domain already in use.
const (
	agentGitName  = "codebox (AI agent)"
	agentGitEmail = "codebox@noreply.etalab.gouv.fr"
)

// guestGitIdentity returns the git identity for guest commits: the agent's
// fixed identity. Nothing reads the host user settings (P11) for guest
// commits any more.
func guestGitIdentity() (name, email string) {
	return agentGitName, agentGitEmail
}

// providerKeyAssignments renders the resolved provider keys as env
// assignments, sorted for a stable environment.
func providerKeyAssignments(keys map[string]string) []string {
	names := make([]string, 0, len(keys))
	for name := range keys {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]string, 0, len(names))
	for _, name := range names {
		out = append(out, name+"="+keys[name])
	}
	return out
}
