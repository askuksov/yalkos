import auth from '../locales/en/auth.json'
import board from '../locales/en/board.json'
import command from '../locales/en/command.json'
import common from '../locales/en/common.json'
import email from '../locales/en/email.json'
import errors from '../locales/en/errors.json'
import issue from '../locales/en/issue.json'
import integrations from '../locales/en/integrations.json'
import issues from '../locales/en/issues.json'
import notifications from '../locales/en/notifications.json'
import projects from '../locales/en/projects.json'
import settings from '../locales/en/settings.json'
import webhooks from '../locales/en/webhooks.json'

/** English catalogs, bundled; other languages will load on demand. */
export const en = { common, auth, settings, issues, board, issue, command, projects, errors, webhooks, integrations, email, notifications }

export const namespaces = Object.keys(en) as (keyof typeof en)[]
