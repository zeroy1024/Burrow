(() => {
  const $ = s => document.querySelector(s);
  const all = s => [...document.querySelectorAll(s)];
  const root = document.documentElement;
  const reducedMotion = matchMedia('(prefers-reduced-motion: reduce)');
  const i18nNodes = all('[data-en]').map(el => [el, el.innerHTML, el.dataset.en]);

  const repo = 'https://github.com/zeroy1024/Burrow';
  const release = $('.hero-meta .version').textContent.trim().replace(/^v/, '');
  const releasedAssets = null;
  const allSystems = [
    ['macOS Apple Silicon', 'Apple Silicon · macOS 13+', 'burrow-' + release + '-arm64.dmg', '.dmg', 'macOS arm64 (.dmg)', 'mac-arm64'],
    ['macOS Intel', 'Intel x64 · macOS 13+', 'burrow-' + release + '-amd64.dmg', '.dmg', 'macOS amd64 (.dmg)', 'mac-amd64'],
    ['macOS Universal', 'Apple Silicon + Intel · macOS 13+', 'burrow-' + release + '-universal.dmg', '.dmg', 'macOS universal (.dmg)', 'mac-universal'],
    ['Windows x64', 'Intel / AMD', 'burrow-setup-' + release + '-amd64.exe', '.exe', 'Windows x64 (.exe)', 'win-amd64'],
    ['Windows ARM64', 'ARM64', 'burrow-setup-' + release + '-arm64.exe', '.exe', 'Windows ARM64 (.exe)', 'win-arm64'],
    ['Linux x64 (.deb)', 'Debian / Ubuntu · x64', 'burrow_' + release + '_amd64.deb', '.deb', 'Linux x64 (.deb)', 'linux-amd64-deb'],
    ['Linux x64 (.rpm)', 'Fedora / RHEL · x64', 'burrow-' + release + '-1.x86_64.rpm', '.rpm', 'Linux x64 (.rpm)', 'linux-amd64-rpm'],
    ['Linux ARM64 (.deb)', 'Debian / Ubuntu · ARM64', 'burrow_' + release + '_arm64.deb', '.deb', 'Linux ARM64 (.deb)', 'linux-arm64-deb'],
    ['Linux ARM64 (.rpm)', 'Fedora / RHEL · ARM64', 'burrow-' + release + '-1.aarch64.rpm', '.rpm', 'Linux ARM64 (.rpm)', 'linux-arm64-rpm']
  ];
  const systems = Array.isArray(releasedAssets)
    ? allSystems.filter(os => releasedAssets.includes(os[2]))
    : allSystems;
  const params = new URLSearchParams(location.search);
  let en = !(params.get('lang') || navigator.language || 'zh').startsWith('zh');
  const systemDark = matchMedia('(prefers-color-scheme: dark)');
  const requestedTheme = params.get('theme');
  let followSystem = requestedTheme !== 'light' && requestedTheme !== 'dark';
  let theme = followSystem ? (systemDark.matches ? 'dark' : 'light') : requestedTheme;
  let wfIdx = 0;
  let gwTabIdx = 0;
  const translatedAttrs = [
    ['aria-label', 'data-label'], ['title', 'data-title-en'],
    ['alt', 'data-alt-en'], ['placeholder', 'data-ph-en']
  ].flatMap(([attr, source]) => all(`[${source}]`).map(el => [
    el, attr, el.getAttribute(attr), el.getAttribute(source)
  ]));

  function pickDefaultSystem(ua) {
    const find = key => systems.findIndex(os => os[5] === key);
    if (/Windows/.test(ua)) {
      return find(/arm64|aarch64/i.test(ua) ? 'win-arm64' : 'win-amd64');
    }
    if (/Macintosh/.test(ua) && navigator.maxTouchPoints < 2) {
      const universal = find('mac-universal');
      return universal !== -1 ? universal : find('mac-arm64');
    }
    if (/Linux/.test(ua) && !/Android/.test(ua)) {
      return find(/arm64|aarch64/i.test(ua) ? 'linux-arm64-deb' : 'linux-amd64-deb');
    }
    return -1;
  }

  function renderDownloads() {
    const idx = pickDefaultSystem(navigator.userAgent);
    const dlUrl = os => repo + '/releases/download/v' + release + '/' + os[2];
    const p1 = $('#primary-dl');
    const p2 = $('#final-primary-dl');
    if (idx === -1) {
      const txt = en ? 'Choose platform' : '选择安装包';
      p1.textContent = txt; p1.href = '#download';
      p2.textContent = txt; p2.href = repo + '/releases/tag/v' + release;
    } else {
      const os = systems[idx];
      const osShort = os[5].startsWith('mac-') ? 'macOS' : os[0];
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

  const LUCIDE = {"mcp": "<path d=\"M7.5 4.5 4.5 7.5a3.5 3.5 0 0 0 5 5l6-6a3.5 3.5 0 0 1 5 5l-3 3\"/><path d=\"m16.5 19.5 3-3a3.5 3.5 0 0 0-5-5l-6 6a3.5 3.5 0 0 1-5-5l3-3\"/>", "panel-left": "<rect width=\"18\" height=\"18\" x=\"3\" y=\"3\" rx=\"2\" /> <path d=\"M9 3v18\" />", "square-terminal": "<path d=\"m7 11 2-2-2-2\" /> <path d=\"M11 13h4\" /> <rect width=\"18\" height=\"18\" x=\"3\" y=\"3\" rx=\"2\" ry=\"2\" />", "folder-sync": "<path d=\"M9 20H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h3.9a2 2 0 0 1 1.69.9l.81 1.2a2 2 0 0 0 1.67.9H20a2 2 0 0 1 2 2v.5\" /> <path d=\"M12 10v4h4\" /> <path d=\"m12 14 1.535-1.605a5 5 0 0 1 8 1.5\" /> <path d=\"M22 22v-4h-4\" /> <path d=\"m22 18-1.535 1.605a5 5 0 0 1-8-1.5\" />", "route": "<circle cx=\"6\" cy=\"19\" r=\"3\" /> <path d=\"M9 19h8.5a3.5 3.5 0 0 0 0-7h-11a3.5 3.5 0 0 1 0-7H15\" /> <circle cx=\"18\" cy=\"5\" r=\"3\" />", "settings": "<path d=\"M9.671 4.136a2.34 2.34 0 0 1 4.659 0 2.34 2.34 0 0 0 3.319 1.915 2.34 2.34 0 0 1 2.33 4.033 2.34 2.34 0 0 0 0 3.831 2.34 2.34 0 0 1-2.33 4.033 2.34 2.34 0 0 0-3.319 1.915 2.34 2.34 0 0 1-4.659 0 2.34 2.34 0 0 0-3.32-1.915 2.34 2.34 0 0 1-2.33-4.033 2.34 2.34 0 0 0 0-3.831A2.34 2.34 0 0 1 6.35 6.051a2.34 2.34 0 0 0 3.319-1.915\" /> <circle cx=\"12\" cy=\"12\" r=\"3\" />", "layout-grid": "<rect width=\"7\" height=\"7\" x=\"3\" y=\"3\" rx=\"1\" /> <rect width=\"7\" height=\"7\" x=\"14\" y=\"3\" rx=\"1\" /> <rect width=\"7\" height=\"7\" x=\"14\" y=\"14\" rx=\"1\" /> <rect width=\"7\" height=\"7\" x=\"3\" y=\"14\" rx=\"1\" />", "bot": "<path d=\"M12 8V4H8\" /> <rect width=\"16\" height=\"12\" x=\"4\" y=\"8\" rx=\"2\" /> <path d=\"M2 14h2\" /> <path d=\"M20 14h2\" /> <path d=\"M15 13v2\" /> <path d=\"M9 13v2\" />", "activity": "<path d=\"M22 12h-2.48a2 2 0 0 0-1.93 1.46l-2.35 8.36a.25.25 0 0 1-.48 0L9.24 2.18a.25.25 0 0 0-.48 0l-2.35 8.36A2 2 0 0 1 4.49 12H2\" />", "search": "<path d=\"m21 21-4.34-4.34\" /> <circle cx=\"11\" cy=\"11\" r=\"8\" />", "plus": "<path d=\"M5 12h14\" /> <path d=\"M12 5v14\" />", "columns-2": "<rect width=\"18\" height=\"18\" x=\"3\" y=\"3\" rx=\"2\" /> <path d=\"M12 3v18\" />", "maximize-2": "<path d=\"M15 3h6v6\" /> <path d=\"m21 3-7 7\" /> <path d=\"m3 21 7-7\" /> <path d=\"M9 21H3v-6\" />", "x": "<path d=\"M18 6 6 18\" /> <path d=\"m6 6 12 12\" />", "zap": "<path d=\"M15.914 4a1.5 1.5 0 00-2.474-1.561l-9 9A1.5 1.5 0 005.5 14h4.002a.5.5 0 01.471.666L8.086 20a1.5 1.5 0 002.475 1.56l9-9A1.5 1.5 0 0018.5 10h-3.997a.5.5 0 01-.472-.667z\" />", "cpu": "<path d=\"M12 20v2\" /> <path d=\"M12 2v2\" /> <path d=\"M17 20v2\" /> <path d=\"M17 2v2\" /> <path d=\"M2 12h2\" /> <path d=\"M2 17h2\" /> <path d=\"M2 7h2\" /> <path d=\"M20 12h2\" /> <path d=\"M20 17h2\" /> <path d=\"M20 7h2\" /> <path d=\"M7 20v2\" /> <path d=\"M7 2v2\" /> <rect x=\"4\" y=\"4\" width=\"16\" height=\"16\" rx=\"2\" /> <rect x=\"8\" y=\"8\" width=\"8\" height=\"8\" rx=\"1\" />", "memory-stick": "<path d=\"M12 12v-2\" /> <path d=\"M12 18v-2\" /> <path d=\"M16 12v-2\" /> <path d=\"M16 18v-2\" /> <path d=\"M2 11h1.5\" /> <path d=\"M20 18v-2\" /> <path d=\"M20.5 11H22\" /> <path d=\"M4 18v-2\" /> <path d=\"M8 12v-2\" /> <path d=\"M8 18v-2\" /> <rect x=\"2\" y=\"6\" width=\"20\" height=\"10\" rx=\"2\" />", "folder": "<path d=\"M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z\" />", "file-text": "<path d=\"M6 22a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h8a2.4 2.4 0 0 1 1.704.706l3.588 3.588A2.4 2.4 0 0 1 20 8v12a2 2 0 0 1-2 2z\" /> <path d=\"M14 2v5a1 1 0 0 0 1 1h5\" /> <path d=\"M10 9H8\" /> <path d=\"M16 13H8\" /> <path d=\"M16 17H8\" />", "code-xml": "<path d=\"m18 16 4-4-4-4\" /> <path d=\"m6 8-4 4 4 4\" /> <path d=\"m14.5 4-5 16\" />", "archive": "<rect width=\"20\" height=\"5\" x=\"2\" y=\"3\" rx=\"1\" /> <path d=\"M4 8v11a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8\" /> <path d=\"M10 12h4\" />", "upload": "<path d=\"M12 3v12\" /> <path d=\"m17 8-5-5-5 5\" /> <path d=\"M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4\" />", "download": "<path d=\"M12 15V3\" /> <path d=\"m7 10 5 5 5-5\" /> <path d=\"M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4\" />", "pause": "<rect x=\"14\" y=\"3\" width=\"5\" height=\"18\" rx=\"1\" /> <rect x=\"5\" y=\"3\" width=\"5\" height=\"18\" rx=\"1\" />", "play": "<path d=\"M5 5a2 2 0 0 1 3.008-1.728l11.997 6.998a2 2 0 0 1 .003 3.458l-12 7A2 2 0 0 1 5 19z\" />", "copy": "<rect width=\"14\" height=\"14\" x=\"8\" y=\"8\" rx=\"2\" ry=\"2\" /> <path d=\"M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2\" />", "check": "<path d=\"M20 6 9 17l-5-5\" />", "loader": "<path d=\"M12 2v4\" /> <path d=\"m16.2 7.8 2.9-2.9\" /> <path d=\"M18 12h4\" /> <path d=\"m16.2 16.2 2.9 2.9\" /> <path d=\"M12 18v4\" /> <path d=\"m4.9 19.1 2.9-2.9\" /> <path d=\"M2 12h4\" /> <path d=\"m4.9 4.9 2.9 2.9\" />", "sun": "<circle cx=\"12\" cy=\"12\" r=\"4\" /> <path d=\"M12 2v2\" /> <path d=\"M12 20v2\" /> <path d=\"m4.93 4.93 1.41 1.41\" /> <path d=\"m17.66 17.66 1.41 1.41\" /> <path d=\"M2 12h2\" /> <path d=\"M20 12h2\" /> <path d=\"m6.34 17.66-1.41 1.41\" /> <path d=\"m19.07 4.93-1.41 1.41\" />", "moon": "<path d=\"M12 3a6 6 0 0 0 9 9 9 9 0 1 1-9-9Z\" />", "pencil": "<path d=\"M21.174 6.812a1 1 0 0 0-3.986-3.987L3.842 16.174a2 2 0 0 0-.5.83l-1.321 4.352a.5.5 0 0 0 .623.622l4.353-1.32a2 2 0 0 0 .83-.497z\" /> <path d=\"m15 5 4 4\" />", "shield": "<path d=\"M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z\" />", "key-round": "<path d=\"M2.586 17.414A2 2 0 0 0 2 18.828V21a1 1 0 0 0 1 1h3a1 1 0 0 0 1-1v-1a1 1 0 0 1 1-1h1a1 1 0 0 0 1-1v-1a1 1 0 0 1 1-1h.172a2 2 0 0 0 1.414-.586l.814-.814a6.5 6.5 0 1 0-4-4z\" /> <circle cx=\"16.5\" cy=\"7.5\" r=\".5\" fill=\"currentColor\" />", "lock": "<rect width=\"18\" height=\"11\" x=\"3\" y=\"11\" rx=\"2\" ry=\"2\" /> <path d=\"M7 11V7a5 5 0 0 1 10 0v4\" />", "globe": "<circle cx=\"12\" cy=\"12\" r=\"10\" /> <path d=\"M12 2a14.5 14.5 0 0 0 0 20 14.5 14.5 0 0 0 0-20\" /> <path d=\"M2 12h20\" />", "circle-check": "<circle cx=\"12\" cy=\"12\" r=\"10\" /> <path d=\"m16 9-5.5 5.5L8 12\" />", "trash": "<path d=\"M10 11v6\" /> <path d=\"M14 11v6\" /> <path d=\"M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6\" /> <path d=\"M3 6h18\" /> <path d=\"M8 6V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2\" />", "refresh-cw": "<path d=\"M3 12a9 9 0 0 1 9-9 9.75 9.75 0 0 1 6.74 2.74L21 8\" /> <path d=\"M21 3v5h-5\" /> <path d=\"M21 12a9 9 0 0 1-9 9 9.75 9.75 0 0 1-6.74-2.74L3 16\" /> <path d=\"M8 16H3v5\" />", "folder-plus": "<path d=\"M12 10v6\" /> <path d=\"M9 13h6\" /> <path d=\"M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z\" />", "chevron-down": "<path d=\"m6 9 6 6 6-6\" />", "chevron-left": "<path d=\"m15 18-6-6 6-6\" />", "chevron-right": "<path d=\"m9 18 6-6-6-6\" />", "ellipsis": "<circle cx=\"12\" cy=\"12\" r=\"1\" /> <circle cx=\"19\" cy=\"12\" r=\"1\" /> <circle cx=\"5\" cy=\"12\" r=\"1\" />", "info": "<circle cx=\"12\" cy=\"12\" r=\"10\" /> <path d=\"M12 16v-4\" /> <path d=\"M12 8h.01\" />", "palette": "<path d=\"M12 22a1 1 0 0 1 0-20 10 9 0 0 1 10 9 5 5 0 0 1-5 5h-2.25a1.75 1.75 0 0 0-1.4 2.8l.3.4a1.75 1.75 0 0 1-1.4 2.8z\" /> <circle cx=\"13.5\" cy=\"6.5\" r=\".5\" fill=\"currentColor\" /> <circle cx=\"17.5\" cy=\"10.5\" r=\".5\" fill=\"currentColor\" /> <circle cx=\"6.5\" cy=\"12.5\" r=\".5\" fill=\"currentColor\" /> <circle cx=\"8.5\" cy=\"7.5\" r=\".5\" fill=\"currentColor\" />", "laptop": "<path d=\"M18 5a2 2 0 0 1 2 2v8.526a2 2 0 0 0 .212.897l1.068 2.127a1 1 0 0 1-.9 1.45H3.62a1 1 0 0 1-.9-1.45l1.068-2.127A2 2 0 0 0 4 15.526V7a2 2 0 0 1 2-2z\" /> <path d=\"M20.054 15.987H3.946\" />", "server": "<rect width=\"20\" height=\"8\" x=\"2\" y=\"2\" rx=\"2\" ry=\"2\" /> <rect width=\"20\" height=\"8\" x=\"2\" y=\"14\" rx=\"2\" ry=\"2\" /> <line x1=\"6\" x2=\"6.01\" y1=\"6\" y2=\"6\" /> <line x1=\"6\" x2=\"6.01\" y1=\"18\" y2=\"18\" />", "circle-alert": "<circle cx=\"12\" cy=\"12\" r=\"10\" /> <line x1=\"12\" x2=\"12\" y1=\"8\" y2=\"12\" /> <line x1=\"12\" x2=\"12.01\" y1=\"16\" y2=\"16\" />", "eye": "<path d=\"M2.062 12.348a1 1 0 0 1 0-.696 10.75 10.75 0 0 1 19.876 0 1 1 0 0 1 0 .696 10.75 10.75 0 0 1-19.876 0\" /> <circle cx=\"12\" cy=\"12\" r=\"3\" />"};
  const t = (zh, enTxt) => en ? enTxt : zh;
  const esc = s => String(s).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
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
    if (reducedMotion.matches || $('#lightbox').open || window.innerWidth < 960 || window.innerHeight < 680) return;
    const now = performance.now(), sec2Top = wfSec.offsetTop;
    if (transitioning || now < wheelLockUntil) { if (window.scrollY <= sec2Top + 40) e.preventDefault(); return; }
    const y = window.scrollY;
    if (y < 48 && e.deltaY > 8) { e.preventDefault(); jumpToWorkflow(); return; }
    if (y >= sec2Top - 48 && y <= sec2Top + 56 && e.deltaY < -16) { e.preventDefault(); jumpBackToHero(); }
  }, { passive: false });

  window.addEventListener('keydown', e => {
    if ($('#lightbox').open || e.target.closest('input, textarea')) return;
    if (e.key === 'Escape') {
      if ($('#bw-modal-mask').classList.contains('open')) { resolveApproval(false); return; }
      if (simFsOpen) { exitSimFullscreen(); return; }
    }
    if (simFsOpen || reducedMotion.matches || window.innerWidth < 960 || window.innerHeight < 680) return;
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
    glide.style.height = active.offsetHeight + 'px';
    glide.style.transform = `translate3d(${active.offsetLeft}px, ${active.offsetTop}px, 0)`;
  }
  let glideRaf = 0;
  const syncAllGlides = () => {
    cancelAnimationFrame(glideRaf);
    glideRaf = requestAnimationFrame(() => {
      moveGlide('#route-pills', '#route-glide');
      moveGlide('#sim-guides', '#sim-glide');
    });
  };
  window.addEventListener('resize', syncAllGlides);
  if (typeof ResizeObserver !== 'undefined') {
    const glideRO = new ResizeObserver(syncAllGlides);
    if ($('#route-pills')) glideRO.observe($('#route-pills'));
    if ($('#sim-guides')) glideRO.observe($('#sim-guides'));
  }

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
  const shots = {
    mixed: { light: 'mixed-light', dark: 'mixed-dark' },
    ssh: { light: 'ssh-light', dark: 'ssh-dark' },
    files: { light: 'files', dark: 'files-dark' },
    forward: { light: 'forward-light', dark: 'forward' },
    gateway: { light: 'gateway', dark: 'gateway-dark' },
    mcp: { light: 'mcp-light', dark: 'mcp' },
    approval: { light: 'approval-light', dark: 'approval' },
    extensions: { light: 'extensions', dark: 'extensions-dark' },
    themes: { light: 'themes', dark: 'themes-dark' },
    desktop: { light: 'desktop-demo', dark: 'desktop-demo-dark' }
  };
  const shotPath = key => '../docs/screenshots/readme/' + (en ? 'en/' : '') + shots[key][theme] + '.png';

  function setShot(img, key) {
    const src = shotPath(key);
    if (img.getAttribute('src') === src) return;
    // Browsers can keep the previous bitmap visible while its replacement loads.
    img.style.visibility = 'hidden';
    img.onload = () => { img.style.visibility = ''; };
    img.src = src;
  }

  const wfData = [
    { key: 'mixed', zh: 'SSH 终端与 RDP 桌面', en: 'SSH terminal and RDP desktop' },
    { key: 'files', zh: '双栏文件传输与队列', en: 'Dual-pane file transfer' },
    { key: 'forward', zh: '端口转发与本地代理', en: 'Port forwarding and SOCKS5' },
    { key: 'ssh', zh: 'Linux 实时监控', en: 'Live Linux metrics' }
  ];
  const wfBtns = all('#wf-steps .wf-step');
  const wfViewport = $('#wf-viewport');
  const preloadedShots = new Map();
  let wfPrevIdx = 0;
  let wfCurrentSrc = '';
  let wfCleanupTimer = 0;

  function preloadShots() {
    for (const key of Object.keys(shots)) {
      const src = shotPath(key);
      if (!preloadedShots.has(src)) {
        const img = new Image();
        img.src = src;
        preloadedShots.set(src, img);
      }
    }
  }

  function renderWorkflow(animate = false) {
    const cur = wfData[wfIdx];
    wfBtns.forEach((b, i) => b.setAttribute('aria-pressed', String(i === wfIdx)));
    const nextSrc = shotPath(cur.key);
    const dir = wfIdx >= wfPrevIdx ? 1 : -1;
    const oldSrc = wfCurrentSrc;
    wfPrevIdx = wfIdx;
    wfCurrentSrc = nextSrc;

    // First render, theme/lang swap, or reduced-motion: swap cleanly without push
    if (!animate || !oldSrc || oldSrc === nextSrc || reducedMotion.matches) {
      clearTimeout(wfCleanupTimer);
      wfViewport.innerHTML = `<span class="wf-slide"><img id="wf-img" width="2880" height="1800" src="${nextSrc}" alt="${en ? cur.en : cur.zh}"></span>`;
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
    nextSlide.innerHTML = `<img id="wf-img" width="2880" height="1800" src="${nextSrc}" alt="${en ? cur.en : cur.zh}">`;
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
    { zh: 'SSH 跳板', en: 'SSH',        parts: ['Mac', 'edge-west (SSH)', 'atlas-api'], hl: 1 },
    ...['WireGuard', 'EasyTier', 'ZeroTier', 'Tailscale'].map(name => ({ zh: name, en: name, parts: ['Mac', name, 'atlas-api'], hl: 1 }))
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
    all('[data-zoom]').forEach(button => setShot(button.querySelector('img'), button.dataset.zoom));
    renderPillarRoutes();
  }

  /* ======================================================
     5. SCREEN 4: INTERACTIVE WORKSPACE DEMO
     ====================================================== */
  const bSchemes = [
    { name: 'Catppuccin Latte', modeZh: '浅色', modeEn: 'Light', dark: false, bg: '#fbfbfc', fg: '#4c4f69', p0: '#5c5f77', p1: '#d20f39', p2: '#40a02b', p3: '#df8e1d', p4: '#1e66f5', p5: '#ea76cb', p6: '#179299', cur: '#dc8a78' },
    { name: 'Catppuccin Mocha', modeZh: '深色', modeEn: 'Dark',  dark: true,  bg: '#1e1e2e', fg: '#cdd6f4', p0: '#45475a', p1: '#f38ba8', p2: '#a6e3a1', p3: '#f9e2af', p4: '#89b4fa', p5: '#f5c2e7', p6: '#94e2d5', cur: '#f5e0dc' },
    { name: 'Dracula',          modeZh: '深色', modeEn: 'Dark',  dark: true,  bg: '#282a36', fg: '#f8f8f2', p0: '#21222c', p1: '#ff5555', p2: '#50fa7b', p3: '#f1fa8c', p4: '#bd93f9', p5: '#ff79c6', p6: '#8be9fd', cur: '#f8f8f2' },
    { name: 'Nord',             modeZh: '深色', modeEn: 'Dark',  dark: true,  bg: '#2e3440', fg: '#d8dee9', p0: '#3b4252', p1: '#bf616a', p2: '#a3be8c', p3: '#ebcb8b', p4: '#81a1c1', p5: '#b48ead', p6: '#88c0d0', cur: '#eceff4' }
  ];
  const hostGroups = [
    { name: '生产环境', nameEn: 'Production', open: true, items: [
      { id: 'atlas-api', os: 'ubuntu', osName: 'Ubuntu 24.04 LTS', ip: 'deploy@192.0.2.20', rtt: 15, cpu: 26, load: '0.83 0.62 0.51', mem: 42, memU: '6.7 / 16.0 GB', memFreeGb: '9.3 GB', disk: 43, downMb: 4.2, upKb: 894, procs: [['atlas-api', 16.8], ['atlas-worker', 8.3], ['redis-server', 5.2], ['nginx', 2.4]] },
      { id: 'atlas-db', os: 'debian', osName: 'Debian 12.8', ip: 'deploy@192.0.2.21', rtt: 18, cpu: 13, load: '0.41 0.38 0.35', mem: 36, memU: '11.5 / 32.0 GB', memFreeGb: '20.5 GB', disk: 51, downMb: 1.8, upKb: 612, procs: [['postgres', 9.2], ['walwriter', 2.1], ['pgbouncer', 1.4], ['node_exp', 0.4]] },
      { id: 'atlas-web', os: 'ubuntu', osName: 'Ubuntu 24.04 LTS', ip: 'deploy@192.0.2.22', rtt: 12, cpu: 19, load: '0.52 0.48 0.44', mem: 34, memU: '5.4 / 16.0 GB', memFreeGb: '10.6 GB', disk: 29, downMb: 6.8, upKb: 3100, procs: [['nginx', 11.2], ['ssr-worker', 5.4], ['vector', 1.8], ['sshd', 0.3]] },
      { id: 'atlas-worker', os: 'alpine', osName: 'Alpine 3.21', ip: 'deploy@192.0.2.23', rtt: 16, cpu: 31, load: '0.94 0.88 0.72', mem: 48, memU: '7.6 / 16.0 GB', memFreeGb: '8.4 GB', disk: 22, downMb: 2.1, upKb: 440, procs: [['worker-pool', 21.4], ['redis-cli', 4.1], ['crond', 1.2], ['metrics', 0.8]] }
    ]},
    { name: '预发布环境', nameEn: 'Staging', open: true, items: [
      { id: 'canary-api', os: 'debian', osName: 'Debian 12.8', ip: 'deploy@192.0.2.24', rtt: 21, cpu: 14, load: '0.31 0.28 0.24', mem: 31, memU: '5.0 / 16.0 GB', memFreeGb: '11.0 GB', disk: 28, downMb: 1.1, upKb: 320, procs: [['canary-api', 9.4], ['caddy', 1.9], ['otelcol', 1.1], ['sshd', 0.2]] },
      { id: 'canary-web', os: 'debian', osName: 'Debian 12.8', ip: 'deploy@192.0.2.25', rtt: 19, cpu: 9, load: '0.18 0.20 0.19', mem: 24, memU: '3.8 / 16.0 GB', memFreeGb: '12.2 GB', disk: 24, downMb: 0.8, upKb: 210, procs: [['caddy', 4.6], ['node', 2.8], ['vector', 0.9], ['sshd', 0.2]] }
    ]},
    { name: '基础设施', nameEn: 'Infrastructure', open: true, items: [
      { id: 'metrics', os: 'rocky', osName: 'Rocky Linux 9.5', ip: 'ops@192.0.2.26', rtt: 14, cpu: 39, load: '1.14 0.96 0.88', mem: 58, memU: '18.6 / 32.0 GB', memFreeGb: '13.4 GB', disk: 61, downMb: 9.6, upKb: 2300, procs: [['victoriamet', 24.1], ['vmagent', 7.2], ['grafana', 4.8], ['nginx', 1.3]] },
      { id: 'edge-west', os: 'debian', osName: 'Debian 12.8', ip: 'ops@192.0.2.27', rtt: 8, cpu: 11, load: '0.24 0.22 0.21', mem: 19, memU: '1.5 / 8.0 GB', memFreeGb: '6.5 GB', disk: 18, downMb: 12.4, upKb: 11900, procs: [['wireguard', 5.2], ['sshd', 2.4], ['coredns', 1.6], ['nftables', 0.5]] },
      { id: 'edge-east', os: 'alpine', osName: 'Alpine 3.21', ip: 'ops@192.0.2.28', rtt: 24, cpu: 8, load: '0.16 0.15 0.14', mem: 16, memU: '1.3 / 8.0 GB', memFreeGb: '6.7 GB', disk: 15, downMb: 7.1, upKb: 6800, procs: [['wireguard', 3.8], ['sshd', 1.9], ['coredns', 1.1], ['chronyd', 0.2]] },
      { id: 'lab-mini', os: 'macos', osName: 'macOS 15.2', ip: 'ops@192.0.2.29', rtt: 3, cpu: 17, load: '1.42 1.28 1.19', mem: 46, memU: '11.0 / 24.0 GB', memFreeGb: '13.0 GB', disk: 37, downMb: 3.4, upKb: 1200, procs: [['orbstack', 8.5], ['burrow', 3.1], ['git-runner', 2.6], ['sshd', 0.4]] }
    ]}
  ];
  const allHosts = hostGroups.flatMap(g => g.items);
  const getHost = id => allHosts.find(h => h.id === id) || allHosts[0];

  const mqMobileWin = matchMedia('(max-width: 680px)');
  const mqCompactWin = matchMedia('(max-width: 960px), (max-height: 540px) and (pointer: coarse)');
  const mqCoarsePointer = matchMedia('(pointer: coarse)');
  const simFsHost = $('#sim-fs-host');
  const simFsStage = $('#sim-fs-stage');
  const simLaunchImg = $('#sim-launch-img');
  let simFsOpen = false, simFsNative = false, simFsPendingModal = false;

  // Core Burrow simulator state
  let bView = 'ssh', bHostId = 'atlas-api', bFileSite = 'atlas-api';
  let bSshTabs = ['atlas-api', 'canary-api', 'metrics'];
  let bFileTabs = ['atlas-api', 'atlas-web', 'canary-api'];
  let bFwdOpen = false, bStatsOpen = false, bSiderOpen = true, bFileSiderOpen = true;
  let bSplitOpen = true, bMaxPane = 0, bFocusedPane = 1, bSplitRatio = 0.43, bFwdHeight = 198;
  let bHostQuery = '', bFileQuery = '', bGwQuery = '', bSetQuery = '';
  let bSchemeMode = 'follow', bLightScheme = 0, bDarkScheme = 1, bFixedScheme = 0;
  let bTermBgMode = 'scheme', bTermFont = 'JetBrains Mono', bTermSize = 11, bTermCursor = 'block';
  let bSetTab = 'extensions', bSetVaultLock = false, bRestoreTabs = true, bSetMaxConc = 3;
  let bMcpOn = true, bMcpTab = 'sessions', bMcpSession = 'atlas-api', bMcpPending = 1;
  let bMcpCalls = 46, bMcpBlocks = 2, bMcpUptimeSec = 2 * 3600 + 17 * 60 + 39, bApRemainSec = 112;
  let bGwIdx = 2, bGwDefaultExit = -1, bGwTesting = null;
  let bSysUptimeSec = 19 * 86400 + 13 * 60 + 20, bCpuSpike = 0;

  let bToastTimer = 0;
  function showBToast(msg) {
    const el = $('#bw-toast');
    if (!el) return;
    el.textContent = msg;
    el.classList.add('show');
    clearTimeout(bToastTimer);
    bToastTimer = setTimeout(() => el.classList.remove('show'), 1800);
  }
  function copyText(str, msg) {
    try { navigator.clipboard?.writeText(str).catch(() => {}); } catch {}
    showBToast(msg || t('已复制到剪贴板', 'Copied to clipboard'));
  }

  const activeSchemeIdx = () => bSchemeMode === 'fixed' ? bFixedScheme : (theme === 'dark' ? bDarkScheme : bLightScheme);

  function renderSimLaunchCard() {
    if (!simLaunchImg) return;
    let key = bView;
    if (bView === 'ssh') {
      key = $('#bp2-protocol').value === 'SSH' ? 'ssh' : 'mixed';
      if (bFwdOpen && !desktopFocused()) key = 'forward';
    }
    if (bView === 'themes' && bSetTab === 'extensions') key = 'extensions';
    setShot(simLaunchImg, key);
  }

  // Port forwards state (bilingual)
  const bFwds = [
    { name: 'Atlas API', kindZh: '本地转发', kindEn: 'Local forward', local: '127.0.0.1:18080', remote: 'localhost:8080', noteZh: '目标可达', noteEn: 'Target reachable', on: true },
    { name: 'PostgreSQL', kindZh: '本地转发', kindEn: 'Local forward', local: '127.0.0.1:15432', remote: 'atlas-db:5432', noteZh: '目标可达', noteEn: 'Target reachable', on: true },
    { name: 'SOCKS', kindZh: 'SOCKS5 代理', kindEn: 'SOCKS5 proxy', local: '127.0.0.1:1080', remoteZh: '由应用指定目标', remoteEn: 'Target chosen by app', noteZh: '', noteEn: '', on: false }
  ];
  const bExtraFwds = [
    { name: 'Redis', kindZh: '本地转发', kindEn: 'Local forward', local: '127.0.0.1:16379', remote: 'redis:6379', noteZh: '目标可达', noteEn: 'Target reachable', on: true },
    { name: 'Grafana', kindZh: '本地转发', kindEn: 'Local forward', local: '127.0.0.1:13000', remote: 'metrics:3000', noteZh: '目标可达', noteEn: 'Target reachable', on: true }
  ];
  let bExtraFwdCursor = 0;

  // Virtual file trees for local & remote panes
  const localFs = {
    '': [
      { name: 'assets', size: '—', bytes: 0, dateZh: '12月11日 09:40', dateEn: 'Dec 11 09:40', ico: 'folder', dir: true },
      { name: 'cmd', size: '—', bytes: 0, dateZh: '12月10日 10:38', dateEn: 'Dec 10 10:38', ico: 'folder', dir: true },
      { name: 'config', size: '—', bytes: 0, dateZh: '12月9日 11:36', dateEn: 'Dec 9 11:36', ico: 'folder', dir: true },
      { name: 'internal', size: '—', bytes: 0, dateZh: '12月11日 14:30', dateEn: 'Dec 11 14:30', ico: 'folder', dir: true },
      { name: 'atlas-api.tar.gz', size: '464.0 MB', bytes: 486539264, dateZh: '12月8日 09:24', dateEn: 'Dec 8 09:24', ico: 'archive', dir: false },
      { name: 'compose.yaml', size: '2.8 KB', bytes: 2867, dateZh: '12月7日 10:22', dateEn: 'Dec 7 10:22', ico: 'code-xml', dir: false },
      { name: 'Dockerfile', size: '1.2 KB', bytes: 1228, dateZh: '12月11日 11:20', dateEn: 'Dec 11 11:20', ico: 'file-text', dir: false },
      { name: 'go.mod', size: '13.4 KB', bytes: 13721, dateZh: '12月10日 12:18', dateEn: 'Dec 10 12:18', ico: 'file-text', dir: false },
      { name: 'nginx.conf', size: '15.8 KB', bytes: 16179, dateZh: '12月8日 14:14', dateEn: 'Dec 8 14:14', ico: 'file-text', dir: false },
      { name: 'web-dist.zip', size: '94.0 MB', bytes: 98566144, dateZh: '12月11日 16:10', dateEn: 'Dec 11 16:10', ico: 'archive', dir: false }
    ],
    assets: [
      { name: 'icon.png', size: '84.2 KB', bytes: 86220, dateZh: '12月11日 09:40', dateEn: 'Dec 11 09:40', ico: 'file-text', dir: false },
      { name: 'brand.svg', size: '4.1 KB', bytes: 4198, dateZh: '12月9日 15:10', dateEn: 'Dec 9 15:10', ico: 'code-xml', dir: false }
    ],
    cmd: [
      { name: 'main.go', size: '6.4 KB', bytes: 6553, dateZh: '12月10日 10:38', dateEn: 'Dec 10 10:38', ico: 'code-xml', dir: false },
      { name: 'server.go', size: '18.2 KB', bytes: 18636, dateZh: '12月10日 09:12', dateEn: 'Dec 10 09:12', ico: 'code-xml', dir: false }
    ],
    config: [
      { name: 'prod.toml', size: '3.9 KB', bytes: 3993, dateZh: '12月9日 11:36', dateEn: 'Dec 9 11:36', ico: 'code-xml', dir: false },
      { name: 'routes.yaml', size: '5.1 KB', bytes: 5222, dateZh: '12月8日 17:05', dateEn: 'Dec 8 17:05', ico: 'code-xml', dir: false }
    ],
    internal: [
      { name: 'router.go', size: '12.6 KB', bytes: 12902, dateZh: '12月11日 14:30', dateEn: 'Dec 11 14:30', ico: 'code-xml', dir: false },
      { name: 'metrics.go', size: '8.8 KB', bytes: 9011, dateZh: '12月10日 19:22', dateEn: 'Dec 10 19:22', ico: 'code-xml', dir: false }
    ]
  };
  const remoteFs = {
    '': [
      { name: 'assets', size: '—', bytes: 0, dateZh: '12月11日 09:40', dateEn: 'Dec 11 09:40', ico: 'folder', dir: true },
      { name: 'backups', size: '—', bytes: 0, dateZh: '12月10日 10:38', dateEn: 'Dec 10 10:38', ico: 'folder', dir: true },
      { name: 'bin', size: '—', bytes: 0, dateZh: '12月9日 11:36', dateEn: 'Dec 9 11:36', ico: 'folder', dir: true },
      { name: 'releases', size: '—', bytes: 0, dateZh: '12月9日 16:26', dateEn: 'Dec 9 16:26', ico: 'folder', dir: true },
      { name: 'atlas.service', size: '1.2 KB', bytes: 1228, dateZh: '12月11日 11:20', dateEn: 'Dec 11 11:20', ico: 'file-text', dir: false },
      { name: 'compose.yaml', size: '2.8 KB', bytes: 2867, dateZh: '12月7日 10:22', dateEn: 'Dec 7 10:22', ico: 'code-xml', dir: false },
      { name: 'config.toml', size: '14.6 KB', bytes: 14950, dateZh: '12月9日 13:16', dateEn: 'Dec 9 13:16', ico: 'code-xml', dir: false },
      { name: 'nginx.conf', size: '15.8 KB', bytes: 16179, dateZh: '12月8日 14:14', dateEn: 'Dec 8 14:14', ico: 'file-text', dir: false },
      { name: 'README.md', size: '16.9 KB', bytes: 17305, dateZh: '12月7日 15:12', dateEn: 'Dec 7 15:12', ico: 'file-text', dir: false },
      { name: 'VERSION', size: '6 B', bytes: 6, dateZh: '12月11日 16:10', dateEn: 'Dec 11 16:10', ico: 'file-text', dir: false }
    ],
    assets: [
      { name: 'favicon.ico', size: '15.1 KB', bytes: 15462, dateZh: '12月11日 09:40', dateEn: 'Dec 11 09:40', ico: 'file-text', dir: false }
    ],
    backups: [
      { name: 'atlas-11.zst', size: '130.0 MB', bytes: 136314880, dateZh: '12月11日 02:00', dateEn: 'Dec 11 02:00', ico: 'archive', dir: false },
      { name: 'atlas-10.zst', size: '128.0 MB', bytes: 134217728, dateZh: '12月10日 02:00', dateEn: 'Dec 10 02:00', ico: 'archive', dir: false }
    ],
    bin: [
      { name: 'atlas-api', size: '24.6 MB', bytes: 25794969, dateZh: '12月9日 11:36', dateEn: 'Dec 9 11:36', ico: 'file-text', dir: false },
      { name: 'atlas-worker', size: '19.4 MB', bytes: 20342374, dateZh: '12月9日 11:36', dateEn: 'Dec 9 11:36', ico: 'file-text', dir: false }
    ],
    releases: [
      { name: 'atlas-v2.8.4.tar.gz', size: '461.2 MB', bytes: 483603251, dateZh: '12月9日 16:26', dateEn: 'Dec 9 16:26', ico: 'archive', dir: false },
      { name: 'atlas-v2.8.3.tar.gz', size: '458.0 MB', bytes: 480247808, dateZh: '12月2日 14:15', dateEn: 'Dec 2 14:15', ico: 'archive', dir: false }
    ]
  };
  let bfLocalPath = '', bfRemotePath = '', bfLocalSel = '', bfRemoteSel = '';
  let bfLocalHist = [''], bfLocalPos = 0, bfRemoteHist = [''], bfRemotePos = 0;
  let bfLocalSort = { key: 'name', asc: true }, bfRemoteSort = { key: 'name', asc: true };
  let bfActiveSide = 'remote';

  function fmtBytes(bytes) {
    const b = Math.max(0, Math.round(bytes || 0));
    if (b < 1024) return b + ' B';
    if (b < 1048576) return (b / 1024).toFixed(1) + ' KB';
    return (b / 1048576).toFixed(1) + ' MB';
  }
  const bQueue = [
    { id: 1, dir: 'up', targetPath: 'releases', name: 'atlas-api.tar.gz', size: '464.0 MB', bytes: 486539264, path: '/Users/demo/Projects/atlas/atlas-api.tar.gz → /srv/app/releases/atlas-api.tar.gz', pct: 65, info: '301.6 MB / 464.0 MB', speedMb: 10.0, etaSec: 16, state: 'running' },
    { id: 2, dir: 'up', targetPath: '', name: 'web-dist.zip', size: '94.0 MB', bytes: 98566144, path: '/Users/demo/Projects/atlas/web-dist.zip → /srv/app/public/web-dist.zip', pct: 25, info: '23.5 MB / 94.0 MB', speedMb: 0, etaSec: 0, state: 'paused' },
    { id: 3, dir: 'down', targetPath: '', name: 'compose.yaml', size: '2.8 KB', bytes: 2867, path: '/srv/app/compose.yaml → /Users/demo/Projects/atlas/compose.yaml', pct: 100, info: '2.8 KB / 2.8 KB', speedMb: 0, doneZh: '用时 1.0 秒', doneEn: '1.0s', doneAt: '09:39:55', state: 'done' }
  ];
  let bQueueSeq = 4;

  // Gateways (full bilingual + upstream index)
  const bGateways = [
    {
      grpZh: 'SSH 网关', grpEn: 'SSH Gateways', name: 'West bastion', proto: 'SSH', addr: 'ops@192.0.2.27:22',
      authZh: '私钥 (ed25519)', authEn: 'Key (ed25519)', user: 'ops', upstreamIdx: -1, hopsCount: 1, active: true,
      note1Zh: '测试会直接向 SSH 跳板机发起握手与公钥认证；不访问目标主机。', note1En: 'Test verifies SSH handshake & key auth to this bastion; target hosts are not touched.',
      note2Zh: '所有经此跳板机的终端、SFTP 和下游代理复用同一连接策略。', note2En: 'Terminals, SFTP, and downstream proxies share this bastion route.',
      hops: [
        { kZh: '起点', kEn: 'Origin', nZh: '本机', nEn: 'This Mac', sZh: '本地网络', sEn: 'Local network', ico: 'laptop' },
        { kZh: 'SSH', kEn: 'SSH', nZh: 'West bastion', nEn: 'West bastion', sZh: '192.0.2.27:22', sEn: '192.0.2.27:22', cur: true, eZh: '直连', eEn: 'Direct', ico: 'square-terminal' },
        { kZh: '终点', kEn: 'Target', nZh: '目标主机', nEn: 'Target host', sZh: '由主机决定', sEn: 'Per host', dst: true, eZh: 'SSH 跳转', eEn: 'SSH jump', ico: 'server' }
      ],
      refs: [['Atlas LAN', 'gw'], ['atlas-api', 'ssh'], ['atlas-db', 'ssh'], ['canary-api', 'ssh']]
    },
    {
      grpZh: 'SSH 网关', grpEn: 'SSH Gateways', name: 'East bastion', proto: 'SSH', addr: 'ops@192.0.2.28:22',
      authZh: '私钥 (ed25519)', authEn: 'Key (ed25519)', user: 'ops', upstreamIdx: -1, hopsCount: 1, active: false,
      note1Zh: '测试会直接向 SSH 跳板机发起握手与公钥认证；不访问目标主机。', note1En: 'Test verifies SSH handshake & key auth to this bastion; target hosts are not touched.',
      note2Zh: '作为华东内网备份跳板入口，可随时切换为应用默认出口。', note2En: 'Secondary regional bastion, selectable as default exit at any time.',
      hops: [
        { kZh: '起点', kEn: 'Origin', nZh: '本机', nEn: 'This Mac', sZh: '本地网络', sEn: 'Local network', ico: 'laptop' },
        { kZh: 'SSH', kEn: 'SSH', nZh: 'East bastion', nEn: 'East bastion', sZh: '192.0.2.28:22', sEn: '192.0.2.28:22', cur: true, eZh: '直连', eEn: 'Direct', ico: 'square-terminal' },
        { kZh: '终点', kEn: 'Target', nZh: '目标主机', nEn: 'Target host', sZh: '由主机决定', sEn: 'Per host', dst: true, eZh: 'SSH 跳转', eEn: 'SSH jump', ico: 'server' }
      ],
      refs: [['Build LAN', 'gw'], ['canary-web', 'ssh']]
    },
    {
      grpZh: 'SOCKS5 代理', grpEn: 'SOCKS5 Proxies', name: 'Atlas LAN', proto: 'SOCKS5', addr: '192.0.2.61:1080',
      authZh: '无认证', authEn: 'None', user: '—', upstreamIdx: 0, hopsCount: 2, active: true,
      note1Zh: '测试会经上游连接本网关，检查 SOCKS5 协商与认证方式；不访问目标主机。', note1En: 'Test connects through upstream to verify SOCKS5 negotiation; target hosts are not touched.',
      note2Zh: '目标主机名交由代理解析；FTP / FTPS 经网关时仅支持被动模式。', note2En: 'Hostnames resolve on the proxy; FTP / FTPS over gateways uses passive mode.',
      hops: [
        { kZh: '起点', kEn: 'Origin', nZh: '本机', nEn: 'This Mac', sZh: '本地网络', sEn: 'Local network', ico: 'laptop' },
        { kZh: 'SSH', kEn: 'SSH', nZh: 'West bastion', nEn: 'West bastion', sZh: '192.0.2.27:22', sEn: '192.0.2.27:22', eZh: '直连', eEn: 'Direct', ico: 'square-terminal' },
        { kZh: 'SOCKS5', kEn: 'SOCKS5', nZh: 'Atlas LAN', nEn: 'Atlas LAN', sZh: '192.0.2.61:1080', sEn: '192.0.2.61:1080', cur: true, eZh: 'SSH 通道', eEn: 'SSH tunnel', ico: 'globe' },
        { kZh: '终点', kEn: 'Target', nZh: '目标主机', nEn: 'Target host', sZh: '由主机决定', sEn: 'Per host', dst: true, eZh: '经代理', eEn: 'Via proxy', ico: 'server' }
      ],
      refs: [['atlas-web', 'ssh'], ['atlas-worker', 'ssh'], ['metrics', 'ssh'], ['atlas-web', 'sftp'], ['atlas-worker', 'sftp'], ['metrics', 'sftp']]
    },
    {
      grpZh: 'SOCKS5 代理', grpEn: 'SOCKS5 Proxies', name: 'Build LAN', proto: 'SOCKS5', addr: '192.0.2.71:1080',
      authZh: '用户名 / 密码', authEn: 'Username / Password', user: 'ci-runner', upstreamIdx: 1, hopsCount: 2, active: false,
      note1Zh: '测试会经上游连接本网关，检查 SOCKS5 协商与认证方式；不访问目标主机。', note1En: 'Test connects through upstream to verify SOCKS5 negotiation; target hosts are not touched.',
      note2Zh: '目标主机名交由代理解析；仅对构建集群子网开放。', note2En: 'Hostnames resolve on the proxy; scoped to build subnet.',
      hops: [
        { kZh: '起点', kEn: 'Origin', nZh: '本机', nEn: 'This Mac', sZh: '本地网络', sEn: 'Local network', ico: 'laptop' },
        { kZh: 'SSH', kEn: 'SSH', nZh: 'East bastion', nEn: 'East bastion', sZh: '192.0.2.28:22', sEn: '192.0.2.28:22', eZh: '直连', eEn: 'Direct', ico: 'square-terminal' },
        { kZh: 'SOCKS5', kEn: 'SOCKS5', nZh: 'Build LAN', nEn: 'Build LAN', sZh: '192.0.2.71:1080', sEn: '192.0.2.71:1080', cur: true, eZh: 'SSH 通道', eEn: 'SSH tunnel', ico: 'globe' },
        { kZh: '终点', kEn: 'Target', nZh: '目标主机', nEn: 'Target host', sZh: '由主机决定', sEn: 'Per host', dst: true, eZh: '经代理', eEn: 'Via proxy', ico: 'server' }
      ],
      refs: [['lab-mini', 'ssh'], ['edge-east', 'ssh']]
    }
  ];

  const networks = [
    ['WireGuard', 'Lab', 'wg.example.com:51820', '导入隧道配置', 'Import a tunnel configuration'],
    ['EasyTier', 'Build mesh', 'atlas', '使用网络名称和对等节点加入', 'Join with a network name and peers'],
    ['ZeroTier', 'Studio', '0123456789abcdef', '加入网络并授权设备', 'Join a network and authorize a device'],
    ['Tailscale', 'Office', 'atlas', '通过浏览器或授权密钥登录', 'Sign in with a browser or auth key']
  ];
  const enabled = new Set(['Tailscale', 'JumpServer']);
  for (const [proto, name, addr, note1Zh, note1En] of networks) {
    bGateways.push({
      proto, name, addr, note1Zh, note1En, grpZh: proto, hopsCount: 1, mesh: true, refs: [],
      note2Zh: '组网网关只能用作第一跳。关闭拓展会断开相关连接，保留配置。',
      note2En: 'Use this gateway as the first hop. Disabling it disconnects sessions and keeps the configuration.',
      hops: [
        { kZh: '起点', kEn: 'Origin', nZh: '本机', nEn: 'This Mac', sZh: '本地网络', sEn: 'Local network', ico: 'laptop' },
        { kZh: proto, kEn: proto, nZh: name, nEn: name, sZh: addr, sEn: addr, eZh: '组网', eEn: 'Network', cur: true, ico: 'globe' },
        { kZh: '终点', kEn: 'Target', nZh: '目标主机', nEn: 'Target host', sZh: '内网地址', sEn: 'Private address', dst: true, eZh: '经网关', eEn: 'Via gateway', ico: 'server' }
      ]
    });
  }

  // MCP Data: Keys, Policies, Sessions, Logs, Audit
  const bMcpKeys = [
    { id: 'k1', nameZh: '发布检查', nameEn: 'Release checks', token: 'brw_live_••••7a2f', scopeZh: '生产只读 + 重启需审批', scopeEn: 'Prod read-only + restart approval', hosts: 'atlas-api, atlas-db, atlas-web', on: true },
    { id: 'k2', nameZh: '运维助手', nameEn: 'Ops assistant', token: 'brw_live_••••9e1c', scopeZh: '仅只读诊断命令', scopeEn: 'Read-only diagnostics only', hosts: 'canary-api, metrics', on: true }
  ];
  const bMcpPolicies = [
    { id: 'p1', nameZh: '只读状态与健康检查', nameEn: 'Read-only status & health', match: 'docker compose ps, curl */health, df -h', action: 'allow', on: true },
    { id: 'p2', nameZh: '容器日志流查看', nameEn: 'Container log streaming', match: 'docker compose logs --tail *', action: 'allow', on: true },
    { id: 'p3', nameZh: '重启服务', nameEn: 'Restart services', match: 'docker compose restart *, systemctl restart *', action: 'ask', on: true }
  ];
  let bMcpSessions = [
    { id: 'atlas-api', addr: 'deploy@192.0.2.20:22', clientZh: '发布检查', clientEn: 'Release checks', live: true, time: '09:41', ops: 3 },
    { id: 'atlas-db',  addr: 'deploy@192.0.2.21:22', clientZh: '发布检查', clientEn: 'Release checks', live: false, time: '09:40', ops: 2 },
    { id: 'atlas-web', addr: 'deploy@192.0.2.22:22', clientZh: '发布检查', clientEn: 'Release checks', live: false, time: '09:31', ops: 2 },
    { id: 'canary-api',addr: 'deploy@192.0.2.24:22', clientZh: '运维助手', clientEn: 'Ops assistant', live: false, time: '09:26', ops: 2 },
    { id: 'metrics',   addr: 'ops@192.0.2.26:22',    clientZh: '运维助手', clientEn: 'Ops assistant', live: false, time: '09:21', ops: 1 }
  ];
  const bMcpSessionLogs = {
    'atlas-api': [
      { time: '09:40:38', ms: '170ms', codeZh: '退出码 0', codeEn: 'exit 0', ok: true, live: false, cmd: `cd /srv/app && docker compose ps --format 'table {{.Service}}\\t{{.Status}}' | tail -n +2`, out: 'api       Up 12 days (healthy)\nworker    Up 12 days (healthy)\nredis     Up 18 days (healthy)\nnginx     Up 18 days (healthy)' },
      { time: '09:40:56', ms: '90ms',  codeZh: '退出码 0', codeEn: 'exit 0', ok: true, live: false, cmd: `curl -fsS http://localhost:8080/health | jq -r '.checks | to_entries[] | "\\(.key): \\(.value)"'`, out: 'database: ok\ncache: ok' },
      { time: '09:41:19', ms: '', codeZh: '运行中', codeEn: 'Running', ok: true, live: true, cmd: 'cd /srv/app && docker compose logs --follow --tail 2 api', out: 'atlas-api | 09:41:22 GET /v1/releases 200 11 ms\natlas-api | 09:41:24 GET /v1/metrics  200  2 ms' }
    ],
    'atlas-db': [
      { time: '09:39:52', ms: '64ms', codeZh: '退出码 0', codeEn: 'exit 0', ok: true, live: false, cmd: 'pg_isready -h 127.0.0.1 -p 5432', out: '127.0.0.1:5432 - accepting connections' },
      { time: '09:40:10', ms: '118ms', codeZh: '退出码 0', codeEn: 'exit 0', ok: true, live: false, cmd: `psql -U postgres -d atlas -c "SELECT state, count(*) FROM pg_stat_activity GROUP BY 1;"`, out: ' active |  4\n idle   | 12' }
    ],
    'atlas-web': [
      { time: '09:31:04', ms: '42ms', codeZh: '退出码 0', codeEn: 'exit 0', ok: true, live: false, cmd: 'nginx -t', out: 'nginx: the configuration file /etc/nginx/nginx.conf syntax is ok\nnginx: configuration file /etc/nginx/nginx.conf test is successful' },
      { time: '09:31:18', ms: '85ms', codeZh: '退出码 0', codeEn: 'exit 0', ok: true, live: false, cmd: 'curl -sI https://atlas.internal/ | head -n 3', out: 'HTTP/2 200\nserver: nginx/1.26.2\nx-cache: HIT' }
    ],
    'canary-api': [
      { time: '09:26:12', ms: '105ms', codeZh: '退出码 0', codeEn: 'exit 0', ok: true, live: false, cmd: 'curl -fsS localhost:8080/version', out: '{"version":"2.9.0-rc1","commit":"9c82de1"}' },
      { time: '09:26:40', ms: '0ms', codeZh: '策略拦截', codeEn: 'Blocked', ok: false, live: false, cmd: 'rm -rf /srv/app/tmp/*', out: 'Denied by policy: destructive write requires interactive confirmation.' }
    ],
    metrics: [
      { time: '09:21:05', ms: '73ms', codeZh: '退出码 0', codeEn: 'exit 0', ok: true, live: false, cmd: 'curl -fsS localhost:8428/health', out: 'OK' }
    ]
  };
  const bMcpAudit = [
    { time: '09:41:19', clientZh: '发布检查', clientEn: 'Release checks', host: 'atlas-api', cmd: 'docker compose logs --follow --tail 2 api', status: 'allow', ms: 'live' },
    { time: '09:40:56', clientZh: '发布检查', clientEn: 'Release checks', host: 'atlas-api', cmd: 'curl -fsS http://localhost:8080/health | jq ...', status: 'allow', ms: '90ms' },
    { time: '09:40:38', clientZh: '发布检查', clientEn: 'Release checks', host: 'atlas-api', cmd: 'docker compose ps --format ...', status: 'allow', ms: '170ms' },
    { time: '09:40:10', clientZh: '发布检查', clientEn: 'Release checks', host: 'atlas-db', cmd: 'psql -c "SELECT state, count(*) FROM pg_stat_activity..."', status: 'allow', ms: '118ms' },
    { time: '09:26:40', clientZh: '运维助手', clientEn: 'Ops assistant', host: 'canary-api', cmd: 'rm -rf /srv/app/tmp/*', status: 'deny', ms: '0ms' }
  ];

  // Per-host terminal sessions (isolated cwd, command history, appended output)
  const termSessions = {};
  function getTermSession(hostId) {
    if (!termSessions[hostId]) {
      termSessions[hostId] = { cwd: hostId === 'lab-mini' ? '~/Projects/Burrow' : '/srv/app', history: [], histIdx: -1, extra: [], cleared: false };
    }
    return termSessions[hostId];
  }
  function defaultBannerForHost(hostId, s) {
    if (hostId === 'atlas-db') {
      return `<span style="color:${s.p4}">›</span> systemctl status postgresql@17-main\n` +
        `<span style="color:${s.p2}">●</span> postgresql@17-main.service\n` +
        `   Active: <span style="color:${s.p2}">active (running)</span> for 18 days\n` +
        `   Main PID: 1432 (postgres) · Memory: 3.2G\n\n` +
        `<span style="color:${s.p4}">›</span> pg_isready\n` +
        `/var/run/postgresql:5432 - <span style="color:${s.p2}">accepting connections</span>\n\n` +
        `<span style="color:${s.p4}">›</span> psql atlas\n` +
        `<span style="color:${s.p4}">atlas⇒</span> SELECT state, count(*) FROM pg_stat_activity GROUP BY 1;\n` +
        ` state  | count\n--------+-------\n active |     4\n idle   |    12\n\n` +
        `<span style="color:${s.p4}">›</span> df -h /data\n` +
        `<span style="color:${s.p4};font-weight:600">Filesystem   Size  Used Avail Use% Mounted on</span>\n` +
        `/dev/vda1     80G   18G   62G  23% /\n` +
        `/dev/vdb1    500G  214G  286G  43% /data`;
    }
    if (hostId === 'metrics') {
      return `<span style="color:${s.p4}">›</span> systemctl status victoriametrics vmagent grafana-server --no-pager\n` +
        `<span style="color:${s.p2}">●</span> victoriametrics.service — <span style="color:${s.p2}">active (running)</span> · 1.4M series/min\n` +
        `<span style="color:${s.p2}">●</span> vmagent.service         — <span style="color:${s.p2}">active (running)</span> · 28 targets up\n` +
        `<span style="color:${s.p2}">●</span> grafana-server.service  — <span style="color:${s.p2}">active (running)</span> · :3000\n\n` +
        `<span style="color:${s.p4}">›</span> curl -s localhost:8428/api/v1/status/tsdb | jq .data.totalSeries\n` +
        `<span style="color:${s.p3}">1482910</span>`;
    }
    if (hostId === 'edge-west' || hostId === 'edge-east') {
      return `<span style="color:${s.p4}">›</span> wg show wg0\n` +
        `interface: <span style="color:${s.p2}">wg0</span>\n` +
        `  listening port: <span style="color:${s.p3}">51820</span>\n` +
        `  peers: <span style="color:${s.p6}">6 connected</span> · latest handshake 14 seconds ago\n` +
        `  transfer: <span style="color:${s.p2}">142.8 GiB received</span>, <span style="color:${s.p4}">139.4 GiB sent</span>\n\n` +
        `<span style="color:${s.p4}">›</span> ss -tlnp | grep -E '22|1080'\n` +
        `LISTEN 0 128 0.0.0.0:22   users:(("sshd",pid=812))\n` +
        `LISTEN 0 128 10.10.0.1:1080 users:(("burrow-gw",pid=1194))`;
    }
    if (hostId === 'lab-mini') {
      return `<span style="color:${s.p4}">›</span> sw_vers\n` +
        `ProductName:    <span style="color:${s.p2}">macOS</span>\n` +
        `ProductVersion: <span style="color:${s.p3}">15.2</span>\n` +
        `BuildVersion:   24C101\n\n` +
        `<span style="color:${s.p4}">›</span> orb list\n` +
        `<span style="color:${s.p4};font-weight:600">NAME       STATE    DISTRO   IP</span>\n` +
        `builder    <span style="color:${s.p2}">running</span>  ubuntu   198.19.249.12\n` +
        `sandbox    <span style="color:${s.p2}">running</span>  alpine   198.19.249.18`;
    }
    const h = getHost(hostId);
    return `<span style="color:${s.p4}">›</span> cd /srv/app\n` +
      `<span style="color:${s.p4}">›</span> git log -3 --oneline\n` +
      `<span style="color:${s.p3}">a18b4d3</span> (<span style="color:${s.p6}">HEAD</span> → <span style="color:${s.p2}">main</span>) Add route metrics\n` +
      `<span style="color:${s.p3}">3f7a2ab</span> Serve cached project summaries\n` +
      `<span style="color:${s.p3}">9c82de1</span> Update API documentation\n\n` +
      `<span style="color:${s.p4}">›</span> docker compose ps\n` +
      `<span style="color:${s.p4};font-weight:600">SERVICE   STATUS                PORT</span>\n` +
      `api       <span style="color:${s.p2}">Up 12 days (healthy)</span>  8080\n` +
      `worker    <span style="color:${s.p2}">Up 12 days (healthy)</span>  -\n` +
      `redis     <span style="color:${s.p2}">Up 18 days (healthy)</span>  6379\n` +
      `nginx     <span style="color:${s.p2}">Up 18 days (healthy)</span>  443\n\n` +
      `<span style="color:${s.p4}">›</span> curl -s localhost:8080/health | jq\n` +
      `{\n  <span style="color:${s.p4}">"host"</span>: <span style="color:${s.p2}">"${h.id}"</span>, <span style="color:${s.p4}">"status"</span>: <span style="color:${s.p2}">"healthy"</span>, <span style="color:${s.p4}">"db"</span>: <span style="color:${s.p2}">"ok"</span>\n}\n\n` +
      `<span style="color:${s.p4}">›</span> docker compose logs --tail 3 api\n` +
      `<span style="opacity:.6">09:41:16</span> <span style="color:${s.p5}">POST</span> /v1/events   <span style="color:${s.p2}">202</span> 23ms\n` +
      `<span style="opacity:.6">09:41:17</span> GET  /health      <span style="color:${s.p2}">200</span>  1ms\n` +
      `<span style="opacity:.6">09:41:24</span> GET  /metrics     <span style="color:${s.p2}">200</span>  2ms`;
  }

  function moveRailPill() {
    const active = $(`#bw-rail .bw-rail-btn[data-brail="${bView}"]`);
    const pill = $('#bw-rail-pill');
    if (!active || !pill) return;
    pill.style.width = active.offsetWidth + 'px';
    pill.style.height = active.offsetHeight + 'px';
    pill.style.transform = `translate3d(${active.offsetLeft}px, ${active.offsetTop}px, 0)`;
  }
  window.addEventListener('resize', moveRailPill);
  if (typeof ResizeObserver !== 'undefined' && $('#bw-rail')) {
    new ResizeObserver(moveRailPill).observe($('#bw-rail'));
  }

  function updatePaneDims() {
    const rows = bFwdOpen ? Math.max(18, Math.round(38 - (bFwdHeight - 100) / 16)) : 38;
    const totalCols = bSplitOpen && !bMaxPane ? 112 : 114;
    const c1 = (bSplitOpen && !bMaxPane) ? Math.max(28, Math.round(totalCols * bSplitRatio)) : totalCols;
    const c2 = Math.max(28, totalCols - c1);
    $('#bp1-dim').textContent = `${c1} × ${rows}`;
    $('#bp2-dim').textContent = $('#bp2-protocol').value === 'SSH' ? `${c2} × ${rows}` : '1420 × 1612';
  }

  function setFwdOpen(open) {
    bFwdOpen = open;
    const card = $('#bw-fwd-card');
    card.style.setProperty('--fwd-h', bFwdHeight + 'px');
    card.classList.toggle('collapsed', !open);
    $('#bw-tb-fwd').setAttribute('aria-pressed', String(open));
    updatePaneDims();
    renderSimLaunchCard();
    requestAnimationFrame(moveRailPill);
  }
  function syncResponsivePanels() {
    $('#bw-ssh-sider').classList.toggle('collapsed', !bSiderOpen);
    $('#bw-files-sider').classList.toggle('collapsed', !bFileSiderOpen);
    $('#bw-stats-card').classList.toggle('collapsed', !bStatsOpen || desktopFocused());
    $('#bw-fwd-card').classList.toggle('collapsed', !bFwdOpen || desktopFocused());
    $('#bw-tb-stats').setAttribute('aria-pressed', String(bStatsOpen));
    syncTitlebarChrome();
  }

  // Fullscreen forced-landscape engine (Plan A for mobile & tablet portrait)
  function layoutFsStage() {
    if (!simFsOpen || !simFsStage) return;
    const vv = window.visualViewport;
    const vw = Math.round(vv ? vv.width : window.innerWidth);
    const vh = Math.round(vv ? vv.height : window.innerHeight);
    const rotated = vh > vw;
    const stageW = rotated ? vh : vw;
    const stageH = rotated ? vw : vh;

    simFsStage.classList.toggle('is-rotated', rotated);
    simFsStage.style.width = stageW + 'px';
    simFsStage.style.height = stageH + 'px';
    if (rotated) {
      simFsStage.style.left = '50%';
      simFsStage.style.top = '50%';
      simFsStage.style.transform = 'translate(-50%, -50%) rotate(90deg)';
    } else {
      simFsStage.style.left = '0';
      simFsStage.style.top = '0';
      simFsStage.style.transform = 'none';
    }

    const topbarH = 38;
    const padX = Math.max(8, Math.min(18, Math.round(stageW * 0.015)));
    const padY = Math.max(6, Math.min(14, Math.round(stageH * 0.018)));
    const availW = Math.max(240, stageW - padX * 2);
    const availH = Math.max(200, stageH - topbarH - padY * 2);

    const minW = 1100, minH = 600;
    const scale = Math.min(1, availW / minW, availH / minH);
    const winW = Math.min(1340, Math.max(minW, Math.floor(availW / scale)));
    const winH = Math.min(760, Math.max(minH, Math.floor(availH / scale)));

    winEl.style.width = winW + 'px';
    winEl.style.height = winH + 'px';
    winEl.style.transform = scale < 0.999 ? `scale(${scale.toFixed(4)})` : 'none';

    const tip = $('#sim-fs-tip');
    if (tip) {
      tip.textContent = rotated
        ? t('桌面交互演示 · 横拿设备即可操作', 'Desktop demo · Hold device sideways')
        : t('桌面交互演示', 'Desktop demo');
    }
    requestAnimationFrame(moveRailPill);
  }

  function openSimFullscreen() {
    if (simFsOpen || !simFsHost) return;
    simFsOpen = true;
    simFsNative = false;
    root.classList.add('sim-fs-lock');
    simFsHost.classList.add('open');
    winEl.classList.add('win-ready', 'sim-fs-active');
    syncResponsivePanels();
    layoutFsStage();

    try {
      const req = simFsHost.requestFullscreen || simFsHost.webkitRequestFullscreen;
      if (req) {
        Promise.resolve(req.call(simFsHost)).then(() => {
          simFsNative = !!document.fullscreenElement;
          if (screen.orientation && screen.orientation.lock) {
            screen.orientation.lock('landscape').catch(() => {});
          }
          requestAnimationFrame(layoutFsStage);
        }).catch(() => {});
      }
    } catch {}

    if (simFsPendingModal && bView === 'mcp') {
      simFsPendingModal = false;
      openApprovalModal();
    }
  }

  function exitSimFullscreen() {
    if (!simFsOpen || !simFsHost) return;
    simFsOpen = false;
    simFsPendingModal = false;
    $('#bw-modal-mask').classList.remove('open');
    try {
      if (screen.orientation && screen.orientation.unlock) screen.orientation.unlock();
      if (document.fullscreenElement) document.exitFullscreen().catch(() => {});
    } catch {}
    simFsNative = false;

    root.classList.remove('sim-fs-lock');
    simFsHost.classList.remove('open');
    winEl.classList.remove('sim-fs-active');
    simFsStage.classList.remove('is-rotated');
    simFsStage.style.cssText = '';
    winEl.style.width = '';
    winEl.style.height = '';
    winEl.style.transform = '';

    syncResponsivePanels();
    renderSimLaunchCard();
    syncAllGlides();
    requestAnimationFrame(moveRailPill);
  }

  if ($('#sim-launch-btn')) $('#sim-launch-btn').onclick = openSimFullscreen;
  if ($('#sim-fs-exit')) $('#sim-fs-exit').onclick = exitSimFullscreen;
  document.addEventListener('fullscreenchange', () => {
    if (simFsOpen && simFsNative && !document.fullscreenElement) exitSimFullscreen();
    else if (simFsOpen) requestAnimationFrame(layoutFsStage);
  });
  window.addEventListener('resize', () => { if (simFsOpen) layoutFsStage(); });
  window.addEventListener('orientationchange', () => { if (simFsOpen) setTimeout(layoutFsStage, 120); });
  if (window.visualViewport) {
    window.visualViewport.addEventListener('resize', () => { if (simFsOpen) layoutFsStage(); });
  }

  mqMobileWin.addEventListener('change', () => {
    syncAllGlides();
    if (simFsOpen) layoutFsStage();
  });
  mqCompactWin.addEventListener('change', () => {
    if (!mqCompactWin.matches && simFsOpen && !document.fullscreenElement) {
      exitSimFullscreen();
      return;
    }
    syncResponsivePanels();
    syncAllGlides();
    requestAnimationFrame(moveRailPill);
  });

  // Dynamic Titlebar Tabs (SSH & Files)
  function renderTitleTabs() {
    $('#bw-tabs').innerHTML = bSshTabs.map(id => {
      const sel = id === bHostId;
      const isSplitTab = sel && bSplitOpen && bMaxPane !== 1;
      const ico = isSplitTab ? bIcon('layout-grid', 'sm') : '<span class="bw-dot-on"></span>';
      const extra = isSplitTab ? ' <span style="opacity:.6">+1</span>' : '';
      const closeBtn = bSshTabs.length > 1 ? `<span class="bw-tab-x" data-close-btab="${id}" title="${t('关闭标签', 'Close tab')}">×</span>` : '';
      return `<button class="bw-tab" data-btab="${id}" aria-selected="${sel}">${ico}<span>${id}</span>${extra}${closeBtn}</button>`;
    }).join('') + `<button class="bw-ibtn" id="bw-add-btab" title="${t('新建标签', 'New tab')}">${bIcon('plus', 'sm')}</button>`;

    all('#bw-tabs .bw-tab').forEach(b => b.onclick = e => {
      if (e.target.closest('[data-close-btab]')) return;
      switchBView('ssh');
      selectBHost(b.dataset.btab);
    });
    all('[data-close-btab]').forEach(x => x.onclick = e => {
      e.stopPropagation();
      const id = x.dataset.closeBtab;
      if (bSshTabs.length <= 1) return;
      bSshTabs = bSshTabs.filter(item => item !== id);
      if (bHostId === id) selectBHost(bSshTabs[0]);
      else renderTitleTabs();
    });
    $('#bw-add-btab').onclick = () => {
      const next = allHosts.find(h => !bSshTabs.includes(h.id));
      if (!next) { showBToast(t('全部演示主机已打开', 'All demo hosts are open')); return; }
      bSshTabs.push(next.id);
      selectBHost(next.id);
    };

    $('#bw-file-tabs').innerHTML = bFileTabs.map(id => {
      const sel = id === bFileSite;
      const closeBtn = bFileTabs.length > 1 ? `<span class="bw-tab-x" data-close-ftab="${id}" title="${t('关闭站点', 'Close site')}">×</span>` : '';
      return `<button class="bw-tab" data-ftab="${id}" aria-selected="${sel}"><span class="bw-dot-on"></span><span>${id}</span>${closeBtn}</button>`;
    }).join('') + `<button class="bw-ibtn" id="bw-add-ftab" title="${t('新建连接', 'New site tab')}">${bIcon('plus', 'sm')}</button>`;

    all('#bw-file-tabs .bw-tab').forEach(b => b.onclick = e => {
      if (e.target.closest('[data-close-ftab]')) return;
      selectFileSite(b.dataset.ftab);
    });
    all('[data-close-ftab]').forEach(x => x.onclick = e => {
      e.stopPropagation();
      const id = x.dataset.closeFtab;
      if (bFileTabs.length <= 1) return;
      bFileTabs = bFileTabs.filter(item => item !== id);
      if (bFileSite === id) selectFileSite(bFileTabs[0]);
      else renderTitleTabs();
    });
    $('#bw-add-ftab').onclick = () => {
      const next = allHosts.find(h => !bFileTabs.includes(h.id));
      if (!next) { showBToast(t('全部站点已打开', 'All sites are open')); return; }
      bFileTabs.push(next.id);
      selectFileSite(next.id);
    };
  }

  function syncTitlebarChrome() {
    const isSSH = bView === 'ssh';
    const isFiles = bView === 'files';
    const hasSiderAndTabs = isSSH || isFiles;
    $('#bw-toggle-sider').hidden = !hasSiderAndTabs;
    $('#bw-tabs').hidden = !isSSH;
    $('#bw-file-tabs').hidden = !isFiles;
    $('#bw-tb-right').hidden = !hasSiderAndTabs;
    $('#bw-tb-fwd').hidden = !isSSH || desktopFocused();
    $('#bw-tb-stats').hidden = !isSSH || desktopFocused();

    const siderOpenNow = isSSH ? bSiderOpen : bFileSiderOpen;
    $('#bw-toggle-sider').setAttribute('aria-pressed', String(siderOpenNow));
    winEl.classList.toggle('sider-folded', hasSiderAndTabs && !siderOpenNow);
    const hasPend = bMcpOn && bMcpPending > 0;
    $('#bw-rail-mcp-dot')?.classList.toggle('off', !hasPend);
    $('#bw-tb-mcp-dot')?.classList.toggle('off', !hasPend);
  }

  function openApprovalModal() {
    if (!bMcpOn) { showBToast(t('MCP 服务已停止，请先开启', 'MCP Server is stopped')); return; }
    bApRemainSec = 112;
    renderApTimer();
    $('#bw-modal-mask').classList.add('open');
  }
  function renderApTimer() {
    const m = String(Math.floor(bApRemainSec / 60)).padStart(2, '0');
    const sec = String(bApRemainSec % 60).padStart(2, '0');
    if ($('#bap-timer')) $('#bap-timer').textContent = t(`剩余 ${m}:${sec}`, `Expires in ${m}:${sec}`);
  }

  function switchBView(next, { openFwd = false, popAp = false } = {}) {
    const changed = next !== bView;
    bView = next;
    all('#bw-rail .bw-rail-btn').forEach(b => b.setAttribute('aria-pressed', String(b.dataset.brail === bView)));
    ['ssh', 'files', 'gateway', 'mcp', 'themes'].forEach(v => {
      const el = $('#bview-' + v);
      el.hidden = v !== bView;
      if (v === bView && changed) { el.classList.remove('anim-enter'); void el.offsetWidth; el.classList.add('anim-enter'); }
    });
    if (openFwd && bView === 'ssh') setFwdOpen(true);
    syncResponsivePanels();
    all('#sim-guides .sim-pill').forEach(b => {
      const m = b.dataset.simview === 'forward' ? (bView === 'ssh' && bFwdOpen) : (b.dataset.simview === bView && !(bView === 'ssh' && bFwdOpen));
      b.setAttribute('aria-pressed', String(m));
    });
    renderSimLaunchCard();
    if (bView === 'gateway') renderBGateways(true);
    if (bView === 'themes') renderSettingsView();
    requestAnimationFrame(() => { moveRailPill(); moveGlide('#sim-guides', '#sim-glide'); });
    if (popAp && bView === 'mcp') {
      if (mqCompactWin.matches && !simFsOpen) simFsPendingModal = true;
      else openApprovalModal();
    } else {
      simFsPendingModal = false;
    }
  }

  all('#bw-rail .bw-rail-btn').forEach(b => b.onclick = () => switchBView(b.dataset.brail));
  all('#sim-guides .sim-pill').forEach(b => b.onclick = () => {
    const v = b.dataset.simview;
    if (v === 'ssh' || v === 'forward') {
      bMaxPane = 0;
      bSplitOpen = true;
      focusPane(1);
      syncPaneLayout();
    }
    if (v === 'themes') return openExtensions();
    if (v === 'forward') switchBView('ssh', { openFwd: true });
    else if (v === 'mcp') switchBView('mcp', { popAp: true });
    else { if (v === 'ssh') setFwdOpen(false); switchBView(v); }
  });
  $('#bw-tb-mcp').onclick = () => switchBView('mcp');
  $('#bw-tb-fwd').onclick = () => {
    if (bView !== 'ssh') switchBView('ssh');
    setFwdOpen(!bFwdOpen);
    all('#sim-guides .sim-pill').forEach(b => b.setAttribute('aria-pressed', String(bFwdOpen ? b.dataset.simview === 'forward' : b.dataset.simview === 'ssh')));
    requestAnimationFrame(() => moveGlide('#sim-guides', '#sim-glide'));
  };
  $('#bw-fwd-close').onclick = () => { setFwdOpen(false); all('#sim-guides .sim-pill').forEach(b => b.setAttribute('aria-pressed', String(b.dataset.simview === 'ssh'))); requestAnimationFrame(() => moveGlide('#sim-guides', '#sim-glide')); };
  $('#bw-tb-stats').onclick = () => { if (bView !== 'ssh') switchBView('ssh'); bStatsOpen = !bStatsOpen; syncResponsivePanels(); };
  $('#bw-toggle-sider').onclick = () => {
    if (bView === 'ssh') bSiderOpen = !bSiderOpen;
    else if (bView === 'files') bFileSiderOpen = !bFileSiderOpen;
    syncResponsivePanels();
  };
  $('#bw-add-host').onclick = () => {
    const next = allHosts.find(h => !bSshTabs.includes(h.id));
    if (next) { bSshTabs.push(next.id); selectBHost(next.id); showBToast(t(`已连接 ${next.id}`, `Connected to ${next.id}`)); }
    else showBToast(t('全部演示主机均已连接', 'All demo hosts connected'));
  };

  function desktopFocused() {
    return bFocusedPane === 2 && $('#bp2-protocol').value !== 'SSH';
  }

  function renderSecondPane() {
    const protocol = $('#bp2-protocol').value;
    const desktop = protocol !== 'SSH';
    const managed = protocol === 'JumpServer';
    const screen = $('#bp2-desktop');
    screen.hidden = !desktop;
    setShot(screen, 'desktop');
    $('#bp2-scroll').hidden = desktop;
    $('[data-qpane="2"]').hidden = desktop;
    $('#bw-pane-2 .bw-foot-stat').hidden = desktop;
    $('#bp2-name').textContent = desktop ? 'atlas-win' : 'atlas-db';
    $('#bp2-addr').textContent = managed ? 'Lion · RDP' : desktop
      ? '192.0.2.34:' + (protocol === 'VNC' ? '5900' : '3389') : 'deploy@192.0.2.21:22';
    $('#bp2-mode').textContent = desktop ? (managed ? 'JumpServer · RDP' : protocol) + t(' · 演示画面', ' · Sample display') : '';
    updatePaneDims();
    syncResponsivePanels();
    renderSimLaunchCard();
  }
  $('#bp2-protocol').onchange = () => {
    focusPane(2);
    renderSecondPane();
    if ($('#bp2-protocol').value === 'SSH') renderPaneOutput(2);
  };

  // Split & maximize controls + drag splitters
  function syncPaneLayout() {
    const panes = $('#bw-panes');
    panes.classList.toggle('single', !bSplitOpen);
    panes.classList.toggle('max-p1', bSplitOpen && bMaxPane === 1);
    panes.classList.toggle('max-p2', bSplitOpen && bMaxPane === 2);
    panes.style.setProperty('--p1', bSplitRatio.toFixed(3));
    panes.style.setProperty('--p2', (1 - bSplitRatio).toFixed(3));
    updatePaneDims();
    renderTitleTabs();
  }
  function focusPane(num, focusInput = false) {
    if (bMaxPane && bMaxPane !== num) {
      bMaxPane = 0;
      syncPaneLayout();
    }
    bFocusedPane = num;
    $('#bw-pane-1').classList.toggle('focused', num === 1);
    $('#bw-pane-2').classList.toggle('focused', num === 2);
    syncResponsivePanels();
    if (focusInput && !desktopFocused() && !mqCoarsePointer.matches) $(`#bw-cmd-in-${num}`)?.focus();
  }
  $('#bw-toggle-split').onclick = () => { bMaxPane = 0; bSplitOpen = !bSplitOpen; focusPane(1); syncPaneLayout(); };
  $('#bw-max-p1').onclick = e => { e.stopPropagation(); focusPane(1); if (!bSplitOpen) { bSplitOpen = true; bMaxPane = 0; } else bMaxPane = bMaxPane === 1 ? 0 : 1; syncPaneLayout(); };
  $('#bw-max-p2').onclick = e => { e.stopPropagation(); focusPane(2); bMaxPane = bMaxPane === 2 ? 0 : 2; syncPaneLayout(); };
  $('#bw-close-p1').onclick = e => { e.stopPropagation(); const sess = getTermSession(bHostId); sess.extra = []; sess.cleared = true; renderPaneOutput(1); showBToast(t('已清空当前终端', 'Cleared terminal')); };
  $('#bw-close-p2').onclick = e => { e.stopPropagation(); bMaxPane = 0; bSplitOpen = false; focusPane(1); syncPaneLayout(); };
  $('#bw-pane-1').onclick = e => focusPane(1, !e.target.closest('button'));
  $('#bw-pane-2').onclick = e => focusPane(2, !e.target.closest('button, select'));

  // Vertical splitter drag between pane 1 & pane 2
  const splitHandle = $('#bw-split-handle');
  if (splitHandle) {
    splitHandle.addEventListener('pointerdown', e => {
      e.preventDefault();
      splitHandle.classList.add('dragging');
      splitHandle.setPointerCapture(e.pointerId);
      const rect = $('#bw-panes').getBoundingClientRect();
      const rotated = simFsOpen && simFsStage?.classList.contains('is-rotated');
      const onMove = ev => {
        const frac = rotated
          ? (ev.clientY - rect.top) / Math.max(1, rect.height)
          : (ev.clientX - rect.left) / Math.max(1, rect.width);
        bSplitRatio = Math.max(0.28, Math.min(0.72, frac));
        syncPaneLayout();
      };
      const onUp = () => {
        splitHandle.classList.remove('dragging');
        splitHandle.removeEventListener('pointermove', onMove);
        splitHandle.removeEventListener('pointerup', onUp);
      };
      splitHandle.addEventListener('pointermove', onMove);
      splitHandle.addEventListener('pointerup', onUp);
    });
  }
  // Horizontal splitter drag on top of Port Forwarding card
  const fwdHandle = $('#bw-fwd-handle');
  if (fwdHandle) {
    fwdHandle.addEventListener('pointerdown', e => {
      e.preventDefault();
      const card = $('#bw-fwd-card');
      card.classList.add('dragging');
      fwdHandle.setPointerCapture(e.pointerId);
      const startY = e.clientY, startX = e.clientX, startH = bFwdHeight;
      const rotated = simFsOpen && simFsStage?.classList.contains('is-rotated');
      const onMove = ev => {
        const delta = rotated ? (ev.clientX - startX) : (startY - ev.clientY);
        bFwdHeight = Math.max(120, Math.min(310, Math.round(startH + delta)));
        card.style.setProperty('--fwd-h', bFwdHeight + 'px');
        updatePaneDims();
      };
      const onUp = () => {
        card.classList.remove('dragging');
        fwdHandle.removeEventListener('pointermove', onMove);
        fwdHandle.removeEventListener('pointerup', onUp);
      };
      fwdHandle.addEventListener('pointermove', onMove);
      fwdHandle.addEventListener('pointerup', onUp);
    });
  }

  // Host tree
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

  // Local command simulation for SSH panes
  const shellCommands = ['help', 'ls', 'll', 'pwd', 'cd', 'cat', 'docker compose ps', 'curl -s localhost:8080/health', 'pg_isready', 'df -h', 'free -h', 'uptime', 'whoami', 'uname -a', 'ps', 'top', 'clear'];
  function renderPaneOutput(paneNum) {
    const s = bSchemes[activeSchemeIdx()];
    const hostId = paneNum === 1 ? bHostId : 'atlas-db';
    const h = getHost(hostId);
    const sess = getTermSession(hostId);
    const user = h.ip.split('@')[0];
    $(`#bp${paneNum}-prompt`).textContent = `${user}@${h.id}:${sess.cwd}#`;
    $(`#bp${paneNum}-prompt`).style.color = s.p2;
    const base = sess.cleared ? '' : defaultBannerForHost(hostId, s);
    const extra = sess.extra.map(item =>
      `<div class="bw-line-new" style="margin-top:7px"><span style="color:${s.p4}">›</span> ${esc(item.cmd)}${item.out ? `\n<span style="color:${item.err ? s.p1 : s.fg}">${item.out}</span>` : ''}</div>`
    ).join('');
    $(`#bp${paneNum}-out`).innerHTML = base + extra;
    const sc = $(`#bp${paneNum}-scroll`);
    if (sc) sc.scrollTop = sc.scrollHeight;
  }

  function runTerminalCmd(paneNum, rawCmd) {
    const cmd = rawCmd.trim();
    if (!cmd) return;
    const hostId = paneNum === 1 ? bHostId : 'atlas-db';
    const h = getHost(hostId);
    const sess = getTermSession(hostId);
    const s = bSchemes[activeSchemeIdx()];
    sess.history.push(cmd);
    sess.histIdx = sess.history.length;

    if (cmd === 'clear') {
      sess.extra = [];
      sess.cleared = true;
      renderPaneOutput(paneNum);
      return;
    }
    let out = '', err = false;
    if (cmd === 'help') {
      out = t('可用命令: ls, ll, pwd, cd <dir>, cat <file>, docker compose ps, curl -s localhost:8080/health, pg_isready, df -h, free -h, uptime, top, whoami, uname -a, clear',
              'Commands: ls, ll, pwd, cd <dir>, cat <file>, docker compose ps, curl -s localhost:8080/health, pg_isready, df -h, free -h, uptime, top, whoami, uname -a, clear');
    } else if (cmd === 'pwd') {
      out = sess.cwd;
    } else if (cmd.startsWith('cd')) {
      const target = cmd.slice(2).trim();
      const subDirs = ['assets', 'backups', 'bin', 'releases'];
      if (!target || target === '~' || target === '/srv/app') sess.cwd = '/srv/app';
      else if (target === '..') sess.cwd = '/srv/app';
      else if (subDirs.includes(target.replace(/\/$/, ''))) sess.cwd = '/srv/app/' + target.replace(/\/$/, '');
      else { out = `cd: no such file or directory: ${esc(target)}`; err = true; }
    } else if (cmd === 'ls' || cmd === 'll') {
      const rel = sess.cwd.replace(/^\/srv\/app\/?/, '');
      const list = remoteFs[rel] || remoteFs[''];
      out = cmd === 'll'
        ? list.map(f => `${f.dir ? 'drwxr-xr-x' : '-rw-r--r--'}  ${f.size.padStart(8)}  ${esc(f.name)}${f.dir ? '/' : ''}`).join('\n')
        : list.map(f => f.dir ? `<span style="color:${s.p4}">${esc(f.name)}/</span>` : esc(f.name)).join('  ');
    } else if (cmd.startsWith('cat ')) {
      const f = cmd.slice(4).trim();
      if (f === 'VERSION') out = '2.8.4';
      else if (f === 'compose.yaml') out = 'services:\n  api:\n    image: ghcr.io/atlas/api:2.8.4\n    ports: ["127.0.0.1:8080:8080"]\n  worker:\n    image: ghcr.io/atlas/worker:2.8.4';
      else if (f === 'config.toml') out = '[server]\nlisten = "127.0.0.1:8080"\nlog_level = "info"\n[db]\npool_max = 32';
      else { out = `cat: ${esc(f)}: No such file or directory`; err = true; }
    } else if (cmd === 'ps' || cmd === 'docker compose ps') {
      out = `<span style="color:${s.p4};font-weight:600">SERVICE   STATUS                PORT</span>\napi       <span style="color:${s.p2}">Up 12 days (healthy)</span>  8080\nworker    <span style="color:${s.p2}">Up 12 days (healthy)</span>  -\nredis     <span style="color:${s.p2}">Up 18 days (healthy)</span>  6379`;
    } else if (cmd.includes('health')) {
      out = `{\n  <span style="color:${s.p4}">"host"</span>: <span style="color:${s.p2}">"${h.id}"</span>, <span style="color:${s.p4}">"status"</span>: <span style="color:${s.p2}">"healthy"</span>, <span style="color:${s.p4}">"db"</span>: <span style="color:${s.p2}">"ok"</span>, <span style="color:${s.p4}">"cache"</span>: <span style="color:${s.p2}">"ok"</span>\n}`;
    } else if (cmd === 'pg_isready') {
      out = `/var/run/postgresql:5432 - <span style="color:${s.p2}">accepting connections</span>`;
    } else if (cmd.startsWith('df')) {
      out = `/dev/vda1    80G   18G   62G  23% /\n/dev/vdb1   500G  214G  286G  43% /data`;
    } else if (cmd.startsWith('free')) {
      out = `              total        used        free\nMem:          16.0G        ${h.memU.split('/')[0].trim()}       ${h.memFreeGb}`;
    } else if (cmd === 'uptime') {
      out = `${new Date().toTimeString().slice(0, 8)} up 19 days, 0:13,  2 users,  load average: ${h.load}`;
    } else if (cmd === 'whoami') {
      out = `${h.ip.split('@')[0]} (${h.id})`;
    } else if (cmd === 'uname -a') {
      out = h.os === 'macos' ? `Darwin ${h.id} 24.2.0 arm64` : `Linux ${h.id} 6.8.0-87-generic x86_64 GNU/Linux`;
    } else if (cmd === 'top') {
      bCpuSpike = 28;
      out = h.procs.map(([n, pct]) => `${n.padEnd(14)} CPU <span style="color:${s.p3}">${(pct + 6.4).toFixed(1)}%</span>`).join('\n');
    } else {
      out = `zsh: command not found: ${esc(cmd)} (try help / ls / docker compose ps / top / clear)`;
      err = true;
    }
    sess.extra.push({ cmd, out, err });
    if (sess.extra.length > 24) sess.extra.shift();
    renderPaneOutput(paneNum);
  }

  [1, 2].forEach(paneNum => {
    const form = $(`#bw-cmd-form-${paneNum}`);
    const inp = $(`#bw-cmd-in-${paneNum}`);
    const mirror = $(`#bp${paneNum}-mirror`);
    const syncMirror = () => { mirror.textContent = inp.value; };
    inp.addEventListener('input', syncMirror);
    inp.addEventListener('focus', () => focusPane(paneNum, false));
    inp.addEventListener('keydown', e => {
      const hostId = paneNum === 1 ? bHostId : 'atlas-db';
      const sess = getTermSession(hostId);
      if (e.key === 'ArrowUp') {
        e.preventDefault();
        if (!sess.history.length) return;
        sess.histIdx = Math.max(0, sess.histIdx - 1);
        inp.value = sess.history[sess.histIdx] || '';
        syncMirror();
      } else if (e.key === 'ArrowDown') {
        e.preventDefault();
        if (!sess.history.length) return;
        sess.histIdx = Math.min(sess.history.length, sess.histIdx + 1);
        inp.value = sess.history[sess.histIdx] || '';
        syncMirror();
      } else if (e.key === 'Tab') {
        e.preventDefault();
        const cur = inp.value.trim();
        if (!cur) return;
        const match = shellCommands.find(c => c.startsWith(cur));
        if (match) { inp.value = match; syncMirror(); }
      }
    });
    form.onsubmit = e => {
      e.preventDefault();
      const val = inp.value;
      inp.value = '';
      syncMirror();
      runTerminalCmd(paneNum, val);
    };
  });
  all('.bw-quick-cmds button').forEach(btn => btn.onclick = e => {
    e.stopPropagation();
    const paneNum = Number(btn.closest('.bw-quick-cmds').dataset.qpane);
    focusPane(paneNum, false);
    runTerminalCmd(paneNum, btn.dataset.qcmd);
  });

  // Apply terminal palette, background mode, font, size, and cursor style live
  function applyBScheme() {
    const s = bSchemes[activeSchemeIdx()];
    const termBg = bTermBgMode === 'card' ? 'var(--bw-card)' : s.bg;
    const termFg = bTermBgMode === 'card' ? 'var(--bw-ink)' : s.fg;
    const fontStack = bTermFont === 'SF Mono'
      ? '"SFMono-Regular", ui-monospace, Menlo, monospace'
      : bTermFont === 'Fira Code'
        ? '"Fira Code", "JetBrains Mono", var(--mono)'
        : '"JetBrains Mono", var(--mono)';

    winEl.dataset.cur = bTermCursor;
    winEl.style.setProperty('--bw-term-font', fontStack);
    winEl.style.setProperty('--bw-term-size', bTermSize + 'px');
    winEl.style.setProperty('--bw-cur-color', s.cur);
    [$('#bw-pane-1'), $('#bw-pane-2')].forEach(el => {
      el.style.background = termBg;
      el.style.color = termFg;
    });
    renderPaneOutput(1);
    renderPaneOutput(2);
    if (bView === 'themes' || $('#bset-main')?.children.length) renderSettingsView();
  }

  // Server status live waveforms (CPU area fill + live dual network chart + live uptime)
  let bWave = [20, 26, 23, 33, 28, 22, 27, 41, 31, 24, 29, 25, 21, 27, 34, 26];
  let bNetDown = [10, 12, 9, 14, 11, 13, 8, 12, 10, 11, 14, 10];
  let bNetUp = [15, 14, 16, 13, 15, 12, 14, 15, 13, 14, 15, 13];
  function drawBWave() {
    const pts = bWave.map((v, i) => [+(i * 11.2).toFixed(1), +Math.max(3, Math.min(31, 30 - (v - 6) * 0.56)).toFixed(1)]);
    const line = pts.map(([x, y], i) => `${i === 0 ? 'M' : 'L'}${x},${y}`).join(' ');
    const last = pts[pts.length - 1];
    const area = `${line} L${last[0]},34 L0,34 Z`;
    $('#bs-cpu-wave').innerHTML =
      `<defs><linearGradient id="bwCpuGrad" x1="0" y1="0" x2="0" y2="1"><stop offset="0%" stop-color="var(--bw-blue)" stop-opacity=".24"/><stop offset="100%" stop-color="var(--bw-blue)" stop-opacity="0"/></linearGradient></defs>` +
      `<path d="${area}" fill="url(#bwCpuGrad)" stroke="none"/>` +
      `<path d="${line}" fill="none" stroke="var(--bw-blue)" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"/>` +
      `<circle cx="${last[0]}" cy="${last[1]}" r="2.2" fill="var(--bw-blue)"/>`;
  }
  function drawBNetWave() {
    const mk = arr => arr.map((y, i) => `${i === 0 ? 'M' : 'L'}${(i * 15.6).toFixed(1)},${y}`).join(' ');
    const svg = $('#bs-net-wave');
    if (!svg) return;
    svg.innerHTML =
      `<path d="${mk(bNetDown)}" fill="none" stroke="var(--bw-blue)" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round"/>` +
      `<path d="${mk(bNetUp)}" fill="none" stroke="var(--bw-violet)" stroke-width="1.3" opacity=".82" stroke-linecap="round" stroke-linejoin="round"/>`;
  }
  function formatUptime(sec) {
    const d = Math.floor(sec / 86400);
    const h = Math.floor((sec % 86400) / 3600);
    const m = Math.floor((sec % 3600) / 60);
    const s = sec % 60;
    return en
      ? `${d}d ${String(h).padStart(2, '0')}h ${String(m).padStart(2, '0')}m ${String(s).padStart(2, '0')}s`
      : `${d}天 ${h}时${String(m).padStart(2, '0')}分${String(s).padStart(2, '0')}秒`;
  }
  setInterval(() => {
    bSysUptimeSec++;
    if (bMcpOn) bMcpUptimeSec++;
    const upEl = $('#bmcp-uptime');
    if (upEl && bMcpOn) {
      const mh = Math.floor(bMcpUptimeSec / 3600), mm = Math.floor((bMcpUptimeSec % 3600) / 60), ms = bMcpUptimeSec % 60;
      upEl.textContent = `${mh}h${String(mm).padStart(2, '0')}m${String(ms).padStart(2, '0')}s`;
    }
    if ($('#bw-modal-mask').classList.contains('open') && bApRemainSec > 0) {
      bApRemainSec--;
      renderApTimer();
      if (bApRemainSec === 0) resolveApproval(false);
    }
    if ($('#bview-ssh').hidden || !bStatsOpen) return;
    if ($('#bs-uptime')) $('#bs-uptime').textContent = formatUptime(bSysUptimeSec);
  }, 1000);

  setInterval(() => {
    if ($('#bview-ssh').hidden || !bStatsOpen) return;
    const h = getHost(bHostId);
    const v = Math.max(5, Math.min(92, Math.round(h.cpu + bCpuSpike + (Math.random() - 0.5) * 8)));
    if (bCpuSpike > 0) bCpuSpike = Math.max(0, bCpuSpike - 7);
    bWave.push(v); if (bWave.length > 16) bWave.shift();
    $('#bs-cpu').textContent = v + '%'; $('#bf-cpu').textContent = v + '%';
    $('#bs-peak').textContent = t('峰值 ', 'Peak ') + Math.max(...bWave) + '%';
    const dRate = Math.max(0.2, +(h.downMb + (Math.random() - 0.5) * 1.1).toFixed(1));
    const uRate = Math.max(80, Math.round(h.upKb + (Math.random() - 0.5) * 180));
    $('#bs-down').textContent = dRate.toFixed(1) + ' MB/s';
    $('#bs-up').textContent = uRate >= 1000 ? (uRate / 1000).toFixed(1) + ' MB/s' : uRate + '.0 KB/s';
    bNetDown.push(Math.max(4, Math.min(16, Math.round(14 - dRate * 0.7 + (Math.random() - 0.5) * 3))));
    bNetUp.push(Math.max(8, Math.min(18, Math.round(16 - (uRate / 1200) * 2 + (Math.random() - 0.5) * 2))));
    if (bNetDown.length > 12) bNetDown.shift();
    if (bNetUp.length > 12) bNetUp.shift();
    drawBWave();
    drawBNetWave();
  }, 1500);

  function selectBHost(id) {
    if (id !== bHostId) focusPane(1);
    bHostId = id;
    if (!bSshTabs.includes(id)) bSshTabs.push(id);
    const h = getHost(id);
    renderTitleTabs();
    renderHostTree();
    $('#bp1-name').textContent = h.id; $('#bp1-addr').textContent = h.ip + ':22';
    $('#bw-fwd-host').textContent = h.id;
    $('#bf-rtt').textContent = h.rtt + ' ms';
    $('#bf-cpu').textContent = h.cpu + '%'; $('#bf-mem').textContent = h.mem + '%';
    $('#bs-os-tile').outerHTML = osBadge(h.os).replace('class="bw-os-tile"', 'class="bw-os-tile" id="bs-os-tile"');
    $('#bs-host').textContent = h.id; $('#bs-hostname').textContent = h.id;
    $('#bs-cpu').textContent = h.cpu + '%'; $('#bs-load').textContent = h.load;
    $('#bs-mem').textContent = h.mem + '%'; $('#bs-mem-bar').style.width = h.mem + '%';
    $('#bs-mem-used').textContent = h.memU; $('#bs-mem-free').textContent = t('可用 ', 'Free ') + h.memFreeGb;
    $('#bs-disk').textContent = h.disk + '%'; $('#bs-disk-bar').style.width = h.disk + '%';
    $('#bs-down').textContent = h.downMb.toFixed(1) + ' MB/s';
    $('#bs-up').textContent = h.upKb >= 1000 ? (h.upKb / 1000).toFixed(1) + ' MB/s' : h.upKb + '.0 KB/s';
    $('#bs-os-name').textContent = h.osName;
    $('#bs-sys-up').textContent = t('运行 19 天 0 小时', 'Up 19d 0h');
    $('#bs-uptime').textContent = formatUptime(bSysUptimeSec);
    $('#bs-procs').innerHTML = h.procs.map(([n, pct]) => `<div class="bw-proc-row"><i class="bw-proc-bg" style="width:${Math.min(100, pct * 3.8)}%"></i><span>${n}</span><span style="color:var(--bw-ink);font-weight:560">${pct.toFixed(1)}%</span></div>`).join('');
    bWave = bWave.map(() => Math.max(5, h.cpu + Math.round((Math.random() - 0.5) * 10)));
    drawBWave();
    drawBNetWave();
    applyBScheme();
  }

  // Port Forwards (with copy / probe / toggle / delete / add)
  function renderBFwds() {
    const run = bFwds.filter(f => f.on).length;
    $('#bw-fwd-cnt').textContent = t(`${run} 条运行`, `${run} active`);
    $('#bw-fwd-rows').innerHTML = bFwds.map((f, i) => {
      const kind = en ? f.kindEn : f.kindZh;
      const remote = f.remote || (en ? f.remoteEn : f.remoteZh);
      const note = en ? f.noteEn : f.noteZh;
      return `<div class="bw-fwd-row">` +
        `<div class="bw-fwd-name"><strong>${f.name}</strong><span class="bw-fwd-sub">${kind}</span></div>` +
        `<code class="bw-fwd-local">${f.local}</code>` +
        `<div class="bw-fwd-remote"><code style="color:var(--bw-ink)">${remote}</code>${note ? `<span class="bw-fwd-sub" style="color:var(--bw-green-txt)">${note}</span>` : ''}</div>` +
        `<button class="bw-fwd-pill ${f.on ? 'on' : 'off'}" data-bfwd="${i}">● ${f.on ? t('监听中', 'Listening') : t('已停止', 'Stopped')}</button>` +
        `<div class="bw-fwd-acts">` +
          `<button class="bw-fwd-ibtn" data-fwd-copy="${i}" title="${t('复制本地地址', 'Copy local address')}">${bIcon('copy', 'xs')}</button>` +
          `<button class="bw-fwd-ibtn" data-fwd-probe="${i}" title="${t('探测目标可达性', 'Probe reachability')}">${bIcon('activity', 'xs')}</button>` +
          `<button class="bw-fwd-ibtn" data-bfwd="${i}" title="${f.on ? t('停止', 'Stop') : t('启动', 'Start')}">${bIcon(f.on ? 'pause' : 'play', 'xs')}</button>` +
        `</div></div>`;
    }).join('');
    all('[data-bfwd]').forEach(b => b.onclick = () => {
      const item = bFwds[Number(b.dataset.bfwd)];
      item.on = !item.on;
      renderBFwds();
    });
    all('[data-fwd-copy]').forEach(b => b.onclick = () => {
      const item = bFwds[Number(b.dataset.fwdCopy)];
      copyText(item.local, t(`已复制 ${item.local}`, `Copied ${item.local}`));
    });
    all('[data-fwd-probe]').forEach(b => b.onclick = () => {
      const item = bFwds[Number(b.dataset.fwdProbe)];
      const ms = 8 + Math.floor(Math.random() * 14);
      item.noteZh = `目标可达 · ${ms} ms`;
      item.noteEn = `Reachable · ${ms} ms`;
      renderBFwds();
      showBToast(t(`${item.name} 探测通过 (${ms} ms)`, `${item.name} reachable (${ms} ms)`));
    });
  }
  $('#bw-fwd-add').onclick = () => {
    if (bExtraFwdCursor < bExtraFwds.length) {
      bFwds.push({ ...bExtraFwds[bExtraFwdCursor++] });
      renderBFwds();
      showBToast(t('已添加新的本地端口转发', 'Added local port forward'));
    } else {
      showBToast(t('演示转发规则已全部添加', 'All demo forwards added'));
    }
  };

  // Files View (real directories, clickable breadcrumbs, sorting, upload/download, queue controls)
  function selectFileSite(id) {
    bFileSite = id;
    if (!bFileTabs.includes(id)) bFileTabs.push(id);
    bfRemotePath = ''; bfRemoteHist = ['']; bfRemotePos = 0; bfRemoteSel = '';
    renderTitleTabs();
    renderBFiles();
  }
  function sortItems(list, sort) {
    return [...list].sort((a, b) => {
      if (a.dir !== b.dir) return a.dir ? -1 : 1;
      let d = 0;
      if (sort.key === 'name') d = a.name.localeCompare(b.name);
      else if (sort.key === 'size') d = a.bytes - b.bytes;
      else d = (a.dateEn || '').localeCompare(b.dateEn || '');
      return sort.asc ? d : -d;
    });
  }
  function renderBreadcrumbs() {
    const lSegs = ['Users', 'demo', 'Projects', 'atlas', ...(bfLocalPath ? [bfLocalPath] : [])];
    $('#bw-local-crumb').innerHTML = bIcon('laptop', 'xs') + lSegs.map((seg, i) => {
      const isLast = i === lSegs.length - 1;
      const target = i < 4 ? '' : seg;
      return (i > 0 ? '<span class="bw-crumb-sep">›</span>' : '') +
        `<button type="button" class="bw-crumb-seg${isLast ? ' cur' : ''}" data-lcrumb="${target}">${seg}</button>`;
    }).join('');
    all('[data-lcrumb]').forEach(b => b.onclick = () => navigateFiles('local', b.dataset.lcrumb));

    const rSegs = [bFileSite, 'srv', 'app', ...(bfRemotePath ? [bfRemotePath] : [])];
    $('#bw-remote-crumb').innerHTML = bIcon('server', 'xs') + rSegs.map((seg, i) => {
      const isLast = i === rSegs.length - 1;
      const target = i < 3 ? '' : seg;
      return (i > 0 ? '<span class="bw-crumb-sep">›</span>' : '') +
        `<button type="button" class="bw-crumb-seg${isLast ? ' cur' : ''}" data-rcrumb="${target}">${seg}</button>`;
    }).join('');
    all('[data-rcrumb]').forEach(b => b.onclick = () => navigateFiles('remote', b.dataset.rcrumb));

    $('#bf-local-back').disabled = bfLocalPos <= 0;
    $('#bf-local-fwd').disabled = bfLocalPos >= bfLocalHist.length - 1;
    $('#bf-remote-back').disabled = bfRemotePos <= 0;
    $('#bf-remote-fwd').disabled = bfRemotePos >= bfRemoteHist.length - 1;
  }
  function navigateFiles(side, nextPath, fromHist = false) {
    if (side === 'local') {
      if (nextPath === bfLocalPath && !fromHist) return;
      bfLocalPath = nextPath; bfLocalSel = '';
      if (!fromHist) { bfLocalHist = bfLocalHist.slice(0, bfLocalPos + 1); bfLocalHist.push(nextPath); bfLocalPos = bfLocalHist.length - 1; }
    } else {
      if (nextPath === bfRemotePath && !fromHist) return;
      bfRemotePath = nextPath; bfRemoteSel = '';
      if (!fromHist) { bfRemoteHist = bfRemoteHist.slice(0, bfRemotePos + 1); bfRemoteHist.push(nextPath); bfRemotePos = bfRemoteHist.length - 1; }
    }
    bfActiveSide = side;
    renderBFiles();
  }
  function enqueueTransfer(dir, file) {
    const lDir = '/Users/demo/Projects/atlas' + (bfLocalPath ? '/' + bfLocalPath : '');
    const rDir = '/srv/app' + (bfRemotePath ? '/' + bfRemotePath : '');
    const path = dir === 'up' ? `${lDir}/${file.name} → ${rDir}/${file.name}` : `${rDir}/${file.name} → ${lDir}/${file.name}`;
    const totalBytes = file.bytes || 4096;
    const pct = totalBytes < 1048576 ? 35 : 12;
    bQueue.unshift({
      id: bQueueSeq++, dir, targetPath: dir === 'up' ? bfRemotePath : bfLocalPath,
      name: file.name, size: file.size, bytes: totalBytes, ico: file.ico || 'file-text',
      path, pct, info: `${fmtBytes(totalBytes * pct / 100)} / ${file.size}`, speedMb: 11.4, etaSec: totalBytes < 1048576 ? 2 : 6, state: 'running', fresh: true
    });
    renderBQueue();
    showBToast(dir === 'up' ? t(`已加入上传队列：${file.name}`, `Queued upload: ${file.name}`) : t(`已加入下载队列：${file.name}`, `Queued download: ${file.name}`));
  }

  function renderBFiles() {
    const q = bFileQuery.trim().toLowerCase();
    $('#bw-file-sites').innerHTML = hostGroups.map((g, gi) => {
      const filtered = g.items.filter(h => !q || h.id.includes(q) || h.ip.includes(q));
      if (!filtered.length) return '';
      return `<button class="bw-grp-btn${g.open ? '' : ' is-closed'}" data-fgfold="${gi}">${bIcon('chevron-down', 'xs')}<span>${en ? g.nameEn : g.name}</span><span class="bw-grp-cnt">${filtered.length}</span></button>` +
        (g.open ? filtered.map(h => `<button class="bw-host-row" data-fsite="${h.id}" aria-selected="${h.id === bFileSite}"><span class="bw-os-tile" style="background:var(--bw-blue-sub);color:var(--bw-blue-txt)">${bIcon('folder', 'sm')}</span><div class="bw-host-meta"><span class="bw-host-name">${h.id}</span><span class="bw-host-sub">${h.ip}</span></div></button>`).join('') : '');
    }).join('');
    all('[data-fgfold]').forEach(b => b.onclick = () => { hostGroups[Number(b.dataset.fgfold)].open = !hostGroups[Number(b.dataset.fgfold)].open; renderBFiles(); });
    all('[data-fsite]').forEach(b => b.onclick = () => selectFileSite(b.dataset.fsite));

    $('#bf-card-local').classList.toggle('active', bfActiveSide === 'local');
    $('#bf-card-remote').classList.toggle('active', bfActiveSide === 'remote');
    renderBreadcrumbs();

    const arrow = s => s.asc ? ' ⌃' : ' ⌄';
    all('[data-fsort]').forEach(btn => {
      const [side, key] = btn.dataset.fsort.split(':');
      const cur = side === 'local' ? bfLocalSort : bfRemoteSort;
      const lbl = key === 'name' ? t('名称', 'Name') : key === 'size' ? t('大小', 'Size') : t('修改时间', 'Modified');
      btn.textContent = lbl + (cur.key === key ? arrow(cur) : '');
    });

    const localList = sortItems(localFs[bfLocalPath] || [], bfLocalSort);
    const remoteList = sortItems(remoteFs[bfRemotePath] || [], bfRemoteSort);

    const renderList = (list, side, selName) => {
      const backRow = (side === 'local' ? bfLocalPath : bfRemotePath)
        ? `<div class="bw-ftbl-row" data-fup="${side}"><span class="bw-fname"><i style="color:var(--bw-blue-txt)">${bIcon('folder', 'sm')}</i>..</span><span class="mono" style="font-size:10.5px;color:var(--bw-muted)">—</span><span class="bw-fdate">${t('返回上级', 'Parent dir')}</span></div>`
        : '';
      return backRow + list.map(f => {
        const dt = en ? f.dateEn : f.dateZh;
        const isSel = f.name === selName;
        const act = f.dir ? '' : `<button type="button" class="bw-row-act" data-fxfer="${side}:${esc(f.name)}">${side === 'local' ? t('上传 ↑', 'Upload ↑') : t('下载 ↓', 'Download ↓')}</button>`;
        return `<div class="bw-ftbl-row${isSel ? ' selected' : ''}${f.dir ? '' : ' has-act'}" data-frow="${side}:${esc(f.name)}" data-fdir="${f.dir ? '1' : '0'}">` +
          `<span class="bw-fname"><i style="color:${f.dir ? 'var(--bw-blue-txt)' : 'var(--bw-sec)'}">${bIcon(f.ico, 'sm')}</i>${esc(f.name)}</span>` +
          `<span class="mono" style="font-size:10.5px;color:var(--bw-muted)">${f.size}</span>` +
          `<span class="bw-fdate">${dt}</span>${act}</div>`;
      }).join('');
    };

    $('#bw-local-list').innerHTML = renderList(localList, 'local', bfLocalSel);
    $('#bw-remote-list').innerHTML = renderList(remoteList, 'remote', bfRemoteSel);
    $('#bf-local-foot').innerHTML = `${bIcon('laptop', 'xs')}<span>${t(`本机 · ${localList.length} 项`, `Local · ${localList.length} items`)}</span>`;
    $('#bf-remote-foot').innerHTML = `${bIcon('lock', 'xs')}<span>${t(`SFTP · ${remoteList.length} 项`, `SFTP · ${remoteList.length} items`)}</span>`;

    all('[data-fup]').forEach(el => el.onclick = () => navigateFiles(el.dataset.fup, ''));
    all('[data-frow]').forEach(el => {
      const [side, name] = el.dataset.frow.split(':');
      const isDir = el.dataset.fdir === '1';
      el.onclick = e => {
        if (e.target.closest('[data-fxfer]')) return;
        bfActiveSide = side;
        if (side === 'local') bfLocalSel = name; else bfRemoteSel = name;
        if (isDir) { navigateFiles(side, name); return; }
        renderBFiles();
      };
    });
    all('[data-fxfer]').forEach(btn => btn.onclick = e => {
      e.stopPropagation();
      const [side, name] = btn.dataset.fxfer.split(':');
      const pool = side === 'local' ? (localFs[bfLocalPath] || []) : (remoteFs[bfRemotePath] || []);
      const file = pool.find(f => f.name === name);
      if (file) enqueueTransfer(side === 'local' ? 'up' : 'down', file);
    });
  }

  $('#bw-file-search').oninput = e => { bFileQuery = e.target.value; renderBFiles(); };
  $('#bf-local-back').onclick = () => { if (bfLocalPos > 0) { bfLocalPos--; navigateFiles('local', bfLocalHist[bfLocalPos], true); } };
  $('#bf-local-fwd').onclick = () => { if (bfLocalPos < bfLocalHist.length - 1) { bfLocalPos++; navigateFiles('local', bfLocalHist[bfLocalPos], true); } };
  $('#bf-remote-back').onclick = () => { if (bfRemotePos > 0) { bfRemotePos--; navigateFiles('remote', bfRemoteHist[bfRemotePos], true); } };
  $('#bf-remote-fwd').onclick = () => { if (bfRemotePos < bfRemoteHist.length - 1) { bfRemotePos++; navigateFiles('remote', bfRemoteHist[bfRemotePos], true); } };
  all('[data-fsort]').forEach(btn => btn.onclick = () => {
    const [side, key] = btn.dataset.fsort.split(':');
    const st = side === 'local' ? bfLocalSort : bfRemoteSort;
    if (st.key === key) st.asc = !st.asc; else { st.key = key; st.asc = true; }
    renderBFiles();
  });
  $('#bf-local-mkdir').onclick = () => {
    const list = localFs[bfLocalPath] || (localFs[bfLocalPath] = []);
    const name = 'draft-' + (list.filter(x => x.dir).length + 1);
    list.unshift({ name, size: '—', bytes: 0, dateZh: '刚刚', dateEn: 'Just now', ico: 'folder', dir: true });
    localFs[name] = [];
    renderBFiles();
    showBToast(t(`已新建本地目录 ${name}`, `Created local folder ${name}`));
  };
  $('#bf-remote-mkdir').onclick = () => {
    const list = remoteFs[bfRemotePath] || (remoteFs[bfRemotePath] = []);
    const name = 'staging-' + (list.filter(x => x.dir).length + 1);
    list.unshift({ name, size: '—', bytes: 0, dateZh: '刚刚', dateEn: 'Just now', ico: 'folder', dir: true });
    remoteFs[name] = [];
    renderBFiles();
    showBToast(t(`已新建远程目录 ${name}`, `Created remote folder ${name}`));
  };
  $('#bf-local-refresh').onclick = () => showBToast(t('已刷新本地目录', 'Local directory refreshed'));
  $('#bf-remote-refresh').onclick = () => showBToast(t(`已刷新 ${bFileSite} 远程目录`, `Refreshed ${bFileSite}`));
  $('#bw-add-site').onclick = () => $('#bw-add-ftab')?.click();

  function renderBQueue() {
    const run = bQueue.filter(q => q.state === 'running').length;
    const done = bQueue.filter(q => q.state === 'done').length;
    $('#bq-total').textContent = t('全部 ', 'All ') + bQueue.length;
    $('#bq-running').textContent = t('进行中 ', 'Active ') + run;
    $('#bq-done').textContent = t('已完成 ', 'Done ') + done;
    const totalSpd = bQueue.filter(q => q.state === 'running').reduce((a, b) => a + (b.speedMb || 10), 0);
    const maxEta = Math.max(0, ...bQueue.filter(q => q.state === 'running').map(q => q.etaSec || 8));
    $('#bq-speed').textContent = run
      ? t(`总速度 ${totalSpd.toFixed(1)} MB/s · 剩余约 00:${String(maxEta).padStart(2, '0')}`, `${totalSpd.toFixed(1)} MB/s · ~00:${String(maxEta).padStart(2, '0')} left`)
      : t('队列空闲', 'Queue idle');
    $('#bq-toggle-all').innerHTML = bIcon(run > 0 ? 'pause' : 'play', 'xs');

    $('#bw-queue-list').innerHTML = bQueue.length ? bQueue.map((q, i) => {
      const isDone = q.state === 'done', isRun = q.state === 'running';
      const freshCls = q.fresh ? ' is-new' : ''; q.fresh = false;
      const bg = isDone ? 'var(--bw-green-sub)' : 'var(--bw-blue-sub)', col = isDone ? 'var(--bw-green-txt)' : 'var(--bw-blue-txt)';
      const bar = isDone ? 'var(--bw-green)' : isRun ? 'var(--bw-blue)' : 'var(--bw-muted)';
      const icoName = isDone ? 'circle-check' : (q.dir === 'down' ? 'download' : 'upload');
      const spdTop = isDone ? (en ? q.doneEn : q.doneZh) : (isRun ? `${(q.speedMb || 10).toFixed(1)} MB/s` : '0 B/s');
      const spdSub = isDone ? `${q.doneAt || '09:42:10'} ${t('完成', 'done')}` : (isRun ? t(`剩余约 00:${String(q.etaSec || 5).padStart(2, '0')}`, `~00:${String(q.etaSec || 5).padStart(2, '0')} left`) : t('剩余 —', 'Paused'));
      const pill = isDone
        ? `<span class="bw-fwd-pill on">${t('已完成', 'Done')}</span>`
        : `<button class="bw-fwd-pill ${isRun ? 'on' : 'off'}" data-bq="${i}">● ${isRun ? t('进行中', 'Active') : t('已暂停', 'Paused')}</button>`;
      const actionBtn = isDone
        ? `<button class="bw-fp-ibtn" data-bq-del="${i}" title="${t('移除', 'Remove')}">${bIcon('x', 'xs')}</button>`
        : `<button class="bw-fp-ibtn" data-bq="${i}" title="${isRun ? t('暂停', 'Pause') : t('继续', 'Resume')}">${bIcon(isRun ? 'pause' : 'play', 'xs')}</button><button class="bw-fp-ibtn" data-bq-del="${i}" title="${t('取消', 'Cancel')}">${bIcon('x', 'xs')}</button>`;
      return `<div class="bw-dock-row${freshCls}">` +
        `<span class="bw-q-ico" style="background:${bg};color:${col}">${bIcon(icoName, 'sm')}</span>` +
        `<div class="bw-dock-info"><strong class="bw-dock-name">${esc(q.name)}</strong><span class="mono bw-dock-path">${esc(q.path)}</span></div>` +
        `<div class="bw-dock-prog"><div class="bw-st-lbl bw-dock-prog-lbl"><span>${q.info}</span><span class="mono">${q.pct}%</span></div><div class="bw-meter" style="margin-top:3px"><i style="width:${q.pct}%;background:${bar}"></i></div></div>` +
        `<span class="mono bw-dock-spd" style="color:${isRun ? 'var(--bw-blue-txt)' : 'var(--bw-muted)'}">${spdTop}<small>${spdSub}</small></span>` +
        `<div class="bw-dock-act">${pill}</div>` +
        `<div class="bw-q-btns">${actionBtn}</div></div>`;
    }).join('') : `<div style="padding:18px;text-align:center;color:var(--bw-muted);font-size:11.5px">${t('当前没有传输任务，悬停任意文件可一键上传或下载', 'No active transfers. Hover any file to upload or download.')}</div>`;

    all('[data-bq]').forEach(b => b.onclick = () => {
      const j = bQueue[Number(b.dataset.bq)];
      j.state = j.state === 'running' ? 'paused' : 'running';
      j.speedMb = j.state === 'running' ? 10.4 : 0;
      renderBQueue();
    });
    all('[data-bq-del]').forEach(b => b.onclick = () => {
      bQueue.splice(Number(b.dataset.bqDel), 1);
      renderBQueue();
    });
  }
  $('#bq-toggle-all').onclick = () => {
    const anyRun = bQueue.some(q => q.state === 'running');
    bQueue.forEach(q => {
      if (q.state !== 'done') {
        q.state = anyRun ? 'paused' : 'running';
        q.speedMb = anyRun ? 0 : 10.2;
      }
    });
    renderBQueue();
  };
  $('#bq-clear-done').onclick = () => {
    for (let i = bQueue.length - 1; i >= 0; i--) if (bQueue[i].state === 'done') bQueue.splice(i, 1);
    renderBQueue();
    showBToast(t('已清理完成记录', 'Cleared completed transfers'));
  };
  setInterval(() => {
    if ($('#bview-files').hidden) return;
    let chg = false, fsChanged = false;
    for (const q of bQueue) {
      if (q.state === 'running') {
        const step = (q.bytes || 0) < 1048576 ? 35 : 5;
        q.pct = Math.min(100, q.pct + step);
        q.etaSec = Math.max(1, Math.round((100 - q.pct) / step));
        q.info = q.pct >= 100 ? `${q.size} / ${q.size}` : `${fmtBytes((q.bytes || 0) * q.pct / 100)} / ${q.size}`;
        if (q.pct >= 100) {
          q.state = 'done'; q.speedMb = 0;
          q.doneZh = '用时 1.8 秒'; q.doneEn = '1.8s'; q.doneAt = new Date().toTimeString().slice(0, 8);
          // Sync completed file into target directory
          const fs = q.dir === 'up' ? remoteFs : localFs;
          const bucket = fs[q.targetPath || ''] || fs[''];
          const existing = bucket.find(f => f.name === q.name);
          if (existing) { existing.dateZh = '刚刚'; existing.dateEn = 'Just now'; }
          else bucket.push({ name: q.name, size: q.size || '2.4 KB', bytes: q.bytes || 2457, dateZh: '刚刚', dateEn: 'Just now', ico: q.ico || 'file-text', dir: false });
          fsChanged = true;
        }
        chg = true;
      }
    }
    if (chg) renderBQueue();
    if (fsChanged) renderBFiles();
  }, 900);

  // Gateways View (working default exit dropdown, search, node icons, solid/dashed arrows, hop-by-hop probe)
  const gatewayEnabled = g => !g.mesh || enabled.has(g.proto);
  const gatewayInUse = (g, i) => gatewayEnabled(g) && (g.active || i === bGwDefaultExit);

  function renderGatewayExitBar() {
    const isDirect = bGwDefaultExit === -1;
    const g = isDirect ? null : bGateways[bGwDefaultExit];
    $('#bgw-exit-label').textContent = isDirect ? t('直连 · 不经过网关', 'Direct · No gateway') : `${g.name} (${g.proto})`;
    $('#bgw-exit-hint').textContent = isDirect
      ? t('连接直接从本机发出', 'Connections go directly from this Mac')
      : t(`未单独指定路由的主机将默认经由 ${g.name}`, `Default hosts route via ${g.name}`);
    if (g && !gatewayEnabled(g)) {
      $('#bgw-exit-hint').textContent = t(`${g.proto} 已关闭，默认连接会被阻止`, `${g.proto} is off. Default connections are blocked.`);
    }
    const activeCnt = bGateways.filter(gatewayInUse).length;
    $('#bgw-top-stat').innerHTML = t(
      `跟随默认 14 · 网关 ${bGateways.length} · <b style="color:var(--bw-green-txt)">使用中 ${activeCnt}</b>`,
      `Default 14 · Gateways ${bGateways.length} · <b style="color:var(--bw-green-txt)">Active ${activeCnt}</b>`
    );
    const opts = [{ idx: -1, label: t('直连 · 不经过网关', 'Direct · No gateway'), sub: t('本机直出', 'Direct') }]
      .concat(bGateways.flatMap((gw, idx) => gatewayEnabled(gw) ? [{ idx, label: gw.name, sub: gw.proto }] : []));
    $('#bgw-exit-pop').innerHTML = opts.map(o =>
      `<button type="button" data-gexit="${o.idx}" aria-selected="${o.idx === bGwDefaultExit}"><span>${o.label}</span><span class="mono" style="font-size:10px;opacity:.7">${o.sub}</span></button>`
    ).join('');
    all('[data-gexit]').forEach(b => b.onclick = e => {
      e.stopPropagation();
      bGwDefaultExit = Number(b.dataset.gexit);
      $('#bgw-exit-pop').hidden = true;
      $('#bgw-exit-btn').setAttribute('aria-expanded', 'false');
      renderBGateways(false);
    });
  }
  $('#bgw-exit-btn').onclick = e => {
    e.stopPropagation();
    const pop = $('#bgw-exit-pop');
    const open = pop.hidden;
    pop.hidden = !open;
    $('#bgw-exit-btn').setAttribute('aria-expanded', String(open));
  };

  function renderBGateways(anim = false) {
    if (bGwTesting) {
      bGwTesting = null;
      $('.bw-gw-path-box').classList.remove('is-testing');
      $('#bgw-test .b-ico')?.classList.remove('bw-spinning');
    }
    $('#bgw-test-out').hidden = true;
    renderGatewayExitBar();
    const q = bGwQuery.trim().toLowerCase();
    const groups = [
      { zh: 'SSH 网关', en: 'SSH Gateways' }, { zh: 'SOCKS5 代理', en: 'SOCKS5 Proxies' },
      ...networks.map(([name]) => ({ zh: name, en: name }))
    ];
    $('#bw-gw-list').innerHTML = groups.map(grp => {
      const list = bGateways.map((g, idx) => ({ ...g, idx }))
        .filter(g => g.grpZh === grp.zh && (!q || g.name.toLowerCase().includes(q) || g.addr.toLowerCase().includes(q) || g.proto.toLowerCase().includes(q)));
      if (!list.length) return '';
      return `<div class="bw-grp-btn">${bIcon('chevron-down', 'xs')}<span>${en ? grp.en : grp.zh}</span><span class="bw-grp-cnt">${list.length}</span></div>` +
        list.map(g => {
          const inUse = gatewayInUse(g, g.idx);
          const hopsLabel = t(`${g.hopsCount} 跳`, `${g.hopsCount} ${g.hopsCount > 1 ? 'hops' : 'hop'}`);
          return `<button class="bw-host-row" data-bgw="${g.idx}" aria-selected="${g.idx === bGwIdx}"><span class="bw-os-tile" style="background:${g.proto === 'SOCKS5' ? 'var(--bw-violet-sub)' : 'var(--bw-blue-sub)'};color:${g.proto === 'SOCKS5' ? 'var(--bw-violet)' : 'var(--bw-blue-txt)'}">${bIcon(g.proto === 'SSH' ? 'square-terminal' : 'globe', 'sm')}</span><div class="bw-host-meta"><span class="bw-host-name">${g.name}${inUse ? ' <span style="color:var(--bw-green);font-size:9px">●</span>' : ''}</span><span class="bw-host-sub">${g.addr}</span></div><span style="font-size:10px;color:var(--bw-muted);white-space:nowrap">${hopsLabel}</span></button>`;
        }).join('');
    }).join('');
    all('[data-bgw]').forEach(b => b.onclick = () => { bGwIdx = Number(b.dataset.bgw); $('#bgw-test-out').hidden = true; renderBGateways(true); });

    const g = bGateways[bGwIdx];
    const inUse = gatewayInUse(g, bGwIdx);
    $('#bgw-ico').innerHTML = bIcon(g.proto === 'SSH' ? 'square-terminal' : 'globe');
    $('#bgw-ico').style.background = g.proto === 'SOCKS5' ? 'var(--bw-violet-sub)' : 'var(--bw-blue-sub)';
    $('#bgw-ico').style.color = g.proto === 'SOCKS5' ? 'var(--bw-violet)' : 'var(--bw-blue-txt)';
    $('#bgw-name').textContent = g.name;
    $('#bgw-proto').textContent = g.proto;
    $('#bgw-addr').textContent = g.addr;
    const disabled = !gatewayEnabled(g);
    $('#bgw-test').disabled = disabled;
    $('#bgw-status').textContent = disabled ? t('拓展已关闭', 'Extension off') : inUse ? t('● 使用中', '● Active') : t('● 就绪', '● Ready');
    $('#bgw-status').style.color = inUse ? 'var(--bw-green-txt)' : 'var(--bw-muted)';

    $('#bgw-hops').innerHTML = g.hops.map((h, i) =>
      (i === 0 ? '' : `<div class="hop-link${h.dst ? ' is-dst' : ''}" data-hlink="${i}"><span>${en ? h.eEn : h.eZh}</span><div class="hop-track"></div></div>`) +
      `<div class="bw-gw-node${h.cur ? ' cur' : ''}${h.dst ? ' dst' : ''}${anim ? ' anim-hop' : ''}" data-hnode="${i}" style="--hi:${i}">` +
        `${h.cur ? `<span class="bw-cur-pill">${t('本网关', 'Current')}</span>` : ''}` +
        `<div class="bw-node-k">${bIcon(h.ico, 'xs')}<span>${en ? h.kEn : h.kZh}</span></div>` +
        `<div style="font-size:12px;font-weight:600;margin-top:3px">${en ? h.nEn : h.nZh}</div>` +
        `<div class="mono" style="font-size:10px;color:var(--bw-sec);margin-top:2px">${en ? h.sEn : h.sZh}</div></div>`
    ).join('');
    $('#bgw-note-1').innerHTML = `${bIcon('info', 'xs')}<span>${en ? g.note1En : g.note1Zh}</span>`;
    $('#bgw-note-2').innerHTML = `${bIcon('info', 'xs')}<span>${en ? g.note2En : g.note2Zh}</span>`;

    const upHtml = g.upstreamIdx >= 0
      ? `<button type="button" class="bw-upstream-pill" id="bgw-jump-up">${bIcon('square-terminal', 'xs')}<span>${bGateways[g.upstreamIdx].name}</span>${bIcon('chevron-right', 'xs')}</button>`
      : `<span>${t('直连', 'Direct')}</span>`;
    $('#bgw-cfg').innerHTML = g.mesh ?
      `<div class="bw-sys-row"><span>${g.proto}</span><span>${g.addr}</span></div>
       <div class="bw-sys-row"><span>${t('拓展功能', 'Extension')}</span><button class="bw-upstream-pill" id="bgw-manage">${t('管理', 'Manage')} ${bIcon('chevron-right', 'xs')}</button></div>` :
      `<div class="bw-sys-row"><span>${t('地址', 'Endpoint')}</span><span>${g.addr}</span></div>` +
      `<div class="bw-sys-row"><span>${t('认证', 'Auth')}</span><span>${en ? g.authEn : g.authZh}</span></div>` +
      `<div class="bw-sys-row"><span>${t('用户名', 'Username')}</span><span>${g.user}</span></div>` +
      `<div class="bw-sys-row"><span>${t('密码', 'Password')}</span><span>—</span></div>` +
      `<div class="bw-sys-row"><span>${t('上游网关', 'Upstream')}</span>${upHtml}</div>` +
      `<div class="bw-sys-row"><span>${t('连接方式', 'Mode')}</span><span>${t('每个目标单独建立连接', 'Per target connection')}</span></div>`;
    if (g.mesh) $('#bgw-manage').onclick = openExtensions;
    if ($('#bgw-jump-up')) $('#bgw-jump-up').onclick = () => { bGwIdx = g.upstreamIdx; $('#bgw-test-out').hidden = true; renderBGateways(true); };

    const refTotal = g.refs.length + (inUse ? 2 : 0);
    $('#bgw-ref-title').textContent = t(`引用 · ${refTotal}`, `References · ${refTotal}`);
    const refKind = k => k === 'ssh' ? t('SSH 主机', 'SSH Host') : k === 'sftp' ? t('SFTP 站点', 'SFTP Site') : t('下游网关', 'Downstream');
    const refIco = k => k === 'ssh' ? 'square-terminal' : k === 'sftp' ? 'folder' : 'globe';
    $('#bgw-refs').innerHTML =
      `<div class="bw-ref-box"><div style="font-size:11px;color:var(--bw-muted);margin-bottom:6px">${t('主机与站点', 'Hosts & Sites')} · ${g.refs.length}</div>` +
      g.refs.map(([name, k]) => `<div class="bw-ref-row"><span class="bw-ref-left"><i>${bIcon(refIco(k), 'xs')}</i>${name}</span><span>${refKind(k)}</span></div>`).join('') +
      `</div>` +
      `<div class="bw-ref-box"><div style="font-size:11px;color:var(--bw-muted);margin-bottom:6px">${t('运行中', 'Active')} · ${inUse ? 2 : 0}</div>` +
      (inUse
        ? `<div class="bw-ref-row"><span class="bw-ref-left"><i>${bIcon('activity', 'xs')}</i>${t('终端、传输或可恢复标签', 'Terminals & restorable tabs')}</span><span>${t('关闭后解除', 'Clears on close')}</span></div>` +
          `<div class="bw-ref-row"><span class="bw-ref-left"><i>${bIcon('activity', 'xs')}</i>${t('文件会话或传输任务', 'File sessions & transfers')}</span><span>${t('关闭后解除', 'Clears on close')}</span></div>`
        : `<div style="font-size:11px;color:var(--bw-muted);padding:6px 0">${t('当前无活动会话', 'No active sessions')}</div>`) +
      `</div>`;
  }
  $('#bw-gw-search').oninput = e => { bGwQuery = e.target.value; renderBGateways(false); };
  $('#bgw-edit').onclick = () => showBToast(t(`已打开 ${bGateways[bGwIdx].name} 配置（演示只读）`, `${bGateways[bGwIdx].name} config (demo preview)`));
  function openExtensions() {
    bSetTab = 'extensions';
    bSetQuery = $('#bw-set-search').value = '';
    switchBView('themes');
  }
  $('#bw-add-gw').onclick = openExtensions;
  $('#bgw-test').onclick = () => {
    if (bGwTesting) return;
    const test = Symbol();
    bGwTesting = test;
    const g = bGateways[bGwIdx];
    const out = $('#bgw-test-out'), box = $('.bw-gw-path-box'), btn = $('#bgw-test');
    const hopsToTest = g.hops.slice(1, g.hops.length - 1);
    box.classList.add('is-testing'); btn.querySelector('.b-ico')?.classList.add('bw-spinning');
    all('[data-hnode]').forEach(el => { el.classList.remove('is-ok', 'is-probe'); el.querySelector('.bw-hop-ms')?.remove(); });
    all('[data-hlink]').forEach(el => el.classList.remove('is-ok'));
    out.hidden = false; out.style.color = 'var(--bw-sec)';
    out.textContent = t('正在逐跳测试握手...', 'Probing hops sequentially...');

    let totalMs = 0;
    const parts = [];
    hopsToTest.forEach((h, idx) => {
      const nodeIdx = idx + 1;
      setTimeout(() => {
        if (bGwTesting !== test) return;
        $(`[data-hnode="${nodeIdx}"]`)?.classList.add('is-probe');
      }, idx * 360);
      setTimeout(() => {
        if (bGwTesting !== test) return;
        const ms = 6 + Math.floor(Math.random() * 11);
        totalMs += ms;
        parts.push(`${h.nZh} (${ms} ms)`);
        const node = $(`[data-hnode="${nodeIdx}"]`);
        if (node) {
          node.classList.remove('is-probe');
          node.classList.add('is-ok');
          node.insertAdjacentHTML('beforeend', `<span class="bw-hop-ms">${ms} ms</span>`);
        }
        $(`[data-hlink="${nodeIdx}"]`)?.classList.add('is-ok');
        if (idx === hopsToTest.length - 1) {
          bGwTesting = null;
          box.classList.remove('is-testing');
          btn.querySelector('.b-ico')?.classList.remove('bw-spinning');
          out.style.color = 'var(--bw-green-txt)';
          out.textContent = t(`✓ 逐跳握手通过：${parts.join(' → ')} · 总计 ${totalMs} ms`, `✓ Handshake ok: ${parts.join(' → ')} · Total ${totalMs} ms`);
        }
      }, idx * 360 + 300);
    });
  };

  // MCP View (All 5 tabs interactive + Timeline UI + Live streaming logs + Copy buttons)
  function renderBMcp() {
    $('#bmcp-sw').setAttribute('aria-pressed', String(bMcpOn));
    $('#bmcp-st').textContent = bMcpOn ? t('● 运行中', '● Running') : t('● 已停止', '● Stopped');
    $('#bmcp-st').style.color = bMcpOn ? 'var(--bw-green-txt)' : 'var(--bw-muted)';
    $('#bmcp-cnt').innerHTML = t(
      `今日调用 <b style="color:var(--bw-ink)">${bMcpCalls}</b> · 拦截 <b style="color:var(--bw-amber-txt)">${bMcpBlocks}</b>`,
      `Calls <b style="color:var(--bw-ink)">${bMcpCalls}</b> · Blocked <b style="color:var(--bw-amber-txt)">${bMcpBlocks}</b>`
    );
    const activeKeys = bMcpKeys.filter(k => k.on).length;
    const activePols = bMcpPolicies.filter(p => p.on).length;
    $('#bmcp-tab-keys').textContent = t(`授权密钥 ${activeKeys}`, `API Keys ${activeKeys}`);
    $('#bmcp-tab-pol').textContent = t(`访问策略 ${activePols}`, `Policies ${activePols}`);
    $('#bmcp-tab-audit').textContent = t(`审计记录 ${bMcpCalls}`, `Audit ${bMcpCalls}`);
    $('#bmcp-tab-sess').textContent = t(`AI 会话 ${bMcpSessions.length}`, `AI Sessions ${bMcpSessions.length}`);
    $('#bmcp-sess-cnt').textContent = String(bMcpSessions.length);
    const pendBtn = $('#bmcp-open-ap');
    pendBtn.classList.toggle('zero', !bMcpOn || bMcpPending === 0);
    $('#bmcp-tab-pend').textContent = bMcpPending > 0
      ? t(`待审批 ${bMcpPending} · 点击体验弹窗`, `Pending ${bMcpPending} · Review`)
      : t('待审批 0', 'Pending 0');

    all('#bmcp-tabs [data-mtab]').forEach(b => b.classList.toggle('active', b.dataset.mtab === bMcpTab));
    $('#bmcp-body').classList.toggle('full-panel', bMcpTab !== 'sessions');
    $('#bmcp-clear-idle').hidden = bMcpTab !== 'sessions';
    syncTitlebarChrome();

    const stream = $('#bmcp-stream');
    if (bMcpTab === 'keys') {
      stream.innerHTML =
        `<div class="bw-mcp-panel-head"><div><strong>${t('授权密钥', 'API Keys')}</strong><div style="font-size:11px;color:var(--bw-muted)">${t('每个本地 AI 客户端使用独立密钥与主机白名单', 'Each local AI client gets its own token and host scope')}</div></div><button class="bw-btn-ctrl" id="bmcp-new-key">${bIcon('plus', 'xs')}<span>${t('新建密钥', 'New key')}</span></button></div>` +
        `<div class="bw-mcp-list">${bMcpKeys.map((k, i) =>
          `<div class="bw-mcp-item"><div style="min-width:0"><div style="display:flex;align-items:center;gap:8px"><strong>${en ? k.nameEn : k.nameZh}</strong><code style="font-size:10.5px;color:var(--bw-sec)">${k.token}</code></div><div style="font-size:11px;color:var(--bw-muted);margin-top:2px">${en ? k.scopeEn : k.scopeZh} · <span class="mono">${k.hosts}</span></div></div>` +
          `<div style="display:flex;align-items:center;gap:8px"><button class="bw-fwd-ibtn" data-kcopy="${i}" title="${t('复制配置片段', 'Copy snippet')}">${bIcon('copy', 'xs')}</button><button class="bw-switch" data-ktog="${i}" aria-pressed="${k.on}"></button></div></div>`
        ).join('')}</div>`;
      all('[data-ktog]').forEach(b => b.onclick = () => { bMcpKeys[Number(b.dataset.ktog)].on = !bMcpKeys[Number(b.dataset.ktog)].on; renderBMcp(); });
      all('[data-kcopy]').forEach(b => b.onclick = () => copyText(`http://127.0.0.1:7801/mcp`, t('已复制 MCP 客户端配置地址', 'Copied MCP endpoint')));
      $('#bmcp-new-key').onclick = () => showBToast(t('桌面端可为新 AI 客户端签发独立密钥', 'Issue scoped client keys in the desktop app'));
      return;
    }

    if (bMcpTab === 'policies') {
      stream.innerHTML =
        `<div class="bw-mcp-panel-head"><div><strong>${t('访问策略', 'Access Policies')}</strong><div style="font-size:11px;color:var(--bw-muted)">${t('匹配规则后按策略处理，未命中时沿用密钥权限', 'Matching rules apply. Otherwise the key’s grants apply.')}</div></div></div>` +
        `<div class="bw-mcp-list">${bMcpPolicies.map((p, i) =>
          `<div class="bw-mcp-item"><div style="min-width:0"><div style="display:flex;align-items:center;gap:8px"><strong>${en ? p.nameEn : p.nameZh}</strong><button type="button" class="bw-fwd-pill ${p.action === 'allow' ? 'on' : 'off'}" data-pact="${i}" style="${p.action === 'ask' ? 'background:var(--bw-amber-sub);color:var(--bw-amber-txt)' : ''}">${p.action === 'allow' ? t('策略放行', 'Auto allow') : t('人工审批', 'Manual approval')}</button></div><div class="mono" style="font-size:10.5px;color:var(--bw-muted);margin-top:3px">${p.match}</div></div>` +
          `<button class="bw-switch" data-ptog="${i}" aria-pressed="${p.on}"></button></div>`
        ).join('')}</div>`;
      all('[data-ptog]').forEach(b => b.onclick = () => { bMcpPolicies[Number(b.dataset.ptog)].on = !bMcpPolicies[Number(b.dataset.ptog)].on; renderBMcp(); });
      all('[data-pact]').forEach(b => b.onclick = () => {
        const p = bMcpPolicies[Number(b.dataset.pact)];
        p.action = p.action === 'allow' ? 'ask' : 'allow';
        renderBMcp();
      });
      return;
    }

    if (bMcpTab === 'audit') {
      stream.innerHTML =
        `<div class="bw-mcp-panel-head"><div><strong>${t('审计记录', 'Audit Log')}</strong><div style="font-size:11px;color:var(--bw-muted)">${t('每次命令执行与审批决定完整落盘在本机', 'Every command and approval decision recorded locally')}</div></div><button class="bw-btn-ctrl" id="bmcp-audit-trig">${t('模拟审批拦截', 'Simulate approval')}</button></div>` +
        `<div><div class="bw-audit-row head"><span>${t('时间', 'Time')}</span><span>${t('客户端', 'Client')}</span><span>${t('主机', 'Host')}</span><span>${t('命令', 'Command')}</span><span>${t('结果', 'Result')}</span></div>` +
        bMcpAudit.map(a => {
          const isOk = a.status !== 'deny';
          const lbl = a.status === 'approved' ? t('人工放行', 'Approved') : a.status === 'deny' ? t('已拒绝', 'Denied') : t('策略放行', 'Allowed');
          return `<div class="bw-audit-row"><span class="mono" style="color:var(--bw-muted)">${a.time}</span><span>${en ? a.clientEn : a.clientZh}</span><span class="mono">${a.host}</span><span class="bw-audit-cmd" title="${esc(a.cmd)}">${esc(a.cmd)}</span><span class="bw-fwd-pill ${isOk ? 'on' : 'off'}" style="${isOk ? '' : 'background:var(--bw-red-sub);color:var(--bw-red-txt)'}">${lbl}</span></div>`;
        }).join('') + `</div>`;
      $('#bmcp-audit-trig').onclick = openApprovalModal;
      return;
    }

    // AI sessions and command output
    const totalOps = bMcpSessions.reduce((s, x) => s + x.ops, 0);
    const activeSess = bMcpSessions.filter(s => s.live);
    const recentSess = bMcpSessions.filter(s => !s.live);
    $('#bmcp-sessions-list').innerHTML =
      `<button class="bw-host-row" data-msess="all" aria-selected="${bMcpSession === 'all'}"><span class="bw-os-tile" style="background:var(--bw-blue-sub);color:var(--bw-blue-txt)">${bIcon('activity', 'sm')}</span><div class="bw-host-meta"><span class="bw-host-name">${t('全部实时动态', 'All Live Activity')}</span><span class="bw-host-sub">${t(`${bMcpSessions.length} 个会话 · ${totalOps} 次操作`, `${bMcpSessions.length} sessions · ${totalOps} ops`)}</span></div></button>` +
      (activeSess.length ? `<div class="bw-grp-btn"><span>${t('进行中', 'Active')}</span><span class="bw-grp-cnt">${activeSess.length}</span></div>` +
        activeSess.map(s => `<button class="bw-host-row" data-msess="${s.id}" aria-selected="${bMcpSession === s.id}"><span class="bw-os-tile" style="background:var(--bw-blue-sub);color:var(--bw-blue-txt)">${bIcon('square-terminal', 'sm')}</span><div class="bw-host-meta"><span class="bw-host-name">${s.id}</span><span class="bw-host-sub">${en ? s.clientEn : s.clientZh} · ${bMcpOn ? t('运行中', 'Live') : t('已暂停', 'Stopped')}</span></div></button>`).join('') : '') +
      (recentSess.length ? `<div class="bw-grp-btn"><span>${t('近期会话', 'Recent')}</span><span class="bw-grp-cnt">${recentSess.length}</span></div>` +
        recentSess.map(s => `<button class="bw-host-row" data-msess="${s.id}" aria-selected="${bMcpSession === s.id}"><span class="bw-os-tile" style="background:var(--bw-control);color:var(--bw-sec)">${bIcon('square-terminal', 'sm')}</span><div class="bw-host-meta"><span class="bw-host-name">${s.id}</span><span class="bw-host-sub">${en ? s.clientEn : s.clientZh} · ${s.time}</span></div></button>`).join('') : '');
    all('[data-msess]').forEach(b => b.onclick = () => { bMcpSession = b.dataset.msess; renderBMcp(); });

    const curS = bMcpSessions.find(s => s.id === bMcpSession);
    const logs = bMcpSession === 'all'
      ? Object.entries(bMcpSessionLogs).flatMap(([hid, arr]) => arr.map(x => ({ ...x, host: hid })))
      : (bMcpSessionLogs[bMcpSession] || []).map(x => ({ ...x, host: bMcpSession }));

    const headTitle = bMcpSession === 'all'
      ? `<strong>${t('全部实时动态', 'All Live Activity')}</strong> <span class="bw-mcp-live">● ${bMcpOn ? t('监听中', 'Live') : t('已停止', 'Stopped')}</span>`
      : `<strong>${curS.id}</strong> <span class="bw-kbd">SSH</span> <span class="bw-mcp-live">${curS.live && bMcpOn ? '● ' + t('运行中', 'Live') : t('已完成', 'Idle')}</span>`;
    const headSub = bMcpSession === 'all'
      ? t(`${bMcpSessions.length} 个会话 · 来自本地 127.0.0.1:7801`, `${bMcpSessions.length} sessions · via 127.0.0.1:7801`)
      : `${curS.addr} · ${t('由', 'by')} ${en ? curS.clientEn : curS.clientZh}`;

    stream.innerHTML =
      `<div class="bw-mcp-stream-head"><div style="min-width:0"><div class="bw-mcp-host-line">${headTitle}</div><div class="mono" style="font-size:10px;color:var(--bw-muted);margin-top:2px">${headSub}</div></div>` +
      `<div style="display:flex;gap:6px"><button class="bw-btn-ctrl" id="bmcp-go-audit">${bIcon('file-text', 'xs')}<span>${t('查看关联审计', 'View audit')}</span></button><button class="bw-btn-ctrl" id="bmcp-btn-trig">${t('模拟审批拦截', 'Simulate approval')}</button></div></div>` +
      `<div class="bw-tl-list">${logs.map((item, idx) => {
        const isLive = item.live && bMcpOn;
        const dotCls = isLive ? 'live' : (item.ok ? 'ok' : 'err');
        const dotIco = isLive ? `<span class="bw-spinning" style="display:grid">${bIcon('loader', 'xs')}</span>` : bIcon(item.ok ? 'check' : 'circle-alert', 'xs');
        const pillStyle = isLive ? 'background:var(--bw-blue-sub);color:var(--bw-blue-txt)' : (item.ok ? '' : 'background:var(--bw-red-sub);color:var(--bw-red-txt)');
        const codeTxt = en ? item.codeEn : item.codeZh;
        return `<div class="bw-tl-item"><div class="bw-tl-rail"><span class="bw-tl-dot ${dotCls}">${dotIco}</span><span class="bw-tl-line"></span></div>` +
          `<div class="bw-cmd-card${item.fresh ? ' is-new' : ''}${isLive ? ' is-live' : ''}">` +
          `<div class="bw-cmd-head"><span class="bw-cmd-title">${t('命令执行', 'Command')}${bMcpSession === 'all' ? ` <span class="bw-kbd">${item.host}</span>` : ''} <span class="mono" style="font-weight:400;color:var(--bw-muted)">${item.time}</span></span><span class="mono bw-cmd-meta">${item.ms ? `<span style="color:var(--bw-muted)">${item.ms}</span>` : ''}<span class="bw-fwd-pill ${item.ok ? 'on' : 'off'}" style="${pillStyle}">${codeTxt}</span></span></div>` +
          `<div class="bw-io-wrap"><div class="bw-io-head"><span class="bw-io-lbl">${t('输入', 'Input')}</span><button type="button" class="bw-io-copy" data-mcopy="${idx}" title="${t('复制命令', 'Copy command')}">${bIcon('copy', 'xs')}</button></div><div class="bw-io-box"><span style="color:var(--bw-blue-txt)">$</span> ${esc(item.cmd)}</div></div>` +
          `<div class="bw-io-wrap"><div class="bw-io-head"><span class="bw-io-lbl">${t('输出', 'Output')}</span><button type="button" class="bw-io-copy" data-mcopy-out="${idx}" title="${t('复制输出', 'Copy output')}">${bIcon('copy', 'xs')}</button></div><div class="bw-io-box" style="color:var(--bw-sec)">${esc(item.out)}</div></div>` +
          `</div></div>`;
      }).join('')}</div>`;

    Object.values(bMcpSessionLogs).flat().forEach(x => { x.fresh = false; });
    $('#bmcp-btn-trig').onclick = openApprovalModal;
    $('#bmcp-go-audit').onclick = () => { bMcpTab = 'audit'; renderBMcp(); };
    all('[data-mcopy]').forEach(b => b.onclick = () => copyText(logs[Number(b.dataset.mcopy)].cmd, t('已复制命令', 'Command copied')));
    all('[data-mcopy-out]').forEach(b => b.onclick = () => copyText(logs[Number(b.dataset.mcopyOut)].out, t('已复制输出', 'Output copied')));
  }

  // Live streaming MCP log tick every 3.2s
  const livePaths = ['/v1/releases', '/v1/metrics', '/v1/projects', '/health', '/v1/events'];
  setInterval(() => {
    if ($('#bview-mcp').hidden || !bMcpOn || bMcpTab !== 'sessions') return;
    if (bMcpSession !== 'atlas-api' && bMcpSession !== 'all') return;
    const liveLog = bMcpSessionLogs['atlas-api']?.find(x => x.live);
    if (!liveLog) return;
    const ts = new Date().toTimeString().slice(0, 8);
    const p = livePaths[Math.floor(Math.random() * livePaths.length)];
    const ms = 2 + Math.floor(Math.random() * 19);
    const lines = liveLog.out.split('\n');
    lines.push(`atlas-api | ${ts} GET ${p.padEnd(12)} 200 ${String(ms).padStart(2)} ms`);
    if (lines.length > 4) lines.shift();
    liveLog.out = lines.join('\n');
    renderBMcp();
  }, 3200);

  function resolveApproval(allow) {
    $('#bw-modal-mask').classList.remove('open');
    if (allow === null) return;
    const ts = new Date().toTimeString().slice(0, 8);
    bMcpPending = Math.max(0, bMcpPending - 1);
    if (allow) {
      bMcpCalls++;
      bMcpSessionLogs['atlas-api'].unshift({ time: ts, ms: '280ms', codeZh: '退出码 0', codeEn: 'exit 0', ok: true, live: false, fresh: true, cmd: 'cd /srv/app && docker compose restart worker', out: '[+] Restarting 1/1 Container atlas-worker  Started' });
      bMcpAudit.unshift({ time: ts, clientZh: '发布检查', clientEn: 'Release checks', host: 'atlas-api', cmd: 'cd /srv/app && docker compose restart worker', status: 'approved', ms: '280ms' });
      getTermSession('atlas-api').extra.push({ cmd: '# [MCP approved] docker compose restart worker', out: '[+] Restarting 1/1 Container atlas-worker  Started', err: false });
      showBToast(t('已放行并写入审计记录', 'Approved and logged to audit'));
    } else {
      bMcpBlocks++;
      bMcpSessionLogs['atlas-api'].unshift({ time: ts, ms: '0ms', codeZh: '已拒绝', codeEn: 'Denied', ok: false, live: false, fresh: true, cmd: 'cd /srv/app && docker compose restart worker', out: 'Request denied by operator. Service left running.' });
      bMcpAudit.unshift({ time: ts, clientZh: '发布检查', clientEn: 'Release checks', host: 'atlas-api', cmd: 'cd /srv/app && docker compose restart worker', status: 'deny', ms: '0ms' });
      showBToast(t('已拒绝本次命令执行', 'Command request denied'));
    }
    renderBMcp();
  }
  $('#bmcp-sw').onclick = () => { bMcpOn = !bMcpOn; renderBMcp(); showBToast(bMcpOn ? t('本机 MCP 服务已启动', 'Local MCP Server started') : t('本机 MCP 服务已停止', 'Local MCP Server stopped')); };
  $('#bmcp-copy-addr').onclick = () => copyText('127.0.0.1:7801', t('已复制监听地址 127.0.0.1:7801', 'Copied 127.0.0.1:7801'));
  all('#bmcp-tabs [data-mtab]').forEach(b => b.onclick = () => { bMcpTab = b.dataset.mtab; renderBMcp(); });
  $('#bmcp-open-ap').onclick = openApprovalModal;
  $('#bmcp-clear-idle').onclick = () => {
    const before = bMcpSessions.length;
    bMcpSessions = bMcpSessions.filter(s => s.live);
    if (bMcpSession !== 'all' && !bMcpSessions.some(s => s.id === bMcpSession)) bMcpSession = 'atlas-api';
    renderBMcp();
    showBToast(before > bMcpSessions.length ? t('已清除空闲 AI 会话', 'Cleared idle AI sessions') : t('没有可清除的空闲会话', 'No idle sessions to clear'));
  };
  $('#bap-allow').onclick = () => resolveApproval(true);
  $('#bap-deny').onclick = () => resolveApproval(false);
  $('#bap-x').onclick = () => resolveApproval(null);

  // Settings and terminal color schemes
  function renderSettingsView() {
    const q = bSetQuery.trim().toLowerCase();
    all('#bw-set-list .bw-set-item').forEach(btn => {
      const match = !q || btn.textContent.toLowerCase().includes(q);
      btn.hidden = !match;
      btn.classList.toggle('active', btn.dataset.settab === bSetTab);
    });
    const main = $('#bset-main');
    if (!main) return;

    if (bSetTab === 'extensions') {
      const rows = networks.map(([id, , , zh, english]) => [id, t(zh, english)]);
      rows.push(['JumpServer', t('在右侧窗格预览托管的 RDP 会话', 'Preview a managed RDP session in the right pane')]);
      main.innerHTML = `<strong>${t('拓展功能', 'Extensions')}</strong>
        <span>${t('新安装时默认关闭。此演示已开启 Tailscale 和 JumpServer。', 'Off on a fresh install. This demo starts with Tailscale and JumpServer enabled.')}</span>
        <div class="bw-set-group">${rows.map(([id, note]) => `
          <div class="bw-set-row"><div><strong>${id}</strong><small>${note}</small></div>
            <button class="bw-switch" aria-label="${id}" data-extension="${id}" aria-pressed="${enabled.has(id)}"></button>
          </div>`).join('')}</div>`;
      all('[data-extension]').forEach(button => button.onclick = () => {
        const id = button.dataset.extension;
        if (enabled.has(id)) enabled.delete(id);
        else enabled.add(id);
        button.setAttribute('aria-pressed', String(enabled.has(id)));
        if (id === 'JumpServer') {
          const select = $('#bp2-protocol');
          if (!enabled.has(id) && select.value === id) {
            select.value = 'SSH';
            bSplitOpen = false;
            bMaxPane = 0;
            focusPane(1);
            syncPaneLayout();
          }
          const managed = select.querySelector('option[value="JumpServer"]');
          managed.hidden = managed.disabled = !enabled.has(id);
          renderSecondPane();
        }
        showBToast(enabled.has(id)
          ? t(`已启用 ${id}`, `${id} enabled`)
          : t(`已关闭 ${id}，保留配置`, `${id} disabled. Settings kept.`));
      });
      return;
    }

    if (bSetTab === 'terminal') {
      const s = bSchemes[activeSchemeIdx()];
      const bg = bTermBgMode === 'card' ? 'var(--bw-card)' : s.bg;
      const fg = bTermBgMode === 'card' ? 'var(--bw-ink)' : s.fg;
      const curName = bTermCursor === 'block' ? t('块状光标', 'Block cursor') : bTermCursor === 'bar' ? t('竖线光标', 'Bar cursor') : t('下划线光标', 'Underline cursor');
      const curHtml = bTermCursor === 'block'
        ? `<span style="display:inline-block;width:7px;height:13px;background:${s.cur};vertical-align:-2px;margin-left:2px"></span>`
        : bTermCursor === 'bar'
          ? `<span style="display:inline-block;width:2px;height:13px;background:${s.cur};vertical-align:-2px;margin-left:2px"></span>`
          : `<span style="display:inline-block;width:7px;height:2px;background:${s.cur};vertical-align:-2px;margin-left:2px"></span>`;
      const optList = bSchemes.map((sc, i) => `<option value="${i}">${sc.name}</option>`).join('');

      main.innerHTML =
        `<div><div style="font-size:15px;font-weight:620">${t('终端', 'Terminal')}</div><div style="font-size:11.5px;color:var(--bw-sec);margin-top:2px">${t('配色、背景、字体与光标 · 修改立即同步到「混合分屏」', 'Palette, background, font and cursor · Applies live to Split Terminal')}</div></div>` +
        `<div class="bw-set-group"><div class="bw-prev-head"><span>${t('预览', 'Preview')}</span><span class="mono">${s.name} · ${bTermFont} ${(bTermSize + 2).toFixed(1)} / 20 · ${curName}</span></div>` +
        `<div id="bset-preview" style="border-radius:7px;padding:12px 14px;font-family:var(--bw-term-font,var(--mono));font-size:${bTermSize + 0.5}px;line-height:1.65;white-space:pre-wrap;border:1px solid var(--bw-border);background:${bg};color:${fg}">` +
        `<span style="color:${s.p2}">deploy@prod-web-01</span>:<span style="color:${s.p4}">/srv/app</span>$ git status -sb\n<span style="color:${s.p2}">## main...origin/main</span>\n <span style="color:${s.p3}">M</span> config/nginx.conf\n<span style="color:${s.p1}">??</span> scripts/backup.sh\n<span style="color:${s.p2}">deploy@prod-web-01</span>:<span style="color:${s.p4}">/srv/app</span>$${curHtml}</div></div>` +
        `<div class="bw-set-group"><div class="bw-set-row" style="border-top:0;padding-top:0"><strong>${t('配色方案', 'Color Schemes')}</strong>` +
        `<div class="bw-seg"><button type="button" data-smode="follow" aria-pressed="${bSchemeMode === 'follow'}">${t('跟随应用明暗', 'Follow theme')}</button><button type="button" data-smode="fixed" aria-pressed="${bSchemeMode === 'fixed'}">${t('固定一种', 'Fixed')}</button></div></div>` +
        `<div class="bw-scheme-grid">${bSchemes.map((sc, i) => {
          const bar = [sc.p0, sc.p1, sc.p2, sc.p3, sc.p4, sc.p5, sc.p6, sc.fg].map(c => `<i style="background:${c}"></i>`).join('');
          const isCur = i === activeSchemeIdx();
          return `<button class="bw-scheme-card" data-bscheme="${i}" aria-pressed="${isCur}">` +
            `<div class="bw-scheme-term" style="background:${sc.bg};color:${sc.fg}"><div style="color:${sc.p2}">deploy@web:~$ ls</div><div>src  bin  a.js</div><div><span style="color:${sc.p3}">WARN</span> <span style="color:${sc.p1}">ERR</span> <span style="color:${sc.p2}">ok</span></div><div class="bw-ansi-bar">${bar}</div></div>` +
            `<div style="display:flex;justify-content:space-between;align-items:center;font-size:11px;padding:0 2px"><strong style="font-weight:580;color:var(--bw-ink)">${sc.name}</strong><span style="font-size:10px;color:var(--bw-blue-txt);display:inline-flex;align-items:center;gap:3px">${bIcon(sc.dark ? 'moon' : 'sun', 'xs')}${en ? sc.modeEn : sc.modeZh}</span></div></button>`;
        }).join('')}</div>` +
        (bSchemeMode === 'follow'
          ? `<div class="bw-set-row"><span>${t('浅色外观时', 'In Light Mode')}</span><select class="bw-select" id="bset-light-sel">${optList}</select></div>` +
            `<div class="bw-set-row"><span>${t('深色外观时', 'In Dark Mode')}</span><select class="bw-select" id="bset-dark-sel">${optList}</select></div>`
          : '') +
        `</div>` +
        `<div class="bw-set-group">` +
        `<div class="bw-set-row"><div><strong>${t('终端背景', 'Background')}</strong><small>${t('使用配色自带底色或与窗口卡片融为一体', 'Use palette background or match window card')}</small></div><div class="bw-seg"><button type="button" data-tbg="scheme" aria-pressed="${bTermBgMode === 'scheme'}">${t('配色自带', 'Palette')}</button><button type="button" data-tbg="card" aria-pressed="${bTermBgMode === 'card'}">${t('与卡片一致', 'Match card')}</button></div></div>` +
        `<div class="bw-set-row"><div><strong>${t('字体与字号', 'Font & Size')}</strong></div><div style="display:flex;align-items:center;gap:8px"><select class="bw-select" id="bset-font-sel"><option value="JetBrains Mono">JetBrains Mono</option><option value="SF Mono">SF Mono</option><option value="Fira Code">Fira Code</option></select><div class="bw-stepper"><button type="button" id="bset-sz-dec">−</button><span class="mono" style="min-width:34px;text-align:center">${(bTermSize + 2).toFixed(1)}</span><button type="button" id="bset-sz-inc">+</button></div></div></div>` +
        `<div class="bw-set-row"><div><strong>${t('光标样式', 'Cursor Style')}</strong></div><div class="bw-seg"><button type="button" data-tcur="block" aria-pressed="${bTermCursor === 'block'}">${t('块状', 'Block')}</button><button type="button" data-tcur="bar" aria-pressed="${bTermCursor === 'bar'}">${t('竖线', 'Bar')}</button><button type="button" data-tcur="underline" aria-pressed="${bTermCursor === 'underline'}">${t('下划线', 'Underline')}</button></div></div>` +
        `</div>`;

      all('[data-bscheme]').forEach(b => b.onclick = () => {
        const idx = Number(b.dataset.bscheme);
        if (bSchemeMode === 'fixed') bFixedScheme = idx;
        else if (theme === 'dark') bDarkScheme = idx;
        else bLightScheme = idx;
        applyBScheme();
      });
      all('[data-smode]').forEach(b => b.onclick = () => { bSchemeMode = b.dataset.smode; applyBScheme(); });
      all('[data-tbg]').forEach(b => b.onclick = () => { bTermBgMode = b.dataset.tbg; applyBScheme(); });
      all('[data-tcur]').forEach(b => b.onclick = () => { bTermCursor = b.dataset.tcur; applyBScheme(); });
      if ($('#bset-light-sel')) { $('#bset-light-sel').value = String(bLightScheme); $('#bset-light-sel').onchange = e => { bLightScheme = Number(e.target.value); applyBScheme(); }; }
      if ($('#bset-dark-sel')) { $('#bset-dark-sel').value = String(bDarkScheme); $('#bset-dark-sel').onchange = e => { bDarkScheme = Number(e.target.value); applyBScheme(); }; }
      $('#bset-font-sel').value = bTermFont;
      $('#bset-font-sel').onchange = e => { bTermFont = e.target.value; applyBScheme(); };
      $('#bset-sz-dec').onclick = () => { bTermSize = Math.max(9.5, +(bTermSize - 0.5).toFixed(1)); applyBScheme(); };
      $('#bset-sz-inc').onclick = () => { bTermSize = Math.min(13.5, +(bTermSize + 0.5).toFixed(1)); applyBScheme(); };
      return;
    }

    if (bSetTab === 'appearance') {
      main.innerHTML =
        `<div><div style="font-size:15px;font-weight:620">${t('外观', 'Appearance')}</div><div style="font-size:11.5px;color:var(--bw-sec);margin-top:2px">${t('切换窗口主题会同步更新整页预览效果', 'Switching theme updates the full preview live')}</div></div>` +
        `<div class="bw-set-group"><div class="bw-set-row"><div><strong>${t('主题模式', 'Theme Mode')}</strong><small>${t('浅色与深色分别使用独立优化的配色层级', 'Tuned light and dark color hierarchies')}</small></div><div class="bw-seg"><button type="button" data-apptheme="light" aria-pressed="${theme === 'light'}">${t('浅色', 'Light')}</button><button type="button" data-apptheme="dark" aria-pressed="${theme === 'dark'}">${t('深色', 'Dark')}</button></div></div>` +
        `<div class="bw-set-row"><div><strong>${t('界面语言', 'Language')}</strong></div><div class="bw-seg"><button type="button" data-applang="zh" aria-pressed="${!en}">简体中文</button><button type="button" data-applang="en" aria-pressed="${en}">English</button></div></div></div>`;
      all('[data-apptheme]').forEach(b => b.onclick = () => chooseTheme(b.dataset.apptheme));
      all('[data-applang]').forEach(b => b.onclick = () => { en = b.dataset.applang === 'en'; renderAll(false); });
      return;
    }

    if (bSetTab === 'general') {
      const label = t('启动时恢复会话', 'Restore sessions on launch');
      main.innerHTML = `<strong>${t('通用', 'General')}</strong>
        <div class="bw-set-group"><div class="bw-set-row"><div><strong>${label}</strong>
          <small>${t('恢复上次的布局，手动连接后继续工作。', 'Restore the layout and reconnect manually.')}</small></div>
          <button class="bw-switch" id="bset-restore" aria-label="${label}" aria-pressed="${bRestoreTabs}"></button>
        </div></div>`;
      $('#bset-restore').onclick = () => { bRestoreTabs = !bRestoreTabs; renderSettingsView(); };
      return;
    }

    if (bSetTab === 'transfers') {
      main.innerHTML =
        `<div><div style="font-size:15px;font-weight:620">${t('文件传输', 'Transfers')}</div><div style="font-size:11.5px;color:var(--bw-sec);margin-top:2px">${t('SFTP / FTP / FTPS 并发队列策略', 'SFTP / FTP / FTPS queue policy')}</div></div>` +
        `<div class="bw-set-group"><div class="bw-set-row"><div><strong>${t('最大并发任务数', 'Max concurrent transfers')}</strong><small>${t('限制同时运行的传输任务数', 'Limit simultaneous transfers')}</small></div><div class="bw-stepper"><button type="button" id="bset-c-dec">−</button><span class="mono">${bSetMaxConc}</span><button type="button" id="bset-c-inc">+</button></div></div>` +
        `<div class="bw-set-row"><div><strong>${t('同名文件冲突', 'On file conflict')}</strong></div><span style="color:var(--bw-sec)">${t('每次询问', 'Ask every time')}</span></div></div>`;
      $('#bset-c-dec').onclick = () => { bSetMaxConc = Math.max(1, bSetMaxConc - 1); renderSettingsView(); };
      $('#bset-c-inc').onclick = () => { bSetMaxConc = Math.min(8, bSetMaxConc + 1); renderSettingsView(); };
      return;
    }

    if (bSetTab === 'vault') {
      main.innerHTML =
        `<div><div style="font-size:15px;font-weight:620">${t('密钥与凭据', 'Vault & Keys')}</div><div style="font-size:11.5px;color:var(--bw-sec);margin-top:2px">${t('本地加密 Vault · 零云端同步、零遥测', 'Local encrypted Vault · Zero cloud sync, zero telemetry')}</div></div>` +
        `<div class="bw-set-group"><div class="bw-set-row"><div><strong>${t('应用启动密码锁', 'Startup master password')}</strong><small>${t('打开 Burrow 时输入主密码解锁本地密钥库', 'Unlock local vault with master password on launch')}</small></div><button class="bw-switch" id="bset-vlock" aria-pressed="${bSetVaultLock}"></button></div>` +
        `<div class="bw-set-row"><div><strong>${t('加密算法', 'Cipher')}</strong></div><span class="mono" style="color:var(--bw-sec)">XChaCha20-Poly1305</span></div>` +
        `<div class="bw-set-row"><div><strong>${t('托管私钥', 'Managed keys')}</strong></div><span class="mono" style="color:var(--bw-sec)">3 keys (ed25519)</span></div></div>`;
      $('#bset-vlock').onclick = () => { bSetVaultLock = !bSetVaultLock; renderSettingsView(); };
      return;
    }

    main.innerHTML =
      `<div><div style="font-size:15px;font-weight:620">${t('关于 Burrow', 'About Burrow')}</div><div style="font-size:11.5px;color:var(--bw-sec);margin-top:2px">${t('原生远程工作区', 'Native remote workspace')}</div></div>` +
      `<div class="bw-set-group"><div class="bw-set-row"><span>${t('当前版本', 'Version')}</span><span class="mono">v${release}</span></div>` +
      `<div class="bw-set-row"><span>${t('开源协议', 'License')}</span><span class="mono">MIT</span></div>` +
      `<div class="bw-set-row"><span>GitHub</span><a href="${repo}" style="color:var(--bw-blue-txt)">zeroy1024/Burrow ↗</a></div></div>`;
  }
  all('#bw-set-list .bw-set-item').forEach(btn => btn.onclick = () => { bSetTab = btn.dataset.settab; renderSettingsView(); renderSimLaunchCard(); });
  $('#bw-set-search').oninput = e => { bSetQuery = e.target.value; renderSettingsView(); };

  // Match the desktop shortcuts while the demo has focus.
  window.addEventListener('keydown', e => {
    const inWin = simFsOpen || winEl.contains(document.activeElement);
    if (!inWin) return;
    const paneShortcut = e.metaKey || e.altKey;
    if (paneShortcut && e.key === '1' && bView === 'ssh') { e.preventDefault(); focusPane(1, true); }
    else if (paneShortcut && e.key === '2' && bView === 'ssh') { e.preventDefault(); if (!bSplitOpen) { bSplitOpen = true; bMaxPane = 0; syncPaneLayout(); } focusPane(2, true); }
    else if ((e.metaKey || (e.ctrlKey && e.shiftKey)) && e.key.toLowerCase() === 'f') {
      const target = bView === 'ssh' ? $('#bw-host-search') : bView === 'files' ? $('#bw-file-search') : bView === 'gateway' ? $('#bw-gw-search') : bView === 'themes' ? $('#bw-set-search') : null;
      if (target) { e.preventDefault(); target.focus(); target.select(); }
    }
  });

  /* ======================================================
     6. GLOBAL RENDER, THEME/LANG, DROPDOWN & LIGHTBOX
     ====================================================== */
  function renderAll(retype = false) {
    finishTypewriter();
    root.dataset.theme = theme;
    root.lang = en ? 'en' : 'zh-Hans';
    document.title = en ? 'Burrow — SSH, RDP and VNC workspace' : 'Burrow — SSH、RDP 与 VNC 远程工作区';
    $('meta[name="description"]').content = t(
      'Burrow 是 macOS、Windows 和 Linux 上的原生远程工作区。并排使用 SSH、RDP 和 VNC，通过 JumpServer 访问资产，传输文件并管理本机 MCP 权限。',
      'A native workspace for macOS, Windows and Linux. Combine SSH, RDP and VNC, reach JumpServer assets, transfer files and manage local MCP access.'
    );
    i18nNodes.forEach(([el, zh, english]) => { el.innerHTML = en ? english : zh; });
    translatedAttrs.forEach(([el, attr, zh, english]) => el.setAttribute(attr, t(zh, english)));
    const docFile = name => repo + '/blob/main/' + name + (en ? '.md' : '.zh.md');
    const docs = {
      readme: docFile('README') + (en ? '#guides' : '#使用文档'),
      remote: docFile('docs/remote-sessions'),
      extensions: docFile('docs/extensions'),
      mcp: docFile('docs/mcp'),
      storage: docFile('docs/storage'),
      architecture: docFile('README') + (en ? '#architecture' : '#项目架构'),
      platform: docFile('docs/platform-support')
    };
    all('[data-doc]').forEach(a => { if (docs[a.dataset.doc]) a.href = docs[a.dataset.doc]; });
    renderDownloads();
    $('#lang-btn').textContent = en ? '中文' : 'EN';
    $('#theme-btn').textContent = theme === 'dark' ? (en ? 'Light' : '浅色') : (en ? 'Dark' : '深色');
    $('#bs-cores').textContent = en ? '8 cores' : '8 核';
    $('#bs-peak').textContent = t('峰值 ', 'Peak ') + Math.max(...bWave) + '%';
    renderWorkflow();
    preloadShots();
    if (dlg.open) setShot(dlgImg, dlg.dataset.shot);
    renderPillars();
    renderSecondPane();
    syncPaneLayout();
    selectBHost(bHostId);
    renderBFwds();
    renderBFiles();
    renderBQueue();
    renderBGateways();
    renderBMcp();
    renderSettingsView();
    renderApTimer();
    syncResponsivePanels();
    if (simFsOpen) layoutFsStage();
    requestAnimationFrame(() => { moveRailPill(); syncAllGlides(); window.BurrowMatrix?.rebuild(); });
    if (retype) startTypewriter();
  }

  $('#lang-btn').onclick = () => { en = !en; renderAll(true); };
  function chooseTheme(next) {
    followSystem = false;
    theme = next;
    renderAll(false);
  }
  $('#theme-btn').onclick = () => chooseTheme(theme === 'dark' ? 'light' : 'dark');
  systemDark.addEventListener('change', e => {
    if (!followSystem) return;
    theme = e.matches ? 'dark' : 'light';
    renderAll(false);
  });

  const more = $('#more-dl'), pop = $('#dl-pop');
  more.onclick = e => { e.stopPropagation(); const open = pop.hidden; pop.hidden = !open; more.setAttribute('aria-expanded', String(open)); };
  document.addEventListener('click', () => {
    pop.hidden = true; more.setAttribute('aria-expanded', 'false');
    if ($('#bgw-exit-pop')) { $('#bgw-exit-pop').hidden = true; $('#bgw-exit-btn')?.setAttribute('aria-expanded', 'false'); }
  });

  const dlg = $('#lightbox'), dlgImg = $('#dlg-img'), dlgTitle = $('#dlg-title');
  function openBox(key, title) {
    dlg.dataset.shot = key;
    setShot(dlgImg, key);
    dlgTitle.textContent = title;
    dlg.showModal();
  }
  $('#wf-viewport').onclick = () => {
    const item = wfData[wfIdx];
    openBox(item.key, t(item.zh, item.en));
  };
  all('[data-zoom]').forEach(btn => btn.onclick = () => openBox(btn.dataset.zoom, btn.querySelector('img').alt));
  $('#dlg-close').onclick = () => dlg.close();
  dlg.onclick = e => { if (e.target === dlg) dlg.close(); };

  renderAll(true);
  syncHeroWithScroll(window.scrollY);
})();
