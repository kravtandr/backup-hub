import { useEffect, useMemo, useRef, useState } from 'react'
import { createRoot } from 'react-dom/client'
import { api, checkSummary, incidentRows, RequestError, timestamp } from './data'
import type { Incident, Operation, Overview, Projects, Run, Reliability, ProjectSummary } from './data'
import { Icon } from './art'
import { Sheet } from './dialogs'
import { Content, pages } from './pages'
import type { Page, Audit } from './pages'
import './style.css'

const roles = { viewer: 'Наблюдатель', agent: 'Агент', owner: 'Владелец' }
const drawerQuery = window.matchMedia('(max-width: 1040px)')

// Keyboard commands remain immediate. Motion is reserved for pointer actions.
window.addEventListener(
  'keydown',
  () => {
    document.documentElement.dataset.input = 'keyboard'
  },
  true,
)
window.addEventListener(
  'pointerdown',
  () => {
    document.documentElement.dataset.input = 'pointer'
  },
  true,
)

function Toast({ text, index }: { text: string; index: number }) {
  const [dismissed, dismiss] = useState(0)
  const visible = index !== dismissed
  useEffect(() => {
    let timer: number
    function arm() {
      window.clearTimeout(timer)
      if (!document.hidden) timer = window.setTimeout(() => dismiss(index), 4500)
    }
    arm()
    document.addEventListener('visibilitychange', arm)
    return () => {
      document.removeEventListener('visibilitychange', arm)
      window.clearTimeout(timer)
    }
  }, [index])
  return (
    <div className="toast" role="status" data-visible={visible} aria-hidden={!visible}>
      <Icon name="check" />
      {text}
    </div>
  )
}

function Brand({ onClick }: { onClick?: () => void }) {
  return (
    <a className="brand" href="#summary" onClick={onClick}>
      <img alt="" width="48" height="48" src="/squirrel.png" />
      <span>Backup Hub</span>
    </a>
  )
}
function Login({ error, submit, busy }: { error: string; submit: (value: string) => void; busy: boolean }) {
  return (
    <main className="login">
      <form
        className="card"
        onSubmit={(e) => {
          e.preventDefault()
          submit(String(new FormData(e.currentTarget).get('access')).trim())
          e.currentTarget.reset()
        }}
      >
        <Brand />
        <h1>Вход в панель</h1>
        <label>
          Токен доступа
          <input
            type="password"
            placeholder="Вставьте токен проекта"
            name="access"
            autoComplete="off"
            required
            minLength={32}
          />
        </label>
        <small>Токен хранится в памяти вкладки до выхода или обновления страницы.</small>
        {error && (
          <div className="message error" role="alert">
            {error}
          </div>
        )}
        <button className="primary" disabled={busy}>
          Войти <Icon name="arrow" />
        </button>
      </form>
    </main>
  )
}
function currentPage(): Page {
  const hash = location.hash.slice(1)
  return Object.hasOwn(pages, hash) ? (hash as Page) : 'summary'
}
type View = { reliability?: Reliability; summary?: ProjectSummary[]; data: Overview; list?: Run[]; audit?: Audit[]; incidents?: Incident[]; section: Page; before?: string }
function App() {
  const [token, setToken] = useState('')
  const [demo, setDemo] = useState(false)
  // Only the disposable 127.0.0.1 demo allows a session without a token.
  const sandbox = location.protocol === 'http:' && location.hostname === '127.0.0.1'
  const [login, setLogin] = useState(!sandbox)
  const [loading, setLoading] = useState(sandbox)
  const [view, setView] = useState<View>()
  const [directory, setDirectory] = useState<Projects>()
  const [project, setProject] = useState('')
  const [page, go] = useState(currentPage)
  const [cursors, setCursors] = useState<string[]>([])
  const before = cursors.at(-1)
  const [generation, update] = useState(0)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState({ text: '', index: 0 })
  const announce = (text: string) => setNotice((n) => ({ text, index: n.index + 1 }))
  // A new invocation must own its form and idempotency key even when the
  // preceding dialog of the same kind is still animating out.
  const [{ op, instance }, setSheet] = useState<{ op: Operation | null; instance: number }>({
    op: null,
    instance: 0,
  })
  const open = (next: Operation | null) => setSheet((s) => ({ op: next, instance: s.instance + 1 }))
  const [narrow, setNarrow] = useState(drawerQuery.matches)
  const [menu, showMenu] = useState(false)
  const drawer = useRef<HTMLDialogElement>(null)
  const closeMenu = () => {
    drawer.current?.close()
    showMenu(false)
  }
  const call = useMemo(() => api(token, () => setDemo(true), project), [token, project])
  const refresh = () => update((g) => g + 1)
  const logout = () => {
    setView(undefined)
    setDirectory(undefined)
    setProject('')
    setToken('')
    setLogin(true)
    open(null)
    setError('')
    announce('')
    closeMenu()
    setCursors([])
  }
  useEffect(() => {
    function select() {
      go(currentPage())
      setCursors([])
      open(null)
      closeMenu()
      window.scrollTo(0, 0)
    }
    function resize() {
      closeMenu()
      setNarrow(drawerQuery.matches)
    }
    window.addEventListener('hashchange', select)
    drawerQuery.addEventListener('change', resize)
    return () => {
      window.removeEventListener('hashchange', select)
      drawerQuery.removeEventListener('change', resize)
    }
  }, [])
  useEffect(() => {
    document.title = [pages[page], page !== 'summary' && project, 'Backup Hub'].filter(Boolean).join(' · ')
  }, [page, project])
  useEffect(() => {
    if (login) return
    let active = true,
      timer: number
    const poll = async () => {
      try {
        if (!project || !directory) {
          const allowed = await call<Projects>('projects')
          if (!active) return
          if (!allowed.projects.includes(allowed.defaultProject)) throw new RequestError('INVALID_PROJECT')
          setDirectory(allowed)
          setProject(allowed.defaultProject)
          return
        }
        const [data, summary, reliability] = await Promise.all([
          call<Overview>('status'),
          page === 'summary' || page === 'reliability'
            ? call<ProjectSummary[]>('summary').then((rows) => checkSummary(directory.projects, rows))
            : undefined,
          page === 'reliability' ? call<Reliability>('reliability') : undefined,
        ])
        if (!active) return
        if (page === 'audit' && data.role !== 'owner') {
          location.hash = 'overview'
          return
        }
        const query = before ? '?before=' + encodeURIComponent(before) : ''
        const url = (page === 'snapshots' ? 'snapshots' : 'runs') + query
        const incidents = page === 'pulse' ? await call<Incident[]>('incidents' + query) : undefined
        if (incidents?.some((i) => i.project !== project)) throw new RequestError('PROJECT_MISMATCH')
        const list = page === 'snapshots' || page === 'history' ? await call<Run[]>(url) : undefined
        if (list?.some((run) => run.project !== project)) throw new RequestError('PROJECT_MISMATCH')
        const audit = page === 'audit' ? await call<Audit[]>('audit') : undefined
        if (active) {
          setView({ data, list, audit, incidents, reliability, summary, section: page, before })
          setError('')
        }
      } catch (e) {
        if (!active) return
        if (e instanceof RequestError && ['UNAUTHORIZED', 'FORBIDDEN', 'PROJECT_MISMATCH'].includes(e.code)) {
          logout()
          if (token) setError(e.message)
          return
        }
        setError((e as Error).message)
      } finally {
        if (active) {
          setLoading(false)
          timer = window.setTimeout(poll, document.hidden ? 30000 : 5000)
        }
      }
    }
    void poll()
    return () => {
      active = false
      window.clearTimeout(timer)
    }
  }, [call, token, directory, project, page, before, generation, login])
  if (login && location.protocol !== 'https:')
    return (
      <main className="login">
        <div className="card">
          <Brand />
          <p>Для входа откройте панель по HTTPS.</p>
        </div>
      </main>
    )
  if (login)
    return (
      <Login
        busy={loading}
        error={error}
        submit={(value) => {
          setLoading(true)
          setError('')
          setToken(value)
          setLogin(false)
        }}
      />
    )
  if (!view || !directory)
    return (
      <main className="login">
        <div className="card">
          <Brand />
          {error ? (
            <>
              <p role="alert">{error}</p>
              <button className="secondary" onClick={refresh}>
                Подключиться снова
              </button>
            </>
          ) : (
            <p>Подключение к панели…</p>
          )}
        </div>
      </main>
    )
  const { data } = view
  const switching = data.project !== project
  const switchProject = (next: string) => {
    if (!directory.projects.includes(next) || next === project) return
    closeMenu()
    open(null)
    announce('')
    setError('')
    setCursors([])
    setLoading(true)
    setProject(next)
    window.scrollTo(0, 0)
  }
  const global = page === 'summary'
  const selectProject = (next: string) => {
    if (!next) {
      location.hash = 'summary'
      return
    }
    if (!directory.projects.includes(next)) return
    switchProject(next)
    if (global) location.hash = 'overview'
  }
  const visible = view.section === page && view.before === before
  const list = visible ? view.list : undefined
  const incidents = visible ? view.incidents : undefined
  const items = incidents ?? list
  const cursor = items?.length === 500 ? items.at(-1)?.id : undefined
  const navigate = (pages: string[]) => {
    setCursors(pages)
    window.scrollTo(0, 0)
  }
  const active = switching ? 0 : data.incidents.filter((i) => !i.closed).length
  const link = (id: Page) => (
    <a key={id} href={'#' + id} aria-current={id === page ? 'page' : undefined} onClick={closeMenu}>
      <Icon name={id} />
      {pages[id]}
      {id === 'pulse' && active > 0 && <span className="count bad">{active}</span>}
    </a>
  )

  const sidebar = (
    <div className="sidebar">
      <div className="brandRow">
        <Brand onClick={closeMenu} />
        {narrow && (
          <button className="icon" aria-label="Закрыть меню" onClick={closeMenu}>
            <Icon name="close" />
          </button>
        )}
      </div>
      <nav aria-label="Основная навигация">
        {link('summary')}
        <div className="group" title={project}>{global ? 'Проект · ' + project : 'Управление'}</div>
        {link('overview')}
        {link('tasks')}
        {link('snapshots')}
        {link('history')}
        <div className="group">Система</div>
        {link('agent')}
        {link('reliability')}
        {link('workers')}
        {link('pulse')}
        {link('alerts')}
        {data.role === 'owner' && link('audit')}
      </nav>
      <div className="account">
        <span className="avatar">{data.actor.slice(0, 1).toUpperCase()}</span>
        <span>
          <b>{data.actor}</b>
          <small>{roles[data.role]}</small>
        </span>
        {!demo && (
          <button className="icon" aria-label="Выйти" title="Выйти" onClick={logout}>
            <Icon name="exit" />
          </button>
        )}
      </div>
    </div>
  )
  return (
    <div className="layout">
      {narrow ? (
        <dialog
          className="drawer"
          aria-label="Меню"
          ref={drawer}
          onClose={(event) => showMenu(event.currentTarget.open)}
          onClick={(e) => {
            if (e.target === e.currentTarget) closeMenu()
          }}
        >
          {sidebar}
        </dialog>
      ) : (
        <aside>{sidebar}</aside>
      )}
      <div className="workspace">
        <header className="bar">
          <button
            className="icon menu"
            aria-label="Открыть меню"
            aria-expanded={menu}
            onClick={() => {
              drawer.current?.showModal()
              showMenu(true)
            }}
          >
            <Icon name="menu" size={23} />
          </button>
          <div className="project">
            {narrow ? (
              <img className="miniMark" alt="Backup Hub" width="34" height="34" src="/squirrel.png" />
            ) : (
              <Icon name="project" size={18} />
            )}
            <div className="picker">
              <select
                aria-label="Проект"
                title={global ? 'Все проекты' : project}
                value={global ? '' : project}
                onChange={(e) => selectProject(e.target.value)}
              >
                <option value="">Все проекты</option>
                {directory.projects.map((name) => (
                  <option key={name} value={name}>
                    {name}
                  </option>
                ))}
              </select>
              <Icon name="down" size={15} />
            </div>
            <span className="breadcrumb">
              <Icon name="right" size={14} />
              {pages[page]}
            </span>
          </div>
          <div className="barRight">
            {demo && (
              <span className="demo" title="Локальные тестовые данные удалятся при остановке демо">
                Демо
              </span>
            )}
            <span
              className={'updated' + (error ? ' offline' : '')}
              title={switching ? project : timestamp(data.now)}
            >
              <span className="pip" />
              {error
                ? 'Нет связи'
                : switching
                  ? 'Подключение…'
                  : 'Обновлено ' + new Date(data.now).toLocaleTimeString('ru-RU')}
            </span>
            <button
              className="icon refresh"
              aria-busy={loading}
              disabled={loading}
              title="Обновить"
              aria-label="Обновить"
              onClick={() => {
                setLoading(true)
                refresh()
              }}
            >
              <Icon name="refresh" size={17} />
            </button>
          </div>
        </header>
        <main className="content" aria-busy={switching && !error}>
          <div className="headingLine">
            <h1>{pages[page]}</h1>
            {!switching && data.role !== 'viewer' && (page === 'overview' || page === 'tasks') && (
              <button className="primary" onClick={() => open({ kind: 'policy' })}>
                <Icon name="plus" />
                Новая задача
              </button>
            )}
          </div>
          {error && (
            <div className="message error" role="alert">
              {error} {!switching && <>Показаны данные на {timestamp(data.now)}.</>}
            </div>
          )}
          {switching ? (
            !error && (
              <div className="card empty" role="status">
                Загружаем проект {project}…
              </div>
            )
          ) : (
            <Content
              key={project + '/' + page}
              page={page}
              data={data}
              open={open}
              list={list}
              incidents={incidents && incidentRows(data.incidents, incidents, !before)}
              audit={view.audit}
              reliability={visible ? view.reliability : undefined}
              summary={visible ? view.summary : undefined}
              switchProject={selectProject}
            />
          )}
          {!switching && (cursor || before) && (
            <div className="tools">
              <button className="secondary" disabled={!before} onClick={() => navigate(cursors.slice(0, -1))}>
                Новее
              </button>
              <span>Страница {cursors.length + 1}</span>
              <button
                className="secondary"
                disabled={!cursor}
                onClick={() => cursor && navigate([...cursors, cursor])}
              >
                Старее
              </button>
            </div>
          )}
        </main>
      </div>
      {notice.text && <Toast {...notice} />}
      {!switching && op && (
        <Sheet
          key={instance}
          data={data}
          op={op}
          call={call}
          open={open}
          refresh={refresh}
          notice={announce}
        />
      )}
    </div>
  )
}

createRoot(document.getElementById('root')!).render(<App />)
