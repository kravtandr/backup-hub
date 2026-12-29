import { Icon } from './art'
import { calendar } from './retention'
import { age, capacity, kinds, measurement, period, span, utc } from './data'
import type { Overview, ProjectSummary, Reliability, Space } from './data'
import { Badge, Empty } from './dialogs'
import type { Open } from './dialogs'

type Props = {
  data: Overview
  report: Reliability
  summary: ProjectSummary[]
  open: Open
  switchProject: (id: string) => void
}
const volumes = { hub: 'Состояние Hub', state: 'Журнал', repository: 'Репозиторий', staging: 'Временные файлы' }
function Volume({ volume }: { volume: Space }) {
  const { label, warning, forecast } = capacity(volume)
  return (
    <div className="row volume">
      <span>{volumes[volume.kind]} {volume.ref}<small>{utc(volume.at)}</small></span>
      <div>
        <span className={warning ? 'condition' : ''}>Свободно · {label}</span>
        {volume.total > 0 && <meter aria-label="Свободное место" low={0.1} optimum={1} max={1} value={volume.available / volume.total} />}
      </div>
      <span className={warning ? 'condition' : 'subtle'}>{forecast}</span>
    </div>
  )
}
function Certificate({ at, now }: { at?: string; now: string }) {
  const days = at && (Date.parse(at) - Date.parse(now)) / 86400000
  return <span className={typeof days === 'number' && days <= 30 ? 'condition' : undefined}>
    {at ? 'TLS до ' + utc(at) : 'Срок TLS неизвестен'}
  </span>
}
export function ProjectList({ summary, switchProject, current }: Pick<Props, 'summary' | 'switchProject'> & { current?: string }) {
  return (
    <section className="card evidence">
      <header className="blockTitle">
        <h2>Доступные проекты</h2>
        <span className="count">{summary.length}</span>
      </header>
      {summary.map((s) => (
        <button type="button" className="row projectHealth" key={s.project} onClick={() => switchProject(s.project)}
          aria-current={s.project === current} disabled={s.project === current}>
          <b>{s.project}</b>
          <span>Свежие копии · {s.fresh}/{s.policies}<small>Из них проверено · {s.tested}</small></span>
          <span>Нет связи · {s.offline}<small>Ждут настроек · {s.pending}</small></span>
          <span className={'badge ' + (s.openIncidents ? 'bad' : 'muted')}>Инциденты · {s.openIncidents}</span>
          <Icon name={s.project === current ? 'project' : 'right'} size={16} />
        </button>
      ))}
    </section>
  )
}
export function ReliabilityPanel({ data, report, summary, open, switchProject }: Props) {
  const { now, running, queued } = report
  const backup = report.export
  return (
    <>
      <ProjectList summary={summary} current={report.project} switchProject={switchProject} />
      <section className="card evidence">
        <header className="blockTitle">
          <h2>Восстановление · {report.project}</h2>
          <a href="#pulse">Инциденты · {report.openIncidents} <Icon name="arrow" size={16} /></a>
        </header>
        {!report.policies.length && <Empty>В этом проекте ещё нет задач.</Empty>}
        {report.policies.map((p) => {
          const plan = data.policies.find((v) => v.name === p.name)
          const c = p.catalog
          const standby = p.standby
          const latest = data.latest[p.name]
          return (
            <article key={p.name} className="row policyHealth">
              <div className="healthTitle">
                <button type="button" disabled={!plan} onClick={() => plan && open({ kind: 'detail', plan })}>
                  <b>{p.name}</b> <Icon name="right" size={16} />
                </button>
                <span className={'badge ' + (p.fresh ? 'good' : 'warn')}>
                  {p.fresh ? 'Свежая копия' : p.pointAgeSeconds === undefined ? 'Нет доверенной копии' : 'Копия устарела'}
                </span>
              </div>
              <dl className="evidenceGrid">
                {p.copies && <div><dt>Хранилища последней точки</dt>
                  <dd className={p.copies.confirmed < p.copies.target ? 'condition' : undefined}>
                    Подтверждено {p.copies.confirmed} из {p.copies.target}
                  </dd>
                  <small>{utc(p.copies.at)}</small></div>}
                {p.replicaOf && <div><dt>Реплика задачи</dt><dd>{p.replicaOf}</dd>
                  <small>{plan?.repositoryRef} · {plan?.workerId}</small></div>}
                <div><dt>Возраст точки / предел RPO</dt>
                  <dd>{measurement(p.pointAgeSeconds)} / {span(p.maxAgeSeconds)}</dd>
                  <small>{utc(latest?.backup?.recoveryPointAt ?? latest?.backup?.dataAt)}</small>
                </div>
                <div><dt>Последний успешный тест</dt><dd>{measurement(p.testSeconds)}</dd>
                  <small>{utc(latest?.test?.finishedAt)}</small></div>
                <div><dt>Восстановление данных</dt><dd>{measurement(p.restoreSeconds)}</dd>
                  <small>Возраст точки при запросе · {measurement(p.restorePointAgeSeconds)}</small></div>
                <div><dt>Сверка с restic</dt>
                  <dd className={c?.missing ? 'condition' : undefined}>{c ? `Доверенных · ${c.matched}, нет · ${c.missing}` : 'Нет сверки'}</dd>
                  <small>{utc(c?.at)}</small></div>
                <div><dt>Глубина истории</dt>
                  <dd className={c?.insufficient ? 'condition' : undefined}>
                    {!c ? 'Нет сверки' : !c.minimumSnapshots && !c.minimumHistory && !plan?.retention ? 'Без порогов' : plan?.retention && !c.retention ? 'Нужна сверка' : c.insufficient ? 'Ниже минимума' : 'В пределах нормы'}
                  </dd>
                  <small>{c?.oldest ? `С ${utc(c.oldest)}` : 'Нет подтверждения'}</small></div>
                {plan?.retention && <div><dt>Отбор точек (UTC)</dt>
                  <dd>{c?.retention ? `Отобрано · ${c.retention.kept}, вне отбора · ${c.retention.outside}` : 'Ожидает полной сверки'}</dd>
                  <small>{calendar(plan.retention, c?.retention?.covered)}</small></div>}
                <div><dt>Запасной воркер</dt>
                  <dd>{p.standbyWorker ? `${p.standbyWorker} · ${p.standbyAvailable ? 'на связи' : 'недоступен'}` : 'Проверка не настроена'}</dd>
                  {p.standbyWorker && <small>{standby?.finishedAt ? `Успешный тест · ${age(now, standby.finishedAt)}` : 'Нет успешного теста'}
                    {p.standbyInterval && ` · интервал ${span(period(p.standbyInterval))}`}</small>}
                </div>
              </dl>
            </article>
          )
        })}
        <p className="evidenceNote">Длительность измеряется до проверки данных. Запуск приложения и переключение трафика сюда не входят.</p>
      </section>
      <section className="card evidence">
        <header className="blockTitle">
          <h2>В работе · {running.length}</h2><a href="#history">В очереди Hub · {queued} <Icon name="arrow" size={16} /></a>
        </header>
        {running.map((r) => <button type="button" className="row healthRun" key={r.id} onClick={() => open({ kind: 'run', run: r })}>
          <span><b>{r.policy}</b><small>{kinds[r.kind]} · {r.workerId}</small></span>
          <span>{age(now, r.startedAt)}</span><Badge run={r} />
        </button>)}
      </section>
      <section className="card evidence">
        <header className="blockTitle"><h2>Hub</h2><Certificate at={report.certificateExpiresAt} now={now} /></header>
        <div className="row volume">
          <b>Экспорт состояния</b>
          <span className={backup.enabled && backup.failed ? 'condition' : ''}>
            {!backup.enabled ? 'Не настроен' : backup.failed ? 'Ошибка экспорта' : backup.lastSuccess ? 'Последний успешный' : 'Ожидается'}
          </span>
          <span>{utc(backup.lastSuccess)}</span>
        </div>
        {report.disk && <Volume volume={report.disk} />}
      </section>
      {report.workers.map((w) => (
        <section className="card evidence" key={w.workerId}>
          <header className="blockTitle"><h2><Icon name="workers" />{w.workerId}</h2><Certificate at={w.certificateExpiresAt} now={now} /></header>
          <div className="row volume">
            <span className={w.online ? '' : 'condition'}>{w.online ? 'На связи' : 'Нет связи'}<small>Данные · {age(now, w.observedAt)}</small></span>
            <span>В очереди воркера · {w.observation?.pending ?? '—'}</span>
            <span>Отчётов к отправке · {w.observation?.reports ?? '—'}</span>
          </div>
          {w.observation?.spaces?.map((v) => <Volume key={v.kind + '/' + v.ref} volume={v} />)}
        </section>
      ))}
      <p className="note">Указано место на локальных томах. Несколько путей могут использовать один диск. Квоты удалённых хранилищ и защита от удаления не проверены.</p>
    </>
  )
}
