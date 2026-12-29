import { Icon } from './art'
import type { SymbolName } from './art'
import { age, size, timestamp, utc } from './data'
import type { ProjectSummary, StorageStatus, StorageUsage } from './data'
import { Empty } from './dialogs'
import { ProjectList } from './reliability'
import { fillLevel, totals } from './storage'

function Metric({ icon, name, value, total, tone }: {
  icon: SymbolName; name: string; value?: number; total?: number; tone: string
}) {
  return (
    <div className="fleetMetric">
      <dt><span className={'tile ' + tone}><Icon name={icon} /></span>{name}</dt>
      <dd>{value ?? '—'}{total !== undefined && <span> из {total}</span>}</dd>
    </div>
  )
}

const backend = { local: 'Локальный диск', rest: 'REST', sftp: 'SFTP', s3: 'S3', mixed: 'Общий пул', unknown: 'Нет привязки' }
function Usage({ usage, now }: { usage?: StorageUsage; now: string }) {
  if (!usage) return (
    <div className="unmeasured">
      <span>Нет замера ёмкости</span>
      <small>Занято и свободно — неизвестно</small>
    </div>
  )
  const level = fillLevel(usage)
  const current = usage.kind === 'current-objects'
  return (
    <div className={'storageUsage' + (usage.stale ? ' outdated' : '')}>
      <div className="usageNumbers">
        <span>{current ? 'Текущие объекты' : 'Занято'} <b>{size(usage.usedBytes)}</b>
          {level && <> из {level.total}</>}</span>
        {level && <strong className={level.urgent ? 'condition' : undefined}>Свободно {level.free}</strong>}
      </div>
      {level && (
        <div className="fillLine">
          <meter className={level.urgent ? 'atLimit' : ''} value={level.percent} max={100}
            aria-label="Заполнено" aria-valuetext={level.label} />
          <span>{level.label}</span>
        </div>
      )}
      <small className="usageDetails">
        {usage.stale && <span className="condition">Замер устарел</span>}
        {!level && <span>{current ? 'Без старых версий · ' : ''}Остаток неизвестен</span>}
        {level?.warning && <span className="condition">{level.warning}</span>}
        {level?.forecast && <span className={level.urgent ? 'condition' : ''}>До заполнения {level.forecast}</span>}
        <time title={utc(usage.at)} dateTime={usage.at}>
          {usage.kind === 'quota' ? 'Квота' : usage.kind === 'volume' ? 'Том' : 'Замер'} · {usage.stale ? timestamp(usage.at) : age(now, usage.at)}
        </time>
      </small>
    </div>
  )
}

function StorageRow({ storage: s, project, now }: { storage: StorageStatus; project: string; now: string }) {
  const refs = s.repositoryRefs.join(', ')
  return (
    <article className="row storageRow">
      <div className="storageName">
        <span className={'tile ' + (s.backend === 's3' ? 'database' : 'folder')}>
          <Icon name={s.backend === 's3' ? 'cloud' : s.backend === 'local' ? 'archive' : 'workers'} />
        </span>
        <div>
          <b>{s.pool || refs}</b>
          <small>{project} · {backend[s.backend]}</small>
          {s.pool && <small>{refs}</small>}
        </div>
      </div>
      <Usage usage={s.usage} now={now} />
      <div className="storageHealth">
        <span className={s.fresh < s.policies ? 'condition' : undefined}>
          {s.policies ? `Свежие копии · ${s.fresh}/${s.policies}` : 'Нет задач'}
        </span>
        {s.latestPointAt && <small title={utc(s.latestPointAt)}>Последняя · {age(now, s.latestPointAt)}</small>}
        <small><span className={'pip ' + (s.online ? 'good' : 'condition')} /> {s.workerId} · {s.online ? 'на связи' : 'нет связи'}</small>
      </div>
    </article>
  )
}

export function Dashboard({ rows, now, switchProject }: {
  rows: ProjectSummary[]; now: string; switchProject: (id: string) => void
}) {
  const t = totals(rows)
  const stores = rows.flatMap(({ project, storage }) => (storage ?? []).map((s) => ({ project, storage: s })))
  return (
    <>
      <dl className="card fleetMetrics" aria-label="Все доступные проекты">
        <Metric icon="project" name="Проекты" value={t.projects} tone="database" />
        <Metric icon="snapshots" name="Свежие копии" value={t.fresh} total={t.policies}
          tone={!t.policies ? 'muted' : t.fresh < t.policies ? 'warn' : 'good'} />
        <Metric icon="workers" name="Воркеры на связи" value={t.online} total={t.workers}
          tone={t.online === t.workers ? 'database' : 'bad'} />
        <Metric icon="pulse" name="Инциденты" value={t.incidents} tone={t.incidents ? 'warn' : 'good'} />
      </dl>
      <section className="card evidence" aria-labelledby="storage-heading">
        <header className="blockTitle">
          <h2 id="storage-heading">Статус хранилищ <span className="count">{stores.length}</span></h2>
        </header>
        {!stores.length && <Empty>{rows.some((r) => !r.storage) ? 'Hub не передал данные о хранилищах.' : 'Пока нет хранилищ для записи копий.'}</Empty>}
        {stores.map(({ project, storage: s }, i) => <StorageRow key={`${project}/${s.workerId}/${s.pool || s.repositoryRefs[0]}/${i}`}
          storage={s} project={project} now={now} />)}
        {!!stores.length && <div className="evidenceNote">
          {stores.some(({ storage }) => !storage.usage) && 'Для удалённых хранилищ нужен отдельный замер. '}
          Несколько репозиториев могут делить один диск. Место на томе учитывает резерв файловой системы.
        </div>}
      </section>
      <ProjectList summary={rows} switchProject={switchProject} />
    </>
  )
}
