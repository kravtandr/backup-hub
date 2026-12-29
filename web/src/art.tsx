const paths = {
  agent: 'M8 6l-6 6 6 6M16 6l6 6-6 6M14 3l-4 18',
  download: 'M12 3v12M7 10l5 5 5-5M4 16v3q0 2 2 2h12q2 0 2-2v-3',
  summary: 'M3 3h7v10H3z M14 3h7v6h-7z M3 17h7v4H3z M14 13h7v8h-7z',
  overview: 'M3 4h7v7H3z M14 4h7v7h-7z M3 15h7v6H3z M14 15h7v6h-7z',
  tasks: 'M9 5h12M9 12h12M9 19h12M2 5l1.5 1.5L6 3.5M2 12l1.5 1.5 2.5-3M2 19l1.5 1.5 2.5-3',
  snapshots: 'M3 7l9-4 9 4-9 4-9-4zm0 5 9 4 9-4M3 17l9 4 9-4',
  history: 'M3 4v6h6 M3.4 9a9 9 0 1 1 .5 7M12 7v5l3 2',
  workers:
    'M5 3h14a2 2 0 0 1 2 2v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2zm0 10h14a2 2 0 0 1 2 2v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4a2 2 0 0 1 2-2zM7 7h.1M7 17h.1M13 7h4M13 17h4',
  alerts: 'M5 16v-6a7 7 0 0 1 14 0v6l2 2H3l2-2M10 21h4',
  pulse: 'M2 12h5l3-8 4 16 3-8h5',
  folder: 'M3 19V5a1 1 0 0 1 1-1h5l3 3h8a1 1 0 0 1 1 1v11a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1zM3 10h18',
  db: 'M4 6a8 3 0 0 1 16 0 8 3 0 0 1-16 0zm0 0v12a8 3 0 0 0 16 0V6M4 12a8 3 0 0 0 16 0',
  arrow: 'M4 12h16m-6-6 6 6-6 6',
  right: 'm9 6 6 6-6 6',
  down: 'm6 9 6 6 6-6',
  play: 'M7 4.7q0-1 1-.4l12 7q1 .7 0 1.4l-12 7q-1 .6-1-.4z',
  refresh: 'M20 4v6h-6M4 20v-6h6M4 9a8.5 8.5 0 0 1 15-2l1 3m0 5a8.5 8.5 0 0 1-15 2l-1-3',
  check: 'm5 12 4 4 10-10',
  reliability: 'M12 2 3 6v5c0 6 5 9 9 11 4-2 9-5 9-11V6zM6 12h3l2-5 2 9 2-4h3',
  shield: 'm12 2 8 3v6q0 7-8 11-8-4-8-11V5z M8.5 11.5 11 14l4.5-5',
  plus: 'M5 12h14M12 5v14',
  close: 'M5 5l14 14M19 5 5 19',
  clock: 'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0M12 7v5l3 2',
  warn: 'M12 4l10 16H2L12 4zm0 5v4m0 3h.01',
  exit: 'M10 4H5v16h5m-1-8h12m-5-5 5 5-5 5',
  search: 'M18 10.5a7.5 7.5 0 1 1-15 0 7.5 7.5 0 1 1 15 0zM16 16l5 5',
  copy: 'M9 8h11v13H9zM5 16H3V3h11v2',
  edit: 'm4 16 12-12a2 2 0 0 1 3 0l1 1a2 2 0 0 1 0 3L8 20l-5 1zM14 6l4 4',
  cloud: 'M6 18h12a4 4 0 0 0 0-8 6 6 0 0 0-12-1 4.5 4.5 0 0 0 0 9z',
  document: 'M5 3h9l5 5v13H5zM14 3v6h5M9 13h6M9 17h4',
  project: 'M4 20V5l9-2v17H4zm9-11h7v11h-7M8 8h1m-1 4h1m-1 4h1m7-3h1m-1 3h1',
  menu: 'M4 6h16M4 12h16M4 18h16',
  send: 'M21 3 3 10l7 3 3 8 8-18zM10 13 21 3',
  archive: 'M3 4h18v5H3zm2 5v11h14V9m-9 4h4',
  audit: 'M5 5h3m8 0h3v16H5V5M9 3h6v4H9zm0 9h6m-6 4h4',
}
export type SymbolName = keyof typeof paths
export function Icon({ name, size = 19 }: { name: SymbolName; size?: number }) {
  return (
    <svg
      aria-hidden="true"
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.75"
      strokeLinecap="round"
      strokeLinejoin="round"
    >
      <path d={paths[name]} />
    </svg>
  )
}

// The same unmodified project mark appears in the navigation and the clearing.
// All landscape details are decorative and independent of backup state.
export function Woodland() {
  return (
    <svg
      className="woodland"
      aria-hidden="true"
      focusable="false"
      viewBox="0 0 560 210"
      preserveAspectRatio="xMaxYMax meet"
    >
      <defs>
        <linearGradient id="haze" x2="1">
          <stop stopColor="white" stopOpacity="0" />
          <stop offset=".36" stopColor="white" />
        </linearGradient>
        <mask id="tree-line">
          <rect width="560" height="210" fill="url(#haze)" />
        </mask>
        <linearGradient id="sun" x1="0" y1="0" x2="0" y2="1">
          <stop stopColor="#ffc881" />
          <stop offset="1" stopColor="#ffe8ba" />
        </linearGradient>
        <path
          id="pine"
          d="M0 0Q-3 13-9 20l5-1q-3 8-11 15l8-2q-5 11-14 18l11-2Q-15 59-26 68q8 1 14-1-5 9-18 20 16 1 28-3v16h4V84q12 4 28 3-13-12-18-20 8 2 14 1-11-10-16-20l11 2Q12 42 7 32l8 2Q8 27 4 19l5 1Q3 13 0 0Z"
        />
        <path
          id="sprig"
          d="M1 0 Q-2-23-25-30 Q-19-11-1-8 Q-4-28 2-38 Q8-26 5-14 Q11-30 28-31 Q24-15 5-8 L4 0Z"
        />
      </defs>
      <g mask="url(#tree-line)">
        <circle cx="388" cy="106" r="88" fill="url(#sun)" />
        <g fill="#fff9ed" opacity=".9">
          <path d="M166 72q7-9 22-8 7-21 27-17 13 3 15 13 20-3 27 12zM444 44q4-8 14-7 7-14 20-9 7 2 8 9 11-1 16 7z" />
          <rect x="279" y="95" width="51" height="3" rx="1.5" />
          <rect x="127" y="81" width="78" height="2.5" rx="1.25" />
        </g>
        <path fill="#f9dbb8" d="M0 153Q78 86 150 115Q189 124 219 108T307 119T450 99Q492 81 560 85V210H0Z" />
        <path fill="#f6c7a8" d="M0 169Q105 107 195 144T366 133Q493 87 560 111V210H0Z" />
        <g fill="none" stroke="#9e6461" strokeWidth="1.8" strokeLinecap="round">
          <path d="M249 83q6 0 9 4 3-6 10-7m10-23q5-1 9 3 2-6 8-8m-3 26q4-1 7 2 1-4 6-6" />
        </g>
        <g fill="#edb197">
          {[128, 162, 178, 203, 242, 267, 281, 293, 453, 471, 486, 500, 515, 535].map((x, i) => (
            <use
              key={x}
              href="#pine"
              transform={
                'translate(' +
                x +
                ' ' +
                (i > 7 ? 91 + (i % 4) * 6 : 119 + (i % 4) * 7) +
                ') scale(' +
                (0.35 + (i % 3) * 0.12) +
                ')'
              }
            />
          ))}
          <path d="M0 176Q128 137 221 159T410 146Q479 116 560 128V210H0Z" />
        </g>
        <g fill="#d48172">
          <use href="#pine" transform="translate(180 113) scale(.66)" />
          <use href="#pine" transform="translate(224 83) scale(.99)" />
          <use href="#pine" transform="translate(249 130) scale(.54)" />
          <use href="#pine" transform="translate(493 61) scale(1.1)" />
          <use href="#pine" transform="translate(536 86) scale(.94)" />
          <path d="M0 195Q125 156 240 175T437 156Q499 134 560 135V210H0Z" />
        </g>
        <g fill="#a75159">
          <use href="#pine" transform="translate(202 123) scale(.7)" />
          <use href="#pine" transform="translate(280 107) scale(.93)" />
          <use href="#pine" transform="translate(530 19) scale(1.52)" />
          <path d="M0 207C155 159 243 209 324 181S483 137 560 161V210H0Z" />
        </g>
        <g fill="#792f4e">
          <use href="#pine" transform="translate(564 -11) scale(2.15)" />
          <path d="M184 210C280 187 314 188 370 171 Q448 166 488 152 T560 146V210Z" />
          <use href="#sprig" transform="translate(318 193) rotate(-24) scale(.8)" />
          <use href="#sprig" transform="translate(471 169) rotate(27) scale(.66)" />
        </g>
        <path
          d="M219 210Q259 206 315 182Q334 174 355 172L374 164H447L461 174Q501 157 560 178V210Z"
          fill="#511939"
        />
        <path d="M344 176L376 163H444L458 169L423 168L394 174L402 167L375 168Z" fill="#993d50" />
        <path d="M258 207q24-16 47-15-21 4-29 14 27-7 39-3-25 1-37 7" fill="#d78369" />
        <g fill="#ec9463">
          <use href="#sprig" transform="translate(340 210) rotate(-24) scale(.65)" />
          <use href="#sprig" transform="translate(515 215) rotate(18) scale(1.16)" />
          <path d="M472 210q5-17 18-19-10 9-10 19m66-10q1-21 14-31v12z" />
        </g>
        <g fill="#ffcb84">
          <circle cx="490" cy="177" r="2.7" />
          <circle cx="311" cy="185" r="2.4" />
          <circle cx="322" cy="182" r="1.6" />
          <circle cx="543" cy="182" r="3.5" />
        </g>
        <image href="/squirrel.png" x="320" y="30" width="153" height="153" />
      </g>
    </svg>
  )
}
