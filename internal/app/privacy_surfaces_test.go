package app_test

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/vektah/gqlparser/v2/ast"

	"github.com/askuksov/yalkos/internal/graphql/linear"
	"github.com/askuksov/yalkos/internal/graphql/native"
	"github.com/askuksov/yalkos/internal/mcpserver"
)

// The coverage guard: every way into the data of a project — GraphQL root
// fields and fields that lead to project data, MCP tools and HTTP routes —
// is either probed by TestPrivacyMatrix or listed here as not scoped to a
// project, with the reason. A new one that is neither fails the guard.

// gqlAPI is one GraphQL schema with the types whose values belong to a
// project.
type gqlAPI struct {
	name   string
	schema *ast.Schema
	// scoped are the types whose values belong to one project.
	scoped map[string]bool
	// probed are the fields (Type.field) whose values TestPrivacyMatrix
	// reads as an outsider, a member and an admin. Fields leading to project
	// data are selected in the matrix's sweeps only when they are listed.
	probed map[string]bool
	// notScoped are the fields that lead to no project data, with the reason.
	notScoped map[string]string
	// typesNotScoped are the object, interface and union types that are
	// neither scoped nor wrappers, with the reason: a new type must be put
	// in scoped or here.
	typesNotScoped map[string]string
	// skip are fields the sweeps leave out: they answer only admins or need
	// arguments; a probe of their own reads them where they lead to projects.
	skip map[string]bool
}

func nativeAPI() gqlAPI {
	return gqlAPI{
		name:   "native",
		schema: native.NewExecutableSchema(native.Config{Resolvers: &native.Resolver{}}).Schema(),
		scoped: set("Project", "State", "Issue", "Comment", "Attachment", "Milestone", "HistoryEntry", "HistoryName",
			"FieldChange", "TimelineItem", "GitItem", "InboxItem", "Notification", "AccessImpact", "MoveImpact", "Progress",
			// A delivery names the issue, comment or milestone it was about.
			"WebhookDelivery"),
		probed:         nativeProbed,
		notScoped:      nativeNotScoped,
		typesNotScoped: nativeTypesNotScoped,
		skip:           set("Project.accessImpact"),
	}
}

func linearAPI() gqlAPI {
	return gqlAPI{
		name:   "linear",
		schema: linear.NewExecutableSchema(linear.Config{Resolvers: &linear.Resolver{}}).Schema(),
		scoped: set("Team", "TeamMembership", "WorkflowState", "Issue", "IssueSearchResult", "IssueRelation", "Comment",
			"Attachment", "Project",
			// A failed delivery holds the receiver's answer, which may repeat
			// the payload.
			"WebhookFailureEvent"),
		probed:         linearProbed,
		notScoped:      linearNotScoped,
		typesNotScoped: linearTypesNotScoped,
		skip:           set("Team.webhooks"),
	}
}

func set(names ...string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	return m
}

// wrapper reports whether t only carries values of other types: a
// connection (nodes and pageInfo), an edge (node and cursor), or a mutation
// payload (a Payload that only root fields return). Its fields are not
// classified on their own; the field returning it is.
func (a gqlAPI) wrapper(t *ast.Definition) bool {
	has := func(names ...string) bool {
		for _, n := range names {
			if t.Fields.ForName(n) == nil {
				return false
			}
		}
		return true
	}
	if has("nodes", "pageInfo") || has("node", "cursor") {
		return true
	}
	return strings.HasSuffix(t.Name, "Payload") && a.onlyRootsReturn(t.Name)
}

// onlyRootsReturn reports whether every field returning type name is a
// root field (of Query or Mutation).
func (a gqlAPI) onlyRootsReturn(name string) bool {
	for owner, t := range a.schema.Types {
		if t.Kind != ast.Object || owner == "Query" || owner == "Mutation" || strings.HasPrefix(owner, "__") {
			continue
		}
		for _, f := range t.Fields {
			if f.Type.Name() == name {
				return false
			}
		}
	}
	return true
}

// leadsToProject reports whether a field of type name yields project data:
// the type is scoped, or a wrapper or union of a scoped type.
func (a gqlAPI) leadsToProject(name string, seen map[string]bool) bool {
	if a.scoped[name] {
		return true
	}
	t := a.schema.Types[name]
	if t == nil || seen[name] {
		return false
	}
	seen[name] = true
	switch {
	case t.Kind == ast.Union || t.Kind == ast.Interface:
		for _, p := range a.schema.PossibleTypes[name] {
			if a.leadsToProject(p.Name, seen) {
				return true
			}
		}
	case t.Kind == ast.Object && a.wrapper(t):
		for _, f := range t.Fields {
			if a.leadsToProject(f.Type.Name(), seen) {
				return true
			}
		}
	}
	return false
}

// classifiable reports whether t must be in scoped or typesNotScoped: an
// object, interface or union that is not a root, a wrapper or introspection.
func (a gqlAPI) classifiable(t *ast.Definition) bool {
	switch {
	case t.Kind != ast.Object && t.Kind != ast.Interface && t.Kind != ast.Union:
		return false
	case strings.HasPrefix(t.Name, "__"), t.Name == "Query", t.Name == "Mutation", t.Name == "Subscription":
		return false
	}
	return !a.scoped[t.Name] && (t.Kind != ast.Object || !a.wrapper(t))
}

// countField reports whether f is a count: on a type that is not scoped it
// may count a project's rows.
func countField(f *ast.FieldDefinition) bool {
	return strings.HasSuffix(f.Name, "Count") && f.Type.Name() == "Int"
}

// needsClass lists every field that must be classified: all root fields,
// every field of a non-wrapper object that leads to project data, and every
// count on such an object.
func (a gqlAPI) needsClass() []string {
	var out []string
	for name, t := range a.schema.Types {
		// A scoped type is classified field by field even when it looks like
		// a wrapper.
		if t.Kind != ast.Object || strings.HasPrefix(name, "__") || (!a.scoped[name] && a.wrapper(t)) {
			continue
		}
		root := name == "Query" || name == "Mutation" || name == "Subscription"
		for _, f := range t.Fields {
			if strings.HasPrefix(f.Name, "__") {
				continue
			}
			if root || a.leadsToProject(f.Type.Name(), map[string]bool{}) || (!a.scoped[name] && countField(f)) {
				out = append(out, name+"."+f.Name)
			}
		}
	}
	slices.Sort(out)
	return out
}

// selector builds selection sets from a schema: every field without
// required arguments, nested objects to a depth. A field leading to project
// data is selected only when it is probed; connections take first: N.
type selector struct {
	a       gqlAPI
	first   int
	visited map[string]bool
}

func newSelector(a gqlAPI) *selector { return &selector{a: a, first: 3, visited: map[string]bool{}} }

func requiredArgs(f *ast.FieldDefinition) bool {
	for _, arg := range f.Arguments {
		if arg.Type.NonNull && arg.DefaultValue == nil {
			return true
		}
	}
	return false
}

// sel selects the fields of typeName: scalars and enums always; objects at
// depth > 0, each one level less deep; wrappers do not count as a level.
func (s *selector) sel(typeName string, depth int) string {
	t := s.a.schema.Types[typeName]
	var b strings.Builder
	b.WriteString("__typename ")
	if t.Kind == ast.Union || t.Kind == ast.Interface {
		for _, p := range s.a.schema.PossibleTypes[typeName] {
			fmt.Fprintf(&b, "... on %s { %s} ", p.Name, s.sel(p.Name, depth))
		}
		return b.String()
	}
	for _, f := range t.Fields {
		if strings.HasPrefix(f.Name, "__") || requiredArgs(f) || s.a.skip[typeName+"."+f.Name] {
			continue
		}
		target := s.a.schema.Types[f.Type.Name()]
		if target.Kind == ast.Scalar || target.Kind == ast.Enum {
			b.WriteString(f.Name + " ")
			continue
		}
		key := typeName + "." + f.Name
		toProject := s.a.leadsToProject(target.Name, map[string]bool{})
		inWrapper := s.a.wrapper(t)
		switch {
		case inWrapper && toProject:
			// A wrapper is not a level of its own; edges repeat the nodes,
			// so only their cursors are read.
			if strings.HasSuffix(t.Name, "Edge") {
				continue
			}
			fmt.Fprintf(&b, "%s { %s} ", f.Name, s.sel(target.Name, depth))
			continue
		case toProject && !inWrapper && !s.a.probed[key]:
			continue
		case depth == 0:
			continue
		}
		args := ""
		if f.Arguments.ForName("first") != nil {
			args = fmt.Sprintf("(first: %d)", s.first)
		}
		d := depth - 1
		if !toProject {
			// Other objects (people, labels, stubs) are read flat.
			d = 0
		} else {
			s.visited[key] = true
		}
		fmt.Fprintf(&b, "%s%s { %s} ", f.Name, args, s.sel(target.Name, d))
	}
	return b.String()
}

// TestEverySurfaceIsClassified fails on every GraphQL field, MCP tool and
// HTTP route that is neither probed by TestPrivacyMatrix nor listed as not
// scoped to a project, and on every listed entry that is stale.
func TestEverySurfaceIsClassified(t *testing.T) {
	covered := map[string]bool{}
	for _, p := range privacyProbes {
		for _, c := range p.covers {
			covered[c] = true
		}
	}
	for _, a := range []gqlAPI{nativeAPI(), linearAPI()} {
		// What the sweeps select counts as probed.
		s := newSelector(a)
		for _, sw := range sweeps(a.name) {
			s.sel(sw.typ, sw.depth)
		}
		for k := range s.visited {
			covered[a.name+":"+k] = true
		}
		var unclassified, stale []string
		for _, k := range a.needsClass() {
			_, ns := a.notScoped[k]
			probed := covered[a.name+":"+k]
			switch {
			case (probed || a.probed[k]) && ns:
				stale = append(stale, k+" (both probed and not scoped)")
			case a.probed[k] && !probed:
				stale = append(stale, k+" (listed as probed, but no probe or sweep reads it)")
			case !probed && !ns:
				unclassified = append(unclassified, k)
			}
		}
		need := set(a.needsClass()...)
		for k := range a.probed {
			if !need[k] {
				stale = append(stale, k+" (probed, but not in the schema or not leading to project data)")
			}
		}
		for k := range a.notScoped {
			if !need[k] {
				stale = append(stale, k+" (not scoped, but not in the schema or not leading to project data)")
			}
		}
		var unknownTypes []string
		for name, t := range a.schema.Types {
			if !a.classifiable(t) {
				if _, ok := a.typesNotScoped[name]; ok {
					stale = append(stale, name+" (type listed as not scoped, but it is scoped, a wrapper or not an object)")
				}
				continue
			}
			if _, ok := a.typesNotScoped[name]; !ok {
				unknownTypes = append(unknownTypes, name)
			}
		}
		for name := range a.typesNotScoped {
			if a.schema.Types[name] == nil {
				stale = append(stale, name+" (type listed as not scoped, but not in the schema)")
			}
		}
		slices.Sort(unknownTypes)
		if len(unknownTypes) > 0 {
			t.Errorf("%s GraphQL: %d types are neither scoped to a project nor listed as not scoped:\n  %s",
				a.name, len(unknownTypes), strings.Join(unknownTypes, "\n  "))
		}
		slices.Sort(stale)
		if len(unclassified) > 0 {
			t.Errorf("%s GraphQL: %d fields are neither probed nor listed as not scoped to a project:\n  %s",
				a.name, len(unclassified), strings.Join(unclassified, "\n  "))
		}
		if len(stale) > 0 {
			t.Errorf("%s GraphQL: stale classification:\n  %s", a.name, strings.Join(stale, "\n  "))
		}
	}

	tools := mcpTools(t)
	var unclassified []string
	for _, tool := range tools {
		_, ns := mcpNotScoped[tool]
		if !covered["mcp:"+tool] && !ns {
			unclassified = append(unclassified, tool)
		}
	}
	for tool := range mcpNotScoped {
		if !slices.Contains(tools, tool) {
			t.Errorf("MCP: %s is listed as not scoped but is not a tool", tool)
		}
	}
	if len(unclassified) > 0 {
		t.Errorf("MCP: tools neither probed nor listed as not scoped to a project: %s", strings.Join(unclassified, ", "))
	}

	routes := httpRoutes(t)
	unclassified = nil
	for _, r := range routes {
		_, ns := routesNotScoped[r]
		if !covered["route:"+r] && !ns {
			unclassified = append(unclassified, r)
		}
	}
	for r := range routesNotScoped {
		if !slices.Contains(routes, r) {
			t.Errorf("HTTP: %q is listed as not scoped but is not a route", r)
		}
	}
	if len(unclassified) > 0 {
		t.Errorf("HTTP: routes neither probed nor listed as not scoped to a project: %q", unclassified)
	}

	// Every probe claims only things that exist.
	known := map[string]bool{}
	for _, a := range []gqlAPI{nativeAPI(), linearAPI()} {
		for _, k := range a.needsClass() {
			known[a.name+":"+k] = true
		}
	}
	for _, tool := range tools {
		known["mcp:"+tool] = true
	}
	for _, r := range routes {
		known["route:"+r] = true
	}
	for _, p := range privacyProbes {
		for _, c := range p.covers {
			if !known[c] {
				t.Errorf("probe %q covers unknown %q", p.name, c)
			}
		}
	}
}

// mcpTools lists the tools the MCP server registers.
func mcpTools(t *testing.T) []string {
	t.Helper()
	srv := httptest.NewServer(mcpserver.NewHandler(mcpserver.Deps{}))
	defer srv.Close()
	c := mcp.NewClient(&mcp.Implementation{Name: "guard", Version: "0"}, nil)
	s, err := c.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: srv.URL, MaxRetries: -1, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = s.Close() }()
	var out []string
	for tool, err := range s.Tools(context.Background(), nil) {
		if err != nil {
			t.Fatalf("list tools: %v", err)
		}
		out = append(out, tool.Name)
	}
	slices.Sort(out)
	if len(out) == 0 {
		t.Fatal("no MCP tools")
	}
	return out
}

var routePattern = regexp.MustCompile(`mux\.Handle(?:Func)?\("([^"]+)"`)

// httpRoutes reads the route patterns from the router's source.
func httpRoutes(t *testing.T) []string {
	t.Helper()
	src, err := os.ReadFile("../httpapi/router.go")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, m := range routePattern.FindAllStringSubmatch(string(src), -1) {
		out = append(out, m[1])
	}
	if len(out) == 0 {
		t.Fatal("no routes found in router.go")
	}
	return out
}

var nativeProbed = set(
	"Comment.development", "Comment.issue", "HistoryEntry.changes", "HistoryEntry.names", "InboxItem.issue", "InboxItem.latest",
	"Issue.attachments", "Issue.children", "Issue.comments", "Issue.development", "Issue.history", "Issue.milestone", "Issue.parent",
	"Issue.project", "Issue.state", "Issue.subIssueProgress", "Issue.timeline",
	"Milestone.development", "Milestone.issues", "Milestone.progress", "Milestone.project",
	"Project.accessImpact", "Project.milestones", "Project.states", "State.project",
)

const (
	whyAccount   = "account, session or invite: no project data"
	whyWorkspace = "workspace settings or people: no project data"
	whyLabels    = "labels are workspace-wide and visible to everyone"
	whyPersonal  = "the caller's own notification settings or channels: no project data"
	whyGitAdmin  = "git connections belong to the workspace and are for Owner and Admins, who see every project"
)

var nativeNotScoped = map[string]string{
	"Query.viewer": whyAccount, "Query.setupStatus": whyAccount, "Query.invite": whyAccount, "Query.invites": whyAccount,
	"Query.passwordReset": whyAccount, "Query.twoFactorStatus": whyAccount, "Query.apiKeys": whyAccount, "Query.members": whyWorkspace, "Query.emailSettings": whyWorkspace,
	"Query.limits": whyWorkspace, "Query.labels": whyLabels, "Query.labelSettings": whyLabels, "Query.notificationSettings": whyPersonal,
	"Query.notificationChannels": whyPersonal, "Query.telegram": whyPersonal, "Query.gitConnections": whyGitAdmin, "Query.gitConnection": whyGitAdmin,

	"Mutation.setup": whyAccount, "Mutation.login": whyAccount, "Mutation.logout": whyAccount, "Mutation.changePassword": whyAccount,
	"Mutation.acceptInvite": whyAccount, "Mutation.requestPasswordReset": whyAccount, "Mutation.resetPassword": whyAccount,
	"Mutation.createInvite": whyAccount, "Mutation.revokeInvite": whyAccount, "Mutation.createApiKey": whyAccount, "Mutation.revokeApiKey": whyAccount,
	"Mutation.verifyTwoFactor": whyAccount, "Mutation.startTwoFactorSetup": whyAccount, "Mutation.replaceAuthenticator": whyAccount,
	"Mutation.confirmTwoFactorSetup": whyAccount, "Mutation.regenerateRecoveryCodes": whyAccount, "Mutation.disableTwoFactor": whyAccount,
	"Mutation.setTwoFactorRequired": whyWorkspace,
	"Mutation.updateMemberRole":     whyWorkspace + "; a role change resets what the user sees (live and package tests)",
	"Mutation.setMemberDisabled":    whyWorkspace, "Mutation.sendTestEmail": whyWorkspace,
	"Mutation.createProject": "makes a new project; Owner and Admins only, who see every project",
	"Mutation.createLabel":   whyLabels, "Mutation.updateLabel": whyLabels, "Mutation.deleteLabel": whyLabels, "Mutation.setDefaultType": whyLabels,
	"Mutation.markAllInboxRead":          "names no issue and answers only true",
	"Mutation.setNotificationPref":       whyPersonal,
	"Mutation.createNotificationChannel": whyPersonal, "Mutation.renameNotificationChannel": whyPersonal,
	"Mutation.deleteNotificationChannel": whyPersonal, "Mutation.testNotificationChannel": whyPersonal, "Mutation.createTelegramLink": whyPersonal,
	"Mutation.createGitConnection": whyGitAdmin, "Mutation.updateGitConnection": whyGitAdmin, "Mutation.rotateGitConnectionSecret": whyGitAdmin,
	"Mutation.deleteGitConnection": whyGitAdmin, "Mutation.reprocessGitEvent": whyGitAdmin,
}

const (
	whyPeople   = "people are visible across the workspace"
	whyPaging   = "paging state of a connection"
	whyGitPart  = "part of a GitItem: read with it, behind its issue, milestone or comment"
	whyWebhooks = "a webhook's own settings; its project and deliveries are classified fields"
	whyStub     = "a type the API never fills: fields returning it are always null or empty"
)

var nativeTypesNotScoped = map[string]string{
	"User": whyPeople, "PageInfo": whyPaging,
	"ApiKey": whyAccount, "CreatedApiKey": whyAccount, "Invite": whyAccount, "CreatedInvite": whyAccount,
	"InviteDetails": whyAccount, "SetupStatus": whyAccount,
	"SignInResult": whyAccount, "VerifyTwoFactorResult": whyAccount, "TwoFactorStatus": whyAccount, "TwoFactorSetup": whyAccount,
	"EmailSettings": whyWorkspace, "TestEmailResult": whyWorkspace, "Limits": whyWorkspace,
	"Label": whyLabels, "LabelSettings": whyLabels,
	"NotificationChannel": whyPersonal, "CreatedNotificationChannel": whyPersonal, "ChannelTestResult": whyPersonal,
	"NotificationPref": whyPersonal, "NotificationSettings": whyPersonal, "TelegramInfo": whyPersonal,
	"GitCI": whyGitPart, "GitCIRun": whyGitPart,
	"GitConnection": whyGitAdmin, "GitConnectionCreated": whyGitAdmin, "GitEvent": whyGitAdmin, "GitRepository": whyGitAdmin,
	"Webhook": whyWebhooks,
}

var linearTypesNotScoped = map[string]string{
	"User": whyPeople, "PageInfo": whyPaging, "IssueLabel": whyLabels,
	"Organization":    "the workspace; its project counts and teams are probed fields",
	"ProjectStatus":   "the fixed list of project statuses",
	"ArchiveResponse": "a constant answer of searchIssues: no project data",
	"Webhook":         whyWebhooks,
	"Reaction":        whyStub, "IssueSharedAccess": "always empty: sharing is not supported",
	"ActorBot": whyStub, "AgentSession": whyStub, "AiPromptRules": whyStub, "Cycle": whyStub, "Document": whyStub,
	"DocumentContent": whyStub, "EntityExternalLink": whyStub, "ExternalEntityInfo": whyStub,
	"ExternalEntityInfoGithubMetadata": whyStub, "ExternalEntityInfoJiraMetadata": whyStub,
	"ExternalEntityInfoMetadata": whyStub, "ExternalEntitySlackMetadata": whyStub, "ExternalUser": whyStub,
	"Favorite": whyStub, "Initiative": whyStub, "InitiativeUpdate": whyStub, "Integration": whyStub,
	"IntegrationsSettings": whyStub, "PaidSubscription": whyStub, "ProjectMilestone": whyStub, "ProjectUpdate": whyStub,
	"SyncedExternalThread": whyStub, "TeamPinnedResource": whyStub, "TeamResourceSection": whyStub, "Template": whyStub,
	"TriageResponsibility": whyStub, "WelcomeMessage": whyStub,
}

var linearProbed = set(
	"Attachment.issue", "Attachment.originalIssue", "Comment.issue", "Comment.parent", "Comment.project", "Comment.resolvingComment",
	"Issue.attachments", "Issue.children", "Issue.comments", "Issue.parent", "Issue.project", "Issue.relations", "Issue.sourceComment",
	"Issue.state", "Issue.team", "IssueRelation.issue", "IssueRelation.relatedIssue",
	"IssueSearchResult.parent", "IssueSearchResult.project", "IssueSearchResult.sourceComment", "IssueSearchResult.state", "IssueSearchResult.team",
	"Organization.createdIssueCount", "Organization.teams", "Project.convertedFromIssue", "Project.issues", "Project.teams",
	"Team.defaultIssueState", "Team.draftWorkflowState", "Team.issues", "Team.markedAsDuplicateWorkflowState", "Team.mergeWorkflowState",
	"Team.mergeableWorkflowState", "Team.parent", "Team.reviewWorkflowState", "Team.startWorkflowState", "Team.states",
	"Team.triageIssueState", "Team.viewerMembership", "User.assignedIssues", "User.createdIssueCount",
	"WorkflowState.inheritedFrom", "WorkflowState.team",
)

const whyNever = "never returned: the field is always null or empty"

var linearNotScoped = map[string]string{
	"Query.issueLabels": whyLabels, "Query.issueLabel": whyLabels, "Mutation.issueLabelUpdate": whyLabels, "Mutation.issueLabelDelete": whyLabels,
	"IssueLabel.team":                   whyLabels + "; team is always null",
	"Query.projectStatus":               "the fixed list of project statuses: no project data",
	"Organization.userCount":            whyWorkspace,
	"Organization.customerCount":        whyNever,
	"IssueSharedAccess.sharedWithCount": whyNever,
	"DocumentContent.issue":             whyNever, "DocumentContent.project": whyNever, "Reaction.comment": whyNever, "Reaction.issue": whyNever,
	"TeamPinnedResource.team": whyNever, "TeamResourceSection.team": whyNever,
}

var mcpNotScoped = map[string]string{
	"list_labels": whyLabels,
	"list_users":  whyWorkspace,
}

var routesNotScoped = map[string]string{
	"GET /healthz":  "health check",
	"GET /readyz":   "readiness check",
	"/api/git/{id}": "incoming events of git hostings, signed by the connection's secret; the answer carries no data",
	"/api/":         "404 for unknown API paths",
	"/mcp/":         "404",
	"/.well-known/": "404",
	"GET /assets/":  "the web app's static files",
	"/":             "the web app's index page",
}
