import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { CalendarDays, CornerDownRight, FolderKanban, Tag, Target, X } from 'lucide-react'
import { type FormEvent, type ReactNode, useId, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useNavigate } from 'react-router'

import { errorMessage, GraphQLRequestError, request } from '../../api/client'
import { useMembers, useProject, useProjectUsers, useViewer } from '../../api/hooks'
import { graphql } from '../../gql'
import type { CreateIssueInput } from '../../gql/graphql'
import { useHotkey } from '../../lib/hotkeys'
import { Avatar } from '../../ui/Avatar'
import { Button } from '../../ui/Button'
import { Dialog } from '../../ui/Dialog'
import { Popover } from '../../ui/Popover'
import { priorityKey } from '../../ui/priority'
import { PriorityIcon } from '../../ui/PriorityIcon'
import { StateIcon } from '../../ui/StateIcon'
import { useToast } from '../../ui/useToast'
import ls from '../labels/labels.module.css'
import { Chip } from '../labels/LabelChips'
import { LabelPicker } from '../labels/LabelPicker'
import { CreateLabelMutation } from '../labels/operations'
import { TypePicker } from '../labels/TypePicker'
import { withLabel } from '../labels/useIssueLabels'
import { colorFor, type IssueLabel, useLabels } from '../labels/useLabels'
import { MarkdownEditor } from '../markdown/MarkdownEditor'
import { MilestonePicker } from '../milestones/MilestonePicker'
import { CreateMilestoneMutation, IssueMilestoneQuery } from '../milestones/operations'
import { useMilestones } from '../milestones/useMilestones'
import { AssigneePicker } from '../pickers/AssigneePicker'
import { IssuePicker } from '../pickers/IssuePicker'
import { PriorityPicker } from '../pickers/PriorityPicker'
import { ProjectPicker } from '../pickers/ProjectPicker'
import { StatePicker } from '../pickers/StatePicker'
import { CreateIssueContext, type CreateIssueApi, type CreateIssueOptions } from './createIssue'
import s from './issues.module.css'

const CreateIssueMutation = graphql(`
  mutation CreateIssue($input: CreateIssueInput!) {
    createIssue(input: $input) { id identifier project { id } }
  }
`)

const lastProjectKey = 'yalkos.lastProject'

function lastProject(): string | undefined {
  try {
    return localStorage.getItem(lastProjectKey) ?? undefined
  } catch {
    return undefined
  }
}

/** Provides openCreateIssue and the C shortcut; renders the dialog. */
export function CreateIssueProvider({ children }: { children: ReactNode }) {
  const [opts, setOpts] = useState<CreateIssueOptions | null>(null)
  const defaults = useRef<CreateIssueOptions | null>(null)
  const api = useMemo<CreateIssueApi>(
    () => ({
      openCreateIssue: (o = {}) => setOpts(o),
      setPageDefaults: (o) => {
        defaults.current = o
      },
      openForPage: () => setOpts(defaults.current ?? {}),
    }),
    [],
  )
  useHotkey('c', () => api.openForPage(), { enabled: opts === null })
  const { t } = useTranslation('issues')
  return (
    <CreateIssueContext.Provider value={api}>
      {children}
      <Dialog open={opts !== null} onClose={() => setOpts(null)} title={t('create.title')} wide>
        {opts && <CreateForm opts={opts} onClose={() => setOpts(null)} />}
      </Dialog>
    </CreateIssueContext.Provider>
  )
}

type Parent = { id: string; identifier: string } | null
type Open = 'project' | 'state' | 'type' | 'labels' | 'milestone' | 'priority' | 'assignee' | 'parent' | null
type Milestone = { id: string; name: string }

function CreateForm({ opts, onClose }: { opts: CreateIssueOptions; onClose: () => void }) {
  const { t } = useTranslation(['issues', 'common'])
  const qc = useQueryClient()
  const toast = useToast()
  const navigate = useNavigate()
  const viewer = useViewer().data
  const users = useMembers().data ?? []
  const ids = { title: useId(), desc: useId(), titleError: useId(), formError: useId() }
  const titleRef = useRef<HTMLInputElement>(null)

  const [projectId, setProjectId] = useState(opts.projectId ?? (opts.parentId ? undefined : lastProject()))
  const project = useProject(projectId).data
  // Assignee and mention choices: users who can see the chosen project.
  const projectUsers = useProjectUsers(projectId)
  const assignable = projectUsers ?? []
  const [stateId, setStateId] = useState<string | undefined>(opts.stateId)
  const labels = useLabels().data
  // undefined: the workspace's default type (until the user picks one).
  const [typeId, setTypeId] = useState<string | null | undefined>(undefined)
  const chosenType = typeId === undefined ? (labels?.defaultTypeId ?? null) : typeId
  const typeLabel = chosenType ? labels?.byId.get(chosenType) : undefined
  // Labels other than the type, kept across "create more".
  const [chosenLabels, setChosenLabels] = useState<IssueLabel[]>([])
  // undefined: not touched, so the page's or the parent's milestone applies.
  // Tagged with its project: a pick never outlives a project change.
  const [milestonePick, setMilestonePick] = useState<{ projectId: string; value: Milestone | null } | undefined>(undefined)
  // Bumped on every milestone pick and project change: a milestone created
  // before a later choice does not replace that choice when it arrives.
  const milestoneChoice = useRef(0)
  const [priority, setPriority] = useState(0)
  const [assigneeId, setAssigneeId] = useState<string | null>(null)
  // A project change to one the assignee cannot see drops the assignee.
  if (assigneeId && projectUsers && !projectUsers.some((u) => u.id === assigneeId)) setAssigneeId(null)
  const [dueDate, setDueDate] = useState('')
  const [parent, setParent] = useState<Parent>(opts.parentId ? { id: opts.parentId, identifier: opts.parentIdentifier ?? '' } : null)
  const [title, setTitle] = useState('')
  const [description, setDescription] = useState('')
  const [attachmentIds, setAttachmentIds] = useState<string[]>([])
  const [uploading, setUploading] = useState(false)
  // A new editor (and its upload list) after "create more".
  const [round, setRound] = useState(0)
  const [createMore, setCreateMore] = useState(false)
  const [errors, setErrors] = useState<Record<string, string>>({})
  const [open, setOpen] = useState<Open>(null)
  const [anchor, setAnchor] = useState<HTMLElement | null>(null)

  const state = project?.states.find((x) => x.id === stateId) ?? project?.states.find((x) => x.isDefault)
  const assignee = users.find((u) => u.id === assigneeId)

  const pickedMilestone = milestonePick && milestonePick.projectId === projectId ? milestonePick.value : undefined
  const pageMilestoneId = opts.milestoneId && projectId === opts.projectId ? opts.milestoneId : undefined
  const milestoneList = useMilestones(projectId && (open === 'milestone' || pageMilestoneId) ? projectId : null).data
  const parentQuery = useQuery({
    queryKey: ['issueMilestone', parent?.id],
    queryFn: () => request(IssueMilestoneQuery, { id: parent?.id ?? '' }),
    enabled: !!parent && !pageMilestoneId && pickedMilestone === undefined,
    select: (d) => d.issue?.milestone ?? null,
  })
  // Until the parent's milestone loads (or while a cached value refreshes, or after a refresh
  // failed) it stays undefined: omitted, the server inherits the current one.
  const parentMilestone = parentQuery.isFetching || parentQuery.isError ? undefined : parentQuery.data
  const prefilledMilestone: Milestone | undefined = pageMilestoneId
    ? { id: pageMilestoneId, name: milestoneList?.find((m) => m.id === pageMilestoneId)?.name ?? '' }
    : parent
      ? (parentMilestone ?? undefined)
      : undefined
  const milestone = pickedMilestone !== undefined ? pickedMilestone : prefilledMilestone
  // A sub-issue whose parent's milestone is not known yet (loading, refetching or failed) gets the
  // parent's milestone from the server, so "No milestone" would be a wrong label.
  const milestoneUnknown =
    pickedMilestone === undefined && !pageMilestoneId && !!parent && (parentQuery.isFetching || parentQuery.isError || parentQuery.data === undefined)
  const milestoneChoices = (milestoneList ?? []).filter((m) => m.id === milestone?.id || (m.status !== 'DONE' && m.status !== 'CANCELED'))

  const createMilestone = useMutation({
    mutationFn: (v: { projectId: string; name: string; choice: number }) =>
      request(CreateMilestoneMutation, { projectId: v.projectId, input: { name: v.name } }),
    onSuccess: (d, v) => {
      if (v.choice !== milestoneChoice.current) return
      setMilestonePick({ projectId: v.projectId, value: { id: d.createMilestone.id, name: v.name } })
    },
    onError: (err) => toast.show(errorMessage(err), { kind: 'error' }),
    onSettled: () => qc.invalidateQueries({ queryKey: ['milestones'] }),
  })

  const createLabel = useMutation({
    mutationFn: (name: string) => request(CreateLabelMutation, { input: { name, color: colorFor(name) } }),
    onSuccess: (d) => {
      const l = d.createLabel
      setChosenLabels((cur) => [...cur.filter((x) => x.id !== l.id), { id: l.id, name: l.name, color: l.color }])
    },
    onError: (err) => toast.show(errorMessage(err), { kind: 'error' }),
    onSettled: () => qc.invalidateQueries({ queryKey: ['labels'] }),
  })

  const create = useMutation({
    mutationFn: (input: CreateIssueInput) => request(CreateIssueMutation, { input }),
    onSuccess: (d) => {
      const created = d.createIssue
      try {
        localStorage.setItem(lastProjectKey, created.project.id)
      } catch {
        // Not remembered; nothing else depends on it.
      }
      toast.show(t('create.created', { identifier: created.identifier }), {
        action: { label: t('common:actions.open'), onClick: () => navigate(`/issue/${created.identifier}`) },
      })
      void qc.invalidateQueries({ queryKey: ['issues'] })
      if (parent) void qc.invalidateQueries({ queryKey: ['children', parent.id] })
      void qc.invalidateQueries({ queryKey: ['issue'] })
      if (createMore) {
        setTitle('')
        setDescription('')
        setAttachmentIds([])
        setRound((r) => r + 1)
        setErrors({})
        titleRef.current?.focus()
      } else {
        onClose()
      }
    },
    onError: (err) => {
      const field = err instanceof GraphQLRequestError && err.code === 'INVALID_INPUT' && err.field ? err.field : 'form'
      setErrors({ [field === 'title' || field === 'description' || field === 'dueDate' ? field : 'form']: errorMessage(err) })
    },
  })

  // A label or milestone still being created would be missing from the issue.
  // Once the issue is being saved, its properties are fixed: nothing picked or created later would be in it.
  const saving = create.isPending
  const busy = saving || uploading || createLabel.isPending || createMilestone.isPending
  const submit = (e?: FormEvent) => {
    e?.preventDefault()
    if (busy) return
    if (!projectId && !parent) {
      setErrors({ form: t('create.chooseProject') })
      return
    }
    const input: CreateIssueInput = { title }
    if (projectId) input.projectId = projectId
    if (parent) input.parentId = parent.id
    if (description.trim()) input.description = description
    if (attachmentIds.length) input.attachmentIds = attachmentIds
    if (stateId) input.stateId = stateId
    if (milestone !== undefined) input.milestoneId = milestone ? milestone.id : null
    const labelIds = [...(chosenType ? [chosenType] : []), ...chosenLabels.map((l) => l.id)]
    if (labelIds.length) input.labelIds = labelIds
    if (priority) input.priority = priority
    if (assigneeId) input.assigneeId = assigneeId
    if (dueDate) input.dueDate = dueDate
    setOpen(null)
    create.mutate(input)
  }

  const opener = (which: Open) => (e: { currentTarget: HTMLElement }) => {
    setAnchor(e.currentTarget)
    setOpen(open === which ? null : which)
  }
  const close = () => setOpen(null)

  return (
    <form
      className={s.createForm}
      onSubmit={submit}
      onKeyDown={(e) => {
        if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) {
          e.preventDefault()
          submit()
        }
      }}
    >
      <label className={s.srOnly} htmlFor={ids.title}>
        {t('create.titleLabel')}
      </label>
      <input
        id={ids.title}
        ref={titleRef}
        className={s.createTitle}
        autoFocus
        required
        placeholder={t('create.titlePlaceholder')}
        value={title}
        onChange={(e) => setTitle(e.target.value)}
        aria-invalid={!!errors.title || undefined}
        aria-describedby={errors.title ? ids.titleError : undefined}
      />
      {errors.title && (
        <p id={ids.titleError} role="alert" className={s.fieldError}>
          {errors.title}
        </p>
      )}
      <MarkdownEditor
        key={round}
        id={ids.desc}
        label={t('create.description')}
        rows={5}
        placeholder={t('create.descriptionPlaceholder')}
        value={description}
        onChange={setDescription}
        onAttachmentsChange={setAttachmentIds}
        onBusyChange={setUploading}
        projectId={projectId}
      />
      {errors.description && (
        <p role="alert" className={s.fieldError}>
          {errors.description}
        </p>
      )}

      <div className={s.props}>
        {!opts.projectId && !opts.parentId && (
          <Button size="sm" icon={<FolderKanban size={14} aria-hidden />} aria-label={t('create.project')} disabled={saving} onClick={opener('project')}>
            {project ? project.key : t('create.chooseProject')}
          </Button>
        )}
        {project && (
          <Button size="sm" aria-label={t('create.state')} icon={state && <StateIcon type={state.type} color={state.color} />} disabled={saving} onClick={opener('state')}>
            {state?.name}
          </Button>
        )}
        {labels && (
          <Button size="sm" aria-label={t('create.type')} icon={typeLabel && <span className={ls.dot} style={{ background: typeLabel.color }} aria-hidden />} disabled={saving} onClick={opener('type')}>
            {typeLabel ? typeLabel.name : t('labels.noType')}
          </Button>
        )}
        {labels && (
          <Button size="sm" aria-label={t('create.labels')} icon={<Tag size={14} aria-hidden />} disabled={saving} onClick={opener('labels')}>
            {t('create.labels')}
          </Button>
        )}
        {chosenLabels.map((l) => (
          <span key={l.id} className={s.labelItem}>
            <Chip label={l} />
            <button type="button" className={s.chipRemove} aria-label={t('create.removeLabel', { name: l.name })} disabled={saving} onClick={() => setChosenLabels((cur) => cur.filter((x) => x.id !== l.id))}>
              <X size={12} aria-hidden />
            </button>
          </span>
        ))}
        {projectId && (
          <Button size="sm" aria-label={t('create.milestone')} icon={<Target size={14} aria-hidden />} disabled={saving} onClick={opener('milestone')}>
            {milestone ? milestone.name || t('create.milestone') : milestoneUnknown ? t('create.milestone') : t('milestones.none')}
          </Button>
        )}
        <Button size="sm" aria-label={t('create.priority')} icon={<PriorityIcon priority={priority} decorative />} disabled={saving} onClick={opener('priority')}>
          {t(`common:priority.${priorityKey(priority)}`)}
        </Button>
        <Button size="sm" aria-label={t('create.assignee')} icon={assignee && <Avatar id={assignee.id} name={assignee.name} size={16} decorative />} disabled={saving} onClick={opener('assignee')}>
          {assignee ? assignee.name : t('common:pickers.noAssignee')}
        </Button>
        <span className={s.dateField}>
          <CalendarDays size={14} aria-hidden />
          <input type="date" aria-label={t('create.dueDate')} value={dueDate} disabled={saving} onChange={(e) => setDueDate(e.target.value)} />
        </span>
        {parent ? (
          <span className={s.chip}>
            <CornerDownRight size={12} aria-hidden />
            <span className={s.chipText}>{t('create.subIssueOf', { identifier: parent.identifier })}</span>
            <button type="button" className={s.chipRemove} aria-label={t('create.removeParent')} disabled={saving} onClick={() => setParent(null)}>
              <X size={12} aria-hidden />
            </button>
          </span>
        ) : (
          projectId && (
            <Button size="sm" icon={<CornerDownRight size={14} aria-hidden />} disabled={saving} onClick={opener('parent')}>
              {t('create.parent')}
            </Button>
          )
        )}
      </div>
      {errors.dueDate && (
        <p role="alert" className={s.fieldError}>
          {errors.dueDate}
        </p>
      )}

      <Popover anchor={anchor} open={open !== null} onClose={close}>
        {open === 'project' && (
          <ProjectPicker
            value={projectId ?? null}
            onClose={close}
            onSelect={(p) => {
              setProjectId(p.id)
              setStateId(undefined)
              setParent(null)
              setMilestonePick(undefined)
              milestoneChoice.current++
              close()
            }}
            placeholder={t('create.project')}
          />
        )}
        {open === 'state' && project && (
          <StatePicker
            states={project.states}
            value={state?.id ?? null}
            onClose={close}
            onSelect={(id) => {
              setStateId(id)
              close()
            }}
          />
        )}
        {open === 'type' && labels && (
          <TypePicker
            types={labels.types}
            value={chosenType}
            allowNone={!labels.defaultTypeId}
            onClose={close}
            onSelect={(id) => {
              setTypeId(id)
              close()
            }}
          />
        )}
        {open === 'labels' && labels && (
          <LabelPicker
            labels={labels}
            selected={chosenLabels.map((l) => l.id)}
            onToggle={(label, on) =>
              setChosenLabels((cur) => (on ? withLabel(labels, cur, label) : cur.filter((l) => l.id !== label.id)))
            }
            onCreate={(name) => {
              if (!saving && !createLabel.isPending) createLabel.mutate(name)
            }}
            onClose={close}
          />
        )}
        {open === 'milestone' && projectId && (
          <MilestonePicker
            milestones={milestoneChoices}
            takenNames={milestoneList?.map((m) => m.name)}
            value={milestone?.id ?? null}
            onClose={close}
            onSelect={(id) => {
              const m = milestoneChoices.find((x) => x.id === id)
              milestoneChoice.current++
              setMilestonePick({ projectId, value: m ? { id: m.id, name: m.name } : null })
              close()
            }}
            onCreate={
              // Hidden until the list is loaded, so a name that already exists is not offered as new.
              project && !project.archivedAt && milestoneList
                ? (name) => {
                    close()
                    if (!saving && !createMilestone.isPending) createMilestone.mutate({ projectId, name, choice: milestoneChoice.current })
                  }
                : undefined
            }
          />
        )}
        {open === 'priority' && (
          <PriorityPicker
            value={priority}
            onClose={close}
            onSelect={(p) => {
              setPriority(p)
              close()
            }}
          />
        )}
        {open === 'assignee' && viewer && (
          <AssigneePicker
            users={assignable}
            viewerId={viewer.id}
            value={assigneeId}
            onClose={close}
            onSelect={(id) => {
              setAssigneeId(id)
              close()
            }}
          />
        )}
        {open === 'parent' && projectId && (
          <IssuePicker
            projectId={projectId}
            value={null}
            onClose={close}
            onSelect={(i) => {
              setParent({ id: i.id, identifier: i.identifier })
              close()
            }}
          />
        )}
      </Popover>

      {errors.form && (
        <p id={ids.formError} role="alert" className={s.fieldError}>
          {errors.form}
        </p>
      )}
      <div className={s.createFooter}>
        <label className={s.createMore}>
          <input type="checkbox" checked={createMore} onChange={(e) => setCreateMore(e.target.checked)} />
          {t('create.createMore')}
        </label>
        <Button type="submit" variant="primary" disabled={busy}>
          {t('create.submit')}
        </Button>
      </div>
    </form>
  )
}
