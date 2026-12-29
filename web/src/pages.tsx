import { useState } from 'react'
import { Dashboard } from './dashboard'
import { ReliabilityPanel } from './reliability'
import { Agent } from './agent'
import { Icon, Woodland } from './art'
import type { SymbolName } from './art'
import {
  age,
  elapsed,
  taskStatus,
  descriptions,
  freshness,
  kinds,
  period,
  size,
  span,
  states,
  tested,
  snapshotStatus,
  timestamp,
  utc,
  workerOnline,
} from './data'
import type { Incident, Overview, Run, Reliability, ProjectSummary } from './data'
import { Badge, Empty } from './dialogs'
import type { Open } from './dialogs'

export const pages = {
  summary: 'Общий обзор',
  overview: 'Обзор проекта',
  tasks: 'Задачи',
  snapshots: 'Снимки',
  history: 'Запуски',
  agent: 'Для агента',
  reliability: 'Надёжность',
  workers: 'Воркеры',
  pulse: 'Инциденты',
  alerts: 'Уведомления',
  audit: 'Аудит',
}
export type Page = keyof typeof pages
export type Audit = { project: string; revision?: number; at: string; actor: string; action: string; subject: string; detail?: string }
export type PageProps = { reliability?: Reliability; summary?: ProjectSummary[]; switchProject: (id: string) => void; data: Overview; open: Open; page: Page; list?: Run[]; audit?: Audit[]; incidents?: Incident[] }
type Section = Pick<PageProps, 'data' | 'open'> & { short?: boolean; search: string }

function BlockTitle({ title, href, count }: { title: string; href: Page; count?: number }) {
  return (
    <header className="blockTitle">
      <h2>
        {title}
        {count !== undefined && <span className="count">{count}</span>}
      </h2>
      <a href={'#' + href}>
        {href === 'tasks' ? 'Все задачи' : 'Все запуски'}
        <Icon name="arrow" size={16} />
      </a>
    </header>
  )
}
function Status({ data }: { data: Overview }) {
  const all = data.policies.length
  const current = data.policies.filter((p) => freshness(data, p) === 'fresh').length
  const checked = data.policies.filter((p) => tested(data, p)).length
  const online = data.workers.filter((w) => workerOnline(data, w)).length
  const incidents = data.incidents.filter((i) => !i.closed).length
  const pending = data.policies.some((p) => p.ackRevision !== p.revision)
  const ok =
    all > 0 && current === all && !incidents && online === data.workers.length && online > 0 && !pending
  const title = !all
    ? 'Настройте резервное копирование'
    : incidents
      ? 'Есть открытые инциденты'
      : online === 0 || online < data.workers.length
        ? 'Потеряна связь с воркером'
        : pending
          ? 'Ожидаем подтверждение воркера'
          : ok
            ? 'Все копии актуальны'
            : 'Не у всех задач есть свежая копия'
  return (
    <section className="summary" aria-label="Состояние резервных копий">
      <div className="summaryText">
        <h2>
          <span className={'signal ' + (ok ? 'good' : all ? 'warn' : 'active')}>
            <Icon name={ok ? 'check' : all ? 'warn' : 'plus'} size={19} />
          </span>
          {incidents > 0 ? (
            <a className="summaryLink" href="#pulse">
              Открытые инциденты · {incidents}
              <Icon name="arrow" size={18} />
            </a>
          ) : (
            title
          )}
        </h2>
        <Woodland />
        <div className="metrics">
          <a href="#tasks">
            <span>Свежие копии</span>
            <strong>
              {current} <small>из {all}</small>
            </strong>
          </a>
          <a href="#snapshots" title="Последние снимки, успешно развёрнутые в тестовой цели">
            <span>Тесты восстановления</span>
            <strong>
              {checked} <small>из {all}</small>
            </strong>
          </a>
          <a href="#workers">
            <span>Воркеры на связи</span>
            <strong>
              {online} <small>из {data.workers.length}</small>
            </strong>
          </a>
        </div>
      </div>
    </section>
  )
}
const matches = (search: string, ...fields: (string | undefined)[]) =>
  !search || fields.some((v) => v?.toLowerCase().includes(search))
function Tasks({ data, open, short, search }: Section) {
  const [attentionOnly, setAttention] = useState(false)
  const matching = data.policies
    .filter((p) => matches(search, p.name, p.workerId, p.sourceRef, p.repositoryRef))
    .map((plan) => ({ plan, status: taskStatus(data, plan) }))
  const attention = matching.filter(({ status }) => status.attention)
  const plans = attentionOnly ? attention : matching
  const writable = data.role !== 'viewer'
  return (
    <section className="card">
      {!short && (
        <div className="filters" role="group" aria-label="Состояние задач">
          <button
            className={!attentionOnly ? 'selected' : ''}
            onClick={() => setAttention(false)}
            aria-pressed={!attentionOnly}
          >
            Все <span>{matching.length}</span>
          </button>
          <button
            className={attentionOnly ? 'selected' : ''}
            onClick={() => setAttention(true)}
            aria-pressed={attentionOnly}
          >
            Требуют внимания <span>{attention.length}</span>
          </button>
        </div>
      )}
      {short && <BlockTitle title="Задачи" href="tasks" count={plans.length} />}
      {!plans.length ? (
        <Empty>
          {attentionOnly
            ? 'Нет задач, требующих внимания.'
            : search
              ? 'Задачи не найдены.'
              : writable
                ? 'Пока нет задач. Создайте задачу для разрешённого источника.'
                : 'В проекте пока нет задач.'}
        </Empty>
      ) : (
        <div className="tasks">
          <div className="gridRow heading">
            <span>Задача</span>
            <span>Интервал</span>
            <span>Последняя копия</span>
            <span>Тест восстановления</span>
            <span />
          </div>
          {plans.slice(0, short ? 5 : undefined).map(({ plan, status }) => {
            const g = data.workers
              .find((w) => w.workerId === plan.workerId)
              ?.grants.find((g) => g.sourceRef === plan.sourceRef && g.repositoryRef === plan.repositoryRef)
            const backup = data.latest[plan.name]?.backup
            const { pending, online, activeRun, incident, fresh } = status
            const condition = !online ? 'Нет связи' : pending ? 'Ожидает воркера' : incident ? 'Инцидент' : ''
            const check = tested(data, plan)
            const detail = () => open({ kind: 'detail', plan })
            return (
              <div key={plan.name} className="gridRow task">
                <button className="mainCell" onClick={detail}>
                  <span className={'tile ' + (g?.sourceKind === 'postgres' ? 'database' : 'folder')}>
                    <Icon name={g?.sourceKind === 'postgres' ? 'db' : 'folder'} />
                  </span>
                  <span>
                    <b>{plan.name}</b>
                    <small className={condition ? 'condition' : 'binding'}>
                      {condition || (
                        <>
                          <span title={plan.sourceRef}>{plan.sourceRef}</span>
                          <span aria-hidden="true">→</span>
                          <span title={plan.repositoryRef}>{plan.repositoryRef}</span>
                        </>
                      )}
                    </small>
                  </span>
                </button>
                <span className="interval">
                  <Icon name="clock" size={15} />
                  {span(period(plan.interval))}
                </span>
                <span className="point" title={utc(backup?.dataAt)}>
                  {activeRun ? (
                    <span className="progress">
                      <Icon name="refresh" size={14} />
                      {states[activeRun.state]}
                    </span>
                  ) : (
                    <span className={fresh === 'stale' ? 'overdue' : ''}>
                      <span
                        className={
                          'pip ' + (fresh === 'fresh' ? 'good' : fresh === 'stale' ? 'bad' : 'muted')
                        }
                      />
                      {fresh === 'stale' ? 'Просрочена' : backup ? age(data.now, backup.recoveryPointAt ?? backup.dataAt) : 'Нет копий'}
                    </span>
                  )}
                  {backup && (
                    <small>
                      {fresh === 'stale' || activeRun ? age(data.now, backup.recoveryPointAt ?? backup.dataAt) : size(backup.bytes)}
                    </small>
                  )}
                </span>
                <span
                  className={'check ' + (check ? 'checked' : 'subtle')}
                  title={check ? 'Развёрнут последний снимок' : 'Нет успешной проверки последнего снимка'}
                >
                  <Icon name={check ? 'shield' : 'clock'} size={17} />
                  {check ? 'Проверено' : plan.restoreTest ? 'Ожидается' : 'Нет теста'}
                </span>
                <div className="rowActions">
                  {writable && (
                    <button
                      className="icon play"
                      title={
                        activeRun
                          ? 'Копирование уже запрошено'
                          : pending
                            ? 'Дождитесь подтверждения воркера'
                            : 'Создать копию'
                      }
                      aria-label={'Создать копию ' + plan.name}
                      disabled={pending || !!activeRun}
                      onClick={() => open({ kind: 'execute', plan, action: 'backup' })}
                    >
                      <Icon name="play" size={17} />
                    </button>
                  )}
                  <button className="icon" aria-label={'Настройки ' + plan.name} onClick={detail}>
                    <Icon name="right" />
                  </button>
                </div>
              </div>
            )
          })}
        </div>
      )}
    </section>
  )
}

const icons: Record<Run['kind'], SymbolName> = {
  backup: 'archive',
  verify: 'shield',
  test: 'pulse',
  restore: 'history',
}
function Runs({ data, open, short, search, list }: { list?: Run[] } & Section) {
  const [kind, setKind] = useState('')
  const runs = list?.filter(
    (r) =>
      (!kind || r.kind === kind) &&
      matches(search, r.policy, r.workerId, r.id, r.snapshotId, r.code, states[r.state], kinds[r.kind]),
  )
  return (
    <section className="card">
      {short ? (
        <BlockTitle title="Последние запуски" href="history" />
      ) : (
        <div className="filters">
          <button aria-pressed={!kind} className={!kind ? 'selected' : ''} onClick={() => setKind('')}>
            Все
          </button>
          {Object.entries(kinds).map(([id, name]) => (
            <button
              key={id}
              aria-pressed={kind === id}
              onClick={() => setKind(id)}
              className={kind === id ? 'selected' : ''}
            >
              {name}
            </button>
          ))}
        </div>
      )}
      {!runs?.length ? (
        <Empty>
          {!runs ? 'Загрузка…' : search || kind ? 'По этому фильтру запусков нет.' : 'Пока нет запусков.'}
        </Empty>
      ) : (
        runs.slice(0, short ? 5 : undefined).map((r) => (
          <button key={r.id} className="run row" onClick={() => open({ kind: 'run', run: r })}>
            <span className={'tile ' + r.kind}>
              <Icon name={icons[r.kind]} size={18} />
            </span>
            <span className="runTitle">
              <b>{kinds[r.kind]}</b>
              <small>{r.policy}</small>
            </span>
            <span className="initiator">{r.trigger === 'replica' ? 'Репликация' : r.trigger === 'manual' ? 'По запросу' : r.trigger === 'standby' ? 'Запасной узел' : 'По расписанию'}</span>
            <span className="time" title={timestamp(r.requestedAt)}>
              {short ? age(data.now, r.requestedAt) : timestamp(r.requestedAt)}
              {r.finishedAt && <span className="runDuration"> · {elapsed(r)}</span>}
            </span>
            <Badge run={r} />
            <Icon name="right" size={16} />
          </button>
        ))
      )}
    </section>
  )
}
function Snapshots({ open, data, list, search }: Section & { list?: Run[] }) {
  const runs = list?.filter((r) => matches(search, r.policy, r.workerId, r.snapshotId, r.repositoryRef))
  return (
    <section className="card">
      {!runs?.length ? (
        <Empty>{!runs ? 'Загрузка…' : search ? 'Совпадений нет.' : 'Подтверждённых снимков пока нет.'}</Empty>
      ) : (
        runs.map((r) => {
          const checked = !!r.testedAt && !r.missing && !r.reviewReason
          return (
            <div className="snapshot row" key={r.id}>
              <button className="mainCell" onClick={() => open({ kind: 'run', run: r })}>
                <span className="tile folder">
                  <Icon name="snapshots" />
                </span>
                <span>
                  <b>{r.policy}</b>
                  <small>
                    <code>{r.snapshotId?.slice(0, 12)}</code>
                  </small>
                </span>
              </button>
              <span>
                <b>{utc(r.dataAt)}</b>
                <small>
                  {r.repositoryRef} · {size(r.bytes)}
                </small>
                {r.retention && <small>{r.retention.reasons.length ? 'В отборе хранения' : 'Вне отбора хранения'}</small>}
              </span>
              <span className={r.reviewReason || r.missing ? 'check condition' : checked ? 'check checked' : 'check subtle'} title={checked ? utc(r.testedAt) : undefined}>
                <Icon name={checked ? 'shield' : 'clock'} size={17} />
                {snapshotStatus(r)}
              </span>
              {data.role !== 'viewer' && (
                <button className="secondary" disabled={r.missing} onClick={() => open({ kind: 'restore', snapshot: r })}>
                  Восстановить
                </button>
              )}
            </div>
          )
        })
      )}
    </section>
  )
}
const delivery: Record<string, string> = {
  sent: 'Доставлено',
  queued: 'В очереди',
  retrying: 'Повторяем отправку',
  failed: 'Ошибка отправки',
  disabled: 'Выключено',
  pending: 'Ожидает отправки',
}
const protection: Record<string, string> = {
  standard: 'Обычный',
  'append-only': 'Только добавление',
  versioned: 'Версионирование',
}
export function Content({ data, open, page, list, audit, incidents, reliability, summary, switchProject }: PageProps) {
  const [query, setQuery] = useState('')
  const search = query.trim().toLowerCase()
  const props = { data, open, search }
  const n = data.notifications
  if (page === 'summary') return summary
    ? <Dashboard rows={summary} now={data.now} switchProject={switchProject} />
    : <Empty>Загружаем общий обзор…</Empty>
  if (page === 'reliability') return reliability && summary
    ? <ReliabilityPanel data={data} report={reliability} summary={summary} open={open} switchProject={switchProject} />
    : <Empty>Загружаем результаты проверок…</Empty>
  if (page === 'agent') return <Agent data={data} />
  if (page === 'overview')
    return (
      <>
        <Status data={data} />
        <Tasks {...props} short />
        <Runs {...props} short list={data.runs} />
      </>
    )
  if (page === 'workers')
    return (
      <>
        <p className="note">
          Воркер сообщает доступные ресурсы и заявленный режим защиты. Права хранилища проверяются отдельно.
        </p>
        {!data.workers.length && (
          <section className="card">
            <Empty>Пока ни один воркер не передал свои разрешения.</Empty>
          </section>
        )}
        {data.workers.map((w) => (
          <section className="card" key={w.workerId}>
            <header className="blockTitle">
              <h2>
                <Icon name="workers" />
                {w.workerId}
              </h2>
              <span className={'badge ' + (workerOnline(data, w) ? 'good' : 'bad')}>
                <span className="pip" />
                {workerOnline(data, w) ? 'На связи' : 'Нет связи'}
              </span>
            </header>
            <div className="caption">Последний контакт · {timestamp(w.lastSeen)}</div>
            {!w.grants.length && <Empty>Нет разрешённых источников.</Empty>}
            {w.grants.map((g, i) => (
              <div className="row grant" key={i}>
                <span>
                  <b>
                    {g.sourceRef} → {g.repositoryRef}
                  </b>
                  <small>
                    {g.sourceKind === 'files' ? 'Файлы' : 'PostgreSQL'} · {g.backend}
                  </small>
                </span>
                <span>
                  {protection[g.protection] ?? g.protection}
                  <small>
                    {g.restoreOnly ? 'Только восстановление' : 'Интервал от ' + span(period(g.minInterval))}
                  </small>
                </span>
                <span>
                  Цели<small>{g.targets.map((t) => t.ref).join(', ') || 'Нет'}</small>
                </span>
                <span>
                  Монитор · {g.monitored ? 'есть' : 'нет'}
                  <small>{g.maxBytes ? 'Лимит ' + size(g.maxBytes) : 'Без лимита копии'}</small>
                </span>
              </div>
            ))}
          </section>
        ))}
      </>
    )
  if (page === 'pulse')
    return (
      <section className="card">
        {!incidents && <Empty>Загрузка…</Empty>}
        {incidents?.length === 0 && (
          <div className="quietState">
            <span className="tile good">
              <Icon name="shield" size={26} />
            </span>
            <h2>Инцидентов пока нет</h2>
            <p>Здесь появятся предупреждения о просроченных копиях, ошибках и потере связи с воркерами.</p>
            <a href="#history">
              Посмотреть запуски <Icon name="arrow" size={15} />
            </a>
          </div>
        )}
        {incidents?.map((i) => (
          <div key={i.id} className="event row">
            <span>
              <b>{i.subject}</b>
              <small>
                {timestamp(i.opened)} · Событий {i.count}
              </small>
            </span>
            <span>
              {descriptions[i.code] || i.code}
              <small>
                {i.kind} · {i.id}
              </small>
            </span>
            <span>
              Telegram<small>{delivery[i.delivery] ?? i.delivery}</small>
            </span>
            <span className={'badge ' + (i.closed ? 'good' : 'bad')}>{i.closed ? 'Закрыт' : 'Открыт'}</span>
          </div>
        ))}
      </section>
    )
  if (page === 'alerts')
    return (
      <section className="card">
        <header className="blockTitle">
          <h2>
            <Icon name="send" />
            Telegram
          </h2>
          <span className={'badge ' + (n.configured ? 'active' : 'muted')}>
            {n.configured ? 'Настроен' : 'Не настроен'}
          </span>
        </header>
        <div className="info">
          {n.configured ? (
            <>
              <p>
                Профиль <b>{n.id}</b>. Доставка сообщений идёт через очередь панели.
              </p>
              {n.last?.state ? (
                <p>
                  Последняя попытка · {timestamp(n.last.at)} · {delivery[n.last.state] ?? n.last.state}{' '}
                  {n.last.code}
                </p>
              ) : (
                <p>Отправок пока нет.</p>
              )}
              {data.role === 'owner' && (
                <button className="primary" onClick={() => open({ kind: 'notify' })}>
                  Проверить отправку
                </button>
              )}
            </>
          ) : (
            <p>
              Для этого проекта нет профиля. Владельцу нужно указать чат и файл токена бота в конфигурации
              Hub.
            </p>
          )}
          <p className="subtle">
            Бот сообщает о проблемах и восстановлении работы. Если сама панель недоступна, для тревог
            потребуется независимый монитор.
          </p>
        </div>
      </section>
    )
  return (
    <>
      <div className="tools">
        <label className="search">
          <Icon name="search" size={18} />
          <input
            type="search"
            aria-label="Поиск"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder={page === 'snapshots' ? 'Задача или ID снимка' : 'Поиск'}
          />
        </label>
        {page !== 'tasks' && (
          <span className="subtle">
            {page === 'audit' ? 'Последние 250 записей' : 'Поиск на странице · до 500 записей'}
          </span>
        )}
      </div>
      {page === 'tasks' ? (
        <Tasks {...props} />
      ) : page === 'snapshots' ? (
        <Snapshots {...props} list={list} />
      ) : page === 'history' ? (
        <Runs {...props} list={list} />
      ) : (
        <section className="card">
          {!audit ? (
            <Empty>Загрузка…</Empty>
          ) : (
            audit
              .filter((r) => matches(search, r.action, r.actor, r.subject, r.detail))
              .map((r, i) => (
                <div className="audit row" key={i}>
                  <span>
                    {timestamp(r.at)}
                    <small>{r.actor} · {r.project}</small>
                  </span>
                  <b>{r.action}{r.revision && <small>Ревизия {r.revision}</small>}</b>
                  <span>
                    {r.subject}
                    <small>{r.detail}</small>
                  </span>
                </div>
              ))
          )}
          {audit && !audit.some((r) => matches(search, r.action, r.actor, r.subject, r.detail)) && (
            <Empty>Записей нет.</Empty>
          )}
        </section>
      )}
    </>
  )
}
