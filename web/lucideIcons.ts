import { dynamicIconImports } from 'lucide-react/dynamic'
import type { Plugin } from 'vite'

const id = 'virtual:lucide-icons'
const bucketSize = 64
// The server keeps up to 32 characters of an icon name.
const maxName = 32

type Attrs = Record<string, unknown>
type Icon = { name: string; node: [string, Attrs][] }
type IconModule = { __iconData?: { name?: string; node?: [string, Attrs][] } }

// The store numbers the shapes itself, so the keys need not be downloaded.
function withoutKey(attrs: Attrs): Attrs {
  return Object.fromEntries(Object.entries(attrs).filter(([k]) => k !== 'key'))
}

/** Every icon by name; an old name points at the icon it was renamed to. */
async function collect(): Promise<[string, Icon][]> {
  const entries = Object.entries(dynamicIconImports as Record<string, () => Promise<unknown>>)
  const icons = await Promise.all(
    entries.map(async ([name, load]): Promise<[string, Icon]> => {
      const data = ((await load()) as IconModule).__iconData
      if (!data?.name || !Array.isArray(data.node)) throw new Error(`lucide-react has no icon data for "${name}"`)
      return [name, { name: data.name, node: data.node.map(([tag, attrs]) => [tag, withoutKey(attrs)]) }]
    }),
  )
  return icons.sort(([a], [b]) => (a < b ? -1 : 1))
}

/**
 * Serves the Lucide icons as small lazy modules: the index knows the first name of
 * every bucket (icons in alphabetical order), so one icon costs one bucket and
 * the whole list of names is loaded only by the picker.
 */
export function lucideIcons(): Plugin {
  let collected: Promise<[string, Icon][]> | undefined
  return {
    name: 'lucide-icons',
    resolveId: (source) => (source === id || source.startsWith(`${id}/`) ? `\0${source}` : undefined),
    async load(resolved) {
      if (resolved !== `\0${id}` && !resolved.startsWith(`\0${id}/`)) return undefined
      const icons = await (collected ??= collect())
      const part = resolved.slice(id.length + 2)
      if (part === 'names') {
        const names = icons.filter(([name, icon]) => icon.name === name && name.length <= maxName).map(([name]) => name)
        return `export default ${JSON.stringify(names)}`
      }
      if (part) {
        const from = Number(part.replace('bucket/', '')) * bucketSize
        return `export default ${JSON.stringify(Object.fromEntries(icons.slice(from, from + bucketSize).map(([name, icon]) => [name, icon.node])))}`
      }
      const firstNames = icons.filter((_, i) => i % bucketSize === 0).map(([name]) => name)
      return [
        `export const firstNames = ${JSON.stringify(firstNames)}`,
        `export const loaders = [${firstNames.map((_, i) => `() => import('${id}/bucket/${i}')`).join(', ')}]`,
        `export const loadNames = () => import('${id}/names')`,
      ].join('\n')
    },
  }
}
