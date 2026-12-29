import type { Retention } from './retention.ts'

export type Target = { ref: string; purpose: 'recovery' | 'test' }
export type Grant = {
  replicaOf?: string
  originRepositoryId?: string
  sourceRef: string
  sourceKind: 'files' | 'postgres'
  repositoryRef: string
  repositoryId: string
  backend: string
  protection: string
  retentionRef: string
  targets: Target[]
  minInterval: string
  minTestInterval: string
  maxBytes?: number
  restoreOnly: boolean
  monitored: boolean
  verifyInterval?: string
  minimumSnapshots?: number
  minimumHistory?: string
}
export type Worker = { workerId: string; project: string; grants: Grant[]; lastSeen: string }
export type Policy = {
  replicaOf?: string
  retention?: Retention
  apiVersion: 'backup-hub/v1'
  project: string
  name: string
  sourceRef: string
  repositoryRef: string
  interval: string
  maxRecoveryPointAge: string
  retentionRef: string
  restoreTest?: { targetRef: string; interval: string }
}
export type Plan = Policy & {
  originRepositoryId?: string
  revision: number
  ackRevision: number
  workerId: string
  sourceKind: Grant['sourceKind']
  repositoryId: string
  createdAt: string
  updatedAt: string
}
export type Run = {
  replicaOf?: string
  origin?: { runId: string; snapshotId: string; repositoryId: string }
  retention?: { verifyRunId: string; reasons: string[] }
  id: string
  project: string
  policy: string
  revision: number
  sourceRef: string
  workerId: string
  repositoryRef: string
  repositoryId: string
  kind: 'backup' | 'verify' | 'test' | 'restore'
  trigger: string
  reviewReason?: string
  missing?: boolean
  progress?: {
    at: string
    percent: number
    bytesDone: number
    bytesTotal: number
    bytesPerSecond?: number
    secondsRemaining?: number
  }
  requestedAt: string
  state: 'queued' | 'running' | 'failed' | 'succeeded' | 'unknown' | 'partial'
  files: number
  bytes: number
  startedAt?: string
  finishedAt?: string
  dataAt?: string
  testedAt?: string
  recoveryPointAt?: string
  snapshotId?: string
  code?: string
  targetRef?: string
}
export type Incident = {
  id: string
  project: string
  kind: string
  subject: string
  code: string
  opened: string
  closed?: string
  delivery: string
  runId?: string
  count: number
}
// Keep long-lived active incidents visible on the first history page.
// Navigate with the original page's cursor, never the merged rows.
export function incidentRows(active: Incident[], page: Incident[], first: boolean) {
  if (!first) return page
  const open = new Map(active.map((item) => [item.id, item]))
  for (const item of page) {
    if (item.closed) open.delete(item.id)
    else open.set(item.id, item)
  }
  return [...open.values(), ...page.filter((item) => item.closed)]
}
export type Projects = { defaultProject: string; projects: string[] }

// Export only desired state, never returned operational metadata. One file
// stays within the same limit as one atomic project preview.
export function projectFiles({ project, policies }: Pick<Overview, 'project' | 'policies'>) {
  const files: string[] = []
  // A primary must exist before the file that references it is applied.
  const ordered = policies.toSorted((a, b) => Number(!!a.replicaOf) - Number(!!b.replicaOf))
  for (let start = 0; start < ordered.length; start += 128) {
    const jobs = ordered.slice(start, start + 128).map((p) => {
      if (p.project !== project) throw new RequestError('PROJECT_MISMATCH')
      return {
        name: p.name,
        sourceRef: p.sourceRef,
        repositoryRef: p.repositoryRef,
        interval: p.interval,
        maxRecoveryPointAge: p.maxRecoveryPointAge,
        retentionRef: p.retentionRef,
        replicaOf: p.replicaOf,
        retention: p.retention && {
          last: p.retention.last, daily: p.retention.daily, weekly: p.retention.weekly,
          monthly: p.retention.monthly, yearly: p.retention.yearly,
        },
        restoreTest: p.restoreTest && {
          targetRef: p.restoreTest.targetRef,
          interval: p.restoreTest.interval,
        },
      }
    })
    files.push(JSON.stringify({ apiVersion: 'backup-hub/v1', project, policies: jobs }, null, 2) + '\n')
  }
  return files
}
export type Overview = {
  now: string
  project: string
  actor: string
  role: 'owner' | 'agent' | 'viewer'
  workers: Worker[]
  policies: Plan[]
  latest: Record<string, Partial<Record<Run['kind'], Run>>>
  runs: Run[]
  incidents: Incident[]
  offlineAfterSeconds: number
  notifications: { configured: boolean; id?: string; last?: { state?: string; code?: string; at?: string } }
}
export type Preview = { id: string; run: Run & { expiresAt: string }; dataLossWindowSeconds: number }
export type PolicyPreview = { changed: boolean; next: Plan; previous?: Plan; expectedRevision: number; previewToken: string }
export type Operation =
  | { kind: 'execute'; plan: Plan; action: 'backup' | 'verify' }
  | { kind: 'policy'; plan?: Plan }
  | { kind: 'restore'; snapshot: Run }
  | { kind: 'run'; run: Run }
  | { kind: 'detail'; plan: Plan }
  | { kind: 'notify' }

export function period(s: string) {
  const m = /^P(?:(\d+)D|T(\d+)([HMS]))$/.exec(s)
  if (!m) return NaN
  return m[1] ? Number(m[1]) * 86400 : Number(m[2]) * ({ H: 3600, M: 60, S: 1 }[m[3]] ?? NaN)
}
export function span(s: number) {
  if (!Number.isFinite(s) || s < 0) return '—'
  if (s >= 86400)
    return (
      Math.floor(s / 86400) + ' дн.' + (s % 86400 >= 3600 ? ' ' + Math.floor((s % 86400) / 3600) + ' ч' : '')
    )
  if (s >= 3600)
    return Math.floor(s / 3600) + ' ч' + (s % 3600 >= 60 ? ' ' + Math.floor((s % 3600) / 60) + ' мин' : '')
  if (s >= 60) return Math.floor(s / 60) + ' мин'
  return Math.floor(s) + ' с'
}
export function size(b: number) {
  if (!Number.isFinite(b) || b < 0) return '—'
  const u = ['Б', 'КиБ', 'МиБ', 'ГиБ', 'ТиБ', 'ПиБ']
  let i = 0
  while (b >= 1024 && i < u.length - 1) {
    i++
    b /= 1024
  }
  return b.toLocaleString('ru-RU', { maximumFractionDigits: 1 }) + ' ' + u[i]
}
export function utc(s?: string) {
  if (!s || !Number.isFinite(Date.parse(s))) return '—'
  return new Date(s).toISOString().slice(0, 19).replace('T', ' ') + ' UTC'
}
export function timestamp(s?: string) {
  if (!s || !Number.isFinite(Date.parse(s))) return '—'
  return new Date(s).toLocaleString('ru-RU', {
    day: '2-digit',
    month: 'short',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
  })
}
export function age(now: string, s?: string) {
  if (!s) return 'Нет данных'
  const delta = (Date.parse(now) - Date.parse(s)) / 1000
  return delta < -5 ? 'Часы расходятся' : delta < 60 ? 'Только что' : span(delta) + ' назад'
}
export function freshness(state: Overview, p: Plan) {
  const backup = state.latest[p.name]?.backup
  if (!backup?.dataAt || backup.missing || backup.reviewReason || backup.state !== 'succeeded' || !backup.snapshotId) return 'missing'
  const age = (Date.parse(state.now) - Date.parse(backup.recoveryPointAt ?? backup.dataAt)) / 1000
  return age >= -5 && age <= period(p.maxRecoveryPointAge) ? 'fresh' : 'stale'
}
export function workerOnline(state: Overview, w: Worker) {
  const diff = Date.parse(state.now) - Date.parse(w.lastSeen)
  return diff >= -5000 && diff <= state.offlineAfterSeconds * 1000
}
export function taskStatus(data: Overview, plan: Plan) {
  const worker = data.workers.find((w) => w.workerId === plan.workerId)
  const online = !!worker && workerOnline(data, worker)
  const pending = plan.revision !== plan.ackRevision
  const fresh = freshness(data, plan)
  const incident = data.incidents.some((i) => !i.closed && i.kind !== 'worker' && i.kind !== 'report' && i.subject === plan.name)
  const activeRun = data.runs.find(
    (r) => r.policy === plan.name && r.kind === 'backup' && (r.state === 'queued' || r.state === 'running'),
  )
  return {
    pending,
    online,
    activeRun,
    incident,
    fresh,
    attention: pending || !online || incident || fresh !== 'fresh',
  }
}
export function elapsed(run: Run) {
  if (!run.startedAt || !run.finishedAt) return '—'
  const seconds = (Date.parse(run.finishedAt) - Date.parse(run.startedAt)) / 1000
  if (seconds < 0 || !Number.isFinite(seconds)) return '—'
  return seconds < 1 ? '< 1 с' : span(seconds)
}
export function tested(state: Overview, p: Plan) {
  const latest = state.latest[p.name]
  const backup = latest?.backup
  if (!backup?.snapshotId || backup.missing || backup.reviewReason || backup.state !== 'succeeded') return false
  // Older Hubs only identify the latest test, never infer success for a different snapshot.
  return !!backup.testedAt || (latest.test?.state === 'succeeded' &&
    latest.test.snapshotId === backup.snapshotId && latest.test.repositoryId === backup.repositoryId)
}
export function choices(state: Overview, r: Run) {
  if (r.missing || r.project !== state.project) return []
  const policy = state.policies?.find((p) => p.name === r.policy)
  return state.workers
    .filter((w) => w.project === state.project)
    .flatMap((w) =>
      w.grants.flatMap((g) =>
        (!policy || g.sourceKind === policy.sourceKind) &&
        g.sourceRef === r.sourceRef &&
        g.repositoryId === r.repositoryId &&
        g.repositoryRef === r.repositoryRef
          ? g.targets.map((t) => ({ ...t, workerId: w.workerId, online: workerOnline(state, w) }))
          : [],
      ),
    )
}
export const kinds = {
  backup: 'Резервная копия',
  test: 'Пробное восстановление',
  restore: 'Восстановление',
  verify: 'Проверка целостности',
}
export const states = {
  queued: 'В очереди',
  running: 'Выполняется',
  succeeded: 'Успешно',
  failed: 'Ошибка',
  partial: 'Неполная копия',
  unknown: 'Нужна проверка',
}
export const descriptions: Record<string, string> = {
  BACKUP_SIZE_ANOMALY: 'Объём или число файлов резко изменились. Снимок сохранён, но не принят как доверенная копия.',
  BACKUP_DURATION_ANOMALY: 'Копирование заняло необычно много времени. Проверьте сохранённый снимок.',
  SNAPSHOT_MISSING: 'Снимок не найден при сверке. Проверьте хранилище и независимую копию.',
  RETENTION_SHORTFALL: 'История пока не покрывает все периоды или минимумы хранения.',
  INVALID_RETENTION: 'Укажите хотя бы один уровень хранения от 1 до 100 000.',
  INVALID_REPLICA_SOURCE: 'Сначала настройте основную задачу. Проверьте источник и ID исходного репозитория.',
  REPLICA_NOT_INDEPENDENT: 'Для каждой копии нужны отдельный воркер и отдельный репозиторий.',
  NO_TRUSTED_SOURCE: 'В основной задаче пока нет доверенной точки.',
  REPLICA_CURRENT: 'В хранилище уже есть эта или более свежая точка.',
  VERIFY_OVERDUE: 'Проверка репозитория просрочена. Проверьте журнал воркера.',
  CATALOG_READ_FAILED: 'Не удалось получить полный каталог. Сохранены результаты предыдущей сверки.',
  STANDBY_UNAVAILABLE: 'Проверьте связь и разрешения запасного воркера.',
  STANDBY_UNTESTED: 'Нет актуального пробного восстановления на запасном воркере.',
  CERTIFICATE_EXPIRING: 'Проверьте срок действия цепочки TLS и обновите сертификаты.',
  HUB_EXPORT_FAILED: 'Не удалось экспортировать состояние Hub. Проверьте настройки, права и место на диске.',
  LOW_DISK_SPACE: 'Свободно не более 10% диска. Проверьте запас места.',
  DISK_FULL_SOON: 'При текущем расходе диска места осталось меньше чем на неделю.',
  WORKER_BACKLOG: 'На воркере накопилась очередь заданий или отчётов.',
  COMMAND_WAITING: 'Команда более пяти минут ожидает начала работы.',
  RUN_TIMEOUT: 'Срок операции превышен. Сверьте журнал воркера перед повтором.',
  BACKUP_OVERRUN: 'Копирование занимает больше интервала. Проверьте нагрузку и расписание.',
  CLOCK_SKEW: 'Часы воркера опережают Hub. Возраст копии рассчитан с поправкой.',
  PLAN_DIVERGED: 'Расписание воркера не совпадает с планом Hub. Владелец должен сверить и утвердить новую ревизию.',
  REPORT_QUARANTINED: 'Отчёт не соответствует каталогу. Сверьте журнал воркера и данные Hub.',
  WORKER_REMOVED: 'Воркер больше не зарегистрирован. Проверьте привязку задачи.',
  DELIVERY_UNCERTAIN: 'Доставка команды не подтверждена. Сверьте состояние цели и журнал воркера.',
  REVIEW_PREVIOUS_RUN: 'Исход прошлого запуска неизвестен. Нужна сверка владельцем перед повтором.',
  PROJECT_REQUIRED: 'Сначала выберите проект.',
  INVALID_PROJECT: 'Проверьте доступ к выбранному проекту.',
  PROJECT_MISMATCH: 'Проект в ответе не совпал с выбранным. Обновите панель.',
  INVALID_NAME: 'Используйте строчные латинские буквы, цифры, точку, дефис и подчёркивание.',
  INVALID_INTERVAL: 'Проверьте минимальный интервал и допустимый возраст копии.',
  STALE_REVISION: 'Задача уже изменена. Откройте её заново.',
  IMMUTABLE_BINDING: 'Нельзя изменить привязку существующей задачи.',
  FORBIDDEN: 'Для этой операции нет разрешения.',
  POLICY_NOT_ALLOWED: 'Воркер не разрешает такую политику.',
  WAITING_FOR_WORKER: 'Воркер ещё не подтвердил настройки задачи.',
  INCOMPLETE_SNAPSHOT: 'Часть файлов не прочитана. Снимок исключён из восстановления.',
  REPOSITORY_MISMATCH: 'Хранилище не совпало с зарегистрированным. Проверьте том.',
  STORAGE_FULL: 'В хранилище недостаточно места.',
  BACKUP_TOO_LARGE: 'Размер данных превышает лимит воркера. Проверьте состав источника.',
  STAGING_CLEANUP_FAILED: 'Проверьте временные файлы на воркере. Автоматическая очистка не удалась.',
  INVALID_SNAPSHOT: 'Снимок не найден или его метаданные не соответствуют задаче.',
  SOURCE_UNAVAILABLE: 'Источник недоступен. Проверьте путь, права и монтирование.',
  REPOSITORY_UNAVAILABLE: 'Хранилище недоступно. Проверьте адрес, том и подключение.',
  INTEGRITY_CHECK_FAILED: 'Проверка хранилища не прошла. Приостановите очистку и проверьте вторую копию.',
  RESTORE_CHECK_FAILED: 'Не удалось подтвердить ожидаемое содержимое восстановленной копии.',
  OUTCOME_UNKNOWN: 'Операция прервалась. Сверьте журнал и состояние цели перед повтором.',
  EXPORT_FAILED: 'Не удалось завершить экспорт базы. Предыдущие полные копии сохранены.',
  IMPORT_FAILED: 'Ошибка импорта. Проверьте целевую базу, роли и расширения.',
  REPOSITORY_LOCKED: 'Хранилище занято другой операцией.',
  WORKER_OFFLINE: 'Воркер перестал выходить на связь.',
  RECOVERY_POINT_TOO_OLD: 'Время последней полной копии превышает допустимый возраст.',
  REQUIRED_FILE_MISSING: 'Нет обязательного файла. Проверьте источник и монтирование.',
  TEST_OVERDUE: 'Пробное восстановление просрочено.',
  WORKER_REJECTED_POLICY: 'Локальные разрешения воркера изменились.',
  MONITOR_UNREACHABLE: 'Не удалось сообщить монитору об успешной копии.',
  TEST_NOT_ALLOWED: 'Не подходит цель или интервал пробного восстановления.',
  TARGET_NOT_EMPTY: 'Цель занята. Существующие данные оставлены без изменений.',
  INVALID_CREDENTIALS: 'Проверьте доступ к файлу секрета на сервере.',
  SNAPSHOT_NEEDS_REVIEW: 'После прерывания найден снимок. Требуется проверка оператора.',
  ALREADY_RUNNING: 'Такая операция уже выполняется.',
  TOO_FREQUENT: 'Подождите перед следующим запуском.',
  EXPIRED: 'Срок плана истёк. Сформируйте новый план.',
  NOT_FOUND: 'Объект не найден в этом проекте.',
  UNAUTHORIZED: 'Проверьте токен доступа.',
  NETWORK: 'Панель недоступна. Проверьте подключение.',
  TEST_CLEANUP_FAILED: 'Проверьте оставшуюся тестовую базу на воркере.',
}
export class RequestError extends Error {
  code: string
  constructor(code: string) {
    super(descriptions[code] || 'Код ошибки ' + code)
    this.code = code
  }
}
export type API = <T>(
  path: string,
  method?: string,
  body?: unknown,
  headers?: Record<string, string>,
  signal?: AbortSignal,
) => Promise<T>
export function api(token: string, onDemo: () => void, project: string): API {
  return async <T>(path: string, method = 'GET', body?: unknown, headers?: Record<string, string>, signal?: AbortSignal) => {
    const directory = path === 'projects' || path === 'summary'
    if (!directory && !project) throw new RequestError('PROJECT_REQUIRED')
    const res = await fetch('/v1/' + path, {
      method,
      cache: 'no-store',
      redirect: 'error',
      signal: signal ? AbortSignal.any([signal, AbortSignal.timeout(15000)]) : AbortSignal.timeout(15000),
      headers: {
        'Content-Type': 'application/json',
        'X-Backup-Hub': 'console',
        ...(token ? { Authorization: 'Bearer ' + token } : {}),
        ...headers,
        ...(directory ? {} : { 'X-Backup-Project': project }),
      },
      body: body === undefined ? undefined : JSON.stringify(body),
    }).catch(() => {
      throw new RequestError('NETWORK')
    })
    if (res.headers.get('X-Backup-Hub-Demo') === '1') onDemo()
    const value = await res.json().catch(() => {
      throw new RequestError('NETWORK')
    })
    if (!res.ok) throw new RequestError(value.code || 'NETWORK')
    if (
      (path === 'reliability' && (value?.project !== project || value.running?.some((r: Run) => r.project !== project))) ||
      path === 'status' &&
      (value?.project !== project || value.policies?.some((p: Plan) => p.project !== project))
    )
      throw new RequestError('PROJECT_MISMATCH')
    return value as T
  }
}

// Once the dialog owns a run, the most recent 100 in status are no longer
// authoritative for it. Never replace a terminal state by a stale list row.
export async function refreshRun(call: API, run: Run, signal: AbortSignal) {
  if (run.state !== 'queued' && run.state !== 'running' && run.code !== 'DELIVERY_UNCERTAIN') return run
  const next = await call<Run>('runs/' + encodeURIComponent(run.id), 'GET', undefined, undefined, signal)
  signal.throwIfAborted()
  if (next.project !== run.project || next.id !== run.id) throw new RequestError('PROJECT_MISMATCH')
  return next
}

export type StorageUsage = {
  kind: 'volume' | 'quota' | 'usage' | 'current-objects'
  at: string
  stale: boolean
  usedBytes: number
  totalBytes?: number
  availableBytes?: number
  daysLeft?: number
}
export type StorageStatus = {
  workerId: string
  pool?: string
  repositoryRefs: string[]
  backend: 'local' | 'rest' | 'sftp' | 's3' | 'mixed' | 'unknown'
  online: boolean
  policies: number
  fresh: number
  latestPointAt?: string
  usage?: StorageUsage
}
export type ProjectSummary = {
  workers?: number
  storage?: StorageStatus[]
  project: string
  policies: number
  fresh: number
  tested: number
  offline: number
  pending: number
  openIncidents: number
}
// Do not render a partial directory as an all-project total, or expose
// unexpected projects when the grant list has changed since sign-in.
export function checkSummary(projects: string[], rows: ProjectSummary[]) {
  const expected = new Set(projects)
  if (!Array.isArray(rows) || rows.some((row) => !expected.delete(row?.project)) || expected.size)
    throw new RequestError('PROJECT_MISMATCH')
  return rows
}
export type Space = {
  kind: 'state' | 'staging' | 'repository' | 'hub'
  ref?: string
  available: number
  total: number
  at: string
  daysLeft?: number
}
export type Reliability = {
  project: string
  now: string
  policies: {
    name: string
    maxAgeSeconds: number
    pointAgeSeconds?: number
    fresh: boolean
    testSeconds?: number
    restoreSeconds?: number
    restorePointAgeSeconds?: number
    replicaOf?: string
    copies?: { target: number; confirmed: number; at?: string; originRunId?: string }
    catalog?: {
      retention?: { target: Retention; covered: Retention; kept: number; outside: number }
      at: string
      matched: number
      missing: number
      minimumSnapshots: number
      minimumHistory?: string
      oldest?: string
      insufficient: boolean
    }
    standbyWorker?: string
    standbyAvailable: boolean
    standby?: Run
    standbyInterval?: string
  }[]
  workers: {
    workerId: string
    online: boolean
    observedAt?: string
    certificateExpiresAt?: string
    observation?: { pending: number; reports: number; spaces?: Space[] }
  }[]
  export: { enabled: boolean; failed: boolean; lastSuccess?: string; lastAttempt?: string }
  disk?: Space
  certificateExpiresAt?: string
  queued: number
  running: Run[]
  openIncidents: number
}
export function measurement(seconds?: number) {
  return seconds === undefined ? 'Нет данных' : seconds < 1 && seconds > 0 ? '< 1 с' : span(seconds)
}
export function capacity(volume: Space) {
  if (!volume.total) return { label: 'Нет данных', warning: false, forecast: 'Нет замера' }
  const days = volume.daysLeft
  return {
    label: size(volume.available) + ' из ' + size(volume.total),
    warning: volume.available <= volume.total / 10 || (days !== undefined && days < 7),
    forecast: days === undefined ? 'Нет прогноза' : days === 0 ? 'Осталось меньше суток' : `Осталось ≈ ${days} дн.`,
  }
}
export function snapshotStatus(r: Run) {
  if (r.missing) return 'Не найден'
  if (r.reviewReason) return 'Нужна проверка'
  return r.testedAt ? 'Проверено' : 'Без подтверждения'
}
