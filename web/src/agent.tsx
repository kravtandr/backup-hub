import { useRef, useState } from 'react'
import { Icon } from './art'
import { projectFiles } from './data'
import type { Overview } from './data'

function Task({ data }: { data: Overview }) {
  const prompt = useRef<HTMLParagraphElement>(null)
  const [result, setResult] = useState<'ready' | 'copied' | 'selected'>('ready')
  const readOnly = data.role === 'viewer'
  const text = readOnly
    ? `Проверь бэкапы проекта «${data.project}» в Backup Hub. Сверь доступ через projects_list, запроси status и сообщи о свежести снимков, результатах восстановления и инцидентах. Ничего не меняй.`
    : `Настрой бэкапы проекта «${data.project}» через Backup Hub. Проверь projects_list, capabilities и status. Сверь backup-hub.json с разрешёнными ресурсами. Если файла нет, подготовь его по требованиям проекта. Проверь изменения через project_preview и примени только согласованные через project_apply. Дождись подтверждения воркеров. Проверь свежую копию каждой задачи и её пробное восстановление в тестовую цель. Не запрашивай секреты и не переключай рабочую среду.`
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(text)
      setResult('copied')
    } catch {
      if (prompt.current) window.getSelection()?.selectAllChildren(prompt.current)
      setResult('selected')
    }
  }
  return (
    <section className="card agentTask">
      <h2>
        <Icon name="agent" size={21} />
        Задание для агента
      </h2>
      <p ref={prompt}>{text}</p>
      <button className="primary" onClick={copy}>
        <Icon name={result === 'copied' ? 'check' : 'copy'} size={17} />
        {result === 'copied' ? 'Задание скопировано' : 'Скопировать задание'}
      </button>
      <div role="status">
        {result === 'selected' ? (
          'Скопируйте выделенный текст вручную.'
        ) : result === 'copied' ? (
          <span className="sr">Задание скопировано</span>
        ) : null}
      </div>
    </section>
  )
}

function Manifest({ data }: { data: Overview }) {
  const files = projectFiles(data)
  const [part, setPart] = useState(0)
  const selected = Math.min(part, files.length - 1)
  const source = files[selected]
  const name = files.length > 1 ? 'backup-hub-' + (selected + 1) + '.json' : 'backup-hub.json'
  return (
    <section className="card manifest">
      <header className="blockTitle">
        <h2>
          <Icon name="document" size={20} />
          {name}
        </h2>
        {source && (
          <a download={name} href={'data:application/json;charset=utf-8,' + encodeURIComponent(source)}>
            <Icon name="download" size={17} />
            Скачать
          </a>
        )}
      </header>
      {files.length > 1 && (
        <label>
          Часть декларации
          <select value={selected} onChange={(e) => setPart(Number(e.target.value))}>
            {files.map((_, i) => (
              <option key={i} value={i}>
                {i + 1} из {files.length}
              </option>
            ))}
          </select>
        </label>
      )}
      {source ? (
        <>
          <pre tabIndex={0} role="region" aria-label="Декларация проекта">
            <code>
              {source.split('\n').map((line, index) => {
                const parts = line.match(/^(\s*)"([a-zA-Z]+)":(.*)$/)
                return (
                  <span key={index}>
                    {parts ? (
                      <>
                        {parts[1]}
                        <strong>"{parts[2]}"</strong>:{parts[3]}
                      </>
                    ) : (
                      line
                    )}
                    {'\n'}
                  </span>
                )
              })}
            </code>
          </pre>
          <p>
            В файле только настройки задач проекта <b>{data.project}</b>. Токены, адреса хранилищ и история
            запусков остаются за его пределами.
          </p>
        </>
      ) : (
        <p>
          У проекта <b>{data.project}</b> пока нет задач. Попросите агента проверить доступные ресурсы и
          подготовить первую декларацию. После применения здесь появится файл.
        </p>
      )}
    </section>
  )
}

export function Agent({ data }: { data: Overview }) {
  return (
    <div className="agentLayout">
      <div>
        <Task data={data} />
        <section className="card agentInstructions">
          <h2>Как подключить</h2>
          <ol>
            <li>
              <b>Подключите MCP по stdio</b>
              <p>
                Укажите путь к <code>backup-hub</code> и аргументы <code>mcp --config</code> с абсолютным
                путём к <code>agent/client.json</code> проекта. Файлы доступа оставьте вне репозитория.
              </p>
            </li>
            <li>
              <b>Добавьте навык backup-hub</b>
              <p>
                Он входит в поставку. Скопируйте папку <code>skills/backup-hub</code> в каталог навыков
                агента.
              </p>
            </li>
            <li>
              <b>Передайте задание</b>
              <p>
                Сохраните декларацию в корне приложения и отправьте задание агенту. Если файл уже есть,
                сначала сравните версии.
              </p>
            </li>
          </ol>
          <a href="/openapi.json" target="_blank" rel="noreferrer">
            Открыть контракт OpenAPI <Icon name="arrow" size={16} />
          </a>
        </section>
      </div>
      <Manifest data={data} />
    </div>
  )
}
