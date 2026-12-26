import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { Icon } from './art'
import { calendar, levels, profileOf, profiles, selection, tiers } from './retention'
import type { Profile, Retention } from './retention'
import {
  age,
  choices,
  descriptions,
  elapsed,
  kinds,
  period,
  size,
  span,
  states,
  taskStatus,
  utc,
  refreshRun,
  timestamp,
} from './data'
import type { API, Operation, Overview, Policy, PolicyPreview, Preview, Run } from './data'

export type Open = (op: Operation | null) => void
type Context = { data: Overview; call: API; open: Open; refresh: () => void; notice: (s: string) => void }
type ActionProps = Context & { op: Operation }

export function Badge({ run }: { run: Run }) {
  if (run.missing || run.reviewReason) return <span className="badge warn">{run.missing ? 'Не найден' : 'Нужна проверка'}</span>
  const tone =
    run.state === 'succeeded' ? 'good' : run.state === 'running' || run.state === 'queued' ? 'active' : 'bad'
  return (
    <span className={'badge ' + tone} data-state={run.state}>
      {run.state === 'running' ? <Icon name="refresh" size={13} /> : <span className="pip" />}
      {run.progress ? run.progress.percent + ' %' : states[run.state]}
    </span>
  )
}
export function Empty({ children }: { children: React.ReactNode }) {
  return <div className="empty">{children}</div>
}
function Field({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <div className="pair">
      <dt>{title}</dt>
      <dd>{children}</dd>
    </div>
  )
}
function Copy({ value }: { value: string }) {
  const [copied, set] = useState<'idle' | 'copied' | 'select'>('idle')
  const text = useRef<HTMLElement>(null)
  return (
    <button
      className="copy"
      title={copied === 'copied' ? 'Скопировано' : 'Скопировать значение'}
      onClick={async () => {
        try {
          await navigator.clipboard.writeText(value)
          set('copied')
        } catch {
          set('select')
          if (text.current) window.getSelection()?.selectAllChildren(text.current)
        }
      }}
    >
      <code ref={text}>{value}</code>
      <Icon name={copied === 'copied' ? 'check' : 'copy'} size={16} />
      <span className="sr" role="status">
        {copied === 'copied'
          ? 'Скопировано'
          : copied === 'select'
            ? 'Скопируйте выделенное значение'
            : 'Скопировать значение'}
      </span>
    </button>
  )
}

function Info({ data, op, open, call }: ActionProps) {
  const [detail, setDetail] = useState(op.kind === 'run' ? op.run : undefined)
  const [error, setError] = useState('')
  useEffect(() => {
    if (!detail || detail.project !== data.project) return
    const controller = new AbortController()
    let timer: number
    async function poll(run: Run) {
      try {
        const next = await refreshRun(call, run, controller.signal)
        if (controller.signal.aborted || next === run) return
        setError('')
        setDetail(next)
        run = next
      } catch (e) {
        if (controller.signal.aborted) return
        setError((e as Error).message)
      }
      timer = window.setTimeout(() => void poll(run), 5000)
    }
    void poll(detail)
    return () => {
      controller.abort()
      window.clearTimeout(timer)
    }
  }, [call, data.project, op])
  if (op.kind === 'run' && detail) {
    const run = detail
    return (
      <>
        <div className="sheetTitle">
          <b>{run.policy}</b>
          <Badge run={run} />
        </div>
        {error && <p className="message error" role="alert">{error} Статус запуска не обновлён.</p>}
        {run.missing && <div className="message error">{descriptions.SNAPSHOT_MISSING}</div>}
        {run.reviewReason && <div className="message warn">{descriptions[run.reviewReason]}</div>}
        {run.progress && (
          <div className="operationProgress">
            <progress aria-label="Ход операции restic" max={100} value={run.progress.percent} />
            <small>
              {size(run.progress.bytesDone)} {run.progress.bytesTotal > 0 && `из ${size(run.progress.bytesTotal)}`}
              {run.progress.bytesPerSecond && ` · ${size(run.progress.bytesPerSecond)}/с`}
              {run.progress.secondsRemaining && ` · ещё ≈ ${span(run.progress.secondsRemaining)}`}
            </small>
            <small>Замер restic · {utc(run.progress.at)}</small>
          </div>
        )}
        {run.code && <div className="message error">{descriptions[run.code] || run.code}</div>}
        <dl>
          <Field title="Операция">{kinds[run.kind]}</Field>
          <Field title="Запуск">
            <Copy value={run.id} />
          </Field>
          <Field title="Инициатор">{run.trigger === 'replica' ? 'Репликация' : run.trigger === 'manual' ? 'По запросу' : run.trigger === 'standby' ? 'Тест запасного узла' : 'Расписание'}</Field>
          <Field title="Воркер">{run.workerId}</Field>
          <Field title="Хранилище">{run.repositoryRef}</Field>
          {run.replicaOf && <Field title="Основная задача">{run.replicaOf}</Field>}
          {run.origin && <Field title="Исходный снимок"><Copy value={run.origin.snapshotId} /></Field>}
          {run.retention && <Field title="Последний отбор">{selection(run.retention.reasons)}</Field>}
          {run.targetRef && <Field title="Цель">{run.targetRef}</Field>}
          <Field title="Начало">{timestamp(run.startedAt)}</Field>
          <Field title="Завершение">{timestamp(run.finishedAt)}</Field>
          {run.finishedAt && <Field title="Длительность">{elapsed(run)}</Field>}
          {run.kind === 'verify' && <Field title="Объём проверки">Все данные репозитория</Field>}
          {run.snapshotId && (
            <Field title="Снимок">
              <Copy value={run.snapshotId} />
            </Field>
          )}
          {run.dataAt && <Field title="Состояние данных">{utc(run.dataAt)}</Field>}
          {run.files > 0 && (
            <Field title="Файлы и объём">
              {run.files} · {size(run.bytes)}
            </Field>
          )}
        </dl>
        {run.state === 'succeeded' && run.kind === 'backup' && run.snapshotId && !run.missing && data.role !== 'viewer' && (
          <footer>
            <button className="primary" onClick={() => open({ kind: 'restore', snapshot: run })}>
              Восстановить из снимка
            </button>
          </footer>
        )}
      </>
    )
  }
  if (op.kind !== 'detail') return null
  const p = data.policies.find((p) => p.name === op.plan.name) ?? op.plan
  const ok = data.latest[p.name]
  const { activeRun, pending } = taskStatus(data, p)
  const worker = data.workers.find((w) => w.workerId === p.workerId)
  const grant = worker?.grants.find((g) => g.sourceRef === p.sourceRef && g.repositoryRef === p.repositoryRef)
  return (
    <>
      <div className="sheetTitle">
        <b>{p.name}</b>
        <span className="subtle">Версия {p.revision}</span>
      </div>
      <dl>
        <Field title="Источник">{p.sourceRef}</Field>
        <Field title="Хранилище">{p.repositoryRef}</Field>
        <Field title="Воркер">{p.workerId}</Field>
        <Field title="Настройки">
          {p.ackRevision === p.revision ? 'Приняты воркером' : 'Ожидают подтверждения'}
        </Field>
        <Field title="Интервал">{span(period(p.interval))}</Field>
        <Field title="Предельный возраст">{span(period(p.maxRecoveryPointAge))}</Field>
        {p.replicaOf && <Field title="Реплика задачи">{p.replicaOf}</Field>}
        <Field title="Профиль хранения">{p.retentionRef}</Field>
        <Field title="Отбор точек (UTC)">{calendar(p.retention)}</Field>
        <Field title="Полное чтение">{grant?.verifyInterval ? span(period(grant.verifyInterval)) : 'Вручную'}</Field>
        <Field title="Минимум снимков">{grant?.minimumSnapshots ?? 'Не задан'}</Field>
        <Field title="Глубина истории">{grant?.minimumHistory ? span(period(grant.minimumHistory)) : 'Не задана'}</Field>
        <Field title="Лимит копии">{grant?.maxBytes ? size(grant.maxBytes) : 'Не задан'}</Field>
        <Field title="Внешний монитор">{grant?.monitored ? 'Подключён' : 'Нет'}</Field>
        <Field title="Последняя копия">{utc(ok?.backup?.dataAt)}</Field>
        <Field title="Проверка целостности">{timestamp(ok?.verify?.finishedAt)}</Field>
        <Field title="Пробное восстановление">{timestamp(ok?.test?.finishedAt)}</Field>
      </dl>
      {data.role !== 'viewer' && (
        <footer className="actions">
          <button className="secondary" onClick={() => open({ kind: 'policy', plan: p })}>
            <Icon name="edit" size={16} />
            Изменить
          </button>
          <button
            className="secondary"
            disabled={pending}
            onClick={() => open({ kind: 'execute', plan: p, action: 'verify' })}
          >
            Проверить хранилище
          </button>
          <button
            className="primary"
            disabled={pending || !!activeRun}
            onClick={() => open({ kind: 'execute', plan: p, action: 'backup' })}
          >
            {p.replicaOf ? 'Обновить реплику' : 'Создать копию'}
          </button>
        </footer>
      )}
    </>
  )
}

function Duration({
  label,
  value,
  onChange,
}: {
  label: string
  value: string
  onChange: (s: string) => void
}) {
  const unit = value.slice(-1)
  const number = value.replace(/\D/g, '')
  const update = (n: string, u: string) => onChange((u === 'D' ? 'P' : 'PT') + n + u)
  return (
    <fieldset className="duration">
      <legend>{label}</legend>
      <div>
        <input
          type="number"
          min="1"
          max={unit === 'D' ? 3650 : 999999}
          aria-label={label}
          value={number}
          onChange={(e) => update(e.target.value, unit)}
          required
        />
        <select
          aria-label={'Единица времени · ' + label}
          value={unit}
          onChange={(e) => update(number, e.target.value)}
        >
          <option value="M">мин</option>
          <option value="H">ч</option>
          <option value="D">дн.</option>
          {unit === 'S' && <option value="S">с</option>}
        </select>
      </div>
    </fieldset>
  )
}
type Execute = (action: () => Promise<void>) => void
type FormProps = ActionProps & {
  execute: Execute
  busy: boolean
  dialog: React.RefObject<HTMLDialogElement | null>
}

// The previous step can be scrolled to the submit button on a small screen.
// Read the new step from its heading and never focus its confirmation action.
function usePreview<T>(dialog: FormProps['dialog']) {
  const [preview, setPreview] = useState<T>()
  useLayoutEffect(() => {
    const el = dialog.current
    if (!el?.open) return
    el.scrollTop = 0
    el.querySelector('h2')?.focus({ preventScroll: true })
  }, [dialog, preview])
  return [preview, setPreview] as const
}

function PolicyForm({ op, data, call, open, notice, refresh, execute, busy, dialog }: FormProps) {
  const prev = op.kind === 'policy' ? op.plan : undefined
  const options = data.workers.flatMap((w) =>
    w.grants
      .filter(
        (g) =>
          !g.restoreOnly &&
          (prev
            ? prev.workerId === w.workerId &&
              prev.sourceRef === g.sourceRef &&
              prev.repositoryRef === g.repositoryRef
            : !data.policies.some((p) => p.sourceRef === g.sourceRef && p.repositoryRef === g.repositoryRef)),
      )
      .map((g) => ({ ...g, workerId: w.workerId })),
  )
  const resource = (o: (typeof options)[number]) =>
    [o.workerId, o.sourceRef, o.repositoryId, o.repositoryRef, o.sourceKind, o.retentionRef, o.replicaOf, o.originRepositoryId].join('/')
  const [source, setSource] = useState(() => (options.length ? resource(options[0]) : ''))
  const [name, setName] = useState(prev?.name ?? '')
  const [interval, setInterval] = useState(prev?.interval ?? 'PT6H')
  const [ageLimit, setAgeLimit] = useState(prev?.maxRecoveryPointAge ?? 'PT8H')
  const [test, setTest] = useState(prev?.restoreTest?.targetRef ?? '')
  const [testInterval, setTestInterval] = useState(prev?.restoreTest?.interval ?? 'P7D')
  const [profile, setProfile] = useState<Profile>(() => profileOf(prev?.retention))
  const [custom, setCustom] = useState<Retention>(prev?.retention ?? profiles.gfs.value)
  const retention = profile === 'custom' ? custom : profiles[profile].value
  const [preview, setPreview] = usePreview<PolicyPreview>(dialog)
  const g = options.find((o) => resource(o) === source)
  if (!g)
    return (
      <Empty>
        Нет свободной разрешённой пары источника и хранилища. Проверьте правила на воркере и дождитесь
        синхронизации.
      </Empty>
    )
  const pick = (id: string) => {
    setSource(id)
    setTest('')
  }
  const tests = g.targets.filter((t) => t.purpose === 'test')
  const value: Policy = {
    apiVersion: 'backup-hub/v1',
    name,
    project: data.project,
    sourceRef: g.sourceRef,
    repositoryRef: g.repositoryRef,
    retentionRef: g.retentionRef,
    replicaOf: g.replicaOf,
    retention,
    interval,
    maxRecoveryPointAge: ageLimit,
    ...(test ? { restoreTest: { targetRef: test, interval: testInterval } } : {}),
  }
  const submit = async () => {
    if (!preview) {
      const next = await call<PolicyPreview>('policies/preview', 'POST', value)
      if (next.changed && next.expectedRevision !== (prev?.revision ?? 0))
        throw new Error(descriptions.STALE_REVISION)
      setPreview(next)
      return
    }
    if (
      preview.next.sourceRef !== g.sourceRef ||
      preview.next.repositoryId !== g.repositoryId ||
      preview.next.repositoryRef !== g.repositoryRef ||
      preview.next.replicaOf !== g.replicaOf ||
      preview.next.originRepositoryId !== g.originRepositoryId ||
      preview.next.workerId !== g.workerId
    )
      throw new Error('Доступные ресурсы изменились. Перепроверьте задачу.')
    await call('policies/' + data.project + '/' + name, 'PUT', value, {
      'If-Match': '"' + preview.previewToken + '"',
    })
    notice('Задача сохранена. Ожидаем подтверждение воркера.')
    open(null)
    refresh()
  }
  if (preview)
    return (
      <>
        <div className="message" role="status">
          {preview.changed ? 'Перед сохранением проверьте настройки.' : 'Изменений нет.'}
        </div>
        <dl>
          <Field title="Задача">{name}</Field>
          <Field title="Воркер">{preview.next.workerId}</Field>
          <Field title="ID хранилища"><Copy value={preview.next.repositoryId} /></Field>
          <Field title="Ревизия">{preview.next.revision}</Field>
          <Field title="Копирование">
            {g.sourceRef} → {g.repositoryRef}
          </Field>
          <Field title="Интервал">
            {prev && prev.interval !== interval ? span(period(prev.interval)) + ' → ' : ''}
            {span(period(interval))}
          </Field>
          <Field title="Предельный возраст">{span(period(ageLimit))}</Field>
          {g.replicaOf && <Field title="Реплика задачи">{g.replicaOf}</Field>}
          {g.originRepositoryId && <Field title="ID источника"><Copy value={g.originRepositoryId} /></Field>}
          <Field title="Профиль хранения">{g.retentionRef}</Field>
          <Field title="Отбор точек (UTC)">{calendar(preview.next.retention)}</Field>
          <Field title="Пробное восстановление">
            {test ? test + ' каждые ' + span(period(testInterval)) : 'Выключено'}
          </Field>
        </dl>
        <footer>
          <button className="secondary" disabled={busy} onClick={() => setPreview(undefined)}>
            Назад
          </button>
          <button disabled={busy || !preview.changed} className="primary" onClick={() => execute(submit)}>
            Сохранить задачу
          </button>
        </footer>
      </>
    )
  return (
    <form
      inert={busy}
      onSubmit={(e) => {
        e.preventDefault()
        execute(submit)
      }}
    >
      <label>
        Название задачи
        <input
          data-initial-focus
          value={name}
          onChange={(e) => setName(e.target.value)}
          placeholder="orders-daily"
          required
          maxLength={63}
          pattern="[a-z0-9][a-z0-9._\x2d]*"
          disabled={!!prev}
        />
        <small>Строчные латинские буквы, цифры, точка, дефис и подчёркивание.</small>
      </label>
      <label>
        Источник и хранилище
        <select value={source} onChange={(e) => pick(e.target.value)} disabled={!!prev}>
          {options.map((opt) => (
            <option value={resource(opt)} key={resource(opt)}>
              {opt.replicaOf ? `Реплика ${opt.replicaOf}` : opt.sourceRef} → {opt.repositoryRef} ({opt.backend}, {opt.workerId})
            </option>
          ))}
        </select>
        <small>
          {g.replicaOf && `Перенос последней доверенной точки задачи ${g.replicaOf}. `}
          Профиль хранения {g.retentionRef}. Интервал от {span(period(g.minInterval))}.
        </small>
      </label>
      <div className="formGrid">
        <Duration label="Интервал" value={interval} onChange={setInterval} />
        <Duration label="Предельный возраст" value={ageLimit} onChange={setAgeLimit} />
      </div>
      <label>
        Отбор точек хранения
        <select value={profile} onChange={(e) => {
          if (retention && profile !== 'custom') setCustom(retention)
          setProfile(e.target.value as Profile)
        }}>
          {Object.entries(profiles).map(([key, option]) => <option key={key} value={key}>{option.label}</option>)}
          <option value="custom">Свой календарь</option>
        </select>
        <small>Отбор после полной сверки с restic. Минимумы владельца сохраняются. Удаления нет.</small>
      </label>
      {profile === 'custom' && (
        <fieldset className="calendarGrid">
          <legend>Количество точек по периодам UTC · 0 отключает уровень</legend>
          {levels.map((k) => <label key={k}>
            {tiers[k]}
            <input type="number" min={0} max={100000} value={custom[k] ?? ''}
              placeholder="0" onChange={(e) => setCustom({ ...custom, [k]: e.target.value === '' ? undefined : Number(e.target.value) })} />
          </label>)}
        </fieldset>
      )}
      <label>
        Пробное восстановление
        <select value={test} onChange={(e) => setTest(e.target.value)}>
          <option value="">Выключено</option>
          {tests.map((t) => (
            <option key={t.ref}>{t.ref}</option>
          ))}
        </select>
      </label>
      {test && <Duration label="Интервал проверки" value={testInterval} onChange={setTestInterval} />}
      <footer>
        <button type="button" disabled={busy} className="secondary" onClick={() => open(null)}>
          Отмена
        </button>
        <button className="primary" disabled={busy}>
          Проверить план
        </button>
      </footer>
    </form>
  )
}

function RestoreForm({ op, data, call, open, refresh, execute, busy, dialog }: FormProps) {
  const id = (target: ReturnType<typeof choices>[number]) =>
    [target.workerId, target.ref, target.purpose].join('/')
  const [selection, choose] = useState(() => {
    const list = op.kind === 'restore' ? choices(data, op.snapshot) : []
    const target = list.find((t) => t.online && t.purpose === 'test') ?? list.find((t) => t.online) ?? list[0]
    return target ? id(target) : ''
  })
  const [preview, setPreview] = usePreview<Preview>(dialog)
  if (op.kind !== 'restore') return null
  const s = op.snapshot
  const targets = choices(data, s)
  const target = targets.find((t) => id(t) === selection)
  const expired = !!preview && Date.parse(preview.run.expiresAt) <= Date.parse(data.now)
  const submit = async () => {
    if (!preview) {
      if (!target?.online) return
      const p = await call<Preview>('restores/preview', 'POST', {
        policy: s.policy,
        snapshotId: s.snapshotId,
        workerId: target.workerId,
        targetRef: target.ref,
      })
      if (
        p.run.project !== data.project ||
        s.project !== data.project ||
        p.run.snapshotId !== s.snapshotId ||
        p.run.workerId !== target.workerId ||
        p.run.targetRef !== target.ref ||
        p.run.repositoryId !== s.repositoryId ||
        p.run.kind !== (target.purpose === 'test' ? 'test' : 'restore')
      ) {
        throw new Error('Цель изменилась. Заново проверьте доступные ресурсы.')
      }
      setPreview(p)
      return
    }
    if (
      expired ||
      !target?.online ||
      target.ref !== preview.run.targetRef ||
      target.workerId !== preview.run.workerId ||
      preview.run.kind !== (target.purpose === 'test' ? 'test' : 'restore')
    )
      throw new Error('Подготовьте новый план для доступной цели.')
    const run = await call<Run>('restores/' + preview.id + '/execute', 'POST')
    open({ kind: 'run', run })
    refresh()
  }
  return (
    <>
      <div className="message">
        Данные будут развёрнуты в новой цели. Рабочее приложение продолжит использовать текущие данные.
      </div>
      {s.reviewReason && <div className="message warn">{descriptions[s.reviewReason]}</div>}
      <dl>
        <Field title="Задача">{s.policy}</Field>
        <Field title="Снимок">
          <Copy value={s.snapshotId!} />
        </Field>
        <Field title="Данные на">
          {utc(s.dataAt)}
          {s.dataAt && <Copy value={s.dataAt} />}
        </Field>
        {s.recoveryPointAt && <Field title="С учётом расхождения часов">{utc(s.recoveryPointAt)}</Field>}
        <Field title="Возраст снимка">{age(data.now, s.recoveryPointAt ?? s.dataAt)}</Field>
        <Field title="Размер">{size(s.bytes)}</Field>
        {preview && (
          <>
            <Field title="Воркер">{preview.run.workerId}</Field>
            <Field title="Цель">{preview.run.targetRef}</Field>
            <Field title="Режим">
              {preview.run.kind === 'test' ? 'Тест с очисткой' : 'Сохранить результат'}
            </Field>
            <Field title="Действует до">
              {utc(preview.run.expiresAt)}
              <Copy value={preview.run.expiresAt} />
            </Field>
          </>
        )}
      </dl>
      {!preview &&
        (targets.length ? (
          <fieldset className="targetChoices" disabled={busy}>
            <legend>Куда восстановить</legend>
            {targets.map((t) => (
              <label key={id(t)} className="targetOption">
                <input
                  type="radio"
                  name="restore-target"
                  value={id(t)}
                  checked={selection === id(t)}
                  onChange={() => choose(id(t))}
                  disabled={!t.online}
                />
                <span>
                  <b>{t.ref}</b> · {t.workerId}
                  <small>
                    {t.purpose === 'test'
                      ? 'Временная проверка с очисткой'
                      : 'Сохранить в новой изолированной цели'}
                    {!t.online ? ' · Нет связи' : ''}
                  </small>
                </span>
              </label>
            ))}
          </fieldset>
        ) : (
          <Empty>Нет разрешённой цели для этого снимка.</Empty>
        ))}
      {preview && (
        <div className="message warn" role="status">
          {preview.run.kind === 'test'
            ? 'Временная копия будет удалена после проверки.'
            : 'Восстановленная копия останется на выбранном узле.'}{' '}
          Изменения после создания снимка в неё не попадут. Возможная потеря данных на момент плана —{' '}
          {span(preview.dataLossWindowSeconds)}.
        </div>
      )}
      {preview && (expired || !target?.online) && (
        <p className="message error" role="alert">
          {expired
            ? 'План устарел. Вернитесь назад и подготовьте новый.'
            : 'Цель недоступна. Вернитесь к выбору цели.'}
        </p>
      )}
      <footer>
        <button
          className="secondary"
          disabled={busy}
          onClick={() => (preview ? setPreview(undefined) : open(null))}
        >
          {preview ? 'Назад' : 'Отмена'}
        </button>
        <button
          disabled={busy || !target?.online || expired}
          className="primary"
          onClick={() => execute(submit)}
        >
          {preview
            ? preview.run.kind === 'test'
              ? 'Запустить тест'
              : 'Восстановить копию'
            : 'Подготовить план'}
        </button>
      </footer>
    </>
  )
}

export function Sheet(props: ActionProps) {
  const { op, open: change, notice, call, refresh } = props
  const ref = useRef<HTMLDialogElement>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [key] = useState(() => crypto.randomUUID())
  useLayoutEffect(() => {
    const el = ref.current!
    el.showModal()
    el.querySelector<HTMLInputElement>('[data-initial-focus]:enabled')?.focus()
    return () => el.close()
  }, [])
  // Close natively at once to release focus. Keep the closing frame only
  // while its CSS transitions run, without a timer or a stale callback.
  const open: Open = (next) => {
    const el = ref.current
    if (!el?.open) return
    if (next) {
      change(next)
      return
    }
    el.close()
    const animations = el.getAnimations()
    if (!animations.length) return change(null)
    void Promise.allSettled(animations.map((a) => a.finished)).then(() => {
      if (ref.current === el && !el.open) change(null)
    })
  }
  const execute: Execute = async (action) => {
    if (busy) return
    setBusy(true)
    setError('')
    try {
      await action()
    } catch (e) {
      setError((e as Error).message)
    } finally {
      setBusy(false)
    }
  }
  const submit = async () => {
    if (op.kind === 'execute') {
      const run = await call<Run>(
        'runs',
        'POST',
        { policy: op.plan.name, kind: op.action },
        { 'Idempotency-Key': key },
      )
      open({ kind: 'run', run })
      refresh()
    } else if (op.kind === 'notify') {
      await call('notification-profiles/' + props.data.notifications.id + '/test', 'POST')
      notice('Тестовое сообщение добавлено в очередь.')
      open(null)
      refresh()
    }
  }
  const title =
    op.kind === 'policy'
      ? op.plan
        ? 'Изменить задачу'
        : 'Новая задача'
      : op.kind === 'detail'
        ? 'Настройки задачи'
        : op.kind === 'run'
          ? 'Детали запуска'
          : op.kind === 'restore'
            ? 'Восстановление'
            : op.kind === 'notify'
              ? 'Проверить Telegram'
              : op.action === 'backup'
                ? op.plan.replicaOf ? 'Обновить реплику' : 'Создать копию'
                : 'Проверить целостность'
  const form = { ...props, open, busy, execute, dialog: ref }
  return (
    <dialog
      className="sheet"
      ref={ref}
      aria-labelledby="sheet-title"
      aria-describedby="sheet-project"
      aria-busy={busy}
      onCancel={(e) => {
        e.preventDefault()
        if (!busy) open(null)
      }}
      onClick={(e) => {
        if (e.target === ref.current && !busy) open(null)
      }}
    >
      <section>
        <header>
          <div>
            <h2 id="sheet-title" tabIndex={-1}>
              <Icon
                name={
                  op.kind === 'policy'
                    ? 'tasks'
                    : op.kind === 'notify'
                      ? 'send'
                      : op.kind === 'restore'
                        ? 'history'
                        : op.kind === 'detail'
                          ? 'folder'
                          : op.kind === 'run'
                            ? 'pulse'
                            : op.action === 'verify'
                              ? 'shield'
                              : 'archive'
                }
                size={21}
              />
              {title}
            </h2>
            <small id="sheet-project">Проект · {props.data.project}</small>
          </div>
          <button className="icon" aria-label="Закрыть окно" disabled={busy} onClick={() => open(null)}>
            <Icon name="close" />
          </button>
        </header>
        {op.kind === 'policy' ? (
          <PolicyForm {...form} />
        ) : op.kind === 'restore' ? (
          <RestoreForm {...form} />
        ) : op.kind === 'notify' || op.kind === 'execute' ? (
          <>
            {op.kind === 'execute' ? (
              <>
                <p>
                  Задача <b>{op.plan.name}</b> на воркере <b>{op.plan.workerId}</b>.
                </p>
                <p>
                  {op.action === 'backup'
                    ? op.plan.replicaOf
                      ? `Последняя доверенная точка задачи ${op.plan.replicaOf} будет перенесена в ${op.plan.repositoryRef}. Повторного чтения живых данных не будет.`
                      : 'Будет создана внеплановая копия в хранилище ' + op.plan.repositoryRef + '.'
                    : 'Воркер прочитает всё содержимое репозитория. Это может занять время и увеличить расходы на трафик.'}
                </p>
              </>
            ) : (
              <p>
                Отправить тестовое сообщение в настроенный чат профиля <b>{props.data.notifications.id}</b>?
              </p>
            )}
            <footer>
              <button disabled={busy} className="secondary" onClick={() => open(null)}>
                Отмена
              </button>
              <button disabled={busy} className="primary" onClick={() => execute(submit)}>
                {op.kind === 'notify' ? 'Отправить' : 'Запустить'}
              </button>
            </footer>
          </>
        ) : (
          <Info {...props} open={open} />
        )}
        {error && (
          <div className="message error" role="alert">
            {error}
          </div>
        )}
      </section>
    </dialog>
  )
}
