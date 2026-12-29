import { size } from './data.ts'
import type { ProjectSummary, StorageUsage } from './data.ts'

export function totals(rows: ProjectSummary[]) {
  const sum = (field: 'policies' | 'fresh' | 'workers' | 'offline' | 'openIncidents') =>
    rows.reduce((total, row) => total + (row[field] ?? 0), 0)
  // Earlier Hub versions had offline counts but not a worker total.
  const workers = rows.every((r) => r.workers !== undefined) ? sum('workers') : undefined
  return {
    projects: rows.length, policies: sum('policies'), fresh: sum('fresh'),
    workers, online: workers === undefined ? undefined : workers - sum('offline'),
    incidents: sum('openIncidents'),
  }
}

// Round the display only; in particular 1 byte free is not a full disk.
export function fillLevel(usage: StorageUsage) {
  const { availableBytes: free, totalBytes: total, usedBytes: used, daysLeft } = usage
  if (!total || total < 0 || !Number.isFinite(total) || free === undefined || !Number.isFinite(free) ||
    free < 0 || free > total || !Number.isFinite(used) || used < 0) return
  const percent = 100 * Math.min(1, used / total)
  const label = percent > 0 && percent < 1 ? '<1%' : percent > 99 && percent < 100 ? '>99%' : `${Math.round(percent)}%`
  const warning = free === 0 ? 'Нет места' : free <= total / 10 ? 'Мало места' : undefined
  const forecast = daysLeft === undefined ? undefined : daysLeft === 0 ? 'Меньше суток' : `≈ ${daysLeft} дн.`
  return {
    free: size(free), total: size(total), percent, label,
    warning: usage.stale ? undefined : warning,
    forecast: usage.stale || !free ? undefined : forecast,
    urgent: !usage.stale && (!!warning || (daysLeft !== undefined && daysLeft < 7)),
  }
}
