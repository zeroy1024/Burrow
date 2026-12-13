(() => {
  const $ = s => document.querySelector(s);
  const all = s => [...document.querySelectorAll(s)];
  const root = document.documentElement;
  const reducedMotion = matchMedia('(prefers-reduced-motion: reduce)');
  const i18nNodes = all('[data-en]').map(el => [el, el.innerHTML, el.dataset.en]);

  const repo = 'https://github.com/zeroy1024/Burrow';
  const verEl = $('.hero-meta .version');
  const release = (verEl ? verEl.textContent.trim() : 'v0.1.19').replace(/^v/, '');
  const systems = [
    ['macOS', 'Apple Silicon · macOS 13+', 'burrow-' + release + '-arm64.dmg', '.dmg', 'macOS arm64 (.dmg)'],
    ['Windows x64', 'Intel / AMD', 'burrow-setup-' + release + '-amd64.exe', '.exe', 'Windows x64 (.exe)'],
    ['Windows ARM64', 'ARM64', 'burrow-setup-' + release + '-arm64.exe', '.exe', 'Windows ARM64 (.exe)']
  ];
  const params = new URLSearchParams(location.search);
  let en = !(params.get('lang') || navigator.language || 'zh').startsWith('zh');
  let theme = params.get('theme') === 'dark' ? 'dark' : 'light';
  let wfIdx = 0;
  let gwTabIdx = 0;
  const labels = all('[data-label]').map(el => [el, el.ariaLabel, el.dataset.label]);

  function renderDownloads() {
    const ua = navigator.userAgent;
    const idx = /Windows/.test(ua)
      ? (/arm64|aarch64/i.test(ua) ? 2 : 1)
      : (/Macintosh/.test(ua) && navigator.maxTouchPoints < 2 ? 0 : -1);
    const dlUrl = os => repo + '/releases/download/v' + release + '/' + os[2];
    const p1 = $('#primary-dl');
    const p2 = $('#final-primary-dl');
    if (idx === -1) {
      const txt = en ? 'Choose platform' : '选择安装包';
      p1.textContent = txt; p1.href = '#download';
      p2.textContent = txt; p2.href = repo + '/releases/tag/v' + release;
    } else {
      const os = systems[idx];
      const osShort = idx === 0 ? 'macOS' : os[0];
      const txt = en ? 'Download for ' + osShort : '下载 ' + osShort + ' 版';
      p1.textContent = txt; p1.href = dlUrl(os); p1.title = os[1];
      p2.textContent = txt; p2.href = dlUrl(os); p2.title = os[1];
    }
    $('#dl-pop').innerHTML = systems.map(os =>
      `<a href="${dlUrl(os)}"><div><strong>${os[0]}</strong><small>${os[1]}</small></div><span class="mono">${os[3]}</span></a>`
    ).join('');
    $('#final-pkgs').innerHTML = systems.map(os =>
      `<a href="${dlUrl(os)}">${os[4]}</a>`
    ).join('') + `<a href="${repo}/releases">${en ? 'All releases ↗' : '全部版本 ↗'}</a>`;
    const bsetVer = $('#bset-ver');
    if (bsetVer) bsetVer.textContent = 'Burrow v' + release;
  }

  const LUCIDE = {"mcp": "<path d=\"M7.5 4.5 4.5 7.5a3.5 3.5 0 0 0 5 5l6-6a3.5 3.5 0 0 1 5 5l-3 3\"/><path d=\"m16.5 19.5 3-3a3.5 3.5 0 0 0-5-5l-6 6a3.5 3.5 0 0 1-5-5l3-3\"/>", "panel-left": "<rect width=\"18\" height=\"18\" x=\"3\" y=\"3\" rx=\"2\" /> <path d=\"M9 3v18\" />", "square-terminal": "<path d=\"m7 11 2-2-2-2\" /> <path d=\"M11 13h4\" /> <rect width=\"18\" height=\"18\" x=\"3\" y=\"3\" rx=\"2\" ry=\"2\" />", "folder-sync": "<path d=\"M9 20H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h3.9a2 2 0 0 1 1.69.9l.81 1.2a2 2 0 0 0 1.67.9H20a2 2 0 0 1 2 2v.5\" /> <path d=\"M12 10v4h4\" /> <path d=\"m12 14 1.535-1.605a5 5 0 0 1 8 1.5\" /> <path d=\"M22 22v-4h-4\" /> <path d=\"m22 18-1.535 1.605a5 5 0 0 1-8-1.5\" />", "route": "<circle cx=\"6\" cy=\"19\" r=\"3\" /> <path d=\"M9 19h8.5a3.5 3.5 0 0 0 0-7h-11a3.5 3.5 0 0 1 0-7H15\" /> <circle cx=\"18\" cy=\"5\" r=\"3\" />", "settings": "<path d=\"M9.671 4.136a2.34 2.34 0 0 1 4.659 0 2.34 2.34 0 0 0 3.319 1.915 2.34 2.34 0 0 1 2.33 4.033 2.34 2.34 0 0 0 0 3.831 2.34 2.34 0 0 1-2.33 4.033 2.34 2.34 0 0 0-3.319 1.915 2.34 2.34 0 0 1-4.659 0 2.34 2.34 0 0 0-3.32-1.915 2.34 2.34 0 0 1-2.33-4.033 2.34 2.34 0 0 0 0-3.831A2.34 2.34 0 0 1 6.35 6.051a2.34 2.34 0 0 0 3.319-1.915\" /> <circle cx=\"12\" cy=\"12\" r=\"3\" />", "layout-grid": "<rect width=\"7\" height=\"7\" x=\"3\" y=\"3\" rx=\"1\" /> <rect width=\"7\" height=\"7\" x=\"14\" y=\"3\" rx=\"1\" /> <rect width=\"7\" height=\"7\" x=\"14\" y=\"14\" rx=\"1\" /> <rect width=\"7\" height=\"7\" x=\"3\" y=\"14\" rx=\"1\" />", "bot": "<path d=\"M12 8V4H8\" /> <rect width=\"16\" height=\"12\" x=\"4\" y=\"8\" rx=\"2\" /> <path d=\"M2 14h2\" /> <path d=\"M20 14h2\" /> <path d=\"M15 13v2\" /> <path d=\"M9 13v2\" />", "activity": "<path d=\"M22 12h-2.48a2 2 0 0 0-1.93 1.46l-2.35 8.36a.25.25 0 0 1-.48 0L9.24 2.18a.25.25 0 0 0-.48 0l-2.35 8.36A2 2 0 0 1 4.49 12H2\" />", "search": "<path d=\"m21 21-4.34-4.34\" /> <circle cx=\"11\" cy=\"11\" r=\"8\" />", "plus": "<path d=\"M5 12h14\" /> <path d=\"M12 5v14\" />", "columns-2": "<rect width=\"18\" height=\"18\" x=\"3\" y=\"3\" rx=\"2\" /> <path d=\"M12 3v18\" />", "maximize-2": "<path d=\"M15 3h6v6\" /> <path d=\"m21 3-7 7\" /> <path d=\"m3 21 7-7\" /> <path d=\"M9 21H3v-6\" />", "x": "<path d=\"M18 6 6 18\" /> <path d=\"m6 6 12 12\" />", "zap": "<path d=\"M15.914 4a1.5 1.5 0 00-2.474-1.561l-9 9A1.5 1.5 0 005.5 14h4.002a.5.5 0 01.471.666L8.086 20a1.5 1.5 0 002.475 1.56l9-9A1.5 1.5 0 0018.5 10h-3.997a.5.5 0 01-.472-.667z\" />", "cpu": "<path d=\"M12 20v2\" /> <path d=\"M12 2v2\" /> <path d=\"M17 20v2\" /> <path d=\"M17 2v2\" /> <path d=\"M2 12h2\" /> <path d=\"M2 17h2\" /> <path d=\"M2 7h2\" /> <path d=\"M20 12h2\" /> <path d=\"M20 17h2\" /> <path d=\"M20 7h2\" /> <path d=\"M7 20v2\" /> <path d=\"M7 2v2\" /> <rect x=\"4\" y=\"4\" width=\"16\" height=\"16\" rx=\"2\" /> <rect x=\"8\" y=\"8\" width=\"8\" height=\"8\" rx=\"1\" />", "memory-stick": "<path d=\"M12 12v-2\" /> <path d=\"M12 18v-2\" /> <path d=\"M16 12v-2\" /> <path d=\"M16 18v-2\" /> <path d=\"M2 11h1.5\" /> <path d=\"M20 18v-2\" /> <path d=\"M20.5 11H22\" /> <path d=\"M4 18v-2\" /> <path d=\"M8 12v-2\" /> <path d=\"M8 18v-2\" /> <rect x=\"2\" y=\"6\" width=\"20\" height=\"10\" rx=\"2\" />", "folder": "<path d=\"M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z\" />", "file-text": "<path d=\"M6 22a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h8a2.4 2.4 0 0 1 1.704.706l3.588 3.588A2.4 2.4 0 0 1 20 8v12a2 2 0 0 1-2 2z\" /> <path d=\"M14 2v5a1 1 0 0 0 1 1h5\" /> <path d=\"M10 9H8\" /> <path d=\"M16 13H8\" /> <path d=\"M16 17H8\" />", "code-xml": "<path d=\"m18 16 4-4-4-4\" /> <path d=\"m6 8-4 4 4 4\" /> <path d=\"m14.5 4-5 16\" />", "archive": "<rect width=\"20\" height=\"5\" x=\"2\" y=\"3\" rx=\"1\" /> <path d=\"M4 8v11a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8\" /> <path d=\"M10 12h4\" />", "upload": "<path d=\"M12 3v12\" /> <path d=\"m17 8-5-5-5 5\" /> <path d=\"M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4\" />", "pause": "<rect x=\"14\" y=\"3\" width=\"5\" height=\"18\" rx=\"1\" /> <rect x=\"5\" y=\"3\" width=\"5\" height=\"18\" rx=\"1\" />", "play": "<path d=\"M5 5a2 2 0 0 1 3.008-1.728l11.997 6.998a2 2 0 0 1 .003 3.458l-12 7A2 2 0 0 1 5 19z\" />", "copy": "<rect width=\"14\" height=\"14\" x=\"8\" y=\"8\" rx=\"2\" ry=\"2\" /> <path d=\"M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2\" />", "pencil": "<path d=\"M21.174 6.812a1 1 0 0 0-3.986-3.987L3.842 16.174a2 2 0 0 0-.5.83l-1.321 4.352a.5.5 0 0 0 .623.622l4.353-1.32a2 2 0 0 0 .83-.497z\" /> <path d=\"m15 5 4 4\" />", "shield": "<path d=\"M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z\" />", "key-round": "<path d=\"M2.586 17.414A2 2 0 0 0 2 18.828V21a1 1 0 0 0 1 1h3a1 1 0 0 0 1-1v-1a1 1 0 0 1 1-1h1a1 1 0 0 0 1-1v-1a1 1 0 0 1 1-1h.172a2 2 0 0 0 1.414-.586l.814-.814a6.5 6.5 0 1 0-4-4z\" /> <circle cx=\"16.5\" cy=\"7.5\" r=\".5\" fill=\"currentColor\" />", "lock": "<rect width=\"18\" height=\"11\" x=\"3\" y=\"11\" rx=\"2\" ry=\"2\" /> <path d=\"M7 11V7a5 5 0 0 1 10 0v4\" />", "globe": "<circle cx=\"12\" cy=\"12\" r=\"10\" /> <path d=\"M12 2a14.5 14.5 0 0 0 0 20 14.5 14.5 0 0 0 0-20\" /> <path d=\"M2 12h20\" />", "circle-check": "<circle cx=\"12\" cy=\"12\" r=\"10\" /> <path d=\"m16 9-5.5 5.5L8 12\" />", "trash": "<path d=\"M10 11v6\" /> <path d=\"M14 11v6\" /> <path d=\"M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6\" /> <path d=\"M3 6h18\" /> <path d=\"M8 6V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2\" />", "refresh-cw": "<path d=\"M3 12a9 9 0 0 1 9-9 9.75 9.75 0 0 1 6.74 2.74L21 8\" /> <path d=\"M21 3v5h-5\" /> <path d=\"M21 12a9 9 0 0 1-9 9 9.75 9.75 0 0 1-6.74-2.74L3 16\" /> <path d=\"M8 16H3v5\" />", "folder-plus": "<path d=\"M12 10v6\" /> <path d=\"M9 13h6\" /> <path d=\"M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z\" />", "chevron-down": "<path d=\"m6 9 6 6 6-6\" />", "chevron-right": "<path d=\"m9 18 6-6-6-6\" />", "ellipsis": "<circle cx=\"12\" cy=\"12\" r=\"1\" /> <circle cx=\"19\" cy=\"12\" r=\"1\" /> <circle cx=\"5\" cy=\"12\" r=\"1\" />", "info": "<circle cx=\"12\" cy=\"12\" r=\"10\" /> <path d=\"M12 16v-4\" /> <path d=\"M12 8h.01\" />", "palette": "<path d=\"M12 22a1 1 0 0 1 0-20 10 9 0 0 1 10 9 5 5 0 0 1-5 5h-2.25a1.75 1.75 0 0 0-1.4 2.8l.3.4a1.75 1.75 0 0 1-1.4 2.8z\" /> <circle cx=\"13.5\" cy=\"6.5\" r=\".5\" fill=\"currentColor\" /> <circle cx=\"17.5\" cy=\"10.5\" r=\".5\" fill=\"currentColor\" /> <circle cx=\"6.5\" cy=\"12.5\" r=\".5\" fill=\"currentColor\" /> <circle cx=\"8.5\" cy=\"7.5\" r=\".5\" fill=\"currentColor\" />", "laptop": "<path d=\"M18 5a2 2 0 0 1 2 2v8.526a2 2 0 0 0 .212.897l1.068 2.127a1 1 0 0 1-.9 1.45H3.62a1 1 0 0 1-.9-1.45l1.068-2.127A2 2 0 0 0 4 15.526V7a2 2 0 0 1 2-2z\" /> <path d=\"M20.054 15.987H3.946\" />", "server": "<rect width=\"20\" height=\"8\" x=\"2\" y=\"2\" rx=\"2\" ry=\"2\" /> <rect width=\"20\" height=\"8\" x=\"2\" y=\"14\" rx=\"2\" ry=\"2\" /> <line x1=\"6\" x2=\"6.01\" y1=\"6\" y2=\"6\" /> <line x1=\"6\" x2=\"6.01\" y1=\"18\" y2=\"18\" />", "circle-alert": "<circle cx=\"12\" cy=\"12\" r=\"10\" /> <line x1=\"12\" x2=\"12\" y1=\"8\" y2=\"12\" /> <line x1=\"12\" x2=\"12.01\" y1=\"16\" y2=\"16\" />", "eye": "<path d=\"M2.062 12.348a1 1 0 0 1 0-.696 10.75 10.75 0 0 1 19.876 0 1 1 0 0 1 0 .696 10.75 10.75 0 0 1-19.876 0\" /> <circle cx=\"12\" cy=\"12\" r=\"3\" />"};
  const OSLOGO = {"ubuntu": "M17.61.455a3.41 3.41 0 0 0-3.41 3.41 3.41 3.41 0 0 0 3.41 3.41 3.41 3.41 0 0 0 3.41-3.41 3.41 3.41 0 0 0-3.41-3.41zM12.92.8C8.923.777 5.137 2.941 3.148 6.451a4.5 4.5 0 0 1 .26-.007 4.92 4.92 0 0 1 2.585.737A8.316 8.316 0 0 1 12.688 3.6 4.944 4.944 0 0 1 13.723.834 11.008 11.008 0 0 0 12.92.8zm9.226 4.994a4.915 4.915 0 0 1-1.918 2.246 8.36 8.36 0 0 1-.273 8.303 4.89 4.89 0 0 1 1.632 2.54 11.156 11.156 0 0 0 .559-13.089zM3.41 7.932A3.41 3.41 0 0 0 0 11.342a3.41 3.41 0 0 0 3.41 3.409 3.41 3.41 0 0 0 3.41-3.41 3.41 3.41 0 0 0-3.41-3.41zm2.027 7.866a4.908 4.908 0 0 1-2.915.358 11.1 11.1 0 0 0 7.991 6.698 11.234 11.234 0 0 0 2.422.249 4.879 4.879 0 0 1-.999-2.85 8.484 8.484 0 0 1-.836-.136 8.304 8.304 0 0 1-5.663-4.32zm11.405.928a3.41 3.41 0 0 0-3.41 3.41 3.41 3.41 0 0 0 3.41 3.41 3.41 3.41 0 0 0 3.41-3.41 3.41 3.41 0 0 0-3.41-3.41z", "debian": "M13.88 12.685c-.4 0 .08.2.601.28.14-.1.27-.22.39-.33a3.001 3.001 0 01-.99.05m2.14-.53c.23-.33.4-.69.47-1.06-.06.27-.2.5-.33.73-.75.47-.07-.27 0-.56-.8 1.01-.11.6-.14.89m.781-2.05c.05-.721-.14-.501-.2-.221.07.04.13.5.2.22M12.38.31c.2.04.45.07.42.12.23-.05.28-.1-.43-.12m.43.12l-.15.03.14-.01V.43m6.633 9.944c.02.64-.2.95-.38 1.5l-.35.181c-.28.54.03.35-.17.78-.44.39-1.34 1.22-1.62 1.301-.201 0 .14-.25.19-.34-.591.4-.481.6-1.371.85l-.03-.06c-2.221 1.04-5.303-1.02-5.253-3.842-.03.17-.07.13-.12.2a3.551 3.552 0 012.001-3.501 3.361 3.362 0 013.732.48 3.341 3.342 0 00-2.721-1.3c-1.18.01-2.281.76-2.651 1.57-.6.38-.67 1.47-.93 1.661-.361 2.601.66 3.722 2.38 5.042.27.19.08.21.12.35a4.702 4.702 0 01-1.53-1.16c.23.33.47.66.8.91-.55-.18-1.27-1.3-1.48-1.35.93 1.66 3.78 2.921 5.261 2.3a6.203 6.203 0 01-2.33-.28c-.33-.16-.77-.51-.7-.57a5.802 5.803 0 005.902-.84c.44-.35.93-.94 1.07-.95-.2.32.04.16-.12.44.44-.72-.2-.3.46-1.24l.24.33c-.09-.6.74-1.321.66-2.262.19-.3.2.3 0 .97.29-.74.08-.85.15-1.46.08.2.18.42.23.63-.18-.7.2-1.2.28-1.6-.09-.05-.28.3-.32-.53 0-.37.1-.2.14-.28-.08-.05-.26-.32-.38-.861.08-.13.22.33.34.34-.08-.42-.2-.75-.2-1.08-.34-.68-.12.1-.4-.3-.34-1.091.3-.25.34-.74.54.77.84 1.96.981 2.46-.1-.6-.28-1.2-.49-1.76.16.07-.26-1.241.21-.37A7.823 7.824 0 0017.702 1.6c.18.17.42.39.33.42-.75-.45-.62-.48-.73-.67-.61-.25-.65.02-1.06 0C15.082.73 14.862.8 13.8.4l.05.23c-.77-.25-.9.1-1.73 0-.05-.04.27-.14.53-.18-.741.1-.701-.14-1.431.03.17-.13.36-.21.55-.32-.6.04-1.44.35-1.18.07C9.6.68 7.847 1.3 6.867 2.22L6.838 2c-.45.54-1.96 1.611-2.08 2.311l-.131.03c-.23.4-.38.85-.57 1.261-.3.52-.45.2-.4.28-.6 1.22-.9 2.251-1.16 3.102.18.27 0 1.65.07 2.76-.3 5.463 3.84 10.776 8.363 12.006.67.23 1.65.23 2.49.25-.99-.28-1.12-.15-2.08-.49-.7-.32-.85-.7-1.34-1.13l.2.35c-.971-.34-.57-.42-1.361-.67l.21-.27c-.31-.03-.83-.53-.97-.81l-.34.01c-.41-.501-.63-.871-.61-1.161l-.111.2c-.13-.21-1.52-1.901-.8-1.511-.13-.12-.31-.2-.5-.55l.14-.17c-.35-.44-.64-1.02-.62-1.2.2.24.32.3.45.33-.88-2.172-.93-.12-1.601-2.202l.15-.02c-.1-.16-.18-.34-.26-.51l.06-.6c-.63-.74-.18-3.102-.09-4.402.07-.54.53-1.1.88-1.981l-.21-.04c.4-.71 2.341-2.872 3.241-2.761.43-.55-.09 0-.18-.14.96-.991 1.26-.7 1.901-.88.7-.401-.6.16-.27-.151 1.2-.3.85-.7 2.421-.85.16.1-.39.14-.52.26 1-.49 3.151-.37 4.562.27 1.63.77 3.461 3.011 3.531 5.132l.08.02c-.04.85.13 1.821-.17 2.711l.2-.42M9.54 13.236l-.05.28c.26.35.47.73.8 1.01-.24-.47-.42-.66-.75-1.3m.62-.02c-.14-.15-.22-.34-.31-.52.08.32.26.6.43.88l-.12-.36m10.945-2.382l-.07.15c-.1.76-.34 1.511-.69 2.212.4-.73.65-1.541.75-2.362M12.45.12c.27-.1.66-.05.95-.12-.37.03-.74.05-1.1.1l.15.02M3.006 5.142c.07.57-.43.8.11.42.3-.66-.11-.18-.1-.42m-.64 2.661c.12-.39.15-.62.2-.84-.35.44-.17.53-.2.83", "alpine": "M5.998 1.607L0 12l5.998 10.393h12.004L24 12 18.002 1.607H5.998zM9.965 7.12L12.66 9.9l1.598 1.595.002-.002 2.41 2.363c-.2.14-.386.252-.563.344a3.756 3.756 0 01-.496.217 2.702 2.702 0 01-.425.111c-.131.023-.25.034-.358.034-.13 0-.242-.014-.338-.034a1.317 1.317 0 01-.24-.072.95.95 0 01-.2-.113l-1.062-1.092-3.039-3.041-1.1 1.053-3.07 3.072a.974.974 0 01-.2.111 1.274 1.274 0 01-.237.073c-.096.02-.209.033-.338.033-.108 0-.227-.009-.358-.031a2.7 2.7 0 01-.425-.114 3.748 3.748 0 01-.496-.217 5.228 5.228 0 01-.563-.343l6.803-6.727zm4.72.785l4.579 4.598 1.382 1.353a5.24 5.24 0 01-.564.344 3.73 3.73 0 01-.494.217 2.697 2.697 0 01-.426.111c-.13.023-.251.034-.36.034-.129 0-.241-.014-.337-.034a1.285 1.285 0 01-.385-.146c-.033-.02-.05-.036-.053-.04l-1.232-1.218-2.111-2.111-.334.334L12.79 9.8l1.896-1.897zm-5.966 4.12v2.529a2.128 2.128 0 01-.356-.035 2.765 2.765 0 01-.422-.116 3.708 3.708 0 01-.488-.214 5.217 5.217 0 01-.555-.34l1.82-1.825Z", "rocky": "M23.332 15.957c.433-1.239.668-2.57.668-3.957 0-6.627-5.373-12-12-12S0 5.373 0 12c0 3.28 1.315 6.251 3.447 8.417L15.62 8.245l3.005 3.005zm-2.192 3.819l-5.52-5.52L6.975 22.9c1.528.706 3.23 1.1 5.025 1.1 3.661 0 6.94-1.64 9.14-4.224z", "macos": "M12.152 6.896c-.948 0-2.415-1.078-3.96-1.04-2.04.027-3.91 1.183-4.961 3.014-2.117 3.675-.546 9.103 1.519 12.09 1.013 1.454 2.208 3.09 3.792 3.039 1.52-.065 2.09-.987 3.935-.987 1.831 0 2.35.987 3.96.948 1.637-.026 2.676-1.48 3.676-2.948 1.156-1.688 1.636-3.325 1.662-3.415-.039-.013-3.182-1.221-3.22-4.857-.026-3.04 2.48-4.494 2.597-4.559-1.429-2.09-3.623-2.324-4.39-2.376-2-.156-3.675 1.09-4.61 1.09zM15.53 3.83c.843-1.012 1.4-2.427 1.245-3.83-1.207.052-2.662.805-3.532 1.818-.78.896-1.454 2.338-1.273 3.714 1.338.104 2.715-.688 3.559-1.701"};
  const OSBRAND = { ubuntu: '#E95420', debian: '#A81D33', alpine: '#0D597F', rocky: '#10B981', macos: '#1d1d1f' };

  function bIcon(name, sz = '') {
    const cls = sz ? 'b-ico b-ico-' + sz : 'b-ico';
    return `<svg class="${cls}" aria-hidden="true" viewBox="0 0 24 24">${LUCIDE[name] || ''}</svg>`;
  }
  function osBadge(key) {
    const color = (key === 'macos' && theme === 'dark') ? '#eeeeee' : OSBRAND[key];
    const bg = `color-mix(in srgb, ${color} var(--bw-os-mix), var(--bw-card))`;
    return `<span class="bw-os-tile" style="background:${bg};color:${color}"><svg class="b-brand" viewBox="0 0 24 24"><path d="${OSLOGO[key]}"/></svg></span>`;
  }
  all('[data-bico]').forEach(el => { el.innerHTML = bIcon(el.dataset.bico, el.dataset.bsz || ''); });

  /* ======================================================
     2. REAL-TIME SYNCED SNAP TRANSITION (HERO <-> WORKFLOW)
     ====================================================== */
  const wfSec = $('#workflow-sec');
  const heroGrid = $('#hero-grid');
  const winEl = $('#burrow-win');
  let transitioning = false, wheelLockUntil = 0, scrollAnimId = 0;

  function syncHeroWithScroll(y) {
    const heroH = Math.max(1, wfSec.offsetTop || window.innerHeight);
    const disperse = reducedMotion.matches ? 0 : Math.min(1, Math.max(0, y / (heroH * 0.78)));
    $('#topbar').classList.toggle('scrolled', y > 20);
    if (!reducedMotion.matches) {
      heroGrid.style.opacity = String(Math.max(0, 1 - disperse * 1.35));
      heroGrid.style.transform = `translate3d(0, ${(-disperse * 32).toFixed(1)}px, 0)`;
    }
    window.BurrowMatrix?.setScroll(disperse, y);
  }

  function animateScrollTo(targetY, duration, onDone) {
    cancelAnimationFrame(scrollAnimId);
    const startY = window.scrollY, diff = targetY - startY, t0 = performance.now();
    function stepS(now) {
      const p = Math.min(1, (now - t0) / duration);
      const ease = p < 0.5 ? 4*p*p*p : 1 - Math.pow(-2*p + 2, 3) / 2;
      const nextY = startY + diff * ease;
      window.scrollTo(0, nextY);
      syncHeroWithScroll(nextY);
      if (p < 1) scrollAnimId = requestAnimationFrame(stepS);
      else if (onDone) onDone();
    }
    scrollAnimId = requestAnimationFrame(stepS);
  }

  function jumpToWorkflow() {
    if (transitioning) return;
    const targetY = wfSec.offsetTop;
    if (reducedMotion.matches) { window.scrollTo(0, targetY); return; }
    transitioning = true;
    wheelLockUntil = performance.now() + 920;
    animateScrollTo(targetY, 700, () => { transitioning = false; });
  }
  function jumpBackToHero() {
    if (transitioning) return;
    if (reducedMotion.matches) { window.scrollTo(0, 0); return; }
    transitioning = true;
    wheelLockUntil = performance.now() + 860;
    animateScrollTo(0, 660, () => { transitioning = false; syncHeroWithScroll(0); });
  }

  window.addEventListener('wheel', e => {
    if (reducedMotion.matches || $('#lightbox').open) return;
    const now = performance.now(), sec2Top = wfSec.offsetTop;
    if (transitioning || now < wheelLockUntil) { if (window.scrollY <= sec2Top + 40) e.preventDefault(); return; }
    const y = window.scrollY;
    if (y < 48 && e.deltaY > 8) { e.preventDefault(); jumpToWorkflow(); return; }
    if (y >= sec2Top - 48 && y <= sec2Top + 56 && e.deltaY < -16) { e.preventDefault(); jumpBackToHero(); }
  }, { passive: false });

  window.addEventListener('keydown', e => {
    if (reducedMotion.matches || $('#lightbox').open || e.target.closest('input, textarea')) return;
    if (e.key === 'Escape' && $('#bw-modal-mask').classList.contains('open')) { resolveApproval(false); return; }
    if (window.scrollY < 48 && (e.key === 'ArrowDown' || e.key === 'PageDown')) { e.preventDefault(); jumpToWorkflow(); }
  });

  $('#scroll-cue').onclick = $('#scroll-cue-bar').onclick = jumpToWorkflow;
  $('#brand-top').onclick = $('#foot-top').onclick = e => { e.preventDefault(); jumpBackToHero(); };
  window.addEventListener('scroll', () => { if (!transitioning) syncHeroWithScroll(window.scrollY); }, { passive: true });
  const revealIO = new IntersectionObserver(entries => {
    for (const entry of entries) {
      if (!entry.isIntersecting) continue;
      if (entry.target === winEl) {
        winEl.classList.add('win-ready');
        requestAnimationFrame(() => { moveRailPill(); moveGlide('#sim-guides', '#sim-glide'); });
      } else {
        entry.target.classList.add('in-view');
        if (entry.target.id === 'gw-pillar') requestAnimationFrame(() => moveGlide('#route-pills', '#route-glide'));
      }
      revealIO.unobserve(entry.target);
    }
  }, { threshold: 0.16 });
  revealIO.observe(winEl);
  all('.reveal-section').forEach(el => revealIO.observe(el));

  function moveGlide(groupSel, glideSel) {
    const grp = $(groupSel), glide = $(glideSel);
    if (!grp || !glide) return;
    const active = grp.querySelector('button[aria-pressed="true"]');
    if (!active) return;
    glide.style.width = active.offsetWidth + 'px';
    glide.style.transform = `translate3d(${active.offsetLeft}px, 0, 0)`;
  }
  window.addEventListener('resize', () => {
    moveGlide('#route-pills', '#route-glide');
    moveGlide('#sim-guides', '#sim-glide');
  });

  /* ======================================================
     3. CLEAN TYPEWRITER INTRO
     ====================================================== */
  const heroCopy = $('#hero-copy');
  let twTimer = 0, twRuns = [], twCursor = null;
  function finishTypewriter() {
    clearTimeout(twTimer); twTimer = 0;
    if (twCursor) { twCursor.remove(); twCursor = null; }
    for (const r of twRuns) { r.node.data = r.text; r.tail.remove(); }
    twRuns = []; heroCopy.classList.remove('is-typing');
  }
  function startTypewriter() {
    finishTypewriter();
    if (reducedMotion.matches) return;
    const targets = [[$('.hero-h1'), en ? 48 : 72], [$('.hero-lead'), en ? 10 : 22]];
    for (const [el, delay] of targets) {
      for (const node of [...el.childNodes]) {
        if (node.nodeType !== Node.TEXT_NODE) continue;
        const text = node.data.replace(/^\s+|\s+$/g, m => m.includes('\n') ? '' : m);
        if (!text) continue;
        const tail = document.createElement('span');
        tail.className = 'tw-untyped'; tail.textContent = text;
        node.data = ''; node.after(tail);
        twRuns.push({ node, text, tail, delay });
      }
    }
    if (!twRuns.length) return;
    twCursor = document.createElement('span');
    twCursor.className = 'tw-cursor'; twCursor.setAttribute('aria-hidden', 'true');
    heroCopy.classList.add('is-typing');
    function stepC(ri, c) {
      const run = twRuns[ri];
      if (c === 1) run.node.after(twCursor);
      run.node.data = run.text.slice(0, c);
      run.tail.textContent = run.text.slice(c);
      if (c < run.text.length) twTimer = setTimeout(stepC, run.delay, ri, c + 1);
      else if (ri + 1 < twRuns.length) twTimer = setTimeout(stepC, 110, ri + 1, 1);
      else finishTypewriter();
    }
    stepC(0, 1);
  }

  /* ======================================================
     4. SCREEN 2 WORKFLOW + SCREEN 3 GATEWAY & MCP PILLARS
     ====================================================== */
  const shotPath = name => '../docs/screenshots/readme/' + (en ? 'en/' : '') + name + '.png';
  const wfData = [
    { dark: 'ssh-dark',    light: 'ssh-light',     zh: '分屏终端与实时负载', en: 'Split Terminal & Metrics' },
    { dark: 'files-dark',  light: 'files',         zh: '双栏文件传输与队列', en: 'Dual-Pane File Transfer' },
    { dark: 'forward',     light: 'forward-light', zh: '端口转发与本地代理', en: 'Port Forwarding & SOCKS5' },
    { dark: 'themes-dark', light: 'themes',        zh: '明暗终端配色设置',   en: 'Terminal Color Schemes' }
  ];
  const wfBtns = all('#wf-steps .wf-step');
  const wfViewport = $('#wf-viewport');
  const wfPreloadCache = new Map();
  let wfPrevIdx = 0;
  let wfCurrentSrc = '';
  let wfCleanupTimer = 0;

  function preloadWfImages() {
    wfData.forEach(item => {
      const src = shotPath(item[theme]);
      if (!wfPreloadCache.has(src)) {
        const im = new Image();
        im.src = src;
        wfPreloadCache.set(src, im);
      }
    });
  }

  function renderWorkflow(animate = false) {
    const cur = wfData[wfIdx];
    wfBtns.forEach((b, i) => b.setAttribute('aria-pressed', String(i === wfIdx)));
    const nextSrc = shotPath(cur[theme]);
    const dir = wfIdx >= wfPrevIdx ? 1 : -1;
    const oldSrc = wfCurrentSrc;
    wfPrevIdx = wfIdx;
    wfCurrentSrc = nextSrc;

    // First render, theme/lang swap, or reduced-motion: swap cleanly without push
    if (!animate || !oldSrc || oldSrc === nextSrc || reducedMotion.matches) {
      clearTimeout(wfCleanupTimer);
      wfViewport.innerHTML = `<span class="wf-slide"><img id="wf-img" width="2880" height="1800" src="${nextSrc}" alt="Burrow"></span>`;
      return;
    }

    // Remove any lingering leaving slides on rapid clicks
    clearTimeout(wfCleanupTimer);
    wfViewport.querySelectorAll('.leave-fwd, .leave-bwd').forEach(el => el.remove());

    const oldSlide = wfViewport.querySelector('.wf-slide');
    if (oldSlide) {
      oldSlide.classList.remove('enter-fwd', 'enter-bwd');
      oldSlide.classList.add(dir > 0 ? 'leave-fwd' : 'leave-bwd');
    }

    const nextSlide = document.createElement('span');
    nextSlide.className = 'wf-slide ' + (dir > 0 ? 'enter-fwd' : 'enter-bwd');
    nextSlide.innerHTML = `<img id="wf-img" width="2880" height="1800" src="${nextSrc}" alt="Burrow">`;
    wfViewport.append(nextSlide);

    wfCleanupTimer = setTimeout(() => {
      if (oldSlide && oldSlide.parentNode) oldSlide.remove();
      nextSlide.classList.remove('enter-fwd', 'enter-bwd');
    }, 460);
  }
  wfBtns.forEach(b => b.onclick = () => {
    const next = Number(b.dataset.wf);
    if (next === wfIdx) return;
    wfIdx = next;
    renderWorkflow(true);
  });

  const gwPillarRoutes = [
    { zh: '多跳串联', en: 'Multi-hop',  parts: ['Mac', 'edge-west (SSH)', 'Atlas LAN (SOCKS5)', 'atlas-api'], hl: 2 },
    { zh: '直连',     en: 'Direct',     parts: ['Mac', 'atlas-api'], hl: 0 },
    { zh: 'SSH 跳板', en: 'SSH Bastion',parts: ['Mac', 'edge-west (SSH)', 'atlas-api'], hl: 1 },
    { zh: 'WireGuard',en: 'WireGuard',  parts: ['Mac', 'wg-01 (WireGuard)', 'atlas-api'], hl: 1 }
  ];
  const rpWrap = $('#route-pills');
  const rpBtns = gwPillarRoutes.map((_, i) => {
    const b = document.createElement('button');
    b.onclick = () => { gwTabIdx = i; renderPillarRoutes(true); };
    rpWrap.append(b);
    return b;
  });
  function renderPillarRoutes(animate = false) {
    const r = gwPillarRoutes[gwTabIdx];
    rpBtns.forEach((b, i) => {
      b.textContent = en ? gwPillarRoutes[i].en : gwPillarRoutes[i].zh;
      b.setAttribute('aria-pressed', String(i === gwTabIdx));
    });
    $('#route-readout').innerHTML = r.parts.map((pt, i) => {
      const inner = i === r.hl ? `<em>${pt}</em>` : pt;
      return animate ? `<b class="r-hop" style="font-weight:inherit;--hi:${i}">${inner}</b>` : inner;
    }).join('<span>→</span>');
    requestAnimationFrame(() => moveGlide('#route-pills', '#route-glide'));
  }

  function renderPillars() {
    $('#pillar-gw-img').src = shotPath(theme === 'dark' ? 'gateway-dark' : 'gateway');
    $('#pillar-mcp-img').src = shotPath(theme === 'dark' ? 'mcp' : 'mcp-light');
    $('#pillar-ap-img').src = shotPath('approval');
    renderPillarRoutes();
  }

  /* ======================================================
     5. SCREEN 4: 1:1 PURE HTML NATIVE BURROW APP ENGINE
     ====================================================== */
  const bSchemes = [
    { name: 'Catppuccin Latte', mode: '浅色', bg: '#fbfbfc', fg: '#4c4f69', p0: '#5c5f77', p1: '#d20f39', p2: '#40a02b', p3: '#df8e1d', p4: '#1e66f5', p5: '#ea76cb', p6: '#179299', cur: '#dc8a78' },
    { name: 'Catppuccin Mocha', mode: '深色', bg: '#1e1e2e', fg: '#cdd6f4', p0: '#45475a', p1: '#f38ba8', p2: '#a6e3a1', p3: '#f9e2af', p4: '#89b4fa', p5: '#f5c2e7', p6: '#94e2d5', cur: '#f5e0dc' },
    { name: 'Dracula',          mode: '深色', bg: '#282a36', fg: '#f8f8f2', p0: '#21222c', p1: '#ff5555', p2: '#50fa7b', p3: '#f1fa8c', p4: '#bd93f9', p5: '#ff79c6', p6: '#8be9fd', cur: '#f8f8f2' },
    { name: 'Nord',             mode: '深色', bg: '#2e3440', fg: '#d8dee9', p0: '#3b4252', p1: '#bf616a', p2: '#a3be8c', p3: '#ebcb8b', p4: '#81a1c1', p5: '#b48ead', p6: '#88c0d0', cur: '#eceff4' }
  ];
  const hostGroups = [
    { name: '生产环境', nameEn: 'Production', open: true, items: [
      { id: 'atlas-api', os: 'ubuntu', osName: 'Ubuntu 24.04 LTS', ip: 'deploy@192.0.2.20', cpu: 26, load: '0.83 0.62 0.51', mem: 42, memU: '6.7 / 16.0 GB', memF: '可用 9.3 GB', disk: 43, down: '4.2 MB/s', up: '894.0 KB/s', procs: [['atlas-api', 16.8], ['atlas-worker', 8.3], ['redis-server', 5.2], ['nginx', 2.4]] },
      { id: 'atlas-db', os: 'debian', osName: 'Debian 12.8', ip: 'deploy@192.0.2.21', cpu: 13, load: '0.41 0.38 0.35', mem: 36, memU: '11.5 / 32.0 GB', memF: '可用 20.5 GB', disk: 51, down: '1.8 MB/s', up: '612.0 KB/s', procs: [['postgres', 9.2], ['walwriter', 2.1], ['pgbouncer', 1.4], ['node_exp', 0.4]] },
      { id: 'atlas-web', os: 'ubuntu', osName: 'Ubuntu 24.04 LTS', ip: 'deploy@192.0.2.22', cpu: 19, load: '0.52 0.48 0.44', mem: 34, memU: '5.4 / 16.0 GB', memF: '可用 10.6 GB', disk: 29, down: '6.8 MB/s', up: '3.1 MB/s', procs: [['nginx', 11.2], ['ssr-worker', 5.4], ['vector', 1.8], ['sshd', 0.3]] },
      { id: 'atlas-worker', os: 'alpine', osName: 'Alpine 3.21', ip: 'deploy@192.0.2.23', cpu: 31, load: '0.94 0.88 0.72', mem: 48, memU: '7.6 / 16.0 GB', memF: '可用 8.4 GB', disk: 22, down: '2.1 MB/s', up: '440.0 KB/s', procs: [['worker-pool', 21.4], ['redis-cli', 4.1], ['crond', 1.2], ['metrics', 0.8]] }
    ]},
    { name: '预发布环境', nameEn: 'Staging', open: true, items: [
      { id: 'canary-api', os: 'debian', osName: 'Debian 12.8', ip: 'deploy@192.0.2.24', cpu: 14, load: '0.31 0.28 0.24', mem: 31, memU: '5.0 / 16.0 GB', memF: '可用 11.0 GB', disk: 28, down: '1.1 MB/s', up: '320.0 KB/s', procs: [['canary-api', 9.4], ['caddy', 1.9], ['otelcol', 1.1], ['sshd', 0.2]] },
      { id: 'canary-web', os: 'debian', osName: 'Debian 12.8', ip: 'deploy@192.0.2.25', cpu: 9, load: '0.18 0.20 0.19', mem: 24, memU: '3.8 / 16.0 GB', memF: '可用 12.2 GB', disk: 24, down: '0.8 MB/s', up: '210.0 KB/s', procs: [['caddy', 4.6], ['node', 2.8], ['vector', 0.9], ['sshd', 0.2]] }
    ]},
    { name: '基础设施', nameEn: 'Infrastructure', open: true, items: [
      { id: 'metrics', os: 'rocky', osName: 'Rocky Linux 9.5', ip: 'ops@192.0.2.26', cpu: 39, load: '1.14 0.96 0.88', mem: 58, memU: '18.6 / 32.0 GB', memF: '可用 13.4 GB', disk: 61, down: '9.6 MB/s', up: '2.3 MB/s', procs: [['victoriamet', 24.1], ['vmagent', 7.2], ['grafana', 4.8], ['nginx', 1.3]] },
      { id: 'edge-west', os: 'debian', osName: 'Debian 12.8', ip: 'ops@192.0.2.27', cpu: 11, load: '0.24 0.22 0.21', mem: 19, memU: '1.5 / 8.0 GB', memF: '可用 6.5 GB', disk: 18, down: '12.4 MB/s', up: '11.9 MB/s', procs: [['wireguard', 5.2], ['sshd', 2.4], ['coredns', 1.6], ['nftables', 0.5]] },
      { id: 'edge-east', os: 'alpine', osName: 'Alpine 3.21', ip: 'ops@192.0.2.28', cpu: 8, load: '0.16 0.15 0.14', mem: 16, memU: '1.3 / 8.0 GB', memF: '可用 6.7 GB', disk: 15, down: '7.1 MB/s', up: '6.8 MB/s', procs: [['wireguard', 3.8], ['sshd', 1.9], ['coredns', 1.1], ['chronyd', 0.2]] },
      { id: 'lab-mini', os: 'macos', osName: 'macOS 15.2', ip: 'ops@192.0.2.29', cpu: 17, load: '1.42 1.28 1.19', mem: 46, memU: '11.0 / 24.0 GB', memF: '可用 13.0 GB', disk: 37, down: '3.4 MB/s', up: '1.2 MB/s', procs: [['orbstack', 8.5], ['burrow', 3.1], ['git-runner', 2.6], ['sshd', 0.4]] }
    ]}
  ];
  const allHosts = hostGroups.flatMap(g => g.items);
  const getHost = id => allHosts.find(h => h.id === id) || allHosts[0];

  let bView = 'ssh', bHostId = 'atlas-api', bFileSite = 'atlas-api', bSchemeIdx = 0, bCustomScheme = false;
  let bFwdOpen = false, bStatsOpen = true, bSiderOpen = true, bFileSiderOpen = true, bSplitOpen = true, bHostQuery = '';
  let bMcpOn = true, bMcpCalls = 46, bMcpBlocks = 2, bGwIdx = 2;

  const bFwds = [
    { name: 'Atlas API', kind: '本地转发', local: '127.0.0.1:18080', remote: 'localhost:8080', note: '目标可达', on: true },
    { name: 'PostgreSQL', kind: '本地转发', local: '127.0.0.1:15432', remote: 'atlas-db:5432', note: '目标可达', on: true },
    { name: 'SOCKS', kind: 'SOCKS5 代理', local: '127.0.0.1:1080', remote: '由应用指定目标', note: '', on: false }
  ];
  const bLocalFiles = [
    { name: 'assets', size: '—', ico: 'folder', dir: true }, { name: 'cmd', size: '—', ico: 'folder', dir: true },
    { name: 'config', size: '—', ico: 'folder', dir: true }, { name: 'internal', size: '—', ico: 'folder', dir: true },
    { name: 'atlas-api.tar.gz', size: '464.0 MB', ico: 'archive', dir: false }, { name: 'compose.yaml', size: '2.8 KB', ico: 'code-xml', dir: false },
    { name: 'Dockerfile', size: '1.2 KB', ico: 'file-text', dir: false }, { name: 'go.mod', size: '13.4 KB', ico: 'file-text', dir: false },
    { name: 'nginx.conf', size: '15.8 KB', ico: 'file-text', dir: false }, { name: 'web-dist.zip', size: '94.0 MB', ico: 'archive', dir: false }
  ];
  const bRemoteFiles = [
    { name: 'assets', size: '—', date: '12月11日 09:40', ico: 'folder' }, { name: 'backups', size: '—', date: '12月10日 10:38', ico: 'folder' },
    { name: 'bin', size: '—', date: '12月9日 11:36', ico: 'folder' }, { name: 'releases', size: '—', date: '12月9日 16:26', ico: 'folder' },
    { name: 'atlas.service', size: '1.2 KB', date: '12月11日 11:20', ico: 'file-text' }, { name: 'compose.yaml', size: '2.8 KB', date: '12月7日 10:22', ico: 'code-xml' },
    { name: 'config.toml', size: '14.6 KB', date: '12月9日 13:16', ico: 'code-xml' }, { name: 'nginx.conf', size: '15.8 KB', date: '12月8日 14:14', ico: 'file-text' },
    { name: 'README.md', size: '16.9 KB', date: '12月7日 15:12', ico: 'file-text' }, { name: 'VERSION', size: '6 B', date: '12月11日 16:10', ico: 'file-text' }
  ];
  const bQueue = [
    { name: 'atlas-api.tar.gz', path: '/Users/demo/Projects/atlas/atlas-api.tar.gz → /srv/app/releases/atlas-api.tar.gz', pct: 65, info: '304.0 MB / 464.0 MB', speed: '10.0 MB/s', state: 'running' },
    { name: 'web-dist.zip', path: '/Users/demo/Projects/atlas/web-dist.zip → /srv/app/public/web-dist.zip', pct: 25, info: '24.0 MB / 94.0 MB', speed: '0 B/s', state: 'paused' },
    { name: 'compose.yaml', path: '/srv/app/compose.yaml → /Users/demo/Projects/atlas/compose.yaml', pct: 100, info: '2.8 KB / 2.8 KB', speed: '用时 1.0 秒', state: 'done' }
  ];
  const bGateways = [
    { grp: 'SSH 网关', name: 'West bastion', proto: 'SSH', addr: 'ops@192.0.2.27:22', upstream: '直连', hopsTxt: '1 跳', hops: [{ k:'起点',n:'本机',s:'本地网络' },{ k:'SSH',n:'West bastion',s:'192.0.2.27:22',cur:true,e:'直连' },{ k:'终点',n:'目标主机',s:'由主机决定',dst:true,e:'SSH 跳转' }] },
    { grp: 'SSH 网关', name: 'East bastion', proto: 'SSH', addr: 'ops@192.0.2.28:22', upstream: '直连', hopsTxt: '1 跳', hops: [{ k:'起点',n:'本机',s:'本地网络' },{ k:'SSH',n:'East bastion',s:'192.0.2.28:22',cur:true,e:'直连' },{ k:'终点',n:'目标主机',s:'由主机决定',dst:true,e:'SSH 跳转' }] },
    { grp: 'SOCKS5 代理', name: 'Atlas LAN', proto: 'SOCKS5', addr: '192.0.2.61:1080', upstream: 'West bastion', hopsTxt: '2 跳', hops: [{ k:'起点',n:'本机',s:'本地网络' },{ k:'SSH',n:'West bastion',s:'192.0.2.27:22',e:'直连' },{ k:'SOCKS5',n:'Atlas LAN',s:'192.0.2.61:1080',cur:true,e:'SSH 通道' },{ k:'终点',n:'目标主机',s:'由主机决定',dst:true,e:'经代理' }] },
    { grp: 'SOCKS5 代理', name: 'Build LAN', proto: 'SOCKS5', addr: '192.0.2.71:1080', upstream: 'East bastion', hopsTxt: '2 跳', hops: [{ k:'起点',n:'本机',s:'本地网络' },{ k:'SSH',n:'East bastion',s:'192.0.2.28:22',e:'直连' },{ k:'SOCKS5',n:'Build LAN',s:'192.0.2.71:1080',cur:true,e:'SSH 通道' },{ k:'终点',n:'目标主机',s:'由主机决定',dst:true,e:'经代理' }] }
  ];
  const bMcpLogs = [
    { time: '09:40:38', ms: '170ms', code: '退出码 0', ok: true, cmd: `cd /srv/app && docker compose ps --format 'table {{.Service}}\\t{{.Status}}' | tail -n +2`, out: 'api       Up 12 days (healthy)\nworker    Up 12 days (healthy)\nredis     Up 18 days (healthy)\nnginx     Up 18 days (healthy)' },
    { time: '09:40:56', ms: '90ms',  code: '退出码 0', ok: true, cmd: `curl -fsS http://localhost:8080/health | jq -r '.checks | to_entries[] | "\\(.key): \\(.value)"'`, out: 'database: ok\ncache: ok' },
    { time: '09:41:19', ms: '运行中', code: '实时',     ok: true, cmd: 'cd /srv/app && docker compose logs --follow --tail 2 api', out: 'atlas-api | 09:41:22 GET /v1/releases 200 11 ms\natlas-api | 09:41:24 GET /v1/metrics  200  2 ms' }
  ];

  function moveRailPill() {
    const active = $(`#bw-rail .bw-rail-btn[data-brail="${bView}"]`);
    const pill = $('#bw-rail-pill');
    if (!active || !pill) return;
    pill.style.transform = `translate3d(0, ${active.offsetTop}px, 0)`;
  }
  window.addEventListener('resize', moveRailPill);

  function setFwdOpen(open) {
    bFwdOpen = open;
    $('#bw-fwd-card').classList.toggle('collapsed', !open);
    $('#bw-tb-fwd').setAttribute('aria-pressed', String(open));
  }
  function syncTitlebarChrome() {
    const isSSH = bView === 'ssh';
    const isFiles = bView === 'files';
    const hasSiderAndTabs = isSSH || isFiles;
    $('#bw-toggle-sider').hidden = !hasSiderAndTabs;
    $('#bw-tabs').hidden = !isSSH;
    $('#bw-file-tabs').hidden = !isFiles;
    // Right toolbar: SSH has bot + route + activity; Files has bot only; Gateways/MCP/Themes have none
    $('#bw-tb-right').hidden = !hasSiderAndTabs;
    $('#bw-tb-fwd').hidden = !isSSH;
    $('#bw-tb-stats').hidden = !isSSH;

    const siderOpenNow = isSSH ? bSiderOpen : bFileSiderOpen;
    $('#bw-toggle-sider').setAttribute('aria-pressed', String(siderOpenNow));
    winEl.classList.toggle('sider-folded', hasSiderAndTabs && !siderOpenNow);
  }

  function switchBView(next, { openFwd = false, popAp = false } = {}) {
    const changed = next !== bView;
    bView = next;
    all('#bw-rail .bw-rail-btn').forEach(b => b.setAttribute('aria-pressed', String(b.dataset.brail === bView)));
    moveRailPill();
    syncTitlebarChrome();
    ['ssh', 'files', 'gateway', 'mcp', 'themes'].forEach(v => {
      const el = $('#bview-' + v);
      el.hidden = v !== bView;
      if (v === bView && changed) { el.classList.remove('anim-enter'); void el.offsetWidth; el.classList.add('anim-enter'); }
    });
    if (openFwd && bView === 'ssh') setFwdOpen(true);
    all('#sim-guides .sim-pill').forEach(b => {
      const m = b.dataset.simview === 'forward' ? (bView === 'ssh' && bFwdOpen) : (b.dataset.simview === bView && !(bView === 'ssh' && bFwdOpen));
      b.setAttribute('aria-pressed', String(m));
    });
    requestAnimationFrame(() => moveGlide('#sim-guides', '#sim-glide'));
    if (bView === 'gateway') renderBGateways(true);
    if (popAp && bView === 'mcp') $('#bw-modal-mask').classList.add('open');
  }

  all('#bw-rail .bw-rail-btn').forEach(b => b.onclick = () => switchBView(b.dataset.brail));
  all('#sim-guides .sim-pill').forEach(b => b.onclick = () => {
    const v = b.dataset.simview;
    if (v === 'forward') switchBView('ssh', { openFwd: true });
    else if (v === 'mcp') switchBView('mcp', { popAp: true });
    else { if (v === 'ssh') setFwdOpen(false); switchBView(v); }
  });
  $('#bw-tb-mcp').onclick = () => switchBView('mcp');
  $('#bw-tb-fwd').onclick = () => {
    if (bView !== 'ssh') switchBView('ssh');
    setFwdOpen(!bFwdOpen);
    all('#sim-guides .sim-pill').forEach(b => b.setAttribute('aria-pressed', String(bFwdOpen ? b.dataset.simview === 'forward' : b.dataset.simview === 'ssh'))); requestAnimationFrame(() => moveGlide('#sim-guides', '#sim-glide'));
  };
  $('#bw-fwd-close').onclick = () => { setFwdOpen(false); all('#sim-guides .sim-pill').forEach(b => b.setAttribute('aria-pressed', String(b.dataset.simview === 'ssh'))); requestAnimationFrame(() => moveGlide('#sim-guides', '#sim-glide')); };
  $('#bw-tb-stats').onclick = () => { if (bView !== 'ssh') switchBView('ssh'); bStatsOpen = !bStatsOpen; $('#bw-stats-card').classList.toggle('collapsed', !bStatsOpen); $('#bw-tb-stats').setAttribute('aria-pressed', String(bStatsOpen)); };
  $('#bw-toggle-sider').onclick = () => {
    if (bView === 'ssh') {
      bSiderOpen = !bSiderOpen;
      $('#bw-ssh-sider').classList.toggle('collapsed', !bSiderOpen);
    } else if (bView === 'files') {
      bFileSiderOpen = !bFileSiderOpen;
      $('#bw-files-sider').classList.toggle('collapsed', !bFileSiderOpen);
    }
    syncTitlebarChrome();
  };
  $('#bw-toggle-split').onclick = () => { bSplitOpen = !bSplitOpen; $('#bw-panes').classList.toggle('single', !bSplitOpen); };
  $('#bw-close-p2').onclick = () => { bSplitOpen = false; $('#bw-panes').classList.add('single'); };
  $('#bw-pane-1').onclick = () => { $('#bw-pane-1').classList.add('focused'); $('#bw-pane-2').classList.remove('focused'); $('#bw-cmd-in').focus(); };
  $('#bw-pane-2').onclick = () => { $('#bw-pane-2').classList.add('focused'); $('#bw-pane-1').classList.remove('focused'); };

  function renderHostTree() {
    const q = bHostQuery.trim().toLowerCase();
    $('#bw-host-tree').innerHTML = hostGroups.map((g, gi) => {
      const filtered = g.items.filter(h => !q || h.id.includes(q) || h.ip.includes(q) || h.os.includes(q));
      if (!filtered.length) return '';
      return `<button class="bw-grp-btn${g.open ? '' : ' is-closed'}" data-gfold="${gi}">${bIcon('chevron-down', 'xs')}<span>${en ? g.nameEn : g.name}</span><span class="bw-grp-cnt">${filtered.length}</span></button>` +
        (g.open ? filtered.map(h => `<button class="bw-host-row" data-bhost="${h.id}" aria-selected="${h.id === bHostId}">${osBadge(h.os)}<div class="bw-host-meta"><span class="bw-host-name">${h.id}</span><span class="bw-host-sub">${h.ip}</span></div></button>`).join('') : '');
    }).join('');
    all('[data-gfold]').forEach(b => b.onclick = () => { hostGroups[Number(b.dataset.gfold)].open = !hostGroups[Number(b.dataset.gfold)].open; renderHostTree(); });
    all('[data-bhost]').forEach(b => b.onclick = () => selectBHost(b.dataset.bhost));
  }
  $('#bw-host-search').oninput = e => { bHostQuery = e.target.value; renderHostTree(); };

  function applyBScheme() {
    const s = bSchemes[bSchemeIdx];
    [$('#bw-pane-1'), $('#bw-pane-2')].forEach(el => { el.style.background = s.bg; el.style.color = s.fg; });
    $('#bp1-prompt').style.color = s.p2;
    const h = getHost(bHostId);
    $('#bp1-out').innerHTML =
      `<span style="color:${s.p4}">›</span> cd /srv/app\n` +
      `<span style="color:${s.p4}">›</span> git log -3 --oneline\n` +
      `<span style="color:${s.p3}">a18b4d3</span> (<span style="color:${s.p6}">HEAD</span> → <span style="color:${s.p2}">main</span>) Add route metrics\n` +
      `<span style="color:${s.p3}">3f7a2ab</span> Serve cached project summaries\n\n` +
      `<span style="color:${s.p4}">›</span> docker compose ps\n` +
      `<span style="color:${s.p4};font-weight:600">SERVICE   STATUS                PORT</span>\n` +
      `api       <span style="color:${s.p2}">Up 12 days (healthy)</span>  8080\n` +
      `worker    <span style="color:${s.p2}">Up 12 days (healthy)</span>  -\n` +
      `redis     <span style="color:${s.p2}">Up 18 days (healthy)</span>  6379\n\n` +
      `<span style="color:${s.p4}">›</span> curl -s localhost:8080/health | jq\n` +
      `{\n  <span style="color:${s.p4}">"host"</span>: <span style="color:${s.p2}">"${h.id}"</span>, <span style="color:${s.p4}">"status"</span>: <span style="color:${s.p2}">"healthy"</span>, <span style="color:${s.p4}">"db"</span>: <span style="color:${s.p2}">"ok"</span>\n}\n\n` +
      `<span style="color:${s.p4}">›</span> docker compose logs --tail 3 api\n` +
      `<span style="opacity:.6">09:41:16</span> <span style="color:${s.p5}">POST</span> /v1/events   <span style="color:${s.p2}">202</span> 23ms\n` +
      `<span style="opacity:.6">09:41:17</span> GET  /health      <span style="color:${s.p2}">200</span>  1ms\n` +
      `<span style="opacity:.6">09:41:24</span> GET  /metrics     <span style="color:${s.p2}">200</span>  2ms`;

    $('#bp2-out').innerHTML =
      `<span style="color:${s.p4}">›</span> systemctl status postgresql@17-main\n` +
      `<span style="color:${s.p2}">●</span> postgresql@17-main.service\n` +
      `   Active: <span style="color:${s.p2}">active (running)</span> for 18 days\n` +
      `   Main PID: 1432 (postgres) · Memory: 3.2G\n\n` +
      `<span style="color:${s.p4}">›</span> pg_isready\n` +
      `/var/run/postgresql:5432 - <span style="color:${s.p2}">accepting connections</span>\n\n` +
      `<span style="color:${s.p4}">›</span> psql atlas\n` +
      `<span style="color:${s.p4}">atlas⇒</span> SELECT state, count(*) FROM pg_stat_activity GROUP BY 1;\n` +
      ` state  | count\n--------+-------\n active |     4\n idle   |    12\n\n` +
      `<span style="color:${s.p4}">›</span> df -h /data\n` +
      `/dev/vda1    80G   18G   62G  23% /\n` +
      `/dev/vdb1   500G  214G  286G  43% /data\n\n` +
      `<span style="color:${s.p2}">deploy@atlas-db:/srv/app#</span> <span class="bw-p2-cur" style="display:inline-block;width:6px;height:12px;border:1px solid ${s.fg};vertical-align:-2px;opacity:.85"></span>`;

    $('#bset-meta').textContent = `${s.name} · JetBrains Mono 13.0 / 20`;
    const prev = $('#bset-preview');
    prev.style.background = s.bg; prev.style.color = s.fg;
    prev.innerHTML =
      `<span style="color:${s.p2}">deploy@prod-web-01</span>:<span style="color:${s.p4}">/srv/app</span>$ git status -sb\n` +
      `<span style="color:${s.p2}">## main...origin/main</span>\n` +
      ` <span style="color:${s.p3}">M</span> config/nginx.conf\n` +
      `<span style="color:${s.p1}">??</span> scripts/backup.sh\n` +
      `<span style="color:${s.p2}">deploy@prod-web-01</span>:<span style="color:${s.p4}">/srv/app</span>$<span style="display:inline-block;width:7px;height:13px;background:${s.cur};vertical-align:-2px;margin-left:2px"></span>`;

    $('#bset-cards').innerHTML = bSchemes.map((sc, i) => {
      const bar = [sc.p0, sc.p1, sc.p2, sc.p3, sc.p4, sc.p5, sc.p6, sc.fg].map(c => `<i style="background:${c}"></i>`).join('');
      return `<button class="bw-scheme-card" data-bscheme="${i}" aria-pressed="${i === bSchemeIdx}">` +
        `<div class="bw-scheme-term" style="background:${sc.bg};color:${sc.fg}"><div style="color:${sc.p2}">deploy@web:~$ ls</div><div>src  bin  a.js</div><div><span style="color:${sc.p3}">WARN</span> <span style="color:${sc.p1}">ERR</span> <span style="color:${sc.p2}">ok</span></div><div class="bw-ansi-bar">${bar}</div></div>` +
        `<div style="display:flex;justify-content:space-between;align-items:center;font-size:11px;padding:0 2px"><strong style="font-weight:580;color:var(--bw-ink)">${sc.name}</strong><span style="font-size:10px;color:var(--bw-blue-txt)">${sc.mode}</span></div></button>`;
    }).join('');
    all('[data-bscheme]').forEach(b => b.onclick = () => { bCustomScheme = true; bSchemeIdx = Number(b.dataset.bscheme); applyBScheme(); });
  }

  $('#bw-cmd-form').onsubmit = e => {
    e.preventDefault();
    const inp = $('#bw-cmd-in'), cmd = inp.value.trim(); inp.value = '';
    if (!cmd) return;
    const s = bSchemes[bSchemeIdx], out = $('#bp1-out');
    if (cmd === 'clear') { out.innerHTML = ''; return; }
    const h = getHost(bHostId);
    const map = {
      help: 'Commands: ps, ls, uptime, whoami, uname -a, clear',
      ps: 'api       Up 12 days (healthy)  :8080\nworker    Up 12 days (healthy)\nredis     Up 18 days (healthy)  :6379',
      ls: 'assets/  backups/  compose.yaml  config.toml  nginx.conf  releases/',
      uptime: `17:04:12 up 19 days, 0:24,  2 users,  load average: ${h.load}`,
      whoami: `${h.ip.split('@')[0]} (${h.id})`,
      'uname -a': `Linux ${h.id} 6.8.0-87-generic x86_64 GNU/Linux`
    };
    const reply = map[cmd] || `burrow-demo: '${cmd.replace(/[<>&]/g, '')}' (try help / ps / ls / uptime / clear)`;
    out.insertAdjacentHTML('beforeend', `<div class="bw-line-new" style="margin-top:8px"><span style="color:${s.p4}">›</span> ${cmd.replace(/[<>&]/g, '')}\n<span style="color:${s.p2}">${reply}</span></div>`);
    const sc = $('#bp1-scroll'); sc.scrollTop = sc.scrollHeight;
  };

  let bWave = [20, 26, 23, 33, 28, 22, 27, 41, 31, 24, 29, 25, 21, 27, 34, 26];
  function drawBWave() {
    const d = bWave.map((v, i) => `${i === 0 ? 'M' : 'L'}${(i * 11.4).toFixed(1)},${Math.max(3, Math.min(31, 30 - (v - 6) * 0.62)).toFixed(1)}`).join(' ');
    $('#bs-cpu-wave').innerHTML = `<path d="${d}"/>`;
  }
  setInterval(() => {
    if ($('#bview-ssh').hidden || !bStatsOpen) return;
    const h = getHost(bHostId);
    const v = Math.max(5, Math.min(68, Math.round(h.cpu + (Math.random() - 0.5) * 8)));
    bWave.push(v); if (bWave.length > 16) bWave.shift();
    $('#bs-cpu').textContent = v + '%'; $('#bf-cpu').textContent = v + '%';
    $('#bs-peak').textContent = (en ? 'Peak ' : '峰值 ') + Math.max(...bWave) + '%';
    drawBWave();
  }, 1600);

  function selectBHost(id) {
    bHostId = id; const h = getHost(id);
    all('#bw-tabs .bw-tab').forEach(b => b.setAttribute('aria-selected', String(b.dataset.btab === id)));
    renderHostTree();
    $('#bp1-name').textContent = h.id; $('#bp1-addr').textContent = h.ip + ':22';
    $('#bp1-prompt').textContent = `${h.ip.split('@')[0]}@${h.id}:/srv/app#`;
    $('#bw-fwd-host').textContent = h.id; $('#bf-cpu').textContent = h.cpu + '%'; $('#bf-mem').textContent = h.mem + '%';
    $('#bs-os-tile').outerHTML = osBadge(h.os).replace('class="bw-os-tile"', 'class="bw-os-tile" id="bs-os-tile"');
    $('#bs-host').textContent = h.id; $('#bs-cpu').textContent = h.cpu + '%'; $('#bs-load').textContent = h.load;
    $('#bs-mem').textContent = h.mem + '%'; $('#bs-mem-bar').style.width = h.mem + '%';
    $('#bs-mem-used').textContent = h.memU; $('#bs-mem-free').textContent = en ? h.memF.replace('可用 ', 'Free ') : h.memF;
    $('#bs-disk').textContent = h.disk + '%'; $('#bs-disk-bar').style.width = h.disk + '%';
    $('#bs-down').textContent = h.down; $('#bs-up').textContent = h.up; $('#bs-os-name').textContent = h.osName;
    $('#bs-procs').innerHTML = h.procs.map(([n, pct]) => `<div class="bw-proc-row"><i class="bw-proc-bg" style="width:${Math.min(100, pct*3.8)}%"></i><span>${n}</span><span style="color:var(--bw-ink);font-weight:560">${pct.toFixed(1)}%</span></div>`).join('');
    bWave = bWave.map(() => Math.max(5, h.cpu + Math.round((Math.random() - 0.5) * 10)));
    drawBWave(); applyBScheme();
  }
  all('#bw-tabs .bw-tab').forEach(b => b.onclick = () => { switchBView('ssh'); selectBHost(b.dataset.btab); });

  function renderBFwds() {
    const run = bFwds.filter(f => f.on).length;
    $('#bw-fwd-cnt').textContent = en ? `${run} active` : `${run} 条运行`;
    $('#bw-fwd-rows').innerHTML = bFwds.map((f, i) =>
      `<div class="bw-fwd-row"><div><strong>${f.name}</strong><span class="bw-fwd-sub">${f.kind}</span></div><code style="color:var(--bw-sec)">${f.local}</code><div><code style="color:var(--bw-ink)">${f.remote}</code>${f.note ? `<span class="bw-fwd-sub" style="color:var(--bw-green-txt)">${f.note}</span>` : ''}</div><button class="bw-fwd-pill ${f.on ? 'on' : 'off'}" data-bfwd="${i}">● ${f.on ? (en ? 'Listening' : '监听中') : (en ? 'Stopped' : '已停止')}</button></div>`
    ).join('');
    all('[data-bfwd]').forEach(b => b.onclick = () => { bFwds[Number(b.dataset.bfwd)].on = !bFwds[Number(b.dataset.bfwd)].on; renderBFwds(); });
  }
  function selectFileSite(id) {
    bFileSite = id;
    all('#bw-file-tabs .bw-tab').forEach(b => b.setAttribute('aria-selected', String(b.dataset.ftab === id)));
    $('#bw-remote-crumb').textContent = `${id} › srv › app`;
    renderBFiles();
  }
  all('#bw-file-tabs .bw-tab').forEach(b => b.onclick = () => selectFileSite(b.dataset.ftab));

  function renderBFiles() {
    $('#bw-file-sites').innerHTML = hostGroups.map(g =>
      `<div class="bw-grp-btn">${bIcon('chevron-down', 'xs')}<span>${en ? g.nameEn : g.name}</span><span class="bw-grp-cnt">${g.items.length}</span></div>` +
      g.items.map(h => `<button class="bw-host-row" data-fsite="${h.id}" aria-selected="${h.id === bFileSite}"><span class="bw-os-tile" style="background:var(--bw-blue-sub);color:var(--bw-blue-txt)">${bIcon('folder', 'sm')}</span><div class="bw-host-meta"><span class="bw-host-name">${h.id}</span><span class="bw-host-sub">${h.ip}</span></div></button>`).join('')
    ).join('');
    all('[data-fsite]').forEach(b => b.onclick = () => selectFileSite(b.dataset.fsite));
    $('#bw-local-list').innerHTML = bLocalFiles.map((f, i) =>
      `<div class="bw-ftbl-row"><span class="bw-fname"><i style="color:${f.dir ? 'var(--bw-blue-txt)' : 'var(--bw-sec)'}">${bIcon(f.ico, 'sm')}</i>${f.name}</span><span class="mono" style="font-size:10.5px;color:var(--bw-muted)">${f.size}</span>${f.dir ? `<span style="text-align:right;color:var(--bw-muted);font-size:10.5px">${en ? 'Folder' : '目录'}</span>` : `<button class="bw-up-chip" data-bup="${i}">${en ? 'Upload ↑' : '上传 ↑'}</button>`}</div>`
    ).join('');
    $('#bw-remote-list').innerHTML = bRemoteFiles.map(f =>
      `<div class="bw-ftbl-row"><span class="bw-fname"><i style="color:${f.ico === 'folder' ? 'var(--bw-blue-txt)' : 'var(--bw-sec)'}">${bIcon(f.ico, 'sm')}</i>${f.name}</span><span class="mono" style="font-size:10.5px;color:var(--bw-muted)">${f.size}</span><span style="text-align:right;font-size:10.5px;color:var(--bw-muted)">${f.date}</span></div>`
    ).join('');
    all('[data-bup]').forEach(b => b.onclick = () => {
      const f = bLocalFiles[Number(b.dataset.bup)];
      bQueue.unshift({ name: f.name, path: `/Users/demo/Projects/atlas/${f.name} → /srv/app/${f.name}`, pct: 10, info: `0.4 MB / ${f.size}`, speed: '11.2 MB/s', state: 'running', fresh: true });
      renderBQueue();
    });
  }
  function renderBQueue() {
    const run = bQueue.filter(q => q.state === 'running').length;
    $('#bq-total').textContent = (en ? 'All ' : '全部 ') + bQueue.length;
    $('#bq-running').textContent = (en ? 'Active ' : '进行中 ') + run;
    $('#bq-speed').textContent = run ? (en ? `${(run * 10.0).toFixed(1)} MB/s · ~00:23 left` : `总速度 ${(run * 10.0).toFixed(1)} MB/s · 剩余约 00:23`) : (en ? 'Idle' : '队列空闲');
    $('#bw-queue-list').innerHTML = bQueue.map((q, i) => {
      const isDone = q.state === 'done', isRun = q.state === 'running';
      const freshCls = q.fresh ? ' is-new' : ''; q.fresh = false;
      const bg = isDone ? 'var(--bw-green-sub)' : 'var(--bw-blue-sub)', col = isDone ? 'var(--bw-green-txt)' : 'var(--bw-blue-txt)';
      const bar = isDone ? 'var(--bw-green)' : isRun ? 'var(--bw-blue)' : 'var(--bw-muted)';
      const st = isDone ? `<span class="bw-fwd-pill on">${en ? 'Done' : '已完成'}</span>` : `<button class="bw-fwd-pill ${isRun ? 'on' : 'off'}" data-bq="${i}">● ${isRun ? (en ? 'Active' : '进行中') : (en ? 'Paused' : '已暂停')}</button>`;
      return `<div class="bw-dock-row${freshCls}"><span class="bw-q-ico" style="background:${bg};color:${col}">${bIcon(isDone ? 'circle-check' : 'upload', 'sm')}</span><div style="min-width:0"><strong style="display:block;overflow:hidden;text-overflow:ellipsis;white-space:nowrap">${q.name}</strong><span class="mono" style="display:block;font-size:9.5px;color:var(--bw-muted);overflow:hidden;text-overflow:ellipsis;white-space:nowrap">${q.path}</span></div><div><div class="bw-st-lbl" style="font-size:10px"><span>${q.info}</span><span class="mono">${q.pct}%</span></div><div class="bw-meter" style="margin-top:3px"><i style="width:${q.pct}%;background:${bar}"></i></div></div><span class="mono" style="font-size:10.5px;color:${isRun ? 'var(--bw-blue-txt)' : 'var(--bw-muted)'}">${q.speed}</span>${st}</div>`;
    }).join('');
    all('[data-bq]').forEach(b => b.onclick = () => { const j = bQueue[Number(b.dataset.bq)]; j.state = j.state === 'running' ? 'paused' : 'running'; j.speed = j.state === 'running' ? '10.0 MB/s' : '0 B/s'; renderBQueue(); });
  }
  setInterval(() => {
    if ($('#bview-files').hidden) return;
    let chg = false;
    for (const q of bQueue) if (q.state === 'running') { q.pct = Math.min(100, q.pct + 4); if (q.pct >= 100) { q.state = 'done'; q.speed = en ? '1.8s' : '用时 1.8 秒'; } chg = true; }
    if (chg) renderBQueue();
  }, 900);

  function renderBGateways(anim = false) {
    const groups = ['SSH 网关', 'SOCKS5 代理'];
    $('#bw-gw-list').innerHTML = groups.map(grp => {
      const list = bGateways.map((g, idx) => ({ ...g, idx })).filter(g => g.grp === grp);
      return `<div class="bw-grp-btn">${bIcon('chevron-down', 'xs')}<span>${grp}</span><span class="bw-grp-cnt">${list.length}</span></div>` +
        list.map(g => `<button class="bw-host-row" data-bgw="${g.idx}" aria-selected="${g.idx === bGwIdx}"><span class="bw-os-tile" style="background:${g.proto === 'SOCKS5' ? 'var(--bw-violet-sub)' : 'var(--bw-blue-sub)'};color:${g.proto === 'SOCKS5' ? 'var(--bw-violet)' : 'var(--bw-blue-txt)'}">${bIcon(g.proto === 'SOCKS5' ? 'globe' : 'square-terminal', 'sm')}</span><div class="bw-host-meta"><span class="bw-host-name">${g.name}</span><span class="bw-host-sub">${g.addr}</span></div><span style="font-size:10px;color:var(--bw-muted)">${g.hopsTxt}</span></button>`).join('');
    }).join('');
    all('[data-bgw]').forEach(b => b.onclick = () => { bGwIdx = Number(b.dataset.bgw); $('#bgw-test-out').hidden = true; renderBGateways(true); });
    const g = bGateways[bGwIdx];
    $('#bgw-ico').innerHTML = bIcon(g.proto === 'SOCKS5' ? 'globe' : 'square-terminal');
    $('#bgw-name').textContent = g.name; $('#bgw-proto').textContent = g.proto; $('#bgw-addr').textContent = g.addr;
    $('#bgw-hops').innerHTML = g.hops.map((h, i) =>
      (i === 0 ? '' : `<div class="hop-link"><span>${h.e}</span><div class="hop-track"></div></div>`) +
      `<div class="bw-gw-node${h.cur ? ' cur' : ''}${h.dst ? ' dst' : ''}${anim ? ' anim-hop' : ''}" style="--hi:${i}">${h.cur ? `<span class="bw-cur-pill">${en ? 'Current' : '本网关'}</span>` : ''}<div style="font-size:10px;color:var(--bw-muted)">${h.k}</div><div style="font-size:12.5px;font-weight:600;margin-top:2px">${h.n}</div><div class="mono" style="font-size:10px;color:var(--bw-sec);margin-top:2px">${h.s}</div></div>`
    ).join('');
    $('#bgw-cfg').innerHTML =
      `<div class="bw-sys-row"><span>${en ? 'Endpoint' : '地址'}</span><span>${g.addr}</span></div>` +
      `<div class="bw-sys-row"><span>${en ? 'Auth' : '认证'}</span><span>${en ? 'None' : '无认证'}</span></div>` +
      `<div class="bw-sys-row"><span>${en ? 'Upstream' : '上游网关'}</span><span style="color:var(--bw-blue-txt)">${g.upstream}</span></div>` +
      `<div class="bw-sys-row"><span>${en ? 'Mode' : '连接方式'}</span><span>${en ? 'Per target' : '按目标建连'}</span></div>`;
  }
  $('#bgw-test').onclick = () => {
    const out = $('#bgw-test-out'), box = $('.bw-gw-path-box'), btn = $('#bgw-test');
    box.classList.add('is-testing'); btn.querySelector('.b-ico')?.classList.add('bw-spinning');
    out.hidden = false; out.classList.remove('bw-line-new'); out.style.color = 'var(--bw-sec)';
    out.textContent = en ? 'Testing handshake through upstream...' : '正在经上游网关测试握手...';
    setTimeout(() => {
      box.classList.remove('is-testing'); btn.querySelector('.b-ico')?.classList.remove('bw-spinning');
      const ms = 12 + Math.floor(Math.random() * 14);
      out.style.color = 'var(--bw-green-txt)';
      out.textContent = en ? `✓ Handshake ok via ${bGateways[bGwIdx].name} (${ms} ms)` : `✓ 测试通过 · 经 ${bGateways[bGwIdx].name} 握手成功 (${ms} ms)`;
      void out.offsetWidth; out.classList.add('bw-line-new');
    }, 520);
  };

  function renderBMcp() {
    $('#bmcp-sw').setAttribute('aria-pressed', String(bMcpOn));
    $('#bmcp-st').textContent = bMcpOn ? (en ? '● Running' : '● 运行中') : (en ? '● Stopped' : '● 已停止');
    $('#bmcp-st').style.color = bMcpOn ? 'var(--bw-green-txt)' : 'var(--bw-muted)';
    $('#bmcp-cnt').innerHTML = en ? `Calls <b style="color:var(--bw-ink)">${bMcpCalls}</b> · Blocked <b style="color:var(--bw-amber-txt)">${bMcpBlocks}</b>` : `今日调用 <b style="color:var(--bw-ink)">${bMcpCalls}</b> · 拦截 <b style="color:var(--bw-amber-txt)">${bMcpBlocks}</b>`;
    $('#bmcp-stream').innerHTML =
      `<div style="display:flex;justify-content:space-between;align-items:center;padding-bottom:8px;border-bottom:1px solid var(--bw-divider)"><div><strong>atlas-api</strong> <span class="bw-kbd" style="margin-left:4px">SSH</span> <span style="color:var(--bw-blue-txt);font-size:11px;margin-left:6px">● ${en ? 'Live' : '运行中'}</span><div class="mono" style="font-size:10px;color:var(--bw-muted);margin-top:2px">deploy@192.0.2.20:22</div></div><button class="bw-btn-ctrl" id="bmcp-btn-trig">${en ? 'Simulate approval' : '模拟审批拦截'}</button></div>` +
      bMcpLogs.map(item =>
        `<div class="bw-cmd-card${item.fresh ? ' is-new' : ''}"><div style="display:flex;justify-content:space-between;align-items:center;font-size:11px"><span style="display:inline-flex;align-items:center;gap:6px;font-weight:580"><i style="color:${item.ok ? 'var(--bw-green-txt)' : 'var(--bw-red-txt)'}">${bIcon(item.ok ? 'circle-check' : 'circle-alert', 'sm')}</i>${en ? 'Command' : '命令执行'} <span class="mono" style="font-weight:400;color:var(--bw-muted)">${item.time}</span></span><span class="mono" style="display:inline-flex;align-items:center;gap:6px"><span style="color:var(--bw-muted)">${item.ms}</span><span class="bw-fwd-pill ${item.ok ? 'on' : 'off'}" style="${item.ok ? '' : 'background:var(--bw-red-sub);color:var(--bw-red-txt)'}">${item.code}</span></span></div><div class="bw-io-box"><span style="color:var(--bw-blue-txt)">$</span> ${item.cmd}</div><div class="bw-io-box" style="color:var(--bw-sec)">${item.out}</div></div>`
      ).join('');
    bMcpLogs.forEach(x => { x.fresh = false; });
    $('#bmcp-btn-trig').onclick = () => { $('#bw-modal-mask').classList.add('open'); };
  }
  function resolveApproval(allow) {
    $('#bw-modal-mask').classList.remove('open');
    if (allow === null) return;
    const ts = new Date().toTimeString().slice(0, 8);
    if (allow) { bMcpCalls++; bMcpLogs.unshift({ time: ts, ms: '280ms', code: en ? 'exit 0' : '退出码 0', ok: true, fresh: true, cmd: 'cd /srv/app && docker compose restart worker', out: '[+] Restarting 1/1 Container atlas-worker  Started' }); }
    else { bMcpBlocks++; bMcpLogs.unshift({ time: ts, ms: '0ms', code: en ? 'Denied' : '已拒绝', ok: false, fresh: true, cmd: 'cd /srv/app && docker compose restart worker', out: 'Request denied by operator. Service left running.' }); }
    renderBMcp();
  }
  $('#bmcp-sw').onclick = () => { bMcpOn = !bMcpOn; renderBMcp(); };
  $('#bmcp-open-ap').onclick = () => { $('#bw-modal-mask').classList.add('open'); };
  $('#bap-allow').onclick = () => resolveApproval(true);
  $('#bap-deny').onclick = () => resolveApproval(false);
  $('#bap-x').onclick = () => resolveApproval(null);

  /* ======================================================
     6. GLOBAL RENDER, THEME/LANG, DROPDOWN & LIGHTBOX
     ====================================================== */
  function renderAll(retype = false) {
    finishTypewriter();
    root.dataset.theme = theme;
    root.lang = en ? 'en' : 'zh-Hans';
    if (!bCustomScheme) bSchemeIdx = theme === 'dark' ? 1 : 0;
    document.title = en ? 'Burrow — Native SSH workspace' : 'Burrow — 原生 SSH 工作区';
    i18nNodes.forEach(([el, zh, english]) => { el.innerHTML = en ? english : zh; });
    labels.forEach(([el, zh, english]) => { el.ariaLabel = en ? english : zh; });
    const docFile = name => repo + '/blob/main/' + name + (en ? '.md' : '.zh.md');
    const docs = {
      readme: docFile('README') + (en ? '#guides' : '#使用文档'),
      mcp: docFile('docs/mcp'),
      storage: docFile('docs/storage'),
      architecture: docFile('README') + (en ? '#architecture' : '#项目架构'),
      platform: docFile('docs/platform-support')
    };
    all('[data-doc]').forEach(a => { if (docs[a.dataset.doc]) a.href = docs[a.dataset.doc]; });
    renderDownloads();
    $('#lang-btn').textContent = en ? '中文' : 'EN';
    $('#theme-btn').textContent = theme === 'dark' ? (en ? 'Light' : '浅色') : (en ? 'Dark' : '深色');
    const hs = $('#bw-host-search'); if (hs) hs.placeholder = en ? hs.dataset.phEn : '搜索主机、标签';
    $('#bs-cores').textContent = en ? '8 cores' : '8 核';
    $('#bs-peak').textContent = (en ? 'Peak ' : '峰值 ') + Math.max(...bWave) + '%';
    renderWorkflow();
    preloadWfImages();
    renderPillars();
    selectBHost(bHostId);
    renderBFwds();
    renderBFiles();
    renderBQueue();
    renderBGateways();
    renderBMcp();
    syncTitlebarChrome();
    requestAnimationFrame(() => { moveRailPill(); moveGlide('#route-pills', '#route-glide'); moveGlide('#sim-guides', '#sim-glide'); });
    if (retype) startTypewriter();
  }

  $('#lang-btn').onclick = () => { en = !en; renderAll(true); };
  $('#theme-btn').onclick = () => { theme = theme === 'dark' ? 'light' : 'dark'; renderAll(false); };

  const more = $('#more-dl'), pop = $('#dl-pop');
  more.onclick = e => { e.stopPropagation(); const open = pop.hidden; pop.hidden = !open; more.setAttribute('aria-expanded', String(open)); };
  document.addEventListener('click', () => { pop.hidden = true; more.setAttribute('aria-expanded', 'false'); });

  const dlg = $('#lightbox'), dlgImg = $('#dlg-img'), dlgTitle = $('#dlg-title');
  const openBox = (src, title) => { dlgImg.src = src; dlgTitle.textContent = title; dlg.showModal(); };
  $('#wf-viewport').onclick = () => openBox(wfCurrentSrc, en ? wfData[wfIdx].en : wfData[wfIdx].zh);
  all('[data-zoom]').forEach(btn => btn.onclick = () => {
    const k = btn.dataset.zoom;
    if (k === 'approval') openBox(shotPath('approval'), en ? 'MCP Approval Prompt' : 'MCP 人工审批弹窗');
    else if (k === 'mcp') openBox(shotPath(theme === 'dark' ? 'mcp' : 'mcp-light'), en ? 'AI Sessions' : 'MCP 实时会话');
    else openBox(shotPath(theme === 'dark' ? 'gateway-dark' : 'gateway'), en ? 'Connection Gateways' : '连接网关');
  });
  $('#dlg-close').onclick = () => dlg.close();
  dlg.onclick = e => { if (e.target === dlg) dlg.close(); };

  renderAll(true);
  syncHeroWithScroll(window.scrollY);
})();
