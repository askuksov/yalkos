package mail

// notificationKeys lists the catalog keys of notification texts. They are
// chosen by the code that words notifications, not by an email template.
var notificationKeys = []string{
	"notification.someone",
	"notification.via.mcp", "notification.via.api", "notification.via.cli",
	"notification.assigned", "notification.unassigned", "notification.mentioned",
	"notification.comment", "notification.comment.noexcerpt", "notification.state",
	"notification.due_soon", "notification.due_soon.nodate",
	"notification.overdue", "notification.overdue.nodate",
	"notification.test",
	"notification.subject.one", "notification.subject.issue", "notification.subject.issues",
	"notification.moreIssues", "notification.more",
}
