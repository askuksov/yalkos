import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useRef, useState } from 'react'

import { GraphQLRequestError, errorMessage, request } from '../../api/client'
import {
  CreateNotificationChannelMutation,
  CreateTelegramLinkMutation,
  DeleteNotificationChannelMutation,
  NotificationChannelsQuery,
  NotificationSettingsQuery,
  RenameNotificationChannelMutation,
  SetNotificationPrefMutation,
  TelegramQuery,
  TestNotificationChannelMutation,
} from '../../api/operations'
import type { NotificationCategory, NotificationChannelKind, NotificationChannelsQuery as ChannelsData, NotificationSettingsQuery as SettingsData } from '../../gql/graphql'
import { i18n } from '../../i18n'
import { useToast } from '../../ui/useToast'

export type Channel = ChannelsData['notificationChannels'][number]
export type Pref = SettingsData['notificationSettings']['prefs'][number]

/** Event categories in the order the matrix lists them. */
export const categories: NotificationCategory[] = ['ASSIGNMENTS', 'MENTIONS', 'COMMENTS', 'STATES', 'DUE_DATES']

/** Kinds that can be added with a form; Telegram is connected through the bot. */
export const formKinds: Exclude<NotificationChannelKind, 'TELEGRAM'>[] = ['DISCORD', 'NTFY', 'SLACK', 'WEBHOOK']

/** How often the channel list is fetched while waiting for Telegram, and how long to wait. */
export const telegramPollMs = 3000
export const telegramWaitMs = 15 * 60_000

const settingsKey = ['notificationSettings']
const channelsKey = ['notificationChannels']
const prefMutationKey = ['setNotificationPref']

export function useNotificationSettings() {
  return useQuery({ queryKey: settingsKey, queryFn: () => request(NotificationSettingsQuery), select: (d) => d.notificationSettings })
}

/** The viewer's channels; `poll` refetches them every few seconds, also while the tab is in the background. */
export function useChannels(poll = false) {
  return useQuery({
    queryKey: channelsKey,
    queryFn: () => request(NotificationChannelsQuery),
    select: (d) => d.notificationChannels,
    refetchInterval: poll ? telegramPollMs : false,
    refetchIntervalInBackground: true,
  })
}

export function useTelegramInfo() {
  return useQuery({ queryKey: ['telegram'], queryFn: () => request(TelegramQuery), select: (d) => d.telegram })
}

/** Sets one cell of the matrix in the cached settings, adding it when the server sent none. */
function withPref(old: SettingsData | undefined, p: Pref): SettingsData | undefined {
  if (!old) return old
  const prefs = old.notificationSettings.prefs
  const has = prefs.some((x) => x.category === p.category && x.target === p.target)
  const next = has ? prefs.map((x) => (x.category === p.category && x.target === p.target ? p : x)) : [...prefs, p]
  return { ...old, notificationSettings: { ...old.notificationSettings, prefs: next } }
}

/** Saves one choice: the checkbox changes at once, goes back when saving fails. */
export function useSetPref() {
  const qc = useQueryClient()
  const toast = useToast()
  return useMutation({
    mutationKey: prefMutationKey,
    // One save at a time, in click order: the server keeps the last value it gets.
    scope: { id: 'notification-pref' },
    mutationFn: (v: Pref) => request(SetNotificationPrefMutation, v),
    onMutate: async (v) => {
      await qc.cancelQueries({ queryKey: settingsKey })
      qc.setQueryData<SettingsData>(settingsKey, (old) => withPref(old, v))
    },
    onError: (err, v) => {
      // Only this cell goes back: other choices may be in flight.
      qc.setQueryData<SettingsData>(settingsKey, (old) => withPref(old, { ...v, enabled: !v.enabled }))
      toast.show(errorMessage(err), { kind: 'error' })
    },
    onSettled: (_data, _err, v) => {
      // The last of several quick clicks reads the server's answer.
      if (qc.isMutating({ mutationKey: prefMutationKey }) <= 1) void qc.invalidateQueries({ queryKey: settingsKey })
      // The inbox and its badge show only the categories whose inbox is on.
      if (v.target === 'inbox') {
        void qc.invalidateQueries({ queryKey: ['inbox'] })
        void qc.invalidateQueries({ queryKey: ['inboxCount'] })
      }
    },
  })
}

/** What a channel change touches: the list and, as every channel is a matrix column, the choices. */
function useRefreshChannels() {
  const qc = useQueryClient()
  return () => Promise.all([qc.invalidateQueries({ queryKey: channelsKey }), qc.invalidateQueries({ queryKey: settingsKey })])
}

export type NewChannel = {
  kind: Exclude<NotificationChannelKind, 'TELEGRAM'>
  name: string
  url: string
  server: string
  topic: string
  token: string
}

export const emptyChannel: NewChannel = { kind: 'DISCORD', name: '', url: '', server: '', topic: '', token: '' }

/** The fields a kind needs. */
export const kindFields: Record<NewChannel['kind'], (keyof NewChannel)[]> = {
  DISCORD: ['url'],
  SLACK: ['url'],
  WEBHOOK: ['url'],
  NTFY: ['server', 'topic', 'token'],
}

/** Only what the kind needs and what was typed, trimmed; the server fills in the rest. */
export function channelInput(v: NewChannel) {
  const input: Record<string, string> = { kind: v.kind }
  for (const f of ['name', ...kindFields[v.kind]] as (keyof NewChannel)[]) {
    const text = v[f].trim()
    if (text) input[f] = text
  }
  return input as { kind: NewChannel['kind'] } & Partial<Record<keyof NewChannel, string>>
}

export function useCreateChannel() {
  const refresh = useRefreshChannels()
  return useMutation({
    // The answer holds a webhook's signing secret: do not keep it in the cache once the form is gone.
    gcTime: 0,
    mutationFn: (v: NewChannel) => request(CreateNotificationChannelMutation, { input: channelInput(v) }),
    onSuccess: () => void refresh(),
  })
}

export function useRenameChannel() {
  const refresh = useRefreshChannels()
  return useMutation({
    mutationFn: (v: { id: string; name: string }) => request(RenameNotificationChannelMutation, v),
    onSuccess: () => void refresh(),
  })
}

export function useDeleteChannel() {
  const refresh = useRefreshChannels()
  const toast = useToast()
  return useMutation({
    mutationFn: (id: string) => request(DeleteNotificationChannelMutation, { id }),
    onSuccess: () => void refresh(),
    onError: (err) => toast.show(errorMessage(err), { kind: 'error' }),
  })
}

export function useTestChannel() {
  const refresh = useRefreshChannels()
  return useMutation({
    mutationFn: (id: string) => request(TestNotificationChannelMutation, { id }),
    // The test changes the last result of the channel.
    onSettled: () => void refresh(),
  })
}

const formFields = ['name', 'url', 'server', 'topic', 'token', 'kind']

/** Field an API error belongs to, or "form" for errors that name none. */
export function errorField(err: unknown): string {
  const field = err instanceof GraphQLRequestError && err.code === 'INVALID_INPUT' ? err.field : undefined
  return field && formFields.includes(field) ? field : 'form'
}

/** Text for an API error on a channel field; other errors use the shared texts. */
export function channelErrorMessage(err: unknown): string {
  if (err instanceof GraphQLRequestError && err.code === 'INVALID_INPUT' && err.field && err.reason) {
    // The ntfy server is an address like the webhook URLs.
    const field = err.field === 'server' ? 'url' : err.field
    const key = `notifications:errors.${field}.${err.reason}`
    if (i18n.exists(key)) return i18n.t(key as 'notifications:errors.url.too_long', err.params ?? {})
  }
  return errorMessage(err)
}

/**
 * Connects Telegram: gets a one-time link, opens it in a new tab and watches the
 * channel list until the bot adds a new Telegram channel, for up to 15 minutes.
 */
export function useTelegramConnect() {
  const toast = useToast()
  const qc = useQueryClient()
  const channels = useChannels().data
  // The Telegram channels there were when the link was made; null when not waiting.
  const [known, setKnown] = useState<string[] | null>(null)
  const [link, setLink] = useState('')
  const connected = known !== null && !!channels?.some((c) => c.kind === 'TELEGRAM' && !known.includes(c.id))
  const waiting = known !== null && !connected
  // A second watcher of the same list that refetches it while waiting.
  useChannels(waiting)

  const create = useMutation({
    mutationFn: () => request(CreateTelegramLinkMutation),
    onSuccess: (d) => {
      setLink(d.createTelegramLink)
      setKnown((channels ?? []).filter((c) => c.kind === 'TELEGRAM').map((c) => c.id))
      window.open(d.createTelegramLink, '_blank', 'noopener')
    },
  })

  // Gives up after 15 minutes; leaving the page drops the timer, and with it the polling.
  useEffect(() => {
    if (!waiting) return
    const id = setTimeout(() => setKnown(null), telegramWaitMs)
    return () => clearTimeout(id)
  }, [waiting])

  const announced = useRef(false)
  useEffect(() => {
    if (!connected) {
      announced.current = false
      return
    }
    if (announced.current) return
    announced.current = true
    // Done waiting: removing the channel later must not start another wait.
    setKnown(null)
    void qc.invalidateQueries({ queryKey: settingsKey })
    toast.show(i18n.t('notifications:telegram.connected'))
  }, [connected, qc, toast])

  return { start: () => create.mutate(), pending: create.isPending, error: create.error, waiting, link }
}
