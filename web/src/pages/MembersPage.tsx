import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { type FormEvent, useId, useState } from 'react'
import { Trans, useTranslation } from 'react-i18next'
import { Link } from 'react-router'

import { PageHeader } from '../app/PageHeader'
import st from '../app/settings.module.css'
import { errorMessage, request } from '../api/client'
import { useEmailEnabled, useViewer } from '../api/hooks'
import {
  CreateInviteMutation, InvitesQuery, MembersQuery, RevokeInviteMutation, SetMemberDisabledMutation,
  SetTwoFactorRequiredMutation, TwoFactorStatusQuery, UpdateMemberRoleMutation,
} from '../api/operations'
import type { EmailStatus, Role } from '../gql/graphql'
import { useCopy } from '../lib/clipboard'
import { formatDateTime } from '../lib/date'
import { Button } from '../ui/Button'
import { Dialog } from '../ui/Dialog'

// While an invite created less than this ago waits for its email, the
// invites reload often: the first attempt is about to finish.
const freshInviteMs = 2 * 60_000

// invitesPollInterval reloads the invites while an email is still being
// sent, so its status updates: every 5 s while one of them was created in the
// last two minutes, every 30 s while only older ones wait for a retry.
function invitesPollInterval(invites: { createdAt: string; emailStatus?: EmailStatus | null }[], now: number) {
  const pending = invites.filter((i) => i.emailStatus === 'PENDING')
  if (pending.length === 0) return false
  return pending.some((i) => now - Date.parse(i.createdAt) < freshInviteMs) ? 5_000 : 30_000
}

export function MembersPage() {
  const { t } = useTranslation(['settings', 'common'])
  const qc = useQueryClient()
  const me = useViewer().data
  const isOwner = me?.role === 'OWNER'
  const isAdmin = isOwner || me?.role === 'ADMIN'
  const emailEnabled = useEmailEnabled()
  const members = useQuery({ queryKey: ['members'], queryFn: () => request(MembersQuery) })
  const invites = useQuery({
    queryKey: ['invites'],
    queryFn: () => request(InvitesQuery),
    enabled: isAdmin,
    refetchInterval: (q) => invitesPollInterval(q.state.data?.invites ?? [], Date.now()),
  })
  const [role, setRole] = useState<Role>('MEMBER')
  const [email, setEmail] = useState('')
  // The last created invite: its link and what happened to its email.
  const [created, setCreated] = useState<{ url: string; sentTo: string; emailOff: boolean } | null>(null)
  const roleId = useId()
  const emailId = useId()
  const emailHintId = useId()
  const { copy, failed, reset } = useCopy()

  const refresh = () => qc.invalidateQueries({ queryKey: ['members'] }).then(() => qc.invalidateQueries({ queryKey: ['invites'] }))
  const createInvite = useMutation({
    mutationFn: (to: string) => request(CreateInviteMutation, { role, days: 7, email: to || null }),
    onSuccess: (d, to) => {
      const queued = d.createInvite.emailQueued
      setCreated({ url: d.createInvite.url, sentTo: queued ? to : '', emailOff: to !== '' && !queued })
      setEmail('')
      reset()
      void refresh()
    },
  })
  const revokeInvite = useMutation({ mutationFn: (id: string) => request(RevokeInviteMutation, { id }), onSuccess: refresh })
  const changeRole = useMutation({
    mutationFn: (v: { userId: string; role: Role }) => request(UpdateMemberRoleMutation, v),
    onSuccess: refresh,
  })
  const toggle = useMutation({
    mutationFn: (v: { userId: string; disabled: boolean }) => request(SetMemberDisabledMutation, v),
    onSuccess: refresh,
  })
  const error = createInvite.error ?? revokeInvite.error ?? changeRole.error ?? toggle.error

  const submit = (e: FormEvent) => {
    e.preventDefault()
    createInvite.mutate(email.trim())
  }

  return (
    <>
      <PageHeader title={t('members.title')} />
      <div className={st.content}>
        {error && <p role="alert">{errorMessage(error)}</p>}
        <div className={st.tableWrap}>
          <table className={st.table}>
            <thead>
              <tr>
                <th>{t('members.name')}</th>
                <th>{t('members.email')}</th>
                <th>{t('members.role')}</th>
                {isAdmin && <th>{t('members.twoFactor')}</th>}
                <th className={st.end}>{t('members.status')}</th>
              </tr>
            </thead>
            <tbody>
              {members.data?.members.map((m) => (
                <tr key={m.id}>
                  <td className={st.wrap}>{m.name}</td>
                  <td className={st.wrap}>{m.email}</td>
                  <td>
                    {isOwner && m.role !== 'OWNER' ? (
                      <select
                        aria-label={t('members.roleOf', { name: m.name })}
                        value={m.role}
                        onChange={(e) => changeRole.mutate({ userId: m.id, role: e.target.value as Role })}
                      >
                        <option value="ADMIN">{t('roles.ADMIN')}</option>
                        <option value="MEMBER">{t('roles.MEMBER')}</option>
                      </select>
                    ) : (
                      t(`roles.${m.role}`)
                    )}
                  </td>
                  {isAdmin && <td>{m.twoFactorEnabled != null && t(m.twoFactorEnabled ? 'members.twoFactorOn' : 'members.twoFactorOff')}</td>}
                  <td className={st.end}>
                    {isAdmin && m.role !== 'OWNER' && m.id !== me?.id ? (
                      <Button size="sm" onClick={() => toggle.mutate({ userId: m.id, disabled: !m.disabled })}>
                        {m.disabled ? t('members.enable') : t('members.disable')}
                      </Button>
                    ) : m.disabled ? (
                      t('members.disabled')
                    ) : (
                      t('members.active')
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>

        {isOwner && (
          <TwoFactorRequirement
            // Unknown until the list is loaded: the confirmation waits for it.
            membersWithout={members.data?.members.filter((m) => !m.disabled && m.twoFactorEnabled === false).length}
          />
        )}

        {isAdmin && (
          <section className={st.section}>
            <h2>{t('members.invite')}</h2>
            <form onSubmit={submit} className={st.inlineRow}>
              <label htmlFor={roleId}>{t('members.inviteRole')}</label>
              <select id={roleId} value={role} onChange={(e) => setRole(e.target.value as Role)}>
                <option value="MEMBER">{t('roles.MEMBER')}</option>
                {isOwner && <option value="ADMIN">{t('roles.ADMIN')}</option>}
              </select>
              <label htmlFor={emailId}>{t('members.inviteEmail')}</label>
              <input
                id={emailId}
                type="email"
                autoComplete="off"
                value={email}
                onChange={(e) => setEmail(e.target.value)}
                aria-describedby={emailHintId}
              />
              <Button type="submit" variant="primary" disabled={createInvite.isPending}>
                {t('members.createInvite')}
              </Button>
            </form>
            <p id={emailHintId} className={st.hint}>{emailEnabled ? t('members.inviteEmailHint') : t('members.inviteEmailHintOff')}</p>
            {created && (
              <div className={st.banner} data-stack="">
                {created.sentTo && <p role="status">{t('members.inviteSent', { email: created.sentTo })}</p>}
                {created.emailOff && <p>{t('members.inviteEmailOff')}</p>}
                <p>{t('members.inviteLink')}</p>
                <div className={st.inlineRow}>
                  <code>{created.url}</code>
                  <Button size="sm" aria-label={t('members.copyInvite')} onClick={() => void copy(created.url)}>
                    {t('common:actions.copy')}
                  </Button>
                  {failed && <span role="status">{t('common:status.copyFailed')}</span>}
                </div>
              </div>
            )}
            {(invites.data?.invites.length ?? 0) > 0 && (
              <>
                <h3>{t('members.invites')}</h3>
                <div className={st.tableWrap}>
                  <table className={st.table}>
                    <thead>
                      <tr>
                        <th>{t('members.email')}</th>
                        <th>{t('members.role')}</th>
                        <th>{t('members.status')}</th>
                        <th>{t('members.expires')}</th>
                        <th>
                          <span className={st.srOnly}>{t('actionsColumn')}</span>
                        </th>
                      </tr>
                    </thead>
                    <tbody>
                      {invites.data?.invites.map((i) => (
                        <tr key={i.id}>
                          <td className={st.wrap}>{i.email}</td>
                          <td>{t(`roles.${i.role}`)}</td>
                          <td>{i.emailStatus && <EmailStatusText status={i.emailStatus} error={i.emailError} />}</td>
                          <td className={st.num}>{formatDateTime(i.expiresAt)}</td>
                          <td className={st.end}>
                            <Button size="sm" aria-label={t('members.revokeInvite', { role: t(`roles.${i.role}`) })} onClick={() => revokeInvite.mutate(i.id)}>
                              {t('members.revoke')}
                            </Button>
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              </>
            )}
          </section>
        )}
      </div>
    </>
  )
}

/** The Owner's switch that makes two-factor authentication mandatory; turning it on is confirmed. */
function TwoFactorRequirement({ membersWithout }: { membersWithout?: number }) {
  const { t } = useTranslation(['settings', 'common'])
  const qc = useQueryClient()
  const id = useId()
  const hintId = useId()
  const [confirming, setConfirming] = useState(false)
  const status = useQuery({ queryKey: ['twoFactorStatus'], queryFn: () => request(TwoFactorStatusQuery), select: (d) => d.twoFactorStatus })
  const save = useMutation({
    mutationFn: (required: boolean) => request(SetTwoFactorRequiredMutation, { required }),
    onSuccess: () => setConfirming(false),
    // Also after a failure: a request that timed out may have been applied.
    onSettled: () =>
      Promise.all([qc.invalidateQueries({ queryKey: ['twoFactorStatus'] }), qc.invalidateQueries({ queryKey: ['members'] })]),
  })
  const s = status.data
  if (!s) return status.error ? <p role="alert">{t('common:status.loadFailed')}</p> : null
  // Only turning on needs the server key and the Owner's own two-factor authentication.
  const blocked = s.required ? null : !s.available ? 'key' : !s.enabled ? 'own' : null
  const close = () => {
    // The dialog stays until the answer is in, so that it is not lost.
    if (save.isPending) return
    setConfirming(false)
    save.reset()
  }
  return (
    <section className={st.section}>
      <div className={st.inlineRow}>
        <input
          id={id}
          type="checkbox"
          role="switch"
          checked={s.required}
          disabled={!!blocked || save.isPending}
          aria-describedby={blocked ? hintId : undefined}
          onChange={(e) => {
            save.reset()
            if (e.target.checked) setConfirming(true)
            else save.mutate(false)
          }}
        />
        <label htmlFor={id}>{t('members.requireTwoFactor')}</label>
      </div>
      {blocked && (
        <p id={hintId} className={st.hint}>
          {blocked === 'key' ? (
            t('members.requireNoKey')
          ) : (
            <Trans t={t} i18nKey="members.requireOwnFirst" components={{ security: <Link to="/settings/security" /> }} />
          )}
        </p>
      )}
      {save.error && !confirming && <p role="alert">{errorMessage(save.error)}</p>}
      <Dialog open={confirming} onClose={close} title={t('members.requireTitle')}>
        <p>{membersWithout === undefined ? t('common:status.loading') : t('members.requireBody', { count: membersWithout })}</p>
        {save.error && <p role="alert">{errorMessage(save.error)}</p>}
        <div className={st.actions}>
          <Button onClick={close} disabled={save.isPending}>
            {t('common:actions.cancel')}
          </Button>
          <Button variant="primary" disabled={membersWithout === undefined || save.isPending} onClick={() => save.mutate(true)}>
            {t('members.requireConfirm')}
          </Button>
        </div>
      </Dialog>
    </section>
  )
}

/** How an invite email went; a failed one shows the delivery error on hover. */
function EmailStatusText({ status, error }: { status: EmailStatus; error?: string | null }) {
  const { t } = useTranslation('settings')
  const key = status === 'SENT' ? 'sent' : status === 'FAILED' ? 'failed' : 'pending'
  return <span title={status === 'FAILED' ? (error ?? undefined) : undefined}>{t(`members.emailStatus.${key}`)}</span>
}
