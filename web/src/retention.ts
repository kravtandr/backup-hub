export const tiers = {
  last: 'Последние', daily: 'Дни', weekly: 'Недели', monthly: 'Месяцы', yearly: 'Годы',
}
export type Tier = keyof typeof tiers
export type Retention = Partial<Record<Tier, number>>
export const levels = Object.keys(tiers) as Tier[]
export const profiles = {
  owner: { label: 'По правилам владельца', value: undefined },
  latest: { label: 'Последняя точка', value: { last: 1 } },
  gfs: { label: 'GFS · 7 дней, 4 недели, 12 месяцев', value: { daily: 7, weekly: 4, monthly: 12 } },
  archive: { label: 'GFS + архив · 14 дней, 8 недель, 12 месяцев, 5 лет', value: { daily: 14, weekly: 8, monthly: 12, yearly: 5 } },
}
export type Profile = keyof typeof profiles | 'custom'
export function profileOf(rule?: Retention): Profile {
  if (!rule) return 'owner'
  for (const key of ['latest', 'gfs', 'archive'] as const) {
    const candidate: Retention = profiles[key].value
    if (levels.every((k) => (rule[k] ?? 0) === (candidate[k] ?? 0))) return key
  }
  return 'custom'
}
export function calendar(rule?: Retention, covered?: Retention) {
  if (!rule) return profiles.owner.label
  return levels.filter((k) => rule[k]).map((k) => {
    const fraction = covered ? `${covered[k] ?? 0}/` : ''
    return `${tiers[k]}: ${fraction}${rule[k]}`
  }).join(' · ')
}
const reasons: Record<string, string> = {
  last: 'последняя', daily: 'день', weekly: 'неделя', monthly: 'месяц', yearly: 'год',
  minimumSnapshots: 'минимум снимков', minimumHistory: 'глубина истории', tested: 'проверена восстановлением',
}
export function selection(items: string[]) {
  return items.length ? items.map((item) => reasons[item] ?? item).join(' · ') : 'Вне отбора, снимок сохранён'
}
