(() => {
  const $ = s => document.querySelector(s);
  const all = s => [...document.querySelectorAll(s)];
  const root = document.documentElement;
  const reducedMotion = matchMedia('(prefers-reduced-motion: reduce)');
  const i18nNodes = all('[data-en]').map(el => [el, el.innerHTML, el.dataset.en]);

  const repo = 'https://github.com/zeroy1024/Burrow';
  const release = $('.hero-meta .version').textContent.trim().replace(/^v/, '');
  const releasedAssets = null;
  const systems = [
    { platform: 'macOS', variant: 'Apple Silicon', file: `burrow-${release}-arm64.dmg` },
    { platform: 'macOS', variant: 'Intel', file: `burrow-${release}-amd64.dmg` },
    { platform: 'macOS', variant: 'Universal', file: `burrow-${release}-universal.dmg` },
    { platform: 'Windows', variant: 'x64', file: `burrow-setup-${release}-amd64.exe` },
    { platform: 'Windows', variant: 'ARM64', file: `burrow-setup-${release}-arm64.exe` },
    { platform: 'Linux', variant: 'Debian / Ubuntu · x64', file: `burrow_${release}_amd64.deb` },
    { platform: 'Linux', variant: 'Fedora / RHEL · x64', file: `burrow-${release}-1.x86_64.rpm` },
    { platform: 'Linux', variant: 'Debian / Ubuntu · ARM64', file: `burrow_${release}_arm64.deb` },
    { platform: 'Linux', variant: 'Fedora / RHEL · ARM64', file: `burrow-${release}-1.aarch64.rpm` }
  ].filter(pkg => !releasedAssets || releasedAssets.includes(pkg.file));
  const platforms = [...new Set(systems.map(pkg => pkg.platform))];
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
    const find = suffix => systems.find(pkg => pkg.file.endsWith(suffix));
    const arm = /arm64|aarch64/i.test(ua);
    if (/Windows/.test(ua)) return find(arm ? 'arm64.exe' : 'amd64.exe');
    if (/Macintosh/.test(ua) && navigator.maxTouchPoints < 2) {
      // Browsers can report an Intel Mac on Apple Silicon.
      return find('universal.dmg') || find('arm64.dmg');
    }
    if (/Linux/.test(ua) && !/Android/.test(ua)) {
      if (/Fedora|RHEL|CentOS/i.test(ua)) return find(arm ? 'aarch64.rpm' : 'x86_64.rpm');
      return find(arm ? 'arm64.deb' : 'amd64.deb');
    }
  }

  function renderDownloads() {
    const preferred = pickDefaultSystem(navigator.userAgent);
    const url = pkg => repo + '/releases/download/v' + release + '/' + pkg.file;
    const format = pkg => pkg.file.slice(pkg.file.lastIndexOf('.'));
    const recommended = t('推荐', 'Recommended');
    const platformName = os => os === 'macOS' ? 'macOS 13+' : os;
    $('#hero-platforms').textContent = platforms.map(platformName).join(' · ');
    $('#final-version').textContent = 'v' + release;
    $('.final-btn-wrap').hidden = !preferred;
    for (const button of [$('#primary-dl'), $('#final-primary-dl')]) {
      if (!preferred) {
        button.textContent = t('选择安装包', 'Choose platform');
        button.href = '#download';
        continue;
      }
      const { platform, variant } = preferred;
      button.textContent = t(`下载 ${platform} 版`, `Download for ${platform}`);
      button.title = platform + ' ' + variant + ' (' + format(preferred) + ')';
      button.href = url(preferred);
    }
    const link = (pkg, menu) => {
      const { platform, variant } = pkg;
      const isDefault = pkg === preferred;
      const title = [platform, variant, format(pkg), isDefault ? recommended : ''].join(' ').trim();
      const badge = isDefault && !menu ? `<small>${recommended}</small>` : '';
      return `<a href="${url(pkg)}" aria-label="${title}" class="${isDefault ? 'recommended' : ''}">
        <span>${menu ? '<strong>' + platform + '</strong> ' : ''}${variant}${badge}</span>
        <span class="mono">${format(pkg)}</span>
      </a>`;
    };
    const groups = platforms.map(os => ({ os, packages: systems.filter(pkg => pkg.platform === os) }));
    $('#dl-pop').innerHTML = groups.map(({ packages }) =>
      `<div>${packages.map(pkg => link(pkg, true)).join('')}</div>`).join('');
    $('#final-pkgs').innerHTML = groups.map(({ os, packages }) =>
      `<div><h3>${platformName(os)}</h3>${packages.map(pkg => link(pkg, false)).join('')}</div>`).join('');
    const bsetVer = $('#bset-ver');
    if (bsetVer) bsetVer.textContent = 'Burrow v' + release;
  }

  const LUCIDE = {"mcp": "<path d=\"M7.5 4.5 4.5 7.5a3.5 3.5 0 0 0 5 5l6-6a3.5 3.5 0 0 1 5 5l-3 3\"/><path d=\"m16.5 19.5 3-3a3.5 3.5 0 0 0-5-5l-6 6a3.5 3.5 0 0 1-5-5l3-3\"/>", "panel-left": "<rect width=\"18\" height=\"18\" x=\"3\" y=\"3\" rx=\"2\" /> <path d=\"M9 3v18\" />", "square-terminal": "<path d=\"m7 11 2-2-2-2\" /> <path d=\"M11 13h4\" /> <rect width=\"18\" height=\"18\" x=\"3\" y=\"3\" rx=\"2\" ry=\"2\" />", "folder-sync": "<path d=\"M9 20H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h3.9a2 2 0 0 1 1.69.9l.81 1.2a2 2 0 0 0 1.67.9H20a2 2 0 0 1 2 2v.5\" /> <path d=\"M12 10v4h4\" /> <path d=\"m12 14 1.535-1.605a5 5 0 0 1 8 1.5\" /> <path d=\"M22 22v-4h-4\" /> <path d=\"m22 18-1.535 1.605a5 5 0 0 1-8-1.5\" />", "route": "<circle cx=\"6\" cy=\"19\" r=\"3\" /> <path d=\"M9 19h8.5a3.5 3.5 0 0 0 0-7h-11a3.5 3.5 0 0 1 0-7H15\" /> <circle cx=\"18\" cy=\"5\" r=\"3\" />", "settings": "<path d=\"M9.671 4.136a2.34 2.34 0 0 1 4.659 0 2.34 2.34 0 0 0 3.319 1.915 2.34 2.34 0 0 1 2.33 4.033 2.34 2.34 0 0 0 0 3.831 2.34 2.34 0 0 1-2.33 4.033 2.34 2.34 0 0 0-3.319 1.915 2.34 2.34 0 0 1-4.659 0 2.34 2.34 0 0 0-3.32-1.915 2.34 2.34 0 0 1-2.33-4.033 2.34 2.34 0 0 0 0-3.831A2.34 2.34 0 0 1 6.35 6.051a2.34 2.34 0 0 0 3.319-1.915\" /> <circle cx=\"12\" cy=\"12\" r=\"3\" />", "layout-grid": "<rect width=\"7\" height=\"7\" x=\"3\" y=\"3\" rx=\"1\" /> <rect width=\"7\" height=\"7\" x=\"14\" y=\"3\" rx=\"1\" /> <rect width=\"7\" height=\"7\" x=\"14\" y=\"14\" rx=\"1\" /> <rect width=\"7\" height=\"7\" x=\"3\" y=\"14\" rx=\"1\" />", "bot": "<path d=\"M12 8V4H8\" /> <rect width=\"16\" height=\"12\" x=\"4\" y=\"8\" rx=\"2\" /> <path d=\"M2 14h2\" /> <path d=\"M20 14h2\" /> <path d=\"M15 13v2\" /> <path d=\"M9 13v2\" />", "activity": "<path d=\"M22 12h-2.48a2 2 0 0 0-1.93 1.46l-2.35 8.36a.25.25 0 0 1-.48 0L9.24 2.18a.25.25 0 0 0-.48 0l-2.35 8.36A2 2 0 0 1 4.49 12H2\" />", "search": "<path d=\"m21 21-4.34-4.34\" /> <circle cx=\"11\" cy=\"11\" r=\"8\" />", "plus": "<path d=\"M5 12h14\" /> <path d=\"M12 5v14\" />", "columns-2": "<rect width=\"18\" height=\"18\" x=\"3\" y=\"3\" rx=\"2\" /> <path d=\"M12 3v18\" />", "maximize-2": "<path d=\"M15 3h6v6\" /> <path d=\"m21 3-7 7\" /> <path d=\"m3 21 7-7\" /> <path d=\"M9 21H3v-6\" />", "x": "<path d=\"M18 6 6 18\" /> <path d=\"m6 6 12 12\" />", "zap": "<path d=\"M15.914 4a1.5 1.5 0 00-2.474-1.561l-9 9A1.5 1.5 0 005.5 14h4.002a.5.5 0 01.471.666L8.086 20a1.5 1.5 0 002.475 1.56l9-9A1.5 1.5 0 0018.5 10h-3.997a.5.5 0 01-.472-.667z\" />", "cpu": "<path d=\"M12 20v2\" /> <path d=\"M12 2v2\" /> <path d=\"M17 20v2\" /> <path d=\"M17 2v2\" /> <path d=\"M2 12h2\" /> <path d=\"M2 17h2\" /> <path d=\"M2 7h2\" /> <path d=\"M20 12h2\" /> <path d=\"M20 17h2\" /> <path d=\"M20 7h2\" /> <path d=\"M7 20v2\" /> <path d=\"M7 2v2\" /> <rect x=\"4\" y=\"4\" width=\"16\" height=\"16\" rx=\"2\" /> <rect x=\"8\" y=\"8\" width=\"8\" height=\"8\" rx=\"1\" />", "memory-stick": "<path d=\"M12 12v-2\" /> <path d=\"M12 18v-2\" /> <path d=\"M16 12v-2\" /> <path d=\"M16 18v-2\" /> <path d=\"M2 11h1.5\" /> <path d=\"M20 18v-2\" /> <path d=\"M20.5 11H22\" /> <path d=\"M4 18v-2\" /> <path d=\"M8 12v-2\" /> <path d=\"M8 18v-2\" /> <rect x=\"2\" y=\"6\" width=\"20\" height=\"10\" rx=\"2\" />", "folder": "<path d=\"M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z\" />", "file-text": "<path d=\"M6 22a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h8a2.4 2.4 0 0 1 1.704.706l3.588 3.588A2.4 2.4 0 0 1 20 8v12a2 2 0 0 1-2 2z\" /> <path d=\"M14 2v5a1 1 0 0 0 1 1h5\" /> <path d=\"M10 9H8\" /> <path d=\"M16 13H8\" /> <path d=\"M16 17H8\" />", "code-xml": "<path d=\"m18 16 4-4-4-4\" /> <path d=\"m6 8-4 4 4 4\" /> <path d=\"m14.5 4-5 16\" />", "archive": "<rect width=\"20\" height=\"5\" x=\"2\" y=\"3\" rx=\"1\" /> <path d=\"M4 8v11a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8\" /> <path d=\"M10 12h4\" />", "upload": "<path d=\"M12 3v12\" /> <path d=\"m17 8-5-5-5 5\" /> <path d=\"M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4\" />", "download": "<path d=\"M12 15V3\" /> <path d=\"m7 10 5 5 5-5\" /> <path d=\"M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4\" />", "pause": "<rect x=\"14\" y=\"3\" width=\"5\" height=\"18\" rx=\"1\" /> <rect x=\"5\" y=\"3\" width=\"5\" height=\"18\" rx=\"1\" />", "play": "<path d=\"M5 5a2 2 0 0 1 3.008-1.728l11.997 6.998a2 2 0 0 1 .003 3.458l-12 7A2 2 0 0 1 5 19z\" />", "copy": "<rect width=\"14\" height=\"14\" x=\"8\" y=\"8\" rx=\"2\" ry=\"2\" /> <path d=\"M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2\" />", "check": "<path d=\"M20 6 9 17l-5-5\" />", "loader": "<path d=\"M12 2v4\" /> <path d=\"m16.2 7.8 2.9-2.9\" /> <path d=\"M18 12h4\" /> <path d=\"m16.2 16.2 2.9 2.9\" /> <path d=\"M12 18v4\" /> <path d=\"m4.9 19.1 2.9-2.9\" /> <path d=\"M2 12h4\" /> <path d=\"m4.9 4.9 2.9 2.9\" />", "sun": "<circle cx=\"12\" cy=\"12\" r=\"4\" /> <path d=\"M12 2v2\" /> <path d=\"M12 20v2\" /> <path d=\"m4.93 4.93 1.41 1.41\" /> <path d=\"m17.66 17.66 1.41 1.41\" /> <path d=\"M2 12h2\" /> <path d=\"M20 12h2\" /> <path d=\"m6.34 17.66-1.41 1.41\" /> <path d=\"m19.07 4.93-1.41 1.41\" />", "moon": "<path d=\"M12 3a6 6 0 0 0 9 9 9 9 0 1 1-9-9Z\" />", "pencil": "<path d=\"M21.174 6.812a1 1 0 0 0-3.986-3.987L3.842 16.174a2 2 0 0 0-.5.83l-1.321 4.352a.5.5 0 0 0 .623.622l4.353-1.32a2 2 0 0 0 .83-.497z\" /> <path d=\"m15 5 4 4\" />", "shield": "<path d=\"M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z\" />", "key-round": "<path d=\"M2.586 17.414A2 2 0 0 0 2 18.828V21a1 1 0 0 0 1 1h3a1 1 0 0 0 1-1v-1a1 1 0 0 1 1-1h1a1 1 0 0 0 1-1v-1a1 1 0 0 1 1-1h.172a2 2 0 0 0 1.414-.586l.814-.814a6.5 6.5 0 1 0-4-4z\" /> <circle cx=\"16.5\" cy=\"7.5\" r=\".5\" fill=\"currentColor\" />", "lock": "<rect width=\"18\" height=\"11\" x=\"3\" y=\"11\" rx=\"2\" ry=\"2\" /> <path d=\"M7 11V7a5 5 0 0 1 10 0v4\" />", "globe": "<circle cx=\"12\" cy=\"12\" r=\"10\" /> <path d=\"M12 2a14.5 14.5 0 0 0 0 20 14.5 14.5 0 0 0 0-20\" /> <path d=\"M2 12h20\" />", "circle-check": "<circle cx=\"12\" cy=\"12\" r=\"10\" /> <path d=\"m16 9-5.5 5.5L8 12\" />", "trash": "<path d=\"M10 11v6\" /> <path d=\"M14 11v6\" /> <path d=\"M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6\" /> <path d=\"M3 6h18\" /> <path d=\"M8 6V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2\" />", "refresh-cw": "<path d=\"M3 12a9 9 0 0 1 9-9 9.75 9.75 0 0 1 6.74 2.74L21 8\" /> <path d=\"M21 3v5h-5\" /> <path d=\"M21 12a9 9 0 0 1-9 9 9.75 9.75 0 0 1-6.74-2.74L3 16\" /> <path d=\"M8 16H3v5\" />", "folder-plus": "<path d=\"M12 10v6\" /> <path d=\"M9 13h6\" /> <path d=\"M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z\" />", "chevron-down": "<path d=\"m6 9 6 6 6-6\" />", "chevron-left": "<path d=\"m15 18-6-6 6-6\" />", "chevron-right": "<path d=\"m9 18 6-6-6-6\" />", "ellipsis": "<circle cx=\"12\" cy=\"12\" r=\"1\" /> <circle cx=\"19\" cy=\"12\" r=\"1\" /> <circle cx=\"5\" cy=\"12\" r=\"1\" />", "info": "<circle cx=\"12\" cy=\"12\" r=\"10\" /> <path d=\"M12 16v-4\" /> <path d=\"M12 8h.01\" />", "palette": "<path d=\"M12 22a1 1 0 0 1 0-20 10 9 0 0 1 10 9 5 5 0 0 1-5 5h-2.25a1.75 1.75 0 0 0-1.4 2.8l.3.4a1.75 1.75 0 0 1-1.4 2.8z\" /> <circle cx=\"13.5\" cy=\"6.5\" r=\".5\" fill=\"currentColor\" /> <circle cx=\"17.5\" cy=\"10.5\" r=\".5\" fill=\"currentColor\" /> <circle cx=\"6.5\" cy=\"12.5\" r=\".5\" fill=\"currentColor\" /> <circle cx=\"8.5\" cy=\"7.5\" r=\".5\" fill=\"currentColor\" />", "laptop": "<path d=\"M18 5a2 2 0 0 1 2 2v8.526a2 2 0 0 0 .212.897l1.068 2.127a1 1 0 0 1-.9 1.45H3.62a1 1 0 0 1-.9-1.45l1.068-2.127A2 2 0 0 0 4 15.526V7a2 2 0 0 1 2-2z\" /> <path d=\"M20.054 15.987H3.946\" />", "server": "<rect width=\"20\" height=\"8\" x=\"2\" y=\"2\" rx=\"2\" ry=\"2\" /> <rect width=\"20\" height=\"8\" x=\"2\" y=\"14\" rx=\"2\" ry=\"2\" /> <line x1=\"6\" x2=\"6.01\" y1=\"6\" y2=\"6\" /> <line x1=\"6\" x2=\"6.01\" y1=\"18\" y2=\"18\" />", "circle-alert": "<circle cx=\"12\" cy=\"12\" r=\"10\" /> <line x1=\"12\" x2=\"12\" y1=\"8\" y2=\"12\" /> <line x1=\"12\" x2=\"12.01\" y1=\"16\" y2=\"16\" />", "eye": "<path d=\"M2.062 12.348a1 1 0 0 1 0-.696 10.75 10.75 0 0 1 19.876 0 1 1 0 0 1 0 .696 10.75 10.75 0 0 1-19.876 0\" /> <circle cx=\"12\" cy=\"12\" r=\"3\" />"};
  const t = (zh, enTxt) => en ? enTxt : zh;
  const esc = s => String(s).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
  const OSLOGO = {"ubuntu": "M17.61.455a3.41 3.41 0 0 0-3.41 3.41 3.41 3.41 0 0 0 3.41 3.41 3.41 3.41 0 0 0 3.41-3.41 3.41 3.41 0 0 0-3.41-3.41zM12.92.8C8.923.777 5.137 2.941 3.148 6.451a4.5 4.5 0 0 1 .26-.007 4.92 4.92 0 0 1 2.585.737A8.316 8.316 0 0 1 12.688 3.6 4.944 4.944 0 0 1 13.723.834 11.008 11.008 0 0 0 12.92.8zm9.226 4.994a4.915 4.915 0 0 1-1.918 2.246 8.36 8.36 0 0 1-.273 8.303 4.89 4.89 0 0 1 1.632 2.54 11.156 11.156 0 0 0 .559-13.089zM3.41 7.932A3.41 3.41 0 0 0 0 11.342a3.41 3.41 0 0 0 3.41 3.409 3.41 3.41 0 0 0 3.41-3.41 3.41 3.41 0 0 0-3.41-3.41zm2.027 7.866a4.908 4.908 0 0 1-2.915.358 11.1 11.1 0 0 0 7.991 6.698 11.234 11.234 0 0 0 2.422.249 4.879 4.879 0 0 1-.999-2.85 8.484 8.484 0 0 1-.836-.136 8.304 8.304 0 0 1-5.663-4.32zm11.405.928a3.41 3.41 0 0 0-3.41 3.41 3.41 3.41 0 0 0 3.41 3.41 3.41 3.41 0 0 0 3.41-3.41 3.41 3.41 0 0 0-3.41-3.41z", "debian": "M13.88 12.685c-.4 0 .08.2.601.28.14-.1.27-.22.39-.33a3.001 3.001 0 01-.99.05m2.14-.53c.23-.33.4-.69.47-1.06-.06.27-.2.5-.33.73-.75.47-.07-.27 0-.56-.8 1.01-.11.6-.14.89m.781-2.05c.05-.721-.14-.501-.2-.221.07.04.13.5.2.22M12.38.31c.2.04.45.07.42.12.23-.05.28-.1-.43-.12m.43.12l-.15.03.14-.01V.43m6.633 9.944c.02.64-.2.95-.38 1.5l-.35.181c-.28.54.03.35-.17.78-.44.39-1.34 1.22-1.62 1.301-.201 0 .14-.25.19-.34-.591.4-.481.6-1.371.85l-.03-.06c-2.221 1.04-5.303-1.02-5.253-3.842-.03.17-.07.13-.12.2a3.551 3.552 0 012.001-3.501 3.361 3.362 0 013.732.48 3.341 3.342 0 00-2.721-1.3c-1.18.01-2.281.76-2.651 1.57-.6.38-.67 1.47-.93 1.661-.361 2.601.66 3.722 2.38 5.042.27.19.08.21.12.35a4.702 4.702 0 01-1.53-1.16c.23.33.47.66.8.91-.55-.18-1.27-1.3-1.48-1.35.93 1.66 3.78 2.921 5.261 2.3a6.203 6.203 0 01-2.33-.28c-.33-.16-.77-.51-.7-.57a5.802 5.803 0 005.902-.84c.44-.35.93-.94 1.07-.95-.2.32.04.16-.12.44.44-.72-.2-.3.46-1.24l.24.33c-.09-.6.74-1.321.66-2.262.19-.3.2.3 0 .97.29-.74.08-.85.15-1.46.08.2.18.42.23.63-.18-.7.2-1.2.28-1.6-.09-.05-.28.3-.32-.53 0-.37.1-.2.14-.28-.08-.05-.26-.32-.38-.861.08-.13.22.33.34.34-.08-.42-.2-.75-.2-1.08-.34-.68-.12.1-.4-.3-.34-1.091.3-.25.34-.74.54.77.84 1.96.981 2.46-.1-.6-.28-1.2-.49-1.76.16.07-.26-1.241.21-.37A7.823 7.824 0 0017.702 1.6c.18.17.42.39.33.42-.75-.45-.62-.48-.73-.67-.61-.25-.65.02-1.06 0C15.082.73 14.862.8 13.8.4l.05.23c-.77-.25-.9.1-1.73 0-.05-.04.27-.14.53-.18-.741.1-.701-.14-1.431.03.17-.13.36-.21.55-.32-.6.04-1.44.35-1.18.07C9.6.68 7.847 1.3 6.867 2.22L6.838 2c-.45.54-1.96 1.611-2.08 2.311l-.131.03c-.23.4-.38.85-.57 1.261-.3.52-.45.2-.4.28-.6 1.22-.9 2.251-1.16 3.102.18.27 0 1.65.07 2.76-.3 5.463 3.84 10.776 8.363 12.006.67.23 1.65.23 2.49.25-.99-.28-1.12-.15-2.08-.49-.7-.32-.85-.7-1.34-1.13l.2.35c-.971-.34-.57-.42-1.361-.67l.21-.27c-.31-.03-.83-.53-.97-.81l-.34.01c-.41-.501-.63-.871-.61-1.161l-.111.2c-.13-.21-1.52-1.901-.8-1.511-.13-.12-.31-.2-.5-.55l.14-.17c-.35-.44-.64-1.02-.62-1.2.2.24.32.3.45.33-.88-2.172-.93-.12-1.601-2.202l.15-.02c-.1-.16-.18-.34-.26-.51l.06-.6c-.63-.74-.18-3.102-.09-4.402.07-.54.53-1.1.88-1.981l-.21-.04c.4-.71 2.341-2.872 3.241-2.761.43-.55-.09 0-.18-.14.96-.991 1.26-.7 1.901-.88.7-.401-.6.16-.27-.151 1.2-.3.85-.7 2.421-.85.16.1-.39.14-.52.26 1-.49 3.151-.37 4.562.27 1.63.77 3.461 3.011 3.531 5.132l.08.02c-.04.85.13 1.821-.17 2.711l.2-.42M9.54 13.236l-.05.28c.26.35.47.73.8 1.01-.24-.47-.42-.66-.75-1.3m.62-.02c-.14-.15-.22-.34-.31-.52.08.32.26.6.43.88l-.12-.36m10.945-2.382l-.07.15c-.1.76-.34 1.511-.69 2.212.4-.73.65-1.541.75-2.362M12.45.12c.27-.1.66-.05.95-.12-.37.03-.74.05-1.1.1l.15.02M3.006 5.142c.07.57-.43.8.11.42.3-.66-.11-.18-.1-.42m-.64 2.661c.12-.39.15-.62.2-.84-.35.44-.17.53-.2.83", "alpine": "M5.998 1.607L0 12l5.998 10.393h12.004L24 12 18.002 1.607H5.998zM9.965 7.12L12.66 9.9l1.598 1.595.002-.002 2.41 2.363c-.2.14-.386.252-.563.344a3.756 3.756 0 01-.496.217 2.702 2.702 0 01-.425.111c-.131.023-.25.034-.358.034-.13 0-.242-.014-.338-.034a1.317 1.317 0 01-.24-.072.95.95 0 01-.2-.113l-1.062-1.092-3.039-3.041-1.1 1.053-3.07 3.072a.974.974 0 01-.2.111 1.274 1.274 0 01-.237.073c-.096.02-.209.033-.338.033-.108 0-.227-.009-.358-.031a2.7 2.7 0 01-.425-.114 3.748 3.748 0 01-.496-.217 5.228 5.228 0 01-.563-.343l6.803-6.727zm4.72.785l4.579 4.598 1.382 1.353a5.24 5.24 0 01-.564.344 3.73 3.73 0 01-.494.217 2.697 2.697 0 01-.426.111c-.13.023-.251.034-.36.034-.129 0-.241-.014-.337-.034a1.285 1.285 0 01-.385-.146c-.033-.02-.05-.036-.053-.04l-1.232-1.218-2.111-2.111-.334.334L12.79 9.8l1.896-1.897zm-5.966 4.12v2.529a2.128 2.128 0 01-.356-.035 2.765 2.765 0 01-.422-.116 3.708 3.708 0 01-.488-.214 5.217 5.217 0 01-.555-.34l1.82-1.825Z", "rocky": "M23.332 15.957c.433-1.239.668-2.57.668-3.957 0-6.627-5.373-12-12-12S0 5.373 0 12c0 3.28 1.315 6.251 3.447 8.417L15.62 8.245l3.005 3.005zm-2.192 3.819l-5.52-5.52L6.975 22.9c1.528.706 3.23 1.1 5.025 1.1 3.661 0 6.94-1.64 9.14-4.224z", "macos": "M12.152 6.896c-.948 0-2.415-1.078-3.96-1.04-2.04.027-3.91 1.183-4.961 3.014-2.117 3.675-.546 9.103 1.519 12.09 1.013 1.454 2.208 3.09 3.792 3.039 1.52-.065 2.09-.987 3.935-.987 1.831 0 2.35.987 3.96.948 1.637-.026 2.676-1.48 3.676-2.948 1.156-1.688 1.636-3.325 1.662-3.415-.039-.013-3.182-1.221-3.22-4.857-.026-3.04 2.48-4.494 2.597-4.559-1.429-2.09-3.623-2.324-4.39-2.376-2-.156-3.675 1.09-4.61 1.09zM15.53 3.83c.843-1.012 1.4-2.427 1.245-3.83-1.207.052-2.662.805-3.532 1.818-.78.896-1.454 2.338-1.273 3.714 1.338.104 2.715-.688 3.559-1.701"};
  OSLOGO.windows = 'M0 0h11.4v11.4H0zM12.6 0H24v11.4H12.6zM0 12.6h11.4V24H0zM12.6 12.6H24V24H12.6z';
  LUCIDE.restore = '<path d="M4 14h6v6m10-10h-6V4M3 21l7-7m4-4 7-7"/>';
  LUCIDE.keyboard = '<rect x="2" y="5" width="20" height="14" rx="2"/><path d="M6 9h.01M10 9h.01M14 9h.01M18 9h.01M6 12h.01M10 12h.01M14 12h.01M18 12h.01M8 15h8"/>';
  const OSBRAND = { windows:'#0078d4', vnc:'#77719e', ubuntu: '#E95420', debian: '#A81D33', alpine: '#0D597F', rocky: '#10B981', macos: '#1d1d1f' };

  function bIcon(name, sz = '') {
    const cls = sz ? 'b-ico b-ico-' + sz : 'b-ico';
    return `<svg class="${cls}" aria-hidden="true" viewBox="0 0 24 24">${LUCIDE[name] || ''}</svg>`;
  }
  function extensionIcon(id) {
    const file = { EasyTier:'easytier.png', WireGuard:'wireguard.png', ZeroTier:'zerotier.svg',
      Tailscale:theme === 'dark' ? 'tailscale-dark.svg' : 'tailscale.svg' };
    const src = id === 'JumpServer' ? '../desktop/internal/views/catalog/jumpserver.svg' : '../desktop/internal/views/gateway/logos/' + file[id];
    return '<img src="' + src + '" alt="" width="30" height="30">';
  }
  function osBadge(key, standalone = false) {
    const color = (key === 'macos' && theme === 'dark') ? '#eeeeee' : OSBRAND[key];
    const icon = key === 'vnc' ? bIcon('laptop') : `<svg class="b-brand" viewBox="0 0 24 24"><path d="${OSLOGO[key]}"/></svg>`;
    const attrs = standalone ? 'id="bs-os-tile" aria-hidden="true"' : 'class="bw-os-tile"';
    return `<span ${attrs} style="color:${color}">${icon}</span>`;
  }
  all('[data-bico]').forEach(el => { el.innerHTML = bIcon(el.dataset.bico, el.dataset.bsz || ''); });

  const hero = $('#hero-sec');
  const winEl = $('#burrow-win');
  function syncHeroWithScroll(y) {
    const disperse = reducedMotion.matches ? 0 : Math.min(1, y / (hero.offsetHeight * .78));
    $('#topbar').classList.toggle('scrolled', y > 20);
    window.BurrowMatrix?.setScroll(disperse, y);
  }

  window.addEventListener('keydown', e => {
    if (e.key !== 'Escape' || e.defaultPrevented || $('#lightbox').open) return;
    if (subMenu) closeSubMenu(true);
    else if (menuEl) closePopup(true);
    else if (!demoDialog.hidden) closeDemoDialog();
    else if ($('#bw-modal-mask').classList.contains('open')) resolveApproval(false);
    else if (simFsOpen) exitSimFullscreen();
  });
  window.addEventListener('scroll', () => syncHeroWithScroll(window.scrollY), { passive: true });
  reducedMotion.addEventListener('change', () => syncHeroWithScroll(window.scrollY));
  const revealIO = new IntersectionObserver(entries => {
    for (const entry of entries) {
      if (!entry.isIntersecting) continue;
      if (entry.target === winEl) {
        winEl.classList.add('win-ready');
        requestAnimationFrame(() => { moveGlide('#sim-guides', '#sim-glide'); });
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
    glide.hidden = !active;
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
    if (reducedMotion.matches || location.hash) return;
    for (const node of [...$('.hero-h1').childNodes]) {
      if (node.nodeType !== Node.TEXT_NODE || !node.data) continue;
      const text = node.data;
      const tail = document.createElement('span');
      tail.className = 'tw-untyped'; tail.textContent = text;
      node.data = ''; node.after(tail);
      twRuns.push({ node, text, tail, delay: en ? 32 : 56 });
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
     WORKSPACE AND PRODUCT SCREENSHOTS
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
    themes: { light: 'themes', dark: 'themes-dark' }
  };
  const shotRoot = '../docs/screenshots/readme/';
  const previewRoot = shotRoot;
  const shotPath = (key, full = false) => (full ? shotRoot : previewRoot) + (en ? 'en/' : '') + shots[key][theme] + '.png';

  function setShot(img, key, full = false) {
    const src = shotPath(key, full);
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
  let wfPrevIdx = 0;
  let wfCurrentSrc = '';
  let wfCleanupTimer = 0;

  // Start only the visible preview. The lightbox requests the original on demand.
  const previewObserver = new IntersectionObserver(entries => {
    for (const { target, isIntersecting } of entries) {
      target.toggleAttribute('data-nearby', isIntersecting);
      if (isIntersecting) loadPreview(target);
    }
  }, { rootMargin: '180px 0px' });
  const previewAreas = [wfViewport, $('.mcp-visual')];
  previewAreas.forEach(area => previewObserver.observe(area));

  function loadPreview(area) {
    if (area === wfViewport) renderWorkflow();
    else area.querySelectorAll('[data-zoom]').forEach(b => setShot(b.querySelector('img'), b.dataset.zoom));
  }

  function renderWorkflow(animate = false) {
    const cur = wfData[wfIdx];
    wfBtns.forEach((b, i) => b.setAttribute('aria-pressed', String(i === wfIdx)));
    const nextSrc = shotPath(cur.key);
    const dir = wfIdx >= wfPrevIdx ? 1 : -1;
    const oldSrc = wfCurrentSrc;
    if (oldSrc === nextSrc) return;
    wfPrevIdx = wfIdx;
    wfCurrentSrc = nextSrc;

    const next = document.createElement('span');
    next.className = 'wf-slide';
    const img = new Image(2880, 1800);
    img.id = 'wf-img';
    img.alt = en ? cur.en : cur.zh;
    next.append(img);

    // Only animate after the requested image arrives. An older load can finish last.
    if (animate && oldSrc && !reducedMotion.matches) {
      img.onload = () => {
        if (wfCurrentSrc !== nextSrc) return;
        clearTimeout(wfCleanupTimer);
        const previous = wfViewport.lastElementChild;
        wfViewport.replaceChildren(previous, next);
        previous.querySelector('img').removeAttribute('id');
        previous.className = 'wf-slide ' + (dir > 0 ? 'leave-fwd' : 'leave-bwd');
        next.classList.add(dir > 0 ? 'enter-fwd' : 'enter-bwd');
        wfCleanupTimer = setTimeout(() => {
          previous.remove();
          next.className = 'wf-slide';
        }, 460);
      };
    } else {
      clearTimeout(wfCleanupTimer);
      wfViewport.replaceChildren(next);
    }
    img.src = nextSrc;
  }
  wfBtns.forEach(b => b.onclick = () => {
    const next = Number(b.dataset.wf);
    if (next === wfIdx) return;
    wfIdx = next;
    renderWorkflow(true);
  });

  const gwPillarRoutes = [
    { zh: '多跳串联', en: 'Multi-hop', proto: 'SOCKS5' },
    { zh: '直连', en: 'Direct' },
    { zh: 'SSH 跳板', en: 'SSH jump', proto: 'SSH' },
    ...['WireGuard', 'EasyTier', 'ZeroTier', 'Tailscale'].map(proto => ({ zh: proto, en: proto, proto }))
  ];
  const rpWrap = $('#route-pills');
  const rpBtns = gwPillarRoutes.map((_, i) => {
    const b = document.createElement('button');
    b.setAttribute('aria-controls', 'gw-topology');
    b.onclick = () => { gwTabIdx = i; renderPillars(); };
    rpWrap.append(b);
    return b;
  });
  function renderPillars() {
    rpBtns.forEach((b, i) => {
      b.textContent = en ? gwPillarRoutes[i].en : gwPillarRoutes[i].zh;
      b.setAttribute('aria-pressed', String(i === gwTabIdx));
    });
    const topology = $('#gw-topology');
    const { proto } = gwPillarRoutes[gwTabIdx];
    const saved = initialDemo.bGateways.find(g => g.proto === proto);
    const hops = saved ? gatewayChain(saved, null) : [];
    topology.innerHTML = gatewayRouteMarkup(hops, true);
    Array.from(topology.children).forEach((node, i) => node.style.setProperty('--step', i));
    requestAnimationFrame(() => moveGlide('#route-pills', '#route-glide'));
  }

  /* ======================================================
     INTERACTIVE WORKSPACE DEMO
     ====================================================== */
  const demoStyle = getComputedStyle(winEl);
  // Hit testing and CSS share the same unscaled desktop metrics (px and ms).
  const metric = name => parseFloat(demoStyle.getPropertyValue('--' + name));
  const gutter = metric('space-sm'), inset = metric('space-xs');
  const resizeStep = metric('resize-keyboard-step');
  const defaultFontSize = metric('terminal-font-size');
  const defaultLineHeight = metric('terminal-line-height');
  function terminalPalette(name) {
    const key = name.toLowerCase().replaceAll(' ', '-');
    const read = role => demoStyle.getPropertyValue('--terminal-' + key + '-' + role).trim();
    const ansi = read('ansi').split(/\s+/);
    const [, p1, p2, p3, p4, p5, p6] = ansi;
    return {
      name, dark: read('dark') === 'true', ansi, p1, p2, p3, p4, p5, p6,
      bg: read('bg'), fg: read('fg'), cur: read('cursor'), title: read('title'), muted: read('muted')
    };
  }
  const bSchemes = ['Catppuccin Latte', 'Catppuccin Mocha', 'Dracula', 'Nord'].map(terminalPalette);
  const hostGroups = [
    { name: '生产环境', nameEn: 'Production', open: true, items: [
      { id: 'atlas-api', os: 'ubuntu', osName: 'Ubuntu 24.04 LTS', ip: 'deploy@192.0.2.20', rtt: 15, cpu: 26, load: '0.83 0.62 0.51', memUsed: 6.7, memTotal: 16.0, disk: 43, downMb: 4.2, upKb: 894, procs: [['atlas-api', 16.8], ['atlas-worker', 8.3], ['redis-server', 5.2], ['nginx', 2.4]] },
      { id: 'atlas-db', os: 'debian', osName: 'Debian 12.8', ip: 'deploy@192.0.2.21', rtt: 18, cpu: 13, load: '0.41 0.38 0.35', memUsed: 11.5, memTotal: 32.0, disk: 51, downMb: 1.8, upKb: 612, procs: [['postgres', 9.2], ['walwriter', 2.1], ['pgbouncer', 1.4], ['node_exp', 0.4]] },
      { id: 'atlas-web', os: 'ubuntu', osName: 'Ubuntu 24.04 LTS', ip: 'deploy@192.0.2.22', rtt: 12, cpu: 19, load: '0.52 0.48 0.44', memUsed: 5.4, memTotal: 16.0, disk: 29, downMb: 6.8, upKb: 3100, procs: [['nginx', 11.2], ['ssr-worker', 5.4], ['vector', 1.8], ['sshd', 0.3]] },
      { id: 'atlas-worker', os: 'alpine', osName: 'Alpine 3.21', ip: 'deploy@192.0.2.23', rtt: 16, cpu: 31, load: '0.94 0.88 0.72', memUsed: 7.6, memTotal: 16.0, disk: 22, downMb: 2.1, upKb: 440, procs: [['worker-pool', 21.4], ['redis-cli', 4.1], ['crond', 1.2], ['metrics', 0.8]] }
    ]},
    { name: '预发布环境', nameEn: 'Staging', open: true, items: [
      { id: 'canary-api', os: 'debian', osName: 'Debian 12.8', ip: 'deploy@192.0.2.24', rtt: 21, cpu: 14, load: '0.31 0.28 0.24', memUsed: 5.0, memTotal: 16.0, disk: 28, downMb: 1.1, upKb: 320, procs: [['canary-api', 9.4], ['caddy', 1.9], ['otelcol', 1.1], ['sshd', 0.2]] },
      { id: 'canary-web', os: 'debian', osName: 'Debian 12.8', ip: 'deploy@192.0.2.25', rtt: 19, cpu: 9, load: '0.18 0.20 0.19', memUsed: 3.8, memTotal: 16.0, disk: 24, downMb: 0.8, upKb: 210, procs: [['caddy', 4.6], ['node', 2.8], ['vector', 0.9], ['sshd', 0.2]] }
    ]},
    { name: '基础设施', nameEn: 'Infrastructure', open: true, items: [
      { id: 'metrics', os: 'rocky', osName: 'Rocky Linux 9.5', ip: 'ops@192.0.2.26', rtt: 14, cpu: 39, load: '1.14 0.96 0.88', memUsed: 18.6, memTotal: 32.0, disk: 61, downMb: 9.6, upKb: 2300, procs: [['victoriamet', 24.1], ['vmagent', 7.2], ['grafana', 4.8], ['nginx', 1.3]] },
      { id: 'edge-west', gateway: 'direct', os: 'debian', osName: 'Debian 12.8', ip: 'ops@192.0.2.27', rtt: 8, cpu: 11, load: '0.24 0.22 0.21', memUsed: 1.5, memTotal: 8.0, disk: 18, downMb: 12.4, upKb: 11900, procs: [['wireguard', 5.2], ['sshd', 2.4], ['coredns', 1.6], ['nftables', 0.5]] },
      { id: 'edge-east', os: 'alpine', osName: 'Alpine 3.21', ip: 'ops@192.0.2.28', rtt: 24, cpu: 8, load: '0.16 0.15 0.14', memUsed: 1.3, memTotal: 8.0, disk: 15, downMb: 7.1, upKb: 6800, procs: [['wireguard', 3.8], ['sshd', 1.9], ['coredns', 1.1], ['chronyd', 0.2]] },
      { id: 'lab-mini', os: 'macos', osName: 'macOS 15.2', ip: 'ops@192.0.2.29', rtt: 3, cpu: 17, load: '1.42 1.28 1.19', memUsed: 11.0, memTotal: 24.0, disk: 37, downMb: 3.4, upKb: 1200, procs: [['orbstack', 8.5], ['burrow', 3.1], ['git-runner', 2.6], ['sshd', 0.4]] }
    ]}
  ];
  let allHosts = hostGroups.flatMap(g => g.items);
  const getHost = id => allHosts.find(h => h.id === id);

  const mqMobileWin = matchMedia('(max-width: 680px)');
  const mqCompactWin = matchMedia('(max-width: 680px), (max-width: 960px) and (pointer: coarse), (max-height: 540px) and (pointer: coarse)');
  const mqCoarsePointer = matchMedia('(pointer: coarse)');
  const simFsHost = $('#sim-fs-host');
  const simFsStage = $('#sim-fs-stage');
  let simFsOpen = false, simFsNative = false;

  // Core Burrow simulator state
  let bView = 'ssh', bFileSite = 'atlas-api';
  let bFileTabs = ['atlas-api', 'atlas-web', 'canary-api'];
  let bFwdOpen = false, bStatsOpen = false, bSiderOpen = true, bFileSiderOpen = true;
  let bGwSiderOpen = true;
  let bHostQuery = '', bFileQuery = '', bGwQuery = '', bSetQuery = '';
  let bSchemeMode = 'follow', bLightScheme = 0, bDarkScheme = 1, bFixedScheme = 0;
  let bTermBgMode = 'scheme', bTermFont = 'JetBrains Mono', bTermSize = defaultFontSize, bTermCursor = 'block';
  let bCustomLineHeight = null;
  const minLineHeight = () => Math.ceil(bTermSize * metric('terminal-min-line-ratio'));
  const termLineHeight = () => bCustomLineHeight ?? Math.round(bTermSize * defaultLineHeight / defaultFontSize);
  let bSetTab = 'extensions', bSetVaultLock = false, bRestoreTabs = true, bSetMaxConc = 3;
  let bMcpOn = true, bMcpTab = 'sessions', bMcpSession = 'atlas-api', bMcpPending = 1;
  let bMcpCalls = 46, bMcpBlocks = 2, bMcpUptimeSec = 2 * 3600 + 17 * 60 + 39, approvalDeadline = 0;
  let bGwIdx = 2, bGwDefaultExit = 2, bGwTesting = null;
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
  async function copyText(str, msg) {
    try {
      await navigator.clipboard.writeText(str);
      showBToast(msg || t('已复制到剪贴板', 'Copied to clipboard'));
    } catch {
      showBToast(t('无法访问剪贴板', 'Clipboard unavailable'));
    }
  }

  const activeSchemeIdx = () => bSchemeMode === 'fixed' ? bFixedScheme : (theme === 'dark' ? bDarkScheme : bLightScheme);
  function activePalette() {
    const scheme = bSchemes[activeSchemeIdx()];
    return bTermBgMode === 'card'
      ? { ...scheme, bg: 'var(--bw-terminal)', title: 'var(--bw-ink)', muted: 'var(--bw-sec)' }
      : scheme;
  }

  const demoForwards = [
    { name: 'Atlas API', kindZh: '本地转发', kindEn: 'Local forward', local: '127.0.0.1:18080', remote: 'localhost:8080', noteZh: '目标可达', noteEn: 'Target reachable', on: true },
    { name: 'PostgreSQL', kindZh: '本地转发', kindEn: 'Local forward', local: '127.0.0.1:15432', remote: 'atlas-db:5432', noteZh: '目标可达', noteEn: 'Target reachable', on: true },
    { name: 'SOCKS', kindZh: 'SOCKS5 代理', kindEn: 'SOCKS5 proxy', local: '127.0.0.1:1080', remoteZh: '由应用指定目标', remoteEn: 'Target chosen by app', noteZh: '', noteEn: '', on: false }
  ];
  const bExtraFwds = [
    { name: 'Redis', local: '127.0.0.1:16379', remote: 'redis:6379' },
    { name: 'Grafana', local: '127.0.0.1:13000', remote: 'metrics:3000' }
  ];
  let hostForwards = new Map([[getHost('atlas-api'), demoForwards]]);

  // Virtual file trees for local & remote panes
  let localFs = {
    '': [
      { name: 'assets', size: '—', bytes: 0, dateZh: '12月11日 09:40', dateEn: 'Dec 11 09:40', ico: 'folder', dir: true },
      { name: 'cmd', size: '—', bytes: 0, dateZh: '12月10日 10:38', dateEn: 'Dec 10 10:38', ico: 'folder', dir: true },
      { name: 'config', size: '—', bytes: 0, dateZh: '12月9日 11:36', dateEn: 'Dec 9 11:36', ico: 'folder', dir: true },
      { name: 'deploy', size: '—', bytes: 0, dateZh: '12月8日 12:34', dateEn: 'Dec 8 12:34', ico: 'folder', dir: true },
      { name: 'docs', size: '—', bytes: 0, dateZh: '12月7日 13:32', dateEn: 'Dec 7 13:32', ico: 'folder', dir: true },
      { name: 'internal', size: '—', bytes: 0, dateZh: '12月11日 14:30', dateEn: 'Dec 11 14:30', ico: 'folder', dir: true },
      { name: 'scripts', size: '—', bytes: 0, dateZh: '12月10日 15:28', dateEn: 'Dec 10 15:28', ico: 'folder', dir: true },
      { name: 'web', size: '—', bytes: 0, dateZh: '12月9日 16:26', dateEn: 'Dec 9 16:26', ico: 'folder', dir: true },
      { name: 'atlas-api.tar.gz', size: '464.0 MB', bytes: 486539264, dateZh: '12月8日 09:24', dateEn: 'Dec 8 09:24', ico: 'archive', dir: false },
      { name: 'compose.yaml', size: '2.8 KB', bytes: 2867, dateZh: '12月7日 10:22', dateEn: 'Dec 7 10:22', ico: 'code-xml', dir: false },
      { name: 'Dockerfile', size: '1.2 KB', bytes: 1228, dateZh: '12月11日 11:20', dateEn: 'Dec 11 11:20', ico: 'file-text', dir: false },
      { name: 'go.mod', size: '13.4 KB', bytes: 13721, dateZh: '12月10日 12:18', dateEn: 'Dec 10 12:18', ico: 'file-text', dir: false },
      { name: 'go.sum', size: '14.6 KB', bytes: 14950, dateZh: '12月9日 13:16', dateEn: 'Dec 9 13:16', ico: 'file-text', dir: false },
      { name: 'LICENSE', size: '1.0 KB', bytes: 1024, dateZh: '12月8日 14:14', dateEn: 'Dec 8 14:14', ico: 'file-text', dir: false },
      { name: 'README.md', size: '16.9 KB', bytes: 17305, dateZh: '12月7日 15:12', dateEn: 'Dec 7 15:12', ico: 'file-text', dir: false },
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
  let remoteFs = {
    '': [
      { name: 'assets', size: '—', bytes: 0, dateZh: '12月11日 09:40', dateEn: 'Dec 11 09:40', ico: 'folder', dir: true },
      { name: 'backups', size: '—', bytes: 0, dateZh: '12月10日 10:38', dateEn: 'Dec 10 10:38', ico: 'folder', dir: true },
      { name: 'bin', size: '—', bytes: 0, dateZh: '12月9日 11:36', dateEn: 'Dec 9 11:36', ico: 'folder', dir: true },
      { name: 'config', size: '—', bytes: 0, dateZh: '12月8日 12:34', dateEn: 'Dec 8 12:34', ico: 'folder', dir: true },
      { name: 'data', size: '—', bytes: 0, dateZh: '12月7日 13:32', dateEn: 'Dec 7 13:32', ico: 'folder', dir: true },
      { name: 'logs', size: '—', bytes: 0, dateZh: '12月11日 14:30', dateEn: 'Dec 11 14:30', ico: 'folder', dir: true },
      { name: 'public', size: '—', bytes: 0, dateZh: '12月10日 15:28', dateEn: 'Dec 10 15:28', ico: 'folder', dir: true },
      { name: 'releases', size: '—', bytes: 0, dateZh: '12月9日 16:26', dateEn: 'Dec 9 16:26', ico: 'folder', dir: true },
      { name: 'scripts', size: '—', bytes: 0, dateZh: '12月8日 09:24', dateEn: 'Dec 8 09:24', ico: 'folder', dir: true },
      { name: 'tmp', size: '—', bytes: 0, dateZh: '12月7日 10:22', dateEn: 'Dec 7 10:22', ico: 'folder', dir: true },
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

  function fmtBytes(bytes) {
    const b = Math.max(0, Math.round(bytes || 0));
    if (b < 1024) return b + ' B';
    if (b < 1048576) return (b / 1024).toFixed(1) + ' KB';
    return (b / 1048576).toFixed(1) + ' MB';
  }

  // The saved gateways share upstream objects so edits also update downstream routes.
  const networks = [
    ['WireGuard', 'Lab', 'wg.example.com:51820', '导入隧道配置', 'Import a tunnel configuration'],
    ['EasyTier', 'Build mesh', 'atlas', '使用网络名称和对等节点加入', 'Join with a network name and peers'],
    ['ZeroTier', 'Studio', '0123456789abcdef', '加入网络并授权设备', 'Join a network and authorize a device'],
    ['Tailscale', 'Office', 'atlas', '通过浏览器或授权密钥登录', 'Sign in with a browser or auth key']
  ];
  let enabled = new Set(['EasyTier', 'ZeroTier', 'Tailscale', 'JumpServer']);
  const westGateway = { name: 'West bastion', proto: 'SSH', source: 'edge-west' };
  const atlasGateway = { name: 'Atlas LAN', proto: 'SOCKS5', addr: '192.0.2.61:1080', upstream: westGateway };
  let bGateways = [
    westGateway,
    { name: 'East bastion', proto: 'SSH', source: 'edge-east' },
    atlasGateway,
    ...networks.map(([proto, name, addr]) => ({ proto, name, addr }))
  ];

  // MCP Data: Keys, Policies, Sessions, Logs, Audit
  let bMcpKeys = [
    { id: 'k1', nameZh: '发布检查', nameEn: 'Release checks', token: 'brw_live_••••7a2f', scopeZh: '生产只读 + 重启需审批', scopeEn: 'Prod read-only + restart approval', hosts: 'atlas-api, atlas-db, atlas-web', on: true },
    { id: 'k2', nameZh: '运维助手', nameEn: 'Ops assistant', token: 'brw_live_••••9e1c', scopeZh: '仅只读诊断命令', scopeEn: 'Read-only diagnostics only', hosts: 'canary-api, metrics', on: true }
  ];
  let bMcpPolicies = [
    { id: 'p1', nameZh: '只读状态与健康检查', nameEn: 'Read-only status & health', match: 'docker compose ps, curl */health, df -h', action: 'allow', on: true },
    { id: 'p2', nameZh: '容器日志流查看', nameEn: 'Container log streaming', match: 'docker compose logs --tail *', action: 'allow', on: true },
    { id: 'p3', nameZh: '重启服务', nameEn: 'Restart services', match: 'docker compose restart *, systemctl restart *', action: 'ask', on: true }
  ];
  let bMcpSessions = [
    { id: 'atlas-api', addr: 'deploy@192.0.2.20:22', clientZh: '发布检查', clientEn: 'Release checks', live: true, time: '09:41', ops: 3 },
    { id: 'atlas-db',  addr: 'deploy@192.0.2.21:22', clientZh: '发布检查', clientEn: 'Release checks', live: false, unread: true, time: '09:40', ops: 2 },
    { id: 'atlas-web', addr: 'deploy@192.0.2.22:22', clientZh: '发布检查', clientEn: 'Release checks', live: false, time: '09:31', ops: 2 },
    { id: 'canary-api',addr: 'deploy@192.0.2.24:22', clientZh: '运维助手', clientEn: 'Ops assistant', live: false, time: '09:26', ops: 2 },
    { id: 'metrics',   addr: 'ops@192.0.2.26:22',    clientZh: '运维助手', clientEn: 'Ops assistant', live: false, time: '09:21', ops: 1 }
  ];
  let bMcpSessionLogs = {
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
  let bMcpAudit = [
    { time: '09:41:19', clientZh: '发布检查', clientEn: 'Release checks', host: 'atlas-api', cmd: 'docker compose logs --follow --tail 2 api', status: 'allow', ms: 'live' },
    { time: '09:40:56', clientZh: '发布检查', clientEn: 'Release checks', host: 'atlas-api', cmd: 'curl -fsS http://localhost:8080/health | jq ...', status: 'allow', ms: '90ms' },
    { time: '09:40:38', clientZh: '发布检查', clientEn: 'Release checks', host: 'atlas-api', cmd: 'docker compose ps --format ...', status: 'allow', ms: '170ms' },
    { time: '09:40:10', clientZh: '发布检查', clientEn: 'Release checks', host: 'atlas-db', cmd: 'psql -c "SELECT state, count(*) FROM pg_stat_activity..."', status: 'allow', ms: '118ms' },
    { time: '09:26:40', clientZh: '运维助手', clientEn: 'Ops assistant', host: 'canary-api', cmd: 'rm -rf /srv/app/tmp/*', status: 'deny', ms: '0ms' }
  ];

  // Audit details outlive the entries in the AI session list.
  for (const entry of bMcpAudit) {
    entry.log = bMcpSessionLogs[entry.host].find(log => log.time === entry.time);
  }

  function defaultBannerForHost(h, s) {
    const hostId = h.id;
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
        `<span style="color:${s.p4}">›</span> df -h\n` +
        `<span style="color:${s.p4};font-weight:600">Filesystem   Size  Used Avail Use% Mounted on</span>\n` +
        diskReport(h);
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

  function localPoint(event, relativeTo = winEl) {
    const r = relativeTo.getBoundingClientRect();
    const rotated = simFsOpen && simFsStage.classList.contains('is-rotated');
    return rotated
      ? { x: (event.clientY - r.top) * relativeTo.offsetWidth / r.height, y: (r.right - event.clientX) * relativeTo.offsetHeight / r.width }
      : { x: (event.clientX - r.left) * relativeTo.offsetWidth / r.width, y: (event.clientY - r.top) * relativeTo.offsetHeight / r.height };
  }

  const demoDialog = $('#bw-dialog');
  let popupAnchor, menuEl, subMenu, returnFocus, reopenDialog, dialogControl;
  function closeSubMenu(restore = false) {
    if (!subMenu) return;
    const parent = menuEl.querySelector('[aria-expanded=true]');
    subMenu.remove();
    subMenu = null;
    parent.setAttribute('aria-expanded', 'false');
    if (restore) parent.focus({preventScroll:true});
  }
  function closePopup(restore = false) {
    closeSubMenu();
    menuEl?.remove();
    if (popupAnchor?.hasAttribute('aria-haspopup')) popupAnchor.setAttribute('aria-expanded', 'false');
    if (restore && popupAnchor?.isConnected) popupAnchor.focus({preventScroll:true});
    menuEl = popupAnchor = null;
  }

  function placePopup(el, x, y) {
    el.style.left = Math.max(gutter, Math.min(x, winEl.clientWidth - el.offsetWidth - gutter)) + 'px';
    el.style.top = Math.max(gutter, Math.min(y, winEl.clientHeight - el.offsetHeight - gutter)) + 'px';
  }

  function showPopup(anchor, html) {
    closePopup();
    popupAnchor = anchor;
    const el = document.createElement('div');
    menuEl = el;
    el.className = 'bw-popup';
    el.innerHTML = html;
    winEl.append(el);
    const r = anchor.getBoundingClientRect();
    const rotated = simFsStage.classList.contains('is-rotated');
    const p = localPoint({clientX: r.left, clientY: rotated ? r.top : r.bottom});
    const position = () => placePopup(el, p.x, p.y + inset);
    position();
    requestAnimationFrame(position);
    if (anchor.hasAttribute('aria-haspopup')) anchor.setAttribute('aria-expanded', 'true');
    el.setAttribute('role', 'menu');
    if (anchor.title) el.setAttribute('aria-label', anchor.title);
    el.onkeydown = menuKeys;
    el.querySelectorAll('button').forEach(item => {
      item.setAttribute('role', 'menuitem');
      item.onpointerenter = e => { if (e.pointerType !== 'touch') item.focus({preventScroll:true}); };
    });
    el.querySelector('button:enabled')?.focus({preventScroll:true});
    el.addEventListener('click', e => {
      if (e.target.closest('button:not([aria-haspopup])') && el === menuEl) closePopup(el.contains(document.activeElement));
    });
    return el;
  }
  document.addEventListener('pointerdown', e => {
    if (menuEl && !menuEl.contains(e.target) && !subMenu?.contains(e.target) && !popupAnchor.contains(e.target)) closePopup();
  }, true);
  winEl.addEventListener('keydown', e => {
    if (e.key !== 'ArrowDown' || menuEl || !e.target.matches('[aria-haspopup=menu]')) return;
    e.preventDefault();
    e.target.click();
  });

  function menuKeys(e) {
    const buttons = [...e.currentTarget.querySelectorAll('button:enabled')];
    const index = buttons.indexOf(e.target);
    switch (e.key) {
      case 'ArrowDown': buttons[(index + 1) % buttons.length].focus(); break;
      case 'ArrowUp': buttons[(index + buttons.length - 1) % buttons.length].focus(); break;
      case 'Home': buttons[0].focus(); break;
      case 'End': buttons.at(-1).focus(); break;
      case 'ArrowRight':
        if (e.currentTarget === menuEl && e.target.hasAttribute('aria-haspopup')) e.target.click();
        break;
      case 'ArrowLeft': closeSubMenu(true); break;
      case 'Tab': closePopup(true); return;
      default: return;
    }
    e.preventDefault();
  }

  function chooseFromGroups(anchor, groups, select) {
    if (anchor === popupAnchor) return closePopup(true);
    const menu = showPopup(anchor, groups.map((g, i) =>
      `<button data-group="${i}" role="menuitem" aria-haspopup="menu" aria-expanded="false" ${g.items.length ? '' : 'disabled'}><span>${esc(t(g.name,g.nameEn))}</span>${bIcon('chevron-right','xs')}</button>`).join(''));
    menu.querySelectorAll('button:enabled').forEach(b => {
      const open = focus => {
        if (b.getAttribute('aria-expanded') !== 'true') {
          closeSubMenu();
          b.setAttribute('aria-expanded', 'true');
          b.focus({preventScroll:true});
          const hosts = groups[Number(b.dataset.group)].items;
          const sub = subMenu = document.createElement('div');
          sub.className = 'bw-popup bw-submenu';
          sub.setAttribute('role', 'menu');
          sub.setAttribute('aria-label', b.textContent);
          sub.innerHTML = hosts.map(h => `<button role="menuitem"><span>${esc(h.id)}</span></button>`).join('');
          winEl.append(sub);
          // Use layout offsets so entrance animations and rotated devices do not move the anchor.
          const right = menu.offsetLeft + menu.offsetWidth + inset;
          const rightSpace = winEl.clientWidth - right - gutter;
          const leftSpace = menu.offsetLeft - inset - gutter;
          sub.style.maxWidth = Math.max(leftSpace, rightSpace) + 'px';
          const left = menu.offsetLeft - sub.offsetWidth - inset;
          placePopup(sub, sub.offsetWidth <= rightSpace ? right : left,
            menu.offsetTop + b.offsetTop - menu.scrollTop - inset);
          sub.onkeydown = menuKeys;
          sub.querySelectorAll('button').forEach((item, i) => {
            item.onpointerenter = e => { if (e.pointerType !== 'touch') item.focus({preventScroll:true}); };
            item.onclick = () => {
              closePopup();
              select(hosts[i]);
            };
          });
        }
        if (focus) subMenu.firstElementChild.focus({preventScroll:true});
      };
      b.onpointerenter = e => { if (e.pointerType !== 'touch') open(false); };
      b.onfocus = () => { if (b.getAttribute('aria-expanded') === 'false') closeSubMenu(); };
      b.onclick = () => open(true);
    });
  }

  function closeDemoDialog() {
    if (demoDialog.hidden) return;
    demoDialog.hidden = true;
    reopenDialog = dialogControl = null;
    demoDialog.replaceChildren();
    $('.bw-body').inert = $('.bw-titlebar').inert = false;
    if (returnFocus?.isConnected) returnFocus.focus({ preventScroll:true });
    else winEl.focus({ preventScroll:true });
    returnFocus = null;
  }

  // A theme change only needs CSS. On language changes rebuild the labels and
  // keep the draft (including unnamed file controls) in form order.
  function translateDemoDialog() {
    const previous = demoDialog.firstElementChild;
    if (!previous || previous.lang === root.lang) return;
    const index = [...previous.elements].indexOf(dialogControl);
    const scroll = previous.scrollTop;
    reopenDialog();
    const current = demoDialog.firstElementChild;
    for (const [i, old] of [...previous.elements].entries()) {
      const field = current.elements[i];
      if (old.type === 'checkbox') field.checked = old.checked;
      else if (old.matches('input,select')) {
        field.value = old.value;
        if (old.matches('select')) field.dispatchEvent(new Event('change'));
      }
    }
    current.elements[index]?.focus({preventScroll:true});
    current.scrollTop = scroll;
  }

  function openDemoDialog(title, html, submitLabel, onSubmit, { compact, danger = false, reopen }) {
    if (demoDialog.hidden) returnFocus = popupAnchor || document.activeElement;
    reopenDialog = reopen;
    workspace.cancelDrag();
    closePopup();
    demoDialog.innerHTML = `<form role="dialog" aria-modal="true" aria-labelledby="bw-dialog-title">
      <strong id="bw-dialog-title">${esc(title)}</strong>${html}
      <footer><button class="bw-btn-ctrl" type="button">${t('取消','Cancel')}</button>
        <button class="bw-btn-primary" type="submit">${esc(submitLabel)}</button></footer></form>`;
    demoDialog.hidden = false;
    $('.bw-body').inert = $('.bw-titlebar').inert = true;
    const form = demoDialog.firstChild;
    form.lang = root.lang;
    if (compact) form.dataset.compact = compact;
    if (danger) form.querySelector('[type=submit]').classList.add('bw-btn-danger');
    form.onkeydown = e => {
      if (e.key !== 'Tab') return;
      const controls = [...form.elements].filter(el => !el.disabled && el.offsetWidth);
      if (e.target === (e.shiftKey ? controls[0] : controls.at(-1))) {
        e.preventDefault();
        (e.shiftKey ? controls.at(-1) : controls[0]).focus();
      }
    };
    form.querySelector('footer [type=button]').onclick = closeDemoDialog;
    form.onsubmit = e => {
      e.preventDefault();
      if (onSubmit(new FormData(form)) !== false) closeDemoDialog();
    };
    form.querySelector('input,select,button').focus({ preventScroll:true });
    return form;
  }
  demoDialog.addEventListener('focusin', e => { dialogControl = e.target; });
  demoDialog.onclick = e => { if (e.target === demoDialog) closeDemoDialog(); };

  let desktopHosts = [
    {id:'atlas-win', protocol:'RDP', ip:'ops@192.0.2.34', label:'RDP · ops@192.0.2.34:3389', os:'windows'},
    {id:'qa-desktop', protocol:'VNC', ip:'VNC · 192.0.2.32', label:'VNC · 192.0.2.32:5900', os:'vnc'},
    {id:'atlas-lion', protocol:'JumpServer', ip:'JumpServer · RDP', label:'RDP · Lion · ops@atlas-win', os:'windows'}
  ];
  const macKeys = /Mac|iPhone|iPad/.test(navigator.platform);
  function shortcutLabel(label) {
    if (macKeys) return label;
    return label.replace(/⌘([1-4])/g, 'Alt+$1').replace(/⇧?⌘/g, 'Ctrl+Shift+');
  }
  all('.bw-search kbd').forEach(k => { k.textContent = shortcutLabel(k.textContent); });
  function sessionTabs(root, choose) {
    const list = root.querySelector('.bw-tab-list'), add = root.querySelector('button');
    add.onclick = () => choose(add);
    function reveal() {
      const current = list.querySelector('[aria-selected=true]');
      if (!current || !list.clientWidth) return;
      const x = current.offsetLeft - list.scrollLeft;
      if (x < 0) list.scrollLeft += x;
      else if (x + current.offsetWidth > list.clientWidth) list.scrollLeft += x + current.offsetWidth - list.clientWidth;
    }
    new ResizeObserver(reveal).observe(list);
    list.addEventListener('wheel', e => {
      if (list.scrollWidth <= list.clientWidth || Math.abs(e.deltaX) >= Math.abs(e.deltaY)) return;
      e.preventDefault();
      list.scrollLeft += e.deltaY;
    }, { passive:false });
    list.onkeydown = e => {
      const n = list.children.length, i = [...list.children].indexOf(e.target);
      if (i < 0 || e.metaKey || e.ctrlKey || e.altKey) return;
      const next = {ArrowLeft:(i+n-1)%n, ArrowRight:(i+1)%n, Home:0, End:n-1}[e.key];
      if (next === undefined) return;
      e.preventDefault();
      list.children[next].click();
      // Both workspaces refresh their tabs on activation. Keep arrow focus on the new tab.
      list.children[next].focus({preventScroll:true});
    };
    return {list, reveal};
  }
  function confirmSessionClose(kind, onConfirm) {
    const message = kind === 'files'
      ? t('关闭此选项卡将结束文件会话。','Closing this tab will end the file session.')
      : kind === 'tab'
        ? t('关闭此标签会结束其中的所有会话。','Closing this tab ends all its sessions.')
        : t('关闭此窗格会结束当前会话。','Closing this pane ends its session.');
    const label = kind === 'files' ? t('关闭选项卡','Close tab') : kind === 'tab' ? t('关闭标签','Close tab') : t('关闭窗格','Close pane');
    openDemoDialog(t('关闭活动连接？','Close active connection?'), '<p>' + message + '</p>', label, onConfirm,
      { compact:'group', danger:true, reopen:() => confirmSessionClose(kind, onConfirm) });
  }
  function beginResize(e) {
    e.preventDefault();
    e.currentTarget.focus({preventScroll:true});
    e.currentTarget.setPointerCapture(e.pointerId);
  }

  const workspace = window.createSessionWorkspace({
    win:winEl, t, metric, gutter, beginResize, icon:bIcon, point:localPoint, popup:showPopup, content:buildPane, refresh:refreshPane,
    tabStrip:sessionTabs($('#bw-tabs'), chooseHost),
    onFocus:sessionChanged, chooseHost, canConnect, captureRoute, shortcutLabel, onSessionsChanged,
    confirmClose(whole, onConfirm) { confirmSessionClose(whole ? 'tab' : 'pane', onConfirm); },
    openFiles(id) { if (selectFileSite(id)) switchBView('files'); }
  });
  const desktopFocused = () => !workspace.current || !!workspace.current.host.protocol;

  const sidebars = {ssh:'bw-ssh-sider',files:'bw-files-sider',gateway:'bw-gw-sider'};
  const defaultSidebar = metric('sider-width');
  const sidebarMin = metric('size-sider-min-width'), sidebarMax = metric('size-sider-max-width');
  let sidebarWidths = {ssh:defaultSidebar, files:defaultSidebar, gateway:defaultSidebar};
  // The monitor can clamp the SSH sidebar below the saved drag width.
  new ResizeObserver(([{target}]) => {
    // A long tab strip has its own observer higher in the layout tree.
    requestAnimationFrame(() => {
      if (target.offsetWidth) $('#bw-tabs').style.setProperty('--sider-width', target.offsetWidth + 'px');
    });
  }).observe($('#bw-ssh-sider'));
  function syncResponsivePanels() {
    const open = { ssh:bSiderOpen, files:bFileSiderOpen, gateway:bGwSiderOpen };
    for (const [view,id] of Object.entries(sidebars)) {
      const panel = document.getElementById(id);
      panel.classList.toggle('collapsed', !open[view]);
      panel.inert = !open[view];
      panel.nextElementSibling.title = t('调整侧栏宽度', 'Resize sidebar');
    }
    winEl.style.setProperty('--sider-width',(sidebarWidths[bView] || defaultSidebar)+'px');
    winEl.classList.toggle('sider-folded', open[bView] === false);
    $('#bw-toggle-sider').setAttribute('aria-pressed', String(!!open[bView]));
    const regular = !desktopFocused();
    for (const [id,shown] of [['bw-stats-card',bStatsOpen],['bw-fwd-card',bFwdOpen]]) {
      const card = document.getElementById(id);
      card.classList.toggle('collapsed', !regular || !shown);
      card.inert = !regular || !shown;
    }
    $('#bw-tb-stats').setAttribute('aria-pressed', String(bStatsOpen));
    $('#bw-tb-fwd').setAttribute('aria-pressed', String(bFwdOpen));
    syncTitlebarChrome();
    winEl.inert = mqCompactWin.matches && !simFsOpen;
    syncScene();
  }

  function syncScene() {
    let guide = bView;
    if (bView === 'ssh') {
      const mixed = workspace.sessions.some(s => s.host.protocol) && workspace.sessions.some(s => !s.host.protocol);
      guide = !desktopFocused() && bFwdOpen ? 'forward' : mixed ? 'ssh' : '';
    } else if (bView === 'themes' && bSetTab !== 'extensions') guide = '';
    else if (bView === 'mcp' && !mcpMask.classList.contains('open') && bMcpTab !== 'pending') guide = '';
    all('#sim-guides button').forEach(b => b.setAttribute('aria-pressed', String(b.dataset.simview === guide)));
    syncAllGlides();
  }

  for (const [view,id] of Object.entries(sidebars)) {
    const panel = document.getElementById(id);
    const grip = document.createElement('div');
    grip.className = 'bw-sider-grip';
    grip.tabIndex = 0;
    grip.setAttribute('role', 'separator');
    grip.setAttribute('aria-orientation', 'vertical');
    const setWidth = width => {
      const before = panel.offsetWidth;
      const target = Math.round(Math.max(sidebarMin, Math.min(sidebarMax, width)));
      if (!before || before === target) return;
      // Let CSS resolve the monitor's temporary limit without replacing a wider preference.
      winEl.style.setProperty('--sider-width', target + 'px');
      const shown = panel.offsetWidth;
      if (shown !== before) sidebarWidths[view] = shown;
      if (shown !== target) winEl.style.setProperty('--sider-width', sidebarWidths[view] + 'px');
    };
    grip.onkeydown = e => {
      if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return;
      e.preventDefault();
      setWidth(panel.offsetWidth + (e.key === 'ArrowLeft' ? -resizeStep : resizeStep));
    };
    panel.after(grip);
    grip.onpointerdown = e => {
      beginResize(e);
      const start = localPoint(e).x, width = panel.offsetWidth;
      winEl.classList.add('resizing');
      grip.onpointermove = event => setWidth(width + localPoint(event).x - start);
      grip.onlostpointercapture = () => { grip.onpointermove = null; winEl.classList.remove('resizing'); };
    };
  }

  function layoutInline() {
    if (simFsOpen) return;
    const viewport = $('#sim-fs-viewport');
    if (!viewport.clientWidth) return;
    const minWidth = window.innerWidth <= 960 ? 1120 : 1180;
    const scale = Math.min(.88, viewport.clientWidth / minWidth);
    winEl.style.width = viewport.clientWidth / scale + 'px';
    winEl.style.height = viewport.clientHeight / scale + 'px';
    winEl.style.setProperty('--win-scale', scale);
  }
  new ResizeObserver(layoutInline).observe($('#sim-fs-viewport'));
  layoutInline();

  // Keep phone controls and pointer coordinates in landscape orientation.
  function layoutFsStage() {
    if (!simFsOpen) return;
    const vv = window.visualViewport;
    const vw = Math.round(vv ? vv.width : window.innerWidth);
    const vh = Math.round(vv ? vv.height : window.innerHeight);
    const rotated = mqCoarsePointer.matches && vh > vw;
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

    const minW = mqCoarsePointer.matches ? 1180 : 1120, minH = 680;
    const scale = Math.min(1, availW / minW, availH / minH);
    const winW = Math.min(1680, Math.max(minW, Math.floor(availW / scale)));
    const winH = Math.min(1050, Math.max(minH, Math.floor(availH / scale)));

    winEl.style.width = winW + 'px';
    winEl.style.height = winH + 'px';
    winEl.style.setProperty('--win-scale', scale);
    winEl.style.transform = scale < 0.999 ? `scale(${scale.toFixed(4)})` : 'none';

    const tip = $('#sim-fs-tip');
    if (tip) {
      tip.textContent = rotated
        ? t('桌面交互演示 · 横拿设备即可操作', 'Desktop demo · Hold device sideways')
        : t('桌面交互演示', 'Desktop demo');
    }
  }

  const demoBackground = all('#topbar, main > :not(#sim-sec), .sim-top, #sim-launch-btn, body > footer');
  let beforeFullscreen;
  function openSimFullscreen() {
    if (simFsOpen) return;
    simFsOpen = true;
    simFsNative = false;
    beforeFullscreen = document.activeElement;
    demoBackground.forEach(el => { el.inert = true; });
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
          if (mqCoarsePointer.matches && screen.orientation && screen.orientation.lock) {
            screen.orientation.lock('landscape').catch(() => {});
          }
          requestAnimationFrame(layoutFsStage);
        }).catch(() => {});
      }
    } catch {}

    if (mcpMask.classList.contains('open')) activateApproval();
    else if (!demoDialog.hidden) demoDialog.querySelector('input,select,button').focus({preventScroll:true});
    else if (bView === 'ssh' && !desktopFocused()) workspace.focusCurrent();
    else $('#sim-fs-exit').focus({ preventScroll: true });
  }

  function exitSimFullscreen() {
    if (!simFsOpen || !simFsHost) return;
    simFsOpen = false;
    closePopup();
    try {
      if (mqCoarsePointer.matches && screen.orientation && screen.orientation.unlock) screen.orientation.unlock();
      if (document.fullscreenElement) document.exitFullscreen().catch(() => {});
    } catch {}
    simFsNative = false;

    root.classList.remove('sim-fs-lock');
    demoBackground.forEach(el => { el.inert = false; });
    simFsHost.classList.remove('open');
    winEl.classList.remove('sim-fs-active');
    simFsStage.classList.remove('is-rotated');
    simFsStage.style.cssText = '';
    winEl.style.transform = '';
    layoutInline();

    syncResponsivePanels();
    if (!winEl.inert && mcpMask.classList.contains('open')) approval.focus({preventScroll:true});
    else if (winEl.inert || demoDialog.hidden) beforeFullscreen?.focus({ preventScroll: true });
  }

  $('#bw-fullscreen').onclick = () => simFsOpen ? exitSimFullscreen() : openSimFullscreen();
  $('#sim-launch-btn').onclick = $('#sim-expand').onclick = openSimFullscreen;
  all('[data-sim-reset]').forEach(button => button.onclick = resetDemo);
  all('[data-try]').forEach(button => button.onclick = () => {
    const view = button.dataset.try;
    if (view === 'gateway') {
      const proto = gwPillarRoutes[gwTabIdx].proto;
      const index = bGateways.findIndex(g => g.proto === proto);
      bGwSiderOpen = true;
      bGwQuery = $('#bw-gw-search').value = '';
      bGwIdx = index;
      missingGateway = index < 0 && proto ? initialDemo.bGateways.find(g => g.proto === proto) : null;
      foldedGateways.delete(proto);
      $('.bw-gw-content').scrollTop = 0;
    }
    switchBView(view, { popAp: view === 'mcp' });
    if (mqCompactWin.matches) openSimFullscreen();
    else $('#sim-sec').scrollIntoView({ block: 'start' });
  });
  $('#sim-fs-exit').onclick = exitSimFullscreen;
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
    if (simFsOpen) layoutFsStage();
    else layoutInline();
    syncResponsivePanels();
    if (!winEl.inert && mcpMask.classList.contains('open')) activateApproval();
    syncAllGlides();
  });

  const {list:fileTabs, reveal:revealFileTab} = sessionTabs($('#bw-file-tabs'),
    add => chooseFromGroups(add, fileGroups, host => selectFileSite(host.id)));
  function renderTitleTabs(focus = fileTabs.contains(document.activeElement)) {
    fileTabs.replaceChildren();
    const counts = new Map();
    for (const id of bFileTabs) {
      const session = fileSessions.get(id);
      const { site, host } = session;
      const count = (counts.get(site) || 0) + 1;
      counts.set(site, count);
      const tab = session.button ||= document.createElement('button');
      tab.className = 'bw-tab';
      tab.setAttribute('role', 'tab');
      tab.dataset.ftab = site;
      tab.title = host?.ip ? `${site} · ${host.ip}` : site;
      tab.setAttribute('aria-selected', String(id === bFileSite));
      const closeLabel = t('关闭站点', 'Close site');
      tab.innerHTML = `<span class="bw-dot-on"></span><strong>${esc(site)}</strong><span class="bw-tab-x" title="${closeLabel}">${bIcon('x', 'sm')}</span>`;
      if (count > 1) {
        const badge = document.createElement('small');
        badge.textContent = '(' + count + ')';
        tab.querySelector('.bw-tab-x').before(badge);
      }
      const close = () => confirmSessionClose('files', () => {
        const index = bFileTabs.indexOf(id);
        bFileTabs.splice(index, 1);
        if (!fileSessions.get(id).queue.length) fileSessions.delete(id);
        activateFileTab(bFileSite === id ? bFileTabs[index] || bFileTabs.at(-1) : bFileSite);
      });
      tab.onclick = e => e.target.closest('.bw-tab-x') ? close() : activateFileTab(id);
      tab.onauxclick = e => { if (e.button === 1) close(); };
      tab.oncontextmenu = e => {
        e.preventDefault();
        const menu = showPopup(tab, `<button>${bIcon('x')}${closeLabel}</button>`);
        menu.querySelector('button').onclick = close;
      };
      fileTabs.append(tab);
    }
    revealFileTab();
    if (focus) {
      const target = fileSession()?.button || $('#bw-add-ftab');
      if (demoDialog.hidden) target.focus({preventScroll:true});
      else returnFocus = target;
    }
  }

  function syncTitlebarChrome() {
    const isSSH = bView === 'ssh';
    const isFiles = bView === 'files';
    $('#bw-toggle-sider').hidden = !sidebars[bView];
    $('#bw-tabs').hidden = !isSSH;
    $('#bw-file-tabs').hidden = !isFiles;
    $('#bw-tb-right').hidden = !isSSH && !isFiles;
    $('#bw-tb-fwd').hidden = !isSSH || desktopFocused();
    $('#bw-tb-stats').hidden = !isSSH || desktopFocused();
    $('#bw-desktop-menu').hidden = !isSSH || !workspace.current?.host.protocol;
    const hasPend = bMcpOn && (bMcpPending > 0 || bMcpSessions.some(s => s.live || s.unread));
    $('#bw-rail-mcp-dot')?.classList.toggle('off', !hasPend);
    $('#bw-tb-mcp-dot')?.classList.toggle('off', !hasPend);
  }

  const mcpMask = $('#bw-modal-mask');
  const approval = $('#bw-modal-mask .bw-modal');
  const approvalSeconds = 112;
  const approvalCommand = $('#bap-command').textContent;
  let mcpReturnFocus, mcpReadyTimer;

  function dismissMcpDialog() {
    clearTimeout(mcpReadyTimer);
    mcpMask.classList.remove('open');
    mcpMask.inert = true;
    $('.bw-body').inert = $('.bw-titlebar').inert = false;
    mcpReturnFocus?.focus({ preventScroll: true });
  }

  // The sample client only requests this one command. Match its rules without evaluating shell input.
  function restartPolicy() {
    const command = 'docker compose restart worker';
    const matches = bMcpPolicies.filter(p => p.on && p.match.split(',').some(part => {
      const rule = part.trim();
      if (rule.endsWith('*')) return command.startsWith(rule.slice(0, -1)) || approvalCommand.startsWith(rule.slice(0, -1));
      return rule === command || rule === approvalCommand;
    }));
    if (matches.some(p => p.action === 'deny')) return 'deny';
    return matches.some(p => p.action === 'ask') ? 'ask' : 'allow';
  }

  function approvalBlocked() {
    if (!bMcpOn) return t('MCP 服务已停止，请先开启', 'Start the MCP server first');
    if (!bMcpKeys.some(key => key.id === 'k1' && key.on)) return t('发布检查密钥已停用','The Release checks key is disabled');
    const network = blockedExtension(getHost('atlas-api'));
    if (network) return t(network + ' 拓展已关闭，连接已阻止', network + ' is disabled. Connection blocked.');
    return '';
  }

  function openApprovalModal() {
    const reason = approvalBlocked();
    if (reason) {
      if (bMcpPending) resolveApproval(false, reason);
      else showBToast(reason);
      return;
    }
    const action = restartPolicy();
    bMcpPending = 1;
    if (action !== 'ask') {
      bMcpTab = 'audit';
      auditHost = 'atlas-api';
      resolveApproval(action === 'allow', action === 'deny' ? t('策略已拒绝请求','Denied by policy') : '', true);
      return;
    }
    renderBMcp();
    renderApTimer();
    $('#bap-allow').disabled = true;
    $('#bap-raw').setAttribute('aria-pressed', 'false');
    $('#bap-command').hidden = false;
    $('#bap-text').hidden = true;
    closePopup();
    mcpReturnFocus = document.activeElement;
    $('.bw-body').inert = $('.bw-titlebar').inert = true;
    mcpMask.inert = false;
    mcpMask.classList.add('open');
    syncScene();
    if (!winEl.inert) activateApproval();
  }

  function activateApproval() {
    approvalDeadline ||= Date.now() + approvalSeconds * 1000;
    renderApTimer();
    approval.focus({ preventScroll: true });
    clearTimeout(mcpReadyTimer);
    mcpReadyTimer = setTimeout(() => { $('#bap-allow').disabled = false; }, 300);
  }

  function renderApTimer() {
    const left = approvalDeadline ? Math.max(0, Math.ceil((approvalDeadline - Date.now()) / 1000)) : approvalSeconds;
    const clock = [Math.floor(left / 60), left % 60].map(n => String(n).padStart(2, '0')).join(':');
    $('#bap-timer').textContent = t('剩余 ', 'Expires in ') + clock;
    const queueTimer = $('#bmcp-queue-timer');
    if (queueTimer) queueTimer.textContent = $('#bap-timer').textContent;
  }

  mcpMask.onkeydown = e => {
    e.stopPropagation();
    if (e.key === 'Escape') { e.preventDefault(); resolveApproval(false); }
    if (e.key !== 'Tab') return;
    const items = all('#bw-modal-mask :is(button, textarea):enabled').filter(el => el.offsetWidth);
    const end = e.shiftKey ? items[0] : items.at(-1);
    if (e.target === end || e.target === approval) {
      e.preventDefault();
      (e.shiftKey ? items.at(-1) : items[0]).focus();
    }
  };
  mcpMask.onclick = e => { if (e.target === mcpMask) resolveApproval(false); };

  function switchBView(next, { popAp = false } = {}) {
    workspace.cancelDrag();
    closePopup();
    closeDemoDialog();
    if (mcpMask.classList.contains('open')) dismissMcpDialog();
    bView = next;
    all('#bw-rail .bw-rail-btn').forEach(b => b.setAttribute('aria-pressed', String(b.dataset.brail === bView)));
    all('.bw-stage > .bw-view').forEach(el => { el.hidden = el.id !== 'bview-' + next; });
    syncResponsivePanels();
    if (bView === 'gateway') renderBGateways();
    if (bView === 'mcp') renderBMcp();
    if (bView === 'themes') renderSettingsView();
    if (popAp) openApprovalModal();
    if (next === 'files') showFileWorkspace();
    if (next === 'ssh') workspace.focusCurrent();
  }

  all('#bw-rail .bw-rail-btn').forEach(b => b.onclick = () => switchBView(b.dataset.brail));
  all('#sim-guides .sim-pill').forEach(b => b.onclick = () => {
    const v = b.dataset.simview;
    if (v === 'ssh' || v === 'forward') {
      const left = getHost('atlas-api'), right = v === 'forward' ? getHost('atlas-db') : desktopHosts[0];
      if (!workspace.showPair(left, right)) return;
      bFwdOpen = bStatsOpen = v === 'forward';
      bSiderOpen = true;
      switchBView('ssh');
    } else if (v === 'themes') openExtensions();
    else switchBView(v, { popAp: v === 'mcp' });
  });
  $('#bw-tb-mcp').onclick = showAgentSessions;
  $('#bw-tb-fwd').onclick = () => { bFwdOpen = !bFwdOpen; syncResponsivePanels(); };
  $('#bw-fwd-close').onclick = () => { bFwdOpen = false; syncResponsivePanels(); };
  $('#bw-tb-stats').onclick = () => { bStatsOpen = !bStatsOpen; syncResponsivePanels(); };
  $('#bw-toggle-sider').onclick = () => {
    if (bView === 'ssh') bSiderOpen = !bSiderOpen;
    if (bView === 'files') bFileSiderOpen = !bFileSiderOpen;
    if (bView === 'gateway') bGwSiderOpen = !bGwSiderOpen;
    syncResponsivePanels();
  };

  $('#bw-desktop-menu').onclick = e => {
    const session = workspace.current;
    const screen = session.el.querySelector('.rd-host');
    const menu = showPopup(e.currentTarget, `
      <button data-full>${bIcon('maximize-2')}${simFsOpen ? t('退出全屏','Exit full screen') : t('全屏','Full screen')}</button>
      <button data-fit>${bIcon('laptop')}${screen.classList.contains('native-size') ? t('适应窗格','Fit to pane') : t('原始像素','Actual size')}</button>
      <button data-read>${bIcon('eye')}${screen.classList.contains('view-only') ? t('允许输入','Enable input') : t('仅查看','View only')}</button>
      <button data-reset>${bIcon('refresh-cw')}${t('刷新远程画面','Refresh display')}</button>`);
    menu.querySelector('[data-full]').onclick = () => simFsOpen ? exitSimFullscreen() : openSimFullscreen();
    const paint = refresh => window.renderRemoteDesktop(screen, {protocol:session.host.protocol, en, theme, refresh});
    menu.querySelector('[data-fit]').onclick = () => {
      screen.classList.toggle('native-size');
      screen.scrollTo(0, 0);
      paint(false);
    };
    menu.querySelector('[data-read]').onclick = () => {
      screen.classList.toggle('view-only');
      paint(false);
    };
    menu.querySelector('[data-reset]').onclick = () => {
      paint(true);
      showBToast(t('已刷新远程画面', 'Display refreshed'));
    };
  };
  const minDock = metric('size-dock-header') + metric('size-dock-row');
  const setDockRows = (card, count) => card.style.setProperty('--dock-rows', Math.max(1, Math.min(metric('dock-max-rows'), count)));
  function dockHeight(parent, value) {
    const minHeight = parseFloat(getComputedStyle(parent).getPropertyValue('--min-pane-h'));
    return Math.max(minDock, Math.min(parent.clientHeight - minHeight - gutter, Math.round(value)));
  }
  function bindDockResize(handle, card) {
    const clamp = height => dockHeight(card.parentElement, height);
    // A held key repeats before the previous height transition has settled.
    const currentHeight = () => {
      const target = parseFloat(card.style.getPropertyValue('--dock-size'));
      return Number.isFinite(target) ? clamp(target) : card.offsetHeight;
    };
    const setHeight = height => {
      const next = clamp(height);
      if (next !== currentHeight()) card.style.setProperty('--dock-size', next + 'px');
    };
    handle.ondblclick = () => card.style.removeProperty('--dock-size');
    handle.onkeydown = e => {
      if (e.key !== 'ArrowUp' && e.key !== 'ArrowDown') return;
      e.preventDefault();
      setHeight(currentHeight() + (e.key === 'ArrowUp' ? resizeStep : -resizeStep));
    };
    handle.onpointerdown = e => {
      beginResize(e);
      card.classList.add('dragging');
      const start = localPoint(e).y, initial = card.offsetHeight;
      handle.onpointermove = ev => setHeight(initial + start - localPoint(ev).y);
      handle.onlostpointercapture = () => { card.classList.remove('dragging'); handle.onpointermove = null; };
    };
  }
  bindDockResize($('#bw-fwd-handle'), $('#bw-fwd-card'));

  let remoteGroups = hostGroups.map(g => ({...g,items:[...g.items]}));
  remoteGroups[0].items.splice(1,0,desktopHosts[0]);
  remoteGroups[1].items.push(desktopHosts[1]);
  remoteGroups.push({name:'JumpServer',nameEn:'JumpServer',open:true,items:[desktopHosts[2]]});
  const visibleGroups = () => remoteGroups.filter(g => g.name !== 'JumpServer' || enabled.has('JumpServer'));
  let selectedHost;

  function chooseHost(anchor) {
    chooseFromGroups(anchor, visibleGroups(), host => workspace.open(host));
  }

  function connectDialog(save, portEdited = false) {
    const label = save ? t('新建主机','New host') : t('快速连接','Quick connect');
    const options = bGateways.map((g, i) => '<option value="' + i + '"' + (gatewayEnabled(g) ? '' : ' disabled') +
      '>' + esc(g.name) + ' · ' + g.proto + '</option>').join('');
    const form = openDemoDialog(label, `
      <small>${t('仅在本页模拟连接，请勿填写真实凭据。','Simulated locally. Do not enter real credentials.')}</small>
      <label>${t('协议','Protocol')}<select name="protocol"><option>SSH</option><option>RDP</option><option>VNC</option></select></label>
      ${save ? `<label>${t('名称','Name')}<input name="name" value="demo-node" required pattern="[a-zA-Z0-9_.\\-]{1,36}"></label>` : ''}
      <label>${t('主机','Host')}<input name="address" value="192.0.2.51" required pattern="[a-zA-Z0-9_.\\-]{1,64}"></label>
      <label>${t('端口','Port')}<input name="port" type="number" min="1" max="65535" required value="22"></label>
      <label>${t('连接网关','Gateway')}<select name="gateway">
        <option value="default">${t('跟随默认','Use default')}</option>
        <option value="direct">${t('直连','Direct')}</option>${options}
      </select></label>`,
      save ? t('保存并连接','Save and connect') : t('连接','Connect'), data => {
        const protocol = data.get('protocol'), addr = data.get('address');
        const id = data.get('name') || addr;
        if (save && [...remoteGroups, ...fileGroups].some(group => group.items.some(h => h.id.toLowerCase() === id.toLowerCase()))) {
          form.elements.name.setCustomValidity(t('此名称已被使用','This name is already in use'));
          form.reportValidity();
          return false;
        }
        const base = protocol === 'SSH' ? getHost('atlas-api') : desktopHosts[protocol === 'RDP' ? 0 : 1];
        const ip = (protocol === 'SSH' ? 'deploy@' : protocol === 'RDP' ? 'ops@' : '') + addr;
        const port = Number(data.get('port'));
        const label = (protocol === 'SSH' ? '' : protocol + ' · ') + ip + ':' + port;
        const route = data.get('gateway');
        const gateway = route === 'direct' ? 'direct' : bGateways[route];
        const host = {...base, id, ip, port, label, gateway, temporary:!save};
        if (!canConnect(host)) return false;
        if (save) {
          remoteGroups[0].items.push(host);
          remoteGroups[0].open = true;
          selectedHost = host;
          bHostQuery = $('#bw-host-search').value = '';
          if (protocol === 'SSH') {
            allHosts.push(host);
            fileGroups[0].items.push(host);
            renderFileSites();
          }
          renderHostTree();
        }
        workspace.open(host);
      }, { reopen:() => connectDialog(save, portEdited) });
    if (save) form.elements.name.oninput = () => form.elements.name.setCustomValidity('');
    const { protocol, port } = form.elements;
    const defaultPort = () => { port.value = {SSH:22,RDP:3389,VNC:5900}[protocol.value]; };
    port.oninput = () => { portEdited = true; };
    port.onblur = () => {
      if (port.value !== '' || port.validity.badInput) return;
      portEdited = false;
      defaultPort();
    };
    protocol.onchange = () => { if (!portEdited) defaultPort(); };
  }
  $('#bw-add-host').onclick = e => {
    const menu = showPopup(e.currentTarget, `
      <button data-new>${bIcon('plus')}${t('新建主机','New host')}</button>
      <button data-quick>${bIcon('zap')}${t('快速连接','Quick connect')}</button>
      ${enabled.has('JumpServer') ? '<hr><button data-managed>'+bIcon('shield')+'JumpServer</button>' : ''}`);
    menu.querySelector('[data-new]').onclick = () => connectDialog(true);
    menu.querySelector('[data-quick]').onclick = () => connectDialog(false);
    if (enabled.has('JumpServer')) menu.querySelector('[data-managed]').onclick = () => workspace.open(desktopHosts[2]);
  };

  function renderHostTree() {
    const q = bHostQuery.trim().toLowerCase();
    const tree = $('#bw-host-tree');
    tree.replaceChildren();
    for (const g of visibleGroups()) {
      const hosts = g.items.filter(h => [h.id,h.ip,h.os,h.protocol || 'ssh',g.name,g.nameEn].some(s => s.toLowerCase().includes(q)));
      if (!hosts.length) continue;
      const group = document.createElement('button');
      group.className = 'bw-grp-btn';
      group.innerHTML = `${bIcon('chevron-down','xs')}${t(g.name,g.nameEn)}<span class="bw-grp-cnt">${hosts.length}</span>`;
      const list = document.createElement('div');
      list.className = 'bw-host-items';
      const content = document.createElement('div');
      list.append(content);
      const fold = closed => {
        list.classList.toggle('folded',closed);
        list.inert = closed;
        group.classList.toggle('is-closed',closed);
        group.setAttribute('aria-expanded',String(!closed));
      };
      fold(!q && !g.open);
      group.onclick = () => { g.open = list.inert; fold(!g.open); };
      tree.append(group,list);
      hosts.forEach(h => {
        const row = document.createElement('button');
        row.className = 'bw-host-row';
        row.dataset.bhost = h.id;
        row.title = t('双击连接或拖入窗格','Double-click to connect or drag into a pane');
        row.setAttribute('aria-selected', String(selectedHost === h));
        row.innerHTML = osBadge(h.os) + `<span class="bw-host-meta"><span class="bw-host-name">${esc(h.id)}</span><span class="bw-host-sub">${esc(h.ip)}</span></span>`;
        row.onpointerdown = e => workspace.dragHost(e,h);
        row.onclick = e => {
          selectedHost = h;
          all('[data-bhost]').forEach(b => b.setAttribute('aria-selected',String(b === row)));
          if (!e.detail || e.detail === 2 || mqCoarsePointer.matches) workspace.open(h);
        };
        row.oncontextmenu = e => {
          e.preventDefault();
          const menu = showPopup(row, `<button>${bIcon('play')}${t('连接','Connect')} ${esc(h.id)}</button>`);
          menu.firstChild.onclick = () => workspace.open(h);
        };
        content.append(row);
      });
    }
    if (!tree.childElementCount) tree.textContent = t('未找到主机','No matching hosts');
  }
  $('#bw-host-search').oninput = e => { bHostQuery = e.target.value; renderHostTree(); };

  // Local command simulation for SSH panes
  const shellCommands = ['help', 'ls', 'll', 'pwd', 'cd', 'cat', 'docker compose ps', 'curl -s localhost:8080/health', 'pg_isready', 'df -h', 'free -h', 'uptime', 'whoami', 'uname -a', 'ps', 'top', 'clear'];
  function apiBanner(s) {
    const prompt = `<b style="color:${s.p2}">deploy@atlas-api</b> <span style="color:${s.p4}">~</span> $ `;
    const services = ['api','worker','web'].map(name =>
      ('atlas-'+name).padEnd(15) + ('atlas/'+name+':2.8.4').padEnd(21) + `<span style="color:${s.p2}">Healthy</span>`);
    const paths = ['/v1/services','/v1/builds','/health','/v1/metrics','/v1/events','/v1/nodes','/v1/deployments'];
    const logs = Array.from({length:21},(_,i) => {
      const path = paths[(i*3 + Math.floor(i/4)) % paths.length];
      return `<div class="bw-log-line"><span>09:41:${String(i+2).padStart(2,'0')}</span><span style="color:${s.p6}">GET</span><span>${path}</span><span style="color:${s.p2}">200</span><span>${String((i*17+12)%43+1).padStart(2)} ms</span></div>`;
    }).join('');
    return [prompt+'docker compose ps','','<b>NAME           IMAGE                STATUS</b>',...services,'',
      prompt+'curl -s 127.0.0.1:8080/health','{',
      `  <span style="color:${s.p4}">"status"</span>:  <span style="color:${s.p2}">"ok"</span>,`,
      `  <span style="color:${s.p4}">"version"</span>: <span style="color:${s.p2}">"2.8.4"</span>,`,
      `  <span style="color:${s.p4}">"replicas"</span>: <span style="color:${s.p5}">4</span>`,
      '}','',prompt+'docker logs --tail 21 atlas-api','',logs].join('\n');
  }

  const termSizeObserver = new ResizeObserver(entries => {
    // A font change can resize the cell probe without resizing the pane.
    const bodies = new Set(entries.map(({target}) => target.closest('.bw-term-body')));
    for (const target of bodies) {
      const cellWidth = parseFloat(getComputedStyle(target.querySelector('.bw-cell')).width) / 10;
      if (!cellWidth || !target.clientWidth) continue;
      const style = getComputedStyle(target), lineHeight = parseFloat(style.lineHeight);
      const height = target.clientHeight - parseFloat(style.paddingTop);
      const width = target.clientWidth - parseFloat(style.paddingLeft) - parseFloat(style.paddingRight);
      const rows = Math.max(1, Math.floor(height / lineHeight));
      target.parentNode.querySelector('.bw-pane-dim').textContent = Math.max(1, Math.floor(width / cellWidth)) + ' × ' + rows;
      if (target.dataset.tail === 'true') target.scrollTop = target.scrollHeight;
    }
  });

  function buildPane(session) {
    const { el,host:h } = session;
    const desktop = !!h.protocol;
    el.classList.toggle('desktop',desktop);
    const rates = desktop ? '<span>↓ 82 KB/s</span><span>↑ 2 KB/s</span>' : h.os === 'macos' ? '' :
      `<span>${bIcon('cpu','xs')}<b class="cpu">${h.cpu}%</b></span><span>${bIcon('memory-stick','xs')}${memoryPercent(h)}%</span>`;
    const footer = `<div class="bw-pane-foot"><div class="bw-foot-stat">
      <span class="bw-foot-pill"></span><span>${bIcon('zap','xs')}${h.rtt ? h.rtt+' ms' : '—'}</span>${rates}</div>
      <span class="bw-pane-dim"></span></div>`;
    if (desktop) {
      el.insertAdjacentHTML('beforeend','<div class="rd-host"></div>'+footer);
      return;
    }
    el.insertAdjacentHTML('beforeend',`<div class="bw-term-body" data-tail="true"><span class="bw-cell">0000000000</span><div class="bw-output"></div>
      <form class="bw-cmd-form"><span class="bw-prompt"></span>
        <span class="bw-term-input-wrap"><span class="bw-term-mirror"></span><span class="bw-term-cur" aria-hidden="true"></span><span class="bw-term-rest"></span><input class="bw-cmd-in" autocomplete="off" autocorrect="off" autocapitalize="off" spellcheck="false"></span>
      </form></div>
      <div class="bw-quick-cmds">${['ls','pwd','uptime','top','help','clear'].map(c => `<button>${c}</button>`).join('')}</div>`+footer);
    const sc = el.querySelector('.bw-term-body');
    termSizeObserver.observe(sc);
    termSizeObserver.observe(sc.querySelector('.bw-cell'));
    // Resizing a pane also fires scroll events. Only user scrolls should pause following output.
    sc.addEventListener('wheel', e => {
      sc.dataset.tail = String(e.deltaY > 0 && sc.scrollHeight - sc.clientHeight - sc.scrollTop <= e.deltaY + 4);
    }, {passive:true});
    sc.ontouchend = () => { sc.dataset.tail = String(sc.scrollTop + sc.clientHeight >= sc.scrollHeight - 4); };
    const input = el.querySelector('input');
    const mirror = () => {
      el.querySelector('.bw-term-mirror').textContent = input.value.slice(0,input.selectionStart);
      el.querySelector('.bw-term-rest').textContent = input.value.slice(input.selectionStart);
      sc.scrollTop = sc.scrollHeight;
    };
    input.oninput = input.onkeyup = input.onselect = mirror;
    input.onkeydown = e => {
      if (e.isComposing) return;
      if (e.key === 'ArrowUp' || e.key === 'ArrowDown') {
        session.histIdx = Math.max(0, Math.min(session.history.length,session.histIdx + (e.key === 'ArrowUp' ? -1 : 1)));
        input.value = session.history[session.histIdx] || '';
      } else if (e.key === 'Tab' && input.value && !e.shiftKey) {
        input.value = shellCommands.find(c => c.startsWith(input.value)) || input.value;
      } else if (e.ctrlKey && e.key === 'l') runTerminalCmd(session,'clear');
      else if (e.ctrlKey && e.key === 'c' && !getSelection().toString()) input.value = '';
      else return;
      e.preventDefault();
      mirror();
    };
    input.form.onsubmit = e => {
      e.preventDefault();
      runTerminalCmd(session,input.value);
      input.value = '';
      mirror();
    };
    el.querySelectorAll('.bw-quick-cmds button').forEach(b => b.onclick = () => runTerminalCmd(session,b.textContent));
  }

  function refreshPane(session,i) {
    const { el,host:h } = session;
    el.querySelector('.bw-foot-pill').textContent = t('已连接','Connected');
    if (h.protocol) {
      const desktop = el.querySelector('.rd-host');
      desktop.id = `bp${i+1}-desktop`;
      window.renderRemoteDesktop(desktop, {protocol:h.protocol, en, theme});
    } else {
      const input = el.querySelector('input');
      input.id = 'bw-cmd-in-' + (i+1);
      input.setAttribute('aria-label',h.id + t(' 终端命令',' terminal command'));
      el.querySelector('.bw-term-body').id = `bp${i+1}-scroll`;
      renderPaneOutput(session);
    }
  }

  function renderPaneOutput(sess) {
    const s = activePalette();
    const h = sess.host;
    const sc = sess.el.querySelector('.bw-term-body');
    const prompt = sc.querySelector('.bw-prompt');
    prompt.textContent = h.ip.split('@')[0] + '@' + h.id + ':' + sess.cwd + '#';
    prompt.style.color = s.p2;
    const base = sess.cleared ? '' : h.id === 'atlas-api' ? apiBanner(s) : defaultBannerForHost(h,s);
    const extra = sess.extra.map(item =>
      `<div><span style="color:${s.p4}">›</span> ${esc(item.cmd)}${item.out ? '\n' + item.out : ''}</div>`
    ).join('');
    sc.querySelector('.bw-output').innerHTML = base + extra;
    if (sc.dataset.tail === 'true') sc.scrollTop = sc.scrollHeight;
  }

  function memoryPercent(h) {
    return Math.round(h.memUsed / h.memTotal * 100);
  }

  const diskCapacity = 120;
  const diskUsed = h => diskCapacity * h.disk / 100;
  function diskReport(h) {
    const used = diskUsed(h);
    const device = h.os === 'macos' ? '/dev/disk3s1' : '/dev/vda1';
    return device + '   ' + diskCapacity + 'G  ' + used.toFixed(1) + 'G  ' +
      (diskCapacity-used).toFixed(1) + 'G  ' + h.disk + '% /' +
      (h.os === 'macos' ? '' : '\n/dev/vdb1    500G  214G  286G  43% /data');
  }

  function runTerminalCmd(sess, rawCmd) {
    const cmd = rawCmd.trim();
    if (!cmd) return;
    const h = sess.host;
    const appFiles = h.temporary ? remoteSeed[''] : filesForHost(h.id);
    sess.el.querySelector('.bw-term-body').dataset.tail = 'true';
    const s = {p2:'var(--ansi-green)',p3:'var(--ansi-yellow)',p4:'var(--ansi-blue)'};
    sess.history.push(cmd);
    sess.histIdx = sess.history.length;

    if (cmd === 'clear') {
      sess.extra = [];
      sess.cleared = true;
      renderPaneOutput(sess);
      return;
    }
    let out = '';
    if (cmd === 'help') {
      out = esc(t('可用命令: ls, ll, pwd, cd <dir>, cat <file>, docker compose ps, curl -s localhost:8080/health, pg_isready, df -h, free -h, uptime, top, whoami, uname -a, clear',
              'Commands: ls, ll, pwd, cd <dir>, cat <file>, docker compose ps, curl -s localhost:8080/health, pg_isready, df -h, free -h, uptime, top, whoami, uname -a, clear'));
    } else if (cmd === 'pwd') {
      out = esc(sess.cwd);
    } else if (cmd.startsWith('cd')) {
      const target = cmd.slice(2).trim();
      const subDirs = appFiles.filter(f => f.dir).map(f => f.name);
      if (!target || target === '~') sess.cwd = h.os === 'macos' ? '~/Projects/Burrow' : '/srv/app';
      else if (target === '/srv/app') sess.cwd = target;
      else if (target === '..') sess.cwd = '/srv/app';
      else if (subDirs.includes(target.replace(/\/$/, ''))) sess.cwd = '/srv/app/' + target.replace(/\/$/, '');
      else out = `cd: no such file or directory: ${esc(target)}`;
    } else if (cmd === 'ls' || cmd === 'll') {
      const rel = sess.cwd.replace(/^\/srv\/app\/?/, '');
      const folder = appFiles.find(f => f.dir && f.name === rel);
      const list = folder ? (folder.items || remoteSeed[rel] || []) : appFiles;
      out = cmd === 'll'
        ? list.map(f => `${f.dir ? 'drwxr-xr-x' : '-rw-r--r--'}  ${f.size.padStart(8)}  ${esc(f.name)}${f.dir ? '/' : ''}`).join('\n')
        : list.map(f => f.dir ? `<span style="color:${s.p4}">${esc(f.name)}/</span>` : esc(f.name)).join('  ');
    } else if (cmd.startsWith('cat ')) {
      const f = cmd.slice(4).trim();
      if (f === 'VERSION') out = '2.8.4';
      else if (f === 'compose.yaml') out = 'services:\n  api:\n    image: ghcr.io/atlas/api:2.8.4\n    ports: ["127.0.0.1:8080:8080"]\n  worker:\n    image: ghcr.io/atlas/worker:2.8.4';
      else if (f === 'config.toml') out = '[server]\nlisten = "127.0.0.1:8080"\nlog_level = "info"\n[db]\npool_max = 32';
      else out = `cat: ${esc(f)}: No such file or directory`;
    } else if (cmd === 'ps' || cmd === 'docker compose ps') {
      out = `<span style="color:${s.p4};font-weight:600">SERVICE   STATUS                PORT</span>\napi       <span style="color:${s.p2}">Up 12 days (healthy)</span>  8080\nworker    <span style="color:${s.p2}">Up 12 days (healthy)</span>  -\nredis     <span style="color:${s.p2}">Up 18 days (healthy)</span>  6379`;
    } else if (cmd.includes('health')) {
      out = `{\n  <span style="color:${s.p4}">"host"</span>: <span style="color:${s.p2}">"${h.id}"</span>, <span style="color:${s.p4}">"status"</span>: <span style="color:${s.p2}">"healthy"</span>, <span style="color:${s.p4}">"db"</span>: <span style="color:${s.p2}">"ok"</span>, <span style="color:${s.p4}">"cache"</span>: <span style="color:${s.p2}">"ok"</span>\n}`;
    } else if (cmd === 'pg_isready') {
      out = `/var/run/postgresql:5432 - <span style="color:${s.p2}">accepting connections</span>`;
    } else if (cmd.startsWith('df')) {
      out = diskReport(h);
    } else if (cmd.startsWith('free')) {
      if (h.os === 'macos') out = 'zsh: command not found: free';
      else out = '       total   used   available\nMem:   ' + h.memTotal.toFixed(1) + 'G  ' +
        h.memUsed.toFixed(1) + 'G  ' + (h.memTotal-h.memUsed).toFixed(1) + 'G';
    } else if (cmd === 'uptime') {
      out = `${new Date().toTimeString().slice(0, 8)} up ${formatUptime(bSysUptimeSec)},  2 users,  load average: ${h.load}`;
    } else if (cmd === 'hostname') {
      out = esc(h.id);
    } else if (cmd === 'whoami') {
      out = esc(h.ip.split('@')[0]);
    } else if (cmd === 'uname -a') {
      out = h.os === 'macos' ? `Darwin ${h.id} 24.2.0 arm64` : `Linux ${h.id} 6.8.0-87-generic x86_64 GNU/Linux`;
    } else if (cmd === 'top') {
      bCpuSpike = 28;
      out = h.procs.map(([n, pct]) => `${n.padEnd(14)} CPU <span style="color:${s.p3}">${(pct + 6.4).toFixed(1)}%</span>`).join('\n');
    } else {
      out = `zsh: command not found: ${esc(cmd)} (try help / ls / docker compose ps / top / clear)`;
    }
    sess.extra.push({ cmd, out });
    if (sess.extra.length > 24) sess.extra.shift();
    renderPaneOutput(sess);
  }

  // Apply terminal palette, background mode, font, size, and cursor style live
  function applyBScheme(refresh = true) {
    const s = activePalette();
    const fontStack = bTermFont === 'SF Mono'
      ? '"SFMono-Regular", ui-monospace, Menlo, monospace'
      : bTermFont === 'Fira Code'
        ? '"Fira Code", "JetBrains Mono", var(--mono)'
        : '"JetBrains Mono", var(--mono)';

    winEl.dataset.cur = bTermCursor;
    winEl.style.setProperty('--bw-term-font', fontStack);
    winEl.style.setProperty('--bw-term-size', bTermSize + 'px');
    winEl.style.setProperty('--bw-term-line', termLineHeight() + 'px');
    winEl.style.setProperty('--bw-cur-color', s.cur);
    winEl.style.setProperty('--ansi-green',s.p2);
    winEl.style.setProperty('--ansi-yellow',s.p3);
    winEl.style.setProperty('--ansi-blue',s.p4);
    winEl.style.setProperty('--term-bg',s.bg);
    winEl.style.setProperty('--term-fg',s.fg);
    winEl.style.setProperty('--term-title',s.title);
    winEl.style.setProperty('--term-muted',s.muted);
    if (!refresh) return;
    workspace.sessions.forEach(refreshPane);
    if (bView === 'themes') renderSettingsView();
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
    if (approvalDeadline) {
      if (Date.now() >= approvalDeadline) resolveApproval(false, t('审批已过期', 'Request expired'));
      else renderApTimer();
    }
    if ($('#bview-ssh').hidden || desktopFocused() || !bStatsOpen) return;
    if ($('#bs-uptime')) $('#bs-uptime').textContent = formatUptime(bSysUptimeSec);
  }, 1000);

  setInterval(() => {
    if ($('#bview-ssh').hidden || desktopFocused() || !bStatsOpen || workspace.current.host.os === 'macos') return;
    const h = workspace.current.host;
    const v = Math.max(5, Math.min(92, Math.round(h.cpu + bCpuSpike + (Math.random() - 0.5) * 8)));
    if (bCpuSpike > 0) bCpuSpike = Math.max(0, bCpuSpike - 7);
    bWave.push(v); if (bWave.length > 16) bWave.shift();
    $('#bs-cpu').textContent = v; workspace.current.el.querySelector('.cpu').textContent = v + '%';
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

  function sessionChanged(session) {
    syncResponsivePanels();
    if (desktopFocused()) return;
    const h = session.host;
    bCpuSpike = 0;
    $('#bw-fwd-host').textContent = $('#bw-fwd-host').title = h.id;
    const monitored = h.os !== 'macos';
    $('.bw-metrics').hidden = $('.bw-st-live').hidden = !monitored;
    $('#bs-unsupported').hidden = monitored;
    $('#bs-disk-used').textContent = diskUsed(h).toFixed(1) + ' / ' + diskCapacity.toFixed(1) + ' GB';
    $('#bs-kernel').textContent = h.os === 'macos' ? 'Darwin 24.2' : '6.8.0-87-generic';
    $('#bs-arch').textContent = h.os === 'macos' ? 'arm64' : 'x86_64';
    $('#bs-os-tile').outerHTML = osBadge(h.os, true);
    $('#bs-host').textContent = h.id; $('#bs-hostname').textContent = h.id;
    $('#bs-cpu').textContent = h.cpu;
    const [one, ...rest] = h.load.split(' ');
    $('#bs-load-one').textContent = one;
    $('#bs-load-rest').textContent = rest.join(' ');
    $('#bs-mem').textContent = $('#bs-mem-bar').style.width = memoryPercent(h) + '%';
    $('#bs-mem-used').textContent = h.memUsed.toFixed(1) + ' / ' + h.memTotal.toFixed(1) + ' GB';
    $('#bs-mem-free').textContent = t('可用 ', 'Free ') + (h.memTotal-h.memUsed).toFixed(1) + ' GB';
    $('#bs-disk').textContent = h.disk + '%'; $('#bs-disk-bar').style.width = h.disk + '%';
    $('#bs-down').textContent = h.downMb.toFixed(1) + ' MB/s';
    $('#bs-up').textContent = h.upKb >= 1000 ? (h.upKb / 1000).toFixed(1) + ' MB/s' : h.upKb + '.0 KB/s';
    $('#bs-os-name').textContent = h.osName;
    $('#bs-sys-up').textContent = t('运行 19 天 0 小时', 'Up 19d 0h');
    $('#bs-uptime').textContent = formatUptime(bSysUptimeSec);
    $('#bs-procs').innerHTML = h.procs.map(([n, pct]) => `<div class="bw-proc-row"><i class="bw-proc-bg" style="width:${Math.min(100, pct)}%"></i><span>${n}</span><span style="color:var(--bw-ink);font-weight:560">${pct.toFixed(1)}%</span></div>`).join('');
    bWave = bWave.map(() => Math.max(5, h.cpu + Math.round((Math.random() - 0.5) * 10)));
    drawBWave();
    $('#bs-peak').textContent = t('峰值 ', 'Peak ') + Math.max(...bWave) + '%';
    drawBNetWave();
    renderBFwds();
  }

  // Rules are saved with the host. A listener lasts only until its last SSH session closes.
  function onSessionsChanged(sessions) {
    const connected = new Set(sessions.map(s => s.host));
    for (const [host, rules] of hostForwards) {
      if (connected.has(host)) continue;
      if (host.temporary) hostForwards.delete(host);
      else rules.forEach(rule => { rule.on = false; });
    }
  }

  function portBusy(port) {
    if (bMcpOn && mcpPort === port) return true;
    const local = '127.0.0.1:' + port;
    return [...hostForwards.values()].some(rules => rules.some(rule => rule.on && rule.local === local));
  }

  function renderBFwds() {
    if (desktopFocused()) return;
    const host = workspace.current.host;
    if (!hostForwards.has(host)) hostForwards.set(host, []);
    const bFwds = hostForwards.get(host);
    setDockRows($('#bw-fwd-card'), bFwds.length);
    const run = bFwds.filter(f => f.on).length;
    $('#bw-fwd-cnt').textContent = t(`${run} 条运行`, `${run} active`);
    $('#bw-fwd-rows').innerHTML = bFwds.map((f, i) => {
      const kind = en ? f.kindEn : f.kindZh;
      const remote = f.remote || (en ? f.remoteEn : f.remoteZh);
      const note = en ? f.noteEn : f.noteZh;
      return `<div class="bw-fwd-row">` +
        `<div class="bw-fwd-name"><strong>${esc(f.name)}</strong><span class="bw-fwd-sub">${kind}</span></div>` +
        `<code class="bw-fwd-local">${f.local}</code>` +
        `<div class="bw-fwd-remote"><code style="color:var(--bw-ink)">${esc(remote)}</code>${note ? `<span class="bw-fwd-sub" style="color:var(--bw-green-txt)">${note}</span>` : ''}</div>` +
        `<button class="bw-fwd-pill ${f.on ? 'on' : 'off'}" data-bfwd="${i}">● ${f.on ? t('监听中', 'Listening') : t('已停止', 'Stopped')}</button>` +
        `<div class="bw-fwd-acts">` +
          `<button class="bw-fwd-ibtn" data-fwd-copy="${i}" title="${t('复制本地地址', 'Copy local address')}">${bIcon('copy', 'xs')}</button>` +
          `<button class="bw-fwd-ibtn" data-fwd-probe="${i}" ${f.remote ? '' : 'disabled'} title="${t('探测目标可达性', 'Probe reachability')}">${bIcon('activity', 'xs')}</button>` +
          `<button class="bw-fwd-ibtn" data-bfwd="${i}" title="${f.on ? t('停止', 'Stop') : t('启动', 'Start')}">${bIcon(f.on ? 'pause' : 'play', 'xs')}</button>` +
          `<button class="bw-fwd-ibtn" data-fwd-more="${i}" aria-haspopup="menu" title="${t('更多','More')}">${bIcon('ellipsis','sm')}</button>` +
        `</div></div>`;
    }).join('');
    if (!bFwds.length) $('#bw-fwd-rows').innerHTML = `<div class="bw-no-rules">${t('暂无转发规则','No port forwards')}</div>`;
    all('[data-fwd-more]').forEach(b => b.onclick = () => {
      const index = Number(b.dataset.fwdMore);
      const menu = showPopup(b, `<button data-delete>${bIcon('trash')}${t('删除规则','Delete rule')}</button>`);
      menu.firstChild.onclick = () => { bFwds.splice(index,1); renderBFwds(); };
    });
    all('[data-bfwd]').forEach(b => b.onclick = () => {
      const item = bFwds[Number(b.dataset.bfwd)];
      if (!item.on && portBusy(Number(item.local.split(':').pop()))) {
        showBToast(t('本地端口已被占用','Local port is in use'));
        return;
      }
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
  $('#bw-fwd-add').onclick = function addForward() {
    const list = hostForwards.get(workspace.current.host);
    const preset = bExtraFwds.find(item => !list.some(f => f.local === item.local));
    const form = openDemoDialog(t('新建端口转发','New port forward'), `
      <label>${t('名称','Name')}<input name="name" maxlength="32" value="${preset?.name || ''}" required></label>
      <label>${t('本地端口','Local port')}<input name="port" type="number" min="1024" max="65535" value="${preset?.local.split(':').pop() || ''}" required></label>
      <label>${t('目标地址','Destination')}<input name="remote" maxlength="90" value="${preset?.remote || ''}" placeholder="localhost:3000" required></label>`,
      t('保存并启动','Save and start'), data => {
        const local = '127.0.0.1:' + Number(data.get('port'));
        if (portBusy(Number(data.get('port'))) || list.some(item => item.local === local)) {
          form.elements.port.setCustomValidity(t('本地端口已被占用','Local port is in use'));
          form.reportValidity();
          return false;
        }
        list.push({name:data.get('name'),kindZh:'本地转发',kindEn:'Local forward',local,remote:data.get('remote'),on:true});
        renderBFwds();
        $('#bw-fwd-rows').scrollTop = $('#bw-fwd-rows').scrollHeight;
      }, { reopen:addForward });
    form.elements.port.oninput = () => form.elements.port.setCustomValidity('');
  };

  // Files View. Tabs share the local tree and the remote tree for the same site.
  function newFolder(name, items = []) {
    return { name, items, dir: true, ico: 'folder', bytes: 0, size: '—', dateZh: '刚刚', dateEn: 'Just now' };
  }
  function fileTree(fs, path) {
    let children = fs[''];
    children.forEach(f => { if (f.dir) f.items = fs[f.name] ||= []; });
    const chain = [];
    for (const name of path.reverse()) {
      chain.unshift(newFolder(name, children));
      children = [chain[0]];
    }
    return chain;
  }
  let localRoot = fileTree(localFs, ['Users', 'demo', 'Projects', 'atlas']);
  const remoteSeed = structuredClone(remoteFs);
  const fileRoots = new Map();
  const fileSessions = new Map();
  const fileSides = ['local', 'remote'];
  const fileColumns = {
    name: ['名称', 'Name'], size: ['大小', 'Size'], date: ['修改时间', 'Modified'],
    mode: ['权限', 'Permissions'], owner: ['所有者', 'Owner']
  };
  let fileGroups = hostGroups.map(g => ({ ...g, items: [...g.items], open: true }));
  let selectedSite;
  const fileGrid = $('.bw-fp-grid'), fileDock = $('.bw-dock');
  // Keep the toolbar, column headers, one file and the status bar above the queue.
  const fileMinHeight = metric('size-file-toolbar') + metric('size-list-row') + metric('size-file-row') + metric('size-status-bar');
  fileDock.parentElement.style.setProperty('--min-pane-h', fileMinHeight + 'px');
  const blankFiles = document.createElement('button');
  blankFiles.className = 'bw-card bw-empty-files';
  blankFiles.onclick = () => $('#bw-add-ftab').click();
  fileGrid.before(blankFiles);
  const recoverFiles = document.createElement('button');
  recoverFiles.className = 'bw-btn-ctrl';
  $('#bq-speed').before(recoverFiles);
  let queueFilter = 'total', dragEntry, conflictMode, transferId, fileTabId, transfersStarted;
  const folderPath = path => path.map(d => d.name).filter(Boolean).map(name => '/' + name).join('');
  const filePane = path => ({ path, history: [path], index: 0, sort: 'name', asc: true, query: '', search: false, selection: new Set() });
  const fileSession = () => fileSessions.get(bFileSite);
  const fileHost = id => fileGroups.flatMap(group => group.items).find(host => host.id === id);
  function remoteRoot(site) {
    if (!fileRoots.has(site)) {
      const fs = site === 'atlas-api' ? remoteFs : structuredClone(remoteSeed);
      fileRoots.set(site, fileTree(fs, ['', 'srv', 'app']));
    }
    return fileRoots.get(site);
  }
  function filesForHost(site) {
    return remoteRoot(site).at(-1).items;
  }
  // History, captured route and transfer queue belong to a single tab.
  function createFileSession(id, site, host) {
    const remote = filePane(remoteRoot(site));
    const session = { id, site, host, gatewayRoute: captureRoute(host), local: filePane(localRoot), remote, queue: [] };
    fileSessions.set(id, session);
    return session;
  }
  function resetFileSessions() {
    fileRoots.clear();
    fileSessions.clear();
    fileTabId = transferId = 0;
    queueFilter = 'total';
    conflictMode = 'ask';
    transfersStarted = false;
    for (const site of bFileTabs) createFileSession(site, site, fileHost(site));
    const sample = fileSession();
    const remote = sample.remote.path;
    const upload = (name, folder) => makeTransfer('local', localRoot, localFs[''].find(f => f.name === name),
      [...remote, remoteFs[''].find(f => f.name === folder)]);
    sample.queue = [
      { ...upload('atlas-api.tar.gz', 'releases'), loaded: 304 * 1048576, elapsed: 30, state: 'running' },
      { ...upload('web-dist.zip', 'public'), loaded: 24 * 1048576, state: 'paused' },
      { ...makeTransfer('remote', remote, remoteFs[''].find(f => f.name === 'compose.yaml'), localRoot), state: 'done', elapsed: 1, doneAt: '09:39:55' }
    ];
  }
  function showFileWorkspace() {
    if (!transfersStarted) {
      transfersStarted = true;
      for (const task of transferTasks()) if (task.state === 'running') task.lastTick = performance.now();
    }
    renderBFiles();
    renderBQueue();
  }
  function activateFileTab(id) {
    bFileSite = id;
    selectedSite = fileSession()?.site;
    renderTitleTabs(bView === 'files');
    renderBFiles();
    renderBQueue();
  }
  function selectFileSite(site, host = fileHost(site)) {
    if (!canConnect(host)) return false;
    const id = site + ':' + ++fileTabId;
    createFileSession(id, site, host);
    bFileTabs.push(id);
    activateFileTab(id);
    return true;
  }
  function disconnectFileRoutes(predicate) {
    for (const [id, session] of fileSessions) if (predicate(session)) fileSessions.delete(id);
    bFileTabs = bFileTabs.filter(id => fileSessions.has(id));
    scheduleTransfers();
    activateFileTab(fileSession()?.id || bFileTabs[0]);
  }
  const detachedTransfers = () => [...fileSessions.values()].filter(session => !bFileTabs.includes(session.id) && session.queue.length);
  recoverFiles.onclick = () => {
    // Closing a tab detaches the queue, it does not create a new connection.
    const recovered = detachedTransfers();
    if (!recovered.length) return;
    bFileTabs.push(...recovered.map(session => session.id));
    activateFileTab(recovered[0].id);
  };

  function renderFileSites() {
    const q = bFileQuery.trim().toLowerCase();
    $('#bw-file-sites').innerHTML = fileGroups.map((g, gi) => {
      const filtered = g.items.filter(h => [h.id, h.ip, g.name, g.nameEn].some(s => s.toLowerCase().includes(q)));
      if (!filtered.length) return '';
      const open = !!q || g.open;
      const rows = filtered.map(h => `<button class="bw-host-row" data-fsite="${h.id}" aria-selected="${h.id === selectedSite}" title="${t('双击连接', 'Double-click to connect')}">
        <span class="bw-os-tile">${bIcon('folder')}${bIcon('lock', 'xs')}</span><span class="bw-host-meta"><span class="bw-host-name">${esc(h.id)}</span><span class="bw-host-sub">${esc(h.ip)}</span></span></button>`).join('');
      return `<button class="bw-grp-btn${open ? '' : ' is-closed'}" data-fgfold="${gi}" aria-expanded="${open}">${bIcon('chevron-down', 'xs')}${t(g.name, g.nameEn)}<span class="bw-grp-cnt">${filtered.length}</span></button>
        <div class="bw-host-items${open ? '' : ' folded'}"${open ? '' : ' inert'}><div>${rows}</div></div>`;
    }).join('');
    all('[data-fgfold]').forEach(b => b.onclick = () => {
      const group = fileGroups[Number(b.dataset.fgfold)];
      const list = b.nextElementSibling;
      group.open = list.inert;
      list.classList.toggle('folded', !group.open);
      list.inert = !group.open;
      b.classList.toggle('is-closed', !group.open);
      b.setAttribute('aria-expanded', String(group.open));
    });
    all('[data-fsite]').forEach(b => b.onclick = e => {
      selectedSite = b.dataset.fsite;
      all('[data-fsite]').forEach(row => row.setAttribute('aria-selected', String(row === b)));
      if (!e.detail || e.detail === 2 || mqCoarsePointer.matches) selectFileSite(selectedSite);
    });
  }
  $('#bw-file-search').oninput = e => { bFileQuery = e.target.value; renderFileSites(); };
  $('#bw-add-site').onclick = function addSite() {
    const form = openDemoDialog(t('新建站点', 'New site'), `
      <small>${t('模拟 SFTP 站点，仅在本页可用。', 'Simulated SFTP site available only on this page.')}</small>
      <label>${t('名称', 'Name')}<input name="site" value="demo-sftp" required pattern="[a-zA-Z0-9_.\\-]{1,36}"></label>
      <label>${t('主机', 'Host')}<input name="host" value="192.0.2.52" required pattern="[a-zA-Z0-9_.\\-]{1,64}"></label>`,
      t('保存并连接', 'Save and connect'), data => {
        const id = data.get('site');
        if ([...remoteGroups, ...fileGroups].some(group => group.items.some(h => h.id.toLowerCase() === id.toLowerCase()))) {
          form.elements.site.setCustomValidity(t('站点名称已存在', 'That site name already exists'));
          form.reportValidity();
          return false;
        }
        const host = { id, ip: 'deploy@' + data.get('host') };
        if (!selectFileSite(id, host)) return false;
        fileGroups[0].items.push(host);
        fileGroups[0].open = true;
        $('#bw-file-search').value = bFileQuery = '';
        renderFileSites();
      }, { reopen:addSite });
    form.elements.site.oninput = () => form.elements.site.setCustomValidity('');
  };

  function focusFiles(side) {
    for (const s of fileSides) $('#bf-card-' + s).classList.toggle('active', s === side);
  }
  function navigateFiles(side, path, index) {
    const pane = fileSession()[side];
    if (index == null) {
      pane.history.splice(pane.index + 1, Infinity, path);
      pane.index++;
    } else pane.index = index;
    Object.assign(pane, { path, selected: null, anchor: null, query: '', search: false, scroll: 0 });
    pane.selection.clear();
    focusFiles(side);
    renderFilePane(side);
    const list = $('#bw-' + side + '-list');
    list.scrollTop = 0;
    list.focus({preventScroll: true});
  }
  function selectEntry(side, entry, reveal = false, event = {}) {
    const pane = fileSession()[side];
    const toggle = event.ctrlKey || event.metaKey;
    if (!toggle || !entry) pane.selection.clear();
    if (entry && event.shiftKey && pane.rows.includes(pane.anchor)) {
      const a = pane.rows.indexOf(pane.anchor), b = pane.rows.indexOf(entry);
      for (let i = Math.min(a, b); i <= Math.max(a, b); i++) pane.selection.add(pane.rows[i]);
    } else {
      pane.anchor = entry;
      if (entry && !(toggle && pane.selection.delete(entry))) pane.selection.add(entry);
    }
    pane.selected = pane.selection.has(entry) ? entry : [...pane.selection].at(-1);
    updateFileSelection(side, reveal);
  }
  function updateFileSelection(side, reveal = false) {
    const pane = fileSession()[side];
    const list = $('#bw-' + side + '-list');
    list.querySelectorAll('[data-frow]').forEach((el, i) => {
      el.setAttribute('aria-selected', String(pane.selection.has(pane.rows[i])));
      if (reveal && pane.rows[i] === pane.selected) el.scrollIntoView({ block: 'nearest' });
    });
    const count = t(`${pane.rows.length} 项`, `${pane.rows.length} items`);
    const n = pane.selection.size;
    const bytes = [...pane.selection].reduce((sum, f) => sum + f.bytes, 0);
    const selected = n ? t(` · 已选择 ${n} 项`, ` · ${n} selected`) + (bytes ? ' · ' + fmtBytes(bytes) : '') : '';
    const source = side === 'local' ? bIcon('laptop') + '<strong>' + t('本机', 'Local') + '</strong>' : bIcon('lock');
    $('#bf-' + side + '-foot').innerHTML = source + esc(count + selected);
  }
  function renderFilePane(side) {
    const pane = fileSession()[side];
    const { path, history, index, sort, asc, query, search } = pane;
    const local = side === 'local';
    const card = $('#bf-card-' + side);
    const input = card.querySelector('input');
    input.value = query;
    const searching = search || !!query;
    card.classList.toggle('searching', searching);
    const toggle = $('#bf-' + side + '-search');
    toggle.setAttribute('aria-expanded', String(searching));
    toggle.title = searching ? t('关闭搜索', 'Close search') : t('搜索当前文件夹', 'Search current folder');
    $('#bf-' + side + '-back').disabled = index === 0;
    $('#bf-' + side + '-fwd').disabled = index === history.length - 1;
    const crumbs = $('#bw-' + side + '-crumb');
    crumbs.innerHTML = bIcon(local ? 'laptop' : 'server', 'sm') + path.map((part, i) =>
      (i ? bIcon('chevron-right', 'xs') : '') + `<button>${esc(part.name || fileSession().site)}</button>`).join('');
    crumbs.querySelectorAll('button').forEach((b, i) => b.onclick = () => {
      if (i + 1 < path.length) navigateFiles(side, path.slice(0, i + 1));
    });
    crumbs.scrollLeft = crumbs.scrollWidth;
    const owner = local ? 'demo' : fileSession().host?.ip.split('@')[0] || 'deploy';
    const mode = f => f.dir ? 'drwxr-xr-x' : '-rw-r--r--';
    const value = f => ({ name: f.name, size: f.bytes, date: f.dateEn, mode: mode(f), owner })[sort];
    pane.rows = path.at(-1).items.filter(f => f.name.toLowerCase().includes(query.trim().toLowerCase()));
    pane.rows.sort((a, b) => {
      if (a.dir !== b.dir) return a.dir ? -1 : 1;
      return String(value(a)).localeCompare(String(value(b)), 'en', { numeric: true }) * (asc ? 1 : -1);
    });
    const head = $('#bf-' + side + '-head');
    head.innerHTML = Object.entries(fileColumns).map(([key, label]) =>
      `<button data-fsort="${side}:${key}">${t(...label)}${sort === key ? bIcon('chevron-down', 'xs') : ''}</button>`).join('');
    head.classList.toggle('asc', asc);
    head.querySelectorAll('button').forEach(b => b.onclick = () => {
      const key = b.dataset.fsort.split(':')[1];
      pane.asc = sort !== key || !asc;
      pane.sort = key;
      renderFilePane(side);
    });
    const list = $('#bw-' + side + '-list');
    list.innerHTML = pane.rows.map((f, i) =>
      `<div class="bw-ftbl-row" data-frow="${i}" draggable="true" role="option">
        <span class="bw-fname${f.dir ? ' folder' : ''}">${bIcon(f.ico)}<span>${esc(f.name)}</span></span>
        <span>${f.size}</span><span>${t(f.dateZh, f.dateEn)}</span><span class="mono">${mode(f)}</span><span>${esc(owner)}</span>
        <button class="bw-row-act" data-fxfer title="${local ? t('上传', 'Upload') : t('下载', 'Download')}">${bIcon(local ? 'upload' : 'download', 'sm')}</button>
      </div>`).join('') || `<div class="bw-files-empty">${query.trim() && path.at(-1).items.length ? t('筛选无结果', 'No matching results') : t('此文件夹为空', 'This folder is empty')}</div>`;
    for (const item of pane.selection) if (!pane.rows.includes(item)) pane.selection.delete(item);
    if (!pane.selection.has(pane.selected)) pane.selected = [...pane.selection].at(-1);
    list.scrollTop = pane.scroll || 0;
    updateFileSelection(side);
  }
  function renderBFiles() {
    renderFileSites();
    const empty = !fileSession();
    blankFiles.hidden = !empty;
    blankFiles.innerHTML = bIcon('plus', 'lg') + t('新建文件连接', 'New file connection');
    fileGrid.hidden = $('#bf-resize').hidden = empty;
    if (!empty) fileSides.forEach(renderFilePane);
  }

  function fileAction(side, action) {
    const { path, selected, selection } = fileSession()[side];
    const items = path.at(-1).items;
    const transfer = side === 'local' ? t('上传', 'Upload') : t('下载', 'Download');
    if (action === 'transfer') return enqueueTransfer(side, [...selection]);
    if (action === 'copy') return copyText(folderPath(path) + '/' + selected.name);
    const preview = action === 'preview', upload = action === 'upload';
    const title = preview ? selected.name : upload ? t('上传文件', 'Upload files') :
      action === 'mkdir' ? t('新建文件夹', 'New folder') : t('重命名', 'Rename');
    const files = fileSession().local.path.at(-1).items.filter(f => !f.dir);
    if (upload && !files.length) return showBToast(t('当前本地目录没有文件', 'No files in the current local folder'));
    const value = preview ? `<p>${esc(folderPath(path))} · ${selected.size} · ${t(selected.dateZh, selected.dateEn)}</p>` :
      upload ? `<label>${t('本地文件', 'Local file')}<select>${files.map(f => `<option>${esc(f.name)}</option>`).join('')}</select></label>` :
      `<label>${t('名称', 'Name')}<input type="text" required autocomplete="off" maxlength="120"></label>`;
    const submit = preview ? transfer : upload ? t('上传', 'Upload') : t('确定', 'OK');
    const form = openDemoDialog(title, value, submit, () => {
      if (preview || upload) {
        closeDemoDialog();
        if (preview) enqueueTransfer(side, [selected]);
        else enqueueTransfer('local', [files[control.selectedIndex]]);
        return false;
      } else {
        const name = control.value.trim();
        if (!name || name.includes('/') || ['.', '..'].includes(name) || items.some(f => f.name === name && !(action === 'rename' && f === selected))) {
          control.setCustomValidity(t('名称无效或已存在', 'Invalid or duplicate name'));
          control.reportValidity();
          return false;
        }
        const entry = action === 'mkdir' ? newFolder(name) : selected;
        if (action === 'mkdir') items.push(entry);
        else entry.name = name;
        fileSession()[side].query = '';
        renderFilePane(side);
        selectEntry(side, entry, true);
      }
    }, { reopen:() => fileAction(side, action) });
    const control = form.querySelector('input,select');
    if (!upload && !preview) {
      control.value = action === 'mkdir' ? title : selected.name;
      control.oninput = () => control.setCustomValidity('');
      control.select();
    }
  }
  function showFileMenu(side, anchor) {
    const count = fileSession()[side].selection.size;
    const actions = [
      ['transfer', side === 'local' ? 'upload' : 'download', side === 'local' ? t('上传所选项目', 'Upload selection') : t('下载所选项目', 'Download selection')],
      ['mkdir', 'folder-plus', t('新建文件夹', 'New folder')],
      ['rename', 'pencil', t('重命名', 'Rename')],
      ['copy', 'copy', t('复制路径', 'Copy path')]
    ];
    const fileMenu = showPopup(anchor, actions.map(([key, icon, label]) => {
      const available = key === 'mkdir' || (key === 'transfer' ? count > 0 : count === 1);
      return `<button data-file-action="${key}" ${available ? '' : 'disabled'}>${bIcon(icon)}${label}</button>`;
    }).join(''));
    fileMenu.querySelectorAll('button').forEach(b => b.onclick = () => fileAction(side, b.dataset.fileAction));
  }
  $('#bview-files').addEventListener('keydown', e => {
    if ((e.metaKey || e.ctrlKey) && e.shiftKey && e.key.toLowerCase() === 'l') {
      e.preventDefault();
      $('#bf-toggle-local').click();
    }
  });
  for (const side of fileSides) {
    const card = $('#bf-card-' + side), list = $('#bw-' + side + '-list');
    const input = card.querySelector('input');
    const btn = key => $('#bf-' + side + '-' + key);
    const pane = () => fileSession()[side];
    const entryAt = target => pane().rows[target.closest('[data-frow]')?.dataset.frow];
    list.setAttribute('aria-multiselectable', 'true');
    list.onscroll = () => {
      if (fileSession() && list.clientHeight) pane().scroll = list.scrollTop;
    };
    const open = entry => {
      if (entry.dir) navigateFiles(side, [...pane().path, entry]);
      else fileAction(side, 'preview');
    };
    card.onpointerdown = card.onfocusin = () => focusFiles(side);
    for (const [key, delta] of [['back', -1], ['fwd', 1]]) btn(key).onclick = () => {
      const index = pane().index + delta;
      navigateFiles(side, pane().history[index], index);
    };
    btn('search').onclick = () => {
      pane().search = !pane().search && !pane().query;
      pane().query = '';
      renderFilePane(side);
      (pane().search ? input : list).focus({preventScroll: true});
    };
    input.oninput = () => {
      Object.assign(pane(), { search: true, query: input.value, scroll: 0 });
      renderFilePane(side);
    };
    input.onkeydown = e => {
      if (e.key !== 'Escape') return;
      e.preventDefault();
      e.stopPropagation();
      pane().search = false;
      pane().query = '';
      renderFilePane(side);
      list.focus({preventScroll: true});
    };
    btn('mkdir').onclick = () => fileAction(side, 'mkdir');
    btn('refresh').onclick = () => {
      if (!reducedMotion.matches) btn('refresh').firstElementChild.animate({transform: ['rotate(0)', 'rotate(360deg)']}, 320);
      renderFilePane(side);
    };
    btn('more').onclick = () => showFileMenu(side, btn('more'));
    list.onclick = e => {
      const entry = entryAt(e.target);
      if (e.target.closest('[data-fxfer]')) {
        if (!pane().selection.has(entry)) selectEntry(side, entry);
        return fileAction(side, 'transfer');
      }
      selectEntry(side, entry, false, e);
      list.focus({preventScroll: true});
      if (entry && mqCoarsePointer.matches && !e.ctrlKey && !e.metaKey && !e.shiftKey) open(entry);
    };
    list.ondblclick = e => {
      const entry = entryAt(e.target);
      if (entry && !e.target.closest('[data-fxfer]')) open(entry);
    };
    list.oncontextmenu = e => {
      e.preventDefault();
      const entry = entryAt(e.target);
      if (!pane().selection.has(entry)) selectEntry(side, entry);
      showFileMenu(side, e.target.closest('[data-frow]') || btn('more'));
    };
    list.onkeydown = e => {
      if (e.target !== list) return;
      const { rows, selected } = pane();
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'a') {
        pane().selection = new Set(rows);
        pane().anchor = rows[0];
        pane().selected = rows.at(-1);
        updateFileSelection(side);
      } else if (e.key === 'Tab' && e.shiftKey === (side === 'remote') && !fileGrid.classList.contains('local-closed')) {
        const other = side === 'local' ? 'remote' : 'local';
        $('#bw-' + other + '-list').focus({preventScroll: true});
      } else if (e.key === 'ArrowUp' || e.key === 'ArrowDown') {
        const index = Math.max(0, Math.min(rows.length - 1, rows.indexOf(selected) + (e.key === 'ArrowUp' ? -1 : 1)));
        selectEntry(side, rows[index], true, e);
      } else if (selected && e.key === 'Enter') open(selected);
      else if (selected && e.key === ' ') fileAction(side, 'preview');
      else if ((e.metaKey || e.altKey) && e.key === 'ArrowLeft') btn('back').click();
      else if ((e.metaKey || e.altKey) && e.key === 'ArrowRight') btn('fwd').click();
      else return;
      e.preventDefault();
    };
    list.ondragstart = e => {
      const entry = entryAt(e.target);
      if (!pane().selection.has(entry)) selectEntry(side, entry);
      dragEntry = { side, entries: [...pane().selection] };
      e.dataTransfer.effectAllowed = 'copy';
      e.dataTransfer.setData('text/plain', entry.name);
    };
    card.ondragover = e => {
      if (!dragEntry || dragEntry.side === side) return;
      e.preventDefault();
      card.classList.add('drop');
      const folder = entryAt(e.target)?.dir && e.target.closest('[data-frow]');
      card.querySelector('.drop')?.classList.remove('drop');
      if (folder) folder.classList.add('drop');
    };
    card.ondragleave = e => { if (!card.contains(e.relatedTarget)) card.classList.remove('drop'); };
    card.ondrop = e => {
      e.preventDefault();
      if (!dragEntry || dragEntry.side === side) return;
      const entry = entryAt(e.target);
      enqueueTransfer(dragEntry.side, dragEntry.entries, entry?.dir ? [...pane().path, entry] : pane().path);
    };
    list.ondragend = () => { dragEntry = null; all('#bview-files .drop').forEach(el => el.classList.remove('drop')); };
  }
  $('#bf-remote-upload').onclick = () => fileAction('remote', 'upload');
  const minLocal = metric('size-pane-min-local'), minRemote = metric('size-pane-min-remote');
  const toggleLocal = $('#bf-toggle-local');
  let localOpen = true;
  function syncLocalPane() {
    // A temporary lack of room must not change the user's local-pane preference.
    const narrow = fileGrid.clientWidth > 0 && fileGrid.clientWidth < minLocal + gutter + minRemote;
    const closed = narrow || !localOpen;
    fileGrid.classList.toggle('local-closed', closed);
    toggleLocal.disabled = narrow;
    toggleLocal.setAttribute('aria-expanded', String(!closed));
    $('#bf-card-local').inert = $('#bf-split').inert = closed;
    if (closed) focusFiles('remote');
  }
  toggleLocal.onclick = () => { localOpen = !localOpen; syncLocalPane(); };
  new ResizeObserver(syncLocalPane).observe(fileGrid);

  bindDockResize($('#bf-resize'), fileDock);
  const fileSplit = $('#bf-split'), localCard = $('#bf-card-local');
  function resizeLocal(width) {
    const size = fileGrid.clientWidth;
    const next = Math.max(minLocal, Math.min(size - gutter - minRemote, Math.round(width)));
    if (next === localCard.offsetWidth) return;
    fileGrid.style.setProperty('--file-split', ((next + gutter / 2) / size * 100) + '%');
  }
  fileSplit.ondblclick = () => fileGrid.style.removeProperty('--file-split');
  fileSplit.onpointerdown = e => {
    beginResize(e);
    const start = localPoint(e).x, initial = localCard.offsetWidth;
    fileSplit.onpointermove = ev => resizeLocal(initial + localPoint(ev).x - start);
    fileSplit.onlostpointercapture = () => { fileSplit.onpointermove = null; };
  };
  fileSplit.onkeydown = e => {
    if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return;
    e.preventDefault();
    resizeLocal(localCard.offsetWidth + (e.key === 'ArrowLeft' ? -resizeStep : resizeStep));
  };

  function makeTransfer(side, source, file, target) {
    const path = folderPath(source) + '/' + file.name + ' → ' + folderPath(target) + '/' + file.name;
    const size = f => f.dir ? f.items.reduce((n, item) => n + size(item), 0) : f.bytes;
    return { id: ++transferId, side, file: structuredClone(file), target, path, bytes: size(file),
      loaded: 0, elapsed: 0, state: 'queued', speed: 10 * 1048576 };
  }
  const transferTasks = () => [...fileSessions.values()].flatMap(session => session.queue);
  function scheduleTransfers() {
    const tasks = transferTasks().sort((a, b) => a.id - b.id);
    let free = bSetMaxConc;
    for (const task of tasks) {
      if (task.state !== 'running') continue;
      if (free) free--;
      else task.state = 'queued';
    }
    for (const task of tasks) {
      if (!free) break;
      if (task.state !== 'queued') continue;
      task.state = 'running';
      task.lastTick = performance.now();
      free--;
    }
  }
  function keepBoth(file, names) {
    const dot = file.name.lastIndexOf('.');
    const ext = !file.dir && dot > 0 ? file.name.slice(dot) : '';
    const stem = file.name.slice(0, file.name.length - ext.length);
    let i = 1;
    do {
      file.name = stem + ' (' + i++ + ')' + ext;
    } while (names.has(file.name));
  }
  function askFileConflict(task, canReplace, answer) {
    const merge = task.file.dir;
    const overwrite = merge ? t('合并文件夹', 'Merge folders') : t('覆盖', 'Replace');
    const prompt = openDemoDialog(t('已存在同名项目', 'An item with this name already exists'),
      `<div class="bf-conflict-details"><strong>${esc(task.file.name)}</strong><small>${t('目标', 'Destination')} · ${esc(folderPath(task.target))}</small></div>
       <label class="bf-apply-all"><input type="checkbox">${t('对本批所有重名项应用', 'Apply to all conflicts in this batch')}</label>`,
      overwrite, () => choose('overwrite'), {compact:'host', reopen:() => askFileConflict(task, canReplace, answer)});
    const choose = action => {
      const repeat = prompt.querySelector('input').checked;
      closeDemoDialog();
      answer(action, repeat);
      return false;
    };
    const submit = prompt.querySelector('[type=submit]');
    submit.disabled = !canReplace;
    for (const [key, label] of [['skip', t('跳过', 'Skip')], ['rename', t('保留两者', 'Keep both')]]) {
      const button = document.createElement('button');
      button.type = 'button';
      button.className = 'bw-btn-ctrl';
      button.textContent = label;
      button.onclick = () => choose(key);
      submit.before(button);
    }
  }
  function enqueueTransfer(side, files, target) {
    const session = fileSession();
    if (side === 'remote' && fileGrid.classList.contains('local-closed')) $('#bf-toggle-local').click();
    const destination = target || (side === 'local' ? session.remote.path : session.local.path);
    const folder = destination.at(-1);
    const pending = files.map(file => makeTransfer(side, session[side].path, file, destination));
    const names = new Set(folder.items.map(file => file.name));
    for (const task of transferTasks()) {
      if (task.state !== 'done' && task.target.at(-1) === folder) names.add(task.file.name);
    }
    let rule = conflictMode;
    const batch = [];
    function prepare() {
      while (pending.length) {
        const task = pending.shift();
        const file = task.file;
        if (names.has(file.name)) {
          const existing = folder.items.find(f => f.name === file.name);
          const replace = existing && existing.dir === file.dir;
          if (rule === 'ask' || (rule === 'overwrite' && !replace)) {
            askFileConflict(task, replace, (action, repeat) => {
              if (repeat) rule = action;
              resolve(task, action);
              prepare();
            });
            return;
          }
          resolve(task, rule);
        } else resolve(task, 'add');
      }
      if (!batch.length) return showBToast(t('已跳过重名项目', 'Skipped existing items'));
      session.queue.unshift(...batch);
      queueFilter = 'total';
      if (fileDock.classList.contains('collapsed')) $('#bq-collapse').click();
      scheduleTransfers();
      renderBQueue();
      $('#bw-queue-list').scrollTop = 0;
    }
    function resolve(task, action) {
      if (action === 'skip') return;
      if (action === 'rename') {
        keepBoth(task.file, names);
        task.path = task.path.slice(0, task.path.lastIndexOf('/') + 1) + task.file.name;
      }
      task.overwrite = action === 'overwrite';
      names.add(task.file.name);
      batch.push(task);
    }
    prepare();
  }
  function mergeFile(folder, file) {
    const existing = folder.items.find(f => f.name === file.name);
    if (!existing) folder.items.push(file);
    else if (existing.dir && file.dir) file.items.forEach(child => mergeFile(existing, child));
    else if (!existing.dir && !file.dir) Object.assign(existing, file);
    else {
      keepBoth(file, new Set(folder.items.map(f => f.name)));
      folder.items.push(file);
    }
  }
  function completeTransfer(task) {
    task.state = 'done';
    task.doneAt = new Date().toTimeString().slice(0, 8);
    const folder = task.target.at(-1);
    const file = { ...task.file, dateZh: '刚刚', dateEn: 'Just now' };
    if (!task.overwrite && folder.items.some(item => item.name === file.name)) {
      keepBoth(file, new Set(folder.items.map(item => item.name)));
      task.path = task.path.slice(0, task.path.lastIndexOf('/') + 1) + file.name;
    }
    mergeFile(folder, file);
    task.file.name = file.name;
  }
  function remaining(bytes, speed) {
    if (!speed) return t('剩余 —', 'Remaining —');
    const sec = Math.ceil(bytes / speed);
    const clock = [Math.floor(sec / 60), sec % 60].map(n => String(n).padStart(2, '0')).join(':');
    return t('剩余约 ' + clock, '~' + clock + ' left');
  }
  const syncFileFilter = () => moveGlide('.bw-filters', '#bq-glide');
  new ResizeObserver(syncFileFilter).observe($('.bw-filters'));
  function renderBQueue(progressOnly = false) {
    const queue = fileSession()?.queue || [];
    const active = queue.filter(q => q.state !== 'done');
    const running = active.filter(q => q.state === 'running');
    const speed = running.reduce((sum, q) => sum + q.speed, 0);
    const left = active.filter(q => q.state !== 'paused').reduce((sum, q) => sum + q.bytes - q.loaded, 0);
    $('#bq-speed').textContent = active.length ? t('总速度 ', 'Total ') + fmtBytes(speed) + '/s · ' + remaining(left, speed) : '';
    // Keep controls and progress bars mounted while bytes advance.
    if (progressOnly) {
      for (const task of running) {
        const row = $('#bq-row-' + task.id);
        if (row) updateTransfer(row, task);
      }
      return;
    }
    const detached = detachedTransfers().reduce((sum, s) => sum + s.queue.length, 0);
    recoverFiles.hidden = !detached;
    recoverFiles.textContent = t(`找回任务 (${detached})`, `Recover transfers (${detached})`);
    $('#bq-speed').hidden = !!detached;
    const done = queue.filter(q => q.state === 'done');
    const rows = { total: queue, running: active, done };
    const labels = { total: t('全部', 'All'), running: t('进行中', 'In progress'), done: t('已完成', 'Completed') };
    for (const key in rows) {
      const b = $('#bq-' + key);
      b.innerHTML = labels[key] + ' <span>' + rows[key].length + '</span>';
      b.setAttribute('aria-pressed', String(queueFilter === key));
      b.onclick = () => { queueFilter = key; renderBQueue(); };
    }
    syncFileFilter();
    const pauseAll = active.some(q => q.state !== 'paused');
    $('#bq-toggle-all').innerHTML = bIcon(active.length && !pauseAll ? 'play' : 'pause');
    $('#bq-toggle-all').disabled = !active.length;
    $('#bq-clear-done').disabled = !done.length;
    $('#bq-toggle-all').onclick = () => {
      active.forEach(q => q.state = pauseAll ? 'paused' : 'queued');
      scheduleTransfers();
      renderBQueue();
    };
    $('#bq-clear-done').onclick = () => { fileSession().queue = active; renderBQueue(); };
    const visible = rows[queueFilter];
    setDockRows(fileDock, visible.length);
    const list = $('#bw-queue-list');
    list.innerHTML = visible.map((q, i) => {
      const complete = q.state === 'done', run = q.state === 'running';
      const icon = complete ? 'check' : q.side === 'local' ? 'upload' : 'download';
      const speed = complete ? t(`用时 ${q.elapsed.toFixed(1)} 秒`, `${q.elapsed.toFixed(1)}s`) : fmtBytes(run ? q.speed : 0) + '/s';
      const paused = q.state === 'paused';
      const label = complete ? t('已完成', 'Done') : run ? t('进行中', 'Active') : paused ? t('已暂停', 'Paused') : t('排队中', 'Queued');
      const toggle = complete ? '' : `<button class="bw-fp-ibtn" data-bq="${i}" title="${paused ? t('继续', 'Resume') : t('暂停', 'Pause')}">${bIcon(paused ? 'play' : 'pause')}</button>`;
      const action = complete ? t('在文件夹中显示', 'Show in folder') : t('取消', 'Cancel');
      return `<div class="bw-dock-row ${q.state}${q.id % 2 ? '' : ' even'}" id="bq-row-${q.id}">
        <span class="bw-q-ico">${bIcon(icon)}</span>
        <div class="bw-dock-info"><strong>${esc(q.file.name)}</strong><span class="mono">${esc(q.path)}</span></div>
        <div><div class="bw-dock-prog"></div><div class="bw-meter"><i></i></div></div>
        <div class="bw-dock-spd">${speed}<small></small></div>
        <span class="bw-dock-status">${label}</span>
        <div class="bw-q-btns">${toggle}<button class="bw-fp-ibtn" data-bq-action="${i}" title="${action}">${bIcon(complete ? 'folder' : 'x')}</button></div>
      </div>`;
    }).join('') || `<div class="bw-files-empty">${queue.length ? t('此分类暂无传输任务', 'No transfers in this category') : t('暂无传输任务', 'No transfers yet')}</div>`;
    list.querySelectorAll('.bw-dock-row').forEach((row, i) => {
      const task = visible[i];
      updateTransfer(row, task);
      const toggle = row.querySelector('[data-bq]');
      if (toggle) toggle.onclick = () => {
        task.state = task.state === 'paused' ? 'queued' : 'paused';
        scheduleTransfers();
        renderBQueue();
      };
      row.ondblclick = () => {
        const side = task.side === 'local' ? 'remote' : 'local';
        if (side === 'local' && fileGrid.classList.contains('local-closed')) $('#bf-toggle-local').click();
        navigateFiles(side, task.target);
        selectEntry(side, task.target.at(-1).items.find(f => f.name === task.file.name), true);
      };
      row.querySelector('[data-bq-action]').onclick = () => {
        if (task.state === 'done') return row.ondblclick();
        queue.splice(queue.indexOf(task), 1);
        scheduleTransfers();
        renderBQueue();
      };
    });
  }
  function updateTransfer(row, task) {
    const complete = task.state === 'done';
    const pct = complete ? 100 : Math.floor(100 * task.loaded / Math.max(1, task.bytes));
    row.querySelector('.bw-dock-prog').innerHTML = fmtBytes(complete ? task.bytes : task.loaded) + ' / ' + fmtBytes(task.bytes) + '<span>' + pct + '%</span>';
    row.querySelector('.bw-meter i').style.width = pct + '%';
    row.querySelector('small').textContent = complete ? task.doneAt + t(' 完成', ' done') :
      remaining(task.bytes - task.loaded, task.state === 'running' ? task.speed : 0);
  }
  $('#bq-collapse').onclick = () => {
    const collapsed = fileDock.classList.toggle('collapsed');
    $('#bq-collapse').setAttribute('aria-expanded', String(!collapsed));
    $('#bf-resize').inert = $('#bw-queue-list').inert = collapsed;
  };
  // Background transfers advance independently of the visible page or tab.
  function tickTransfers() {
    if (!transfersStarted) return;
    const now = performance.now();
    let finished = false, changed = false;
    for (const task of transferTasks()) {
      if (task.state !== 'running') continue;
      const seconds = (now - task.lastTick) / 1000;
      task.lastTick = now;
      task.elapsed += seconds;
      task.loaded = Math.min(task.bytes, task.loaded + seconds * task.speed);
      changed = true;
      if (task.loaded >= task.bytes) {
        completeTransfer(task);
        finished = true;
      }
    }
    if (finished) {
      scheduleTransfers();
      if (bView === 'gateway') renderBGateways();
    }
    if (!changed || bView !== 'files') return;
    if (finished && fileSession()) fileSides.forEach(renderFilePane);
    renderBQueue(!finished);
  }
  setInterval(tickTransfers, 1000);

  // Gateways
  let missingGateway;
  const gatewayKinds = ['SSH', 'SOCKS5', ...networks.map(([id]) => id)];
  const foldedGateways = new Set();
  // Resolve SSH hops via their saved source host. A source that follows the
  // default connects directly when the default path itself runs through it.
  function gatewayChain(g, exit = bGateways[bGwDefaultExit], path = []) {
    if (!g) return [];
    if (path.includes(g)) return null;
    const next = [...path, g];
    const hops = g.source ? captureRoute(getHost(g.source), exit, next) : gatewayChain(g.upstream, exit, next);
    return hops && [...hops, g];
  }
  function captureRoute(host, exit = bGateways[bGwDefaultExit], path = []) {
    if (host?.gateway === 'direct') return [];
    if (host && path.includes(host)) return null;
    const hops = gatewayChain(host?.gateway || exit, exit, host ? [...path, host] : path);
    return host && !host.gateway && !hops ? [] : hops;
  }
  function missingNetwork(hops) {
    return hops.find(h => h.proto !== 'SSH' && h.proto !== 'SOCKS5' && !enabled.has(h.proto))?.proto;
  }
  function blockedExtension(host) {
    if (host?.protocol === 'JumpServer' && !enabled.has('JumpServer')) return 'JumpServer';
    return missingNetwork(captureRoute(host));
  }
  function canConnect(host) {
    if (host?.gateway && host.gateway !== 'direct' && !bGateways.includes(host.gateway)) {
      showBToast(t('原网关已删除，请重新选择连接路径。', 'The gateway was deleted. Choose another route.'));
      return false;
    }
    const network = blockedExtension(host);
    if (!network) return true;
    showBToast(t(`请先启用 ${network} 拓展，或更换连接路径。`, `Enable ${network} or choose another route first.`));
    return false;
  }
  const gatewayEnabled = g => !missingNetwork(gatewayChain(g));
  const validExit = g => !missingNetwork(gatewayChain(g, g));
  const routeHosts = () => [...new Set([...remoteGroups, ...fileGroups].flatMap(group => group.items))];
  const defaultFollowers = () => routeHosts().filter(h => !h.gateway).length;
  const terminalUses = g => workspace.connected.some(s => s.gatewayRoute.includes(g));
  const filesUse = g => [...fileSessions.values()].some(s => s.gatewayRoute.includes(g) &&
    (bFileTabs.includes(s.id) || s.queue.some(task => task.state !== 'done')));
  const gatewayInUse = g => terminalUses(g) || filesUse(g);
  function gatewayAddress(g) {
    if (!g.source) return g.addr;
    const host = getHost(g.source);
    return host.ip + ':' + (host.port || 22);
  }
  const gatewayLabel = proto => proto === 'SOCKS5' ? t('SOCKS5 代理', 'SOCKS5 proxies') : proto + t(' 网关', ' gateways');

  function gatewayTile(proto, live = false) {
    const glyph = proto === 'SSH' ? 'square-terminal' : proto === 'SOCKS5' ? 'globe' : null;
    return `<span class="bw-gw-tile" data-kind="${proto}">${glyph ? bIcon(glyph) : extensionIcon(proto)}${live ? '<i></i>' : ''}</span>`;
  }

  function renderGatewayExitBar() {
    const g = bGateways[bGwDefaultExit];
    $('#bgw-exit-label').innerHTML = g ? `${gatewayTile(g.proto)}<span>${esc(g.name)}</span><small>${g.proto}</small>` : t('直连', 'Direct');
    $('#bgw-exit-hint').innerHTML = !g ? t('连接直接从本机发出', 'Connect directly from this computer') :
      !gatewayEnabled(g) ? t('所需拓展已关闭，默认连接会被阻止', 'Extension disabled. Default connections are blocked.') :
      t('本机', 'This Mac') + gatewayChain(g).map(h => `${bIcon('chevron-right', 'xs')}<span class="mono">${esc(h.name)}</span>`).join('');
    $('#bgw-top-stat').innerHTML = `${t('跟随默认', 'Following default')} <b>${defaultFollowers()}</b>
      ${t('网关', 'Gateways')} <b>${bGateways.length}</b> ${t('使用中', 'In use')} <b>${bGateways.filter(gatewayInUse).length}</b>`;
  }

  function setGatewayExit(i) {
    missingGateway = null;
    const exit = bGateways[i];
    invalidateGatewayTests(h => {
      if (!h.source || getHost(h.source).gateway) return false;
      return gatewayChain(h).at(-2) !== gatewayChain(h, exit || null).at(-2);
    });
    bGwDefaultExit = i;
    bGwIdx = i;
    bGwQuery = $('#bw-gw-search').value = '';
    if (i >= 0) foldedGateways.delete(bGateways[i].proto);
    renderBGateways();
  }
  $('#bgw-exit-btn').onclick = e => {
    const menu = [null, ...bGateways].map((g, idx) => {
      const label = g ? `${gatewayTile(g.proto)}<span>${esc(g.name)}</span><small>${g.proto}</small>` : `<span>${t('直连', 'Direct')}</span>`;
      const reason = g && !validExit(g) ? t('拓展已关闭', 'Extension off') : '';
      return `<button data-gexit="${idx - 1}" ${reason ? 'disabled' : ''}>${label}${reason ? `<small>${reason}</small>` : ''}${idx - 1 === bGwDefaultExit ? bIcon('check') : ''}</button>`;
    }).join('');
    const pop = showPopup(e.currentTarget, menu);
    pop.querySelectorAll('[data-gexit]').forEach(b => b.onclick = () => setGatewayExit(Number(b.dataset.gexit)));
  };

  function renderGatewayList() {
    const query = bGwQuery.trim().toLowerCase();
    const list = $('#bw-gw-list');
    list.innerHTML = gatewayKinds.map(proto => {
      const rows = bGateways.filter(g => g.proto === proto && `${g.name} ${proto} ${gatewayAddress(g)}`.toLowerCase().includes(query));
      if (!rows.length) return '';
      const open = !!query || !foldedGateways.has(proto);
      return `<button class="bw-grp-btn${open ? '' : ' is-closed'}" data-gwgroup="${proto}" aria-expanded="${open}" ${query ? 'disabled' : ''}>
        ${bIcon('chevron-down', 'xs')}${gatewayLabel(proto)}<span class="bw-grp-cnt">${rows.length}</span></button>
        <div class="bw-gw-group" ${open ? '' : 'inert'}><div>${rows.map(g => {
          const i = bGateways.indexOf(g), hops = gatewayChain(g).length;
          return `<button class="bw-host-row" data-bgw="${i}" aria-selected="${i === bGwIdx}">
            ${gatewayTile(proto, gatewayInUse(g))}
            <span class="bw-host-meta"><span class="bw-host-name">${esc(g.name)}</span><span class="bw-host-sub">${esc(gatewayAddress(g))}</span></span>
            <span class="bw-gw-labels">${i === bGwDefaultExit ? `<b>${t('默认', 'Default')}</b>` : ''}
              ${hops > 1 ? `<span>${bIcon('route', 'xs')} ${hops}${t(' 跳', ' hops')}</span>` : ''}</span>
            <span class="bw-gw-more">${bIcon('ellipsis')}</span>
          </button>`;
        }).join('')}</div></div>`;
    }).join('') || `<div class="bw-gw-empty">${t('没有匹配的网关', 'No matching gateways')}</div>`;
    list.querySelectorAll('[data-gwgroup]').forEach(b => b.onclick = () => {
      const key = b.dataset.gwgroup;
      const open = foldedGateways.has(key);
      if (open) foldedGateways.delete(key);
      else foldedGateways.add(key);
      b.setAttribute('aria-expanded', open);
      b.classList.toggle('is-closed', !open);
      b.nextElementSibling.inert = !open;
    });
    list.querySelectorAll('[data-bgw]').forEach(b => {
      const i = Number(b.dataset.bgw);
      b.onclick = e => e.target.closest('.bw-gw-more') ? gatewayMenu(b, i) : selectGateway(i);
      b.oncontextmenu = e => { e.preventDefault(); gatewayMenu(b, i); };
    });
  }

  function selectGateway(i) {
    missingGateway = null;
    bGwIdx = i;
    foldedGateways.delete(bGateways[i].proto);
    $('.bw-gw-content').scrollTop = 0;
    renderBGateways();
  }

  function gatewayRouteMarkup(hops, preview = false) {
    const g = hops.at(-1);
    let step = -1;
    if (!preview && g.tested) step = hops.length;
    if (!preview && bGwTesting?.gateway === g) step = bGwTesting.step;
    const link = (via, state) => {
      const label = !via ? t('直连', 'Direct') : via === 'SSH' ? t('SSH 通道', 'SSH tunnel') :
        via === 'SOCKS5' ? t('经代理', 'Via proxy') : preview ? t('内网', 'Private') : via;
      return `<div class="bw-gw-link ${state}">${label}<div></div></div>`;
    };
    const end = (origin, kind, name, sub) =>
      `<div class="bw-gw-node ${origin ? 'origin' : 'target'}">
        <span><i>${bIcon(origin ? 'laptop' : 'server', 'xs')}</i>${kind}</span><strong>${name}</strong><small>${sub}</small></div>`;
    const target = preview ? end(false, t('目标主机', 'Target host'), 'atlas-api', '192.0.2.20:22')
      : end(false, t('终点', 'Destination'), t('目标主机', 'Target host'), t('由主机或站点决定', 'Set by host or site'));
    return end(true, t('起点', 'Origin'), t('本机', 'This Mac'), t('本地网络', 'Local network')) +
      hops.map((h, i) => {
        const state = i < step ? 'ok' : i === step ? 'probing' : '';
        const mark = state === 'ok' ? bIcon('check', 'xs') : state ? bIcon('loader', 'xs') : '';
        const tag = preview || h === g ? 'div' : 'button';
        const attr = preview ? '' : `data-hop="${bGateways.indexOf(h)}"`;
        return link(hops[i - 1]?.proto, state) + `<${tag} class="bw-gw-node ${h === g ? 'cur' : ''}" ${attr}>
          ${h === g && !preview ? `<b>${t('本网关', 'Current')}</b>` : ''}
          <span>${gatewayTile(h.proto)}${h.proto}<i class="${state}">${mark}</i></span>
          <strong>${esc(h.name)}</strong><small class="mono">${esc(gatewayAddress(h).split('@').pop())}</small></${tag}>`;
      }).join('') + link(g?.proto, 'target') + target;
  }

  function renderGatewayRoute(g) {
    const hops = gatewayChain(g);
    $('#bgw-hops').innerHTML = gatewayRouteMarkup(hops);
    const strip = $('#bgw-test-out');
    const running = bGwTesting?.gateway === g;
    $('#bgw-test').disabled = running || !gatewayEnabled(g);
    strip.className = 'bw-gw-note';
    if (running) {
      const i = bGwTesting.step;
      strip.classList.add('probing');
      strip.innerHTML = `${bIcon('loader')}<span>${t('正在连接', 'Connecting')} ${i + 1}/${hops.length} · ${esc(hops[i].name)}</span><button>${t('取消', 'Cancel')}</button>`;
      strip.querySelector('button').onclick = () => { resetGatewayTest(); renderGatewayRoute(g); };
    } else if (g.tested && gatewayEnabled(g)) {
      strip.classList.add('ok');
      strip.innerHTML = `${bIcon('check')}<b>${t('连接成功', 'Connected')}</b><span>${g.proto} · ${g.tested} ms</span>
        <button>${bIcon('refresh-cw', 'xs')} ${t('再次测试', 'Test again')}</button>`;
      strip.querySelector('button').onclick = testGateway;
    } else {
      const via = hops.length > 1 ? t('经上游', 'via the upstream gateway') : t('直接', 'directly');
      const hint = gatewayEnabled(g) ? t(`测试会${via}连接本网关，检查 ${g.proto} 握手与认证方式，测试不会访问目标主机。`,
        `Test the ${g.proto} handshake ${via} without contacting the target host.`) : t('启用所需的拓展后即可测试连接。', 'Enable the required extension to test this connection.');
      strip.innerHTML = bIcon('info', 'xs') + hint;
    }
  }

  function stopGatewayTest() {
    if (bGwTesting) clearTimeout(bGwTesting.timer);
    bGwTesting = null;
  }
  function resetGatewayTest() {
    stopGatewayTest();
    missingGateway = null;
  }
  function invalidateGatewayTests(matches) {
    if (bGwTesting && gatewayChain(bGwTesting.gateway).some(matches)) stopGatewayTest();
    for (const g of bGateways) if (g.tested && gatewayChain(g).some(matches)) g.tested = 0;
  }
  function testGateway() {
    stopGatewayTest();
    const g = bGateways[bGwIdx], count = gatewayChain(g).length;
    g.tested = 0;
    bGwTesting = { gateway: g, step: 0 };
    const tick = () => {
      if (bGwTesting.step === count) {
        g.tested = 8 * count + 3;
        bGwTesting = null;
      } else {
        bGwTesting.timer = setTimeout(() => { bGwTesting.step++; tick(); }, 650);
      }
      if (bGateways[bGwIdx] === g) renderGatewayRoute(g);
    };
    tick();
  }

  function renderGatewayDetails(g) {
    const up = gatewayChain(g).at(-2);
    const upstream = up ? `<button id="bgw-jump-up" data-hop="${bGateways.indexOf(up)}">${gatewayTile(up.proto)}<span>${esc(up.name)}</span>${bIcon('chevron-right', 'xs')}</button>` : t('直连', 'Direct');
    const address = [t('地址', 'Address'), `<span class="mono">${esc(gatewayAddress(g))}</span>`];
    const via = [t('上游网关', 'Upstream'), upstream];
    const auth = t('认证', 'Authentication');
    let facts, note;
    if (g.proto === 'SSH') {
      facts = [[t('来源主机', 'Source host'), esc(g.source)], address, [auth, 'SSH Agent'], [t('TCP 保活', 'TCP keepalive'), '30 s'],
        [t('健康检查', 'Health check'), '15 s'], via, [t('连接共享', 'Sharing'), t('多个目标共用一个 SSH 连接', 'One SSH connection for multiple targets')]];
      note = t(`使用 ${esc(g.source)} 的连接设置和认证信息。`, `Uses connection settings and authentication from ${esc(g.source)}.`);
    } else if (g.proto === 'SOCKS5') {
      facts = [address, [auth, t('无认证', 'None')], [t('用户名', 'Username'), '—'], [t('密码', 'Password'), '—'], via,
        [t('连接方式', 'Mode'), t('每个目标单独建立连接', 'Separate connection per target')]];
      note = t('目标主机名交由代理解析。FTP / FTPS 经网关时仅支持被动模式。', 'The proxy resolves hostnames. FTP / FTPS requires passive mode through a gateway.');
    } else {
      facts = [address, [t('拓展功能', 'Extension'), `<button id="bgw-manage">${t('管理', 'Manage')}${bIcon('chevron-right', 'xs')}</button>`],
        [t('连接共享', 'Sharing'), t('共用一个隧道', 'Shared tunnel')]];
      note = t('组网网关只能用作第一跳。关闭拓展会保留配置。', 'Network gateways must be the first hop. Disabling the extension keeps the configuration.');
    }
    $('#bgw-cfg').innerHTML = facts.map(([label, value]) => `<div><span>${label}</span>${value}</div>`).join('');
    if ($('#bgw-manage')) $('#bgw-manage').onclick = openExtensions;
    $('#bgw-note-2').innerHTML = bIcon('info', 'xs') + note;

    const refs = gatewayReferences(g);
    $('#bgw-ref-title').textContent = refs.length;
    $('#bgw-ref-note').hidden = !refs.length;
    $('#bgw-refs').innerHTML = refs.map(([kind, icon, label, detail, idx]) => {
      const tag = idx == null ? 'div' : 'button';
      return `<${tag} ${idx == null ? '' : `data-hop="${idx}"`}>${kind} &nbsp; 1<span>${bIcon(icon, 'xs')}${label}<small>${detail}</small></span></${tag}>`;
    }).join('') || `<div>${bIcon('circle-check')} ${t('当前无引用，可以删除本网关。', 'No references. You can delete this gateway.')}</div>`;
  }

  function gatewayReferences(g) {
    const refs = [];
    if (g === bGateways[bGwDefaultExit]) refs.push([t('应用设置', 'App settings'), 'route', t('应用默认出口', 'Default gateway'), t(`跟随默认的 ${defaultFollowers()} 个会话`, `${defaultFollowers()} sessions follow default`)]);
    for (const h of routeHosts()) {
      if (h.gateway === g) refs.push([t('远程会话', 'Remote sessions'), 'square-terminal', esc(h.id), t('使用此网关', 'Uses this gateway')]);
    }
    bGateways.forEach((other, i) => {
      if (other.upstream === g) refs.push([t('下游网关', 'Downstream gateways'), 'route', esc(other.name), t('使用此上游网关', 'Uses this gateway'), i]);
    });
    const running = t('运行中', 'Running'), close = t('关闭后解除', 'Released when closed');
    if (terminalUses(g)) refs.push([running, 'activity', t('远程会话', 'Remote sessions'), close]);
    if (filesUse(g)) refs.push([running, 'folder-sync', t('文件会话或传输任务', 'File sessions or transfers'), close]);
    return refs;
  }

  function renderGatewayExample() {
    const sample = missingGateway;
    const direct = t('直连', 'Direct');
    const disabled = sample && !gatewayEnabled(sample);
    const title = sample ? t(`${sample.proto} 示例`, `${sample.proto} example`) : direct;
    const note = sample ? t('这个示例网关已删除。', 'This sample gateway was deleted.') :
      t('本机直接访问目标主机。', 'Connect to the target directly from this computer.');
    const action = sample ? (disabled ? t('管理拓展功能', 'Manage extensions') : t('添加网关', 'Add gateway')) :
      bGwDefaultExit < 0 ? t('默认出口', 'Default gateway') : t('设为默认出口', 'Set as default gateway');
    $('.bw-gw-wrap').insertAdjacentHTML('beforeend', `<div id="bgw-example" class="bw-card">
      <div class="bw-gw-detail-head">${bIcon('route')}<strong class="bw-gw-title">${title}</strong>
        <button class="bw-btn-ctrl" ${!sample && bGwDefaultExit < 0 ? 'disabled' : ''}>${action}</button></div>
      <div class="bw-gw-content"><div class="bw-gw-path-box">${gatewayRouteMarkup(gatewayChain(sample, null), true)}</div>
        <p class="bw-gw-note">${bIcon('info', 'xs')}${note}</p></div></div>`);
    $('#bgw-example button').onclick = () => {
      if (!sample) setGatewayExit(-1);
      else if (disabled) openExtensions();
      else editGateway(sample.proto);
    };
  }

  function renderBGateways() {
    const g = bGateways[bGwIdx];
    renderGatewayExitBar();
    renderGatewayList();
    $('.bw-gw-detail').hidden = !g;
    $('#bgw-example')?.remove();
    if (!g) return renderGatewayExample();
    $('#bgw-ico').innerHTML = gatewayTile(g.proto);
    $('#bgw-name').textContent = g.name;
    $('#bgw-proto').textContent = g.proto;
    $('#bgw-addr').textContent = gatewayAddress(g);
    $('#bgw-default').hidden = bGwIdx !== bGwDefaultExit;
    const status = $('#bgw-status');
    status.hidden = gatewayEnabled(g) && !gatewayInUse(g);
    status.classList.toggle('off', !gatewayEnabled(g));
    status.textContent = gatewayEnabled(g) ? t('● 使用中', '● In use') : t('拓展已关闭', 'Extension off');
    renderGatewayRoute(g);
    renderGatewayDetails(g);
  }

  function gatewayMenu(anchor, i) {
    const g = bGateways[i];
    const pop = showPopup(anchor, `
      <button data-gaction="test" ${!gatewayEnabled(g) || bGwTesting?.gateway === g ? 'disabled' : ''}>${bIcon('play')}${t('测试连接', 'Test connection')}</button>
      <button data-gaction="edit">${bIcon('pencil')}${t('编辑网关', 'Edit gateway')}</button>
      <button data-gaction="default" ${bGwDefaultExit === i || !validExit(g) ? 'disabled' : ''}>${bIcon('route')}${t('设为应用默认出口', 'Set as default gateway')}</button>
      <hr><button data-gaction="delete" style="color:var(--bw-red-txt)">${bIcon('trash')}${t('删除网关', 'Delete gateway')}</button>`);
    pop.querySelector('[data-gaction=test]').onclick = () => { selectGateway(i); testGateway(); };
    pop.querySelector('[data-gaction=edit]').onclick = () => editGateway(g.proto, g);
    pop.querySelector('[data-gaction=default]').onclick = () => setGatewayExit(i);
    pop.querySelector('[data-gaction=delete]').onclick = function deleteGateway() {
      const blocked = gatewayReferences(g).length > 0;
      const prompt = blocked ? t('请先解除所有引用。', 'Remove all references first.') : t('从演示中移除这个网关？', 'Remove this gateway from the demo?');
      openDemoDialog(t('删除网关', 'Delete gateway'), `<strong>${esc(g.name)}</strong><p>${prompt}</p>`, blocked ? t('查看引用', 'View references') : t('删除', 'Delete'), () => {
        if (blocked) { selectGateway(i); return; }
        if (bGwTesting?.gateway === g) stopGatewayTest();
        bGateways.splice(i, 1);
        if (bGwDefaultExit > i) bGwDefaultExit--;
        if (!bGateways.length || bGwIdx < 0) { bGwIdx = -1; renderBGateways(); }
        else selectGateway(Math.min(bGwIdx > i ? bGwIdx - 1 : bGwIdx, bGateways.length - 1));
      }, { compact:'host', danger:!blocked, reopen:deleteGateway });
    };
  }

  function editGateway(proto, g) {
    const field = (label, name, value) => `<label>${label}<input name="${name}" value="${esc(value).replace(/"/g, '&quot;')}" maxlength="48" required pattern=".*\\S.*"></label>`;
    const selector = (label, name, choices, current) => `<label>${label}<select name="${name}">${choices.map(([key, text, loop]) =>
      `<option value="${key}" ${key === current ? 'selected' : ''} ${loop ? 'disabled' : ''}>${esc(text)}${loop ? t(' · 路由循环', ' · Routing loop') : ''}</option>`).join('')}</select></label>`;
    const ssh = proto === 'SSH', socks = proto === 'SOCKS5';
    const sample = networks.find(([id]) => id === proto);
    let fields = field(t('名称', 'Name'), 'name', g?.name || '') + `<label>${t('类型', 'Type')}<span>${proto}</span></label>`;
    if (ssh) {
      fields += selector(t('SSH 主机', 'SSH host'), 'source', allHosts.map(h => [h.id, h.id, !captureRoute(h, undefined, g ? [g] : [])]), g?.source);
      fields += `<label>${t('上游网关', 'Upstream')}<span id="bgw-follow"></span></label>`;
    } else fields += field(t('地址', 'Address'), 'addr', g?.addr || sample?.[2] || '192.0.2.71:1080');
    if (socks) {
      const choices = [[-1, t('直连', 'Direct')]];
      bGateways.forEach((h, i) => {
        if (!g || gatewayChain(h, undefined, [g])) choices.push([i, h.name]);
      });
      fields += selector(t('上游网关', 'Upstream'), 'upstream', choices, bGateways.indexOf(g?.upstream));
    }
    const form = openDemoDialog(g ? t('编辑网关', 'Edit gateway') : t('添加网关', 'Add gateway'), fields, t('保存', 'Save'), fd => {
      const name = fd.get('name').trim();
      if (bGateways.some(h => h !== g && h.name === name)) {
        form.elements.namedItem('name').setCustomValidity(t('网关名称已存在', 'Gateway name already exists'));
        form.reportValidity();
        return false;
      }
      const addr = fd.get('addr')?.trim();
      if (socks) {
        const port = addr.match(/^(?:\[[\da-f:]+\]|[\w.-]+):(\d{1,5})$/i)?.[1];
        if (!port || +port < 1 || +port > 65535) {
          form.elements.addr.setCustomValidity(t('请输入主机和端口，例如 192.0.2.61:1080。', 'Enter a host and port, e.g. 192.0.2.61:1080.'));
          form.reportValidity();
          return false;
        }
      }
      const draft = { name, proto, addr, source: fd.get('source'), upstream: bGateways[fd.get('upstream')] };
      if (g) {
        Object.assign(g, draft);
        invalidateGatewayTests(h => h === g);
      } else bGateways.push(draft);
      bGwQuery = $('#bw-gw-search').value = '';
      selectGateway(g ? bGateways.indexOf(g) : bGateways.length - 1);
    }, { reopen:() => editGateway(proto, g) });
    form.elements.namedItem('name').oninput = e => e.target.setCustomValidity('');
    if (socks) form.elements.addr.oninput = e => e.target.setCustomValidity('');
    if (ssh) {
      const source = form.elements.source;
      source.onchange = () => {
        const up = captureRoute(getHost(source.value), undefined, g ? [g] : []).at(-1);
        $('#bgw-follow').textContent = t('跟随来源主机', 'Follow source host') + ' · ' + (up?.name || t('直连', 'Direct'));
      };
      source.onchange();
    }
  }

  function openExtensions() {
    bSetTab = 'extensions';
    bSetQuery = $('#bw-set-search').value = '';
    switchBView('themes');
  }
  $('#bw-add-gw').onclick = e => {
    const pop = showPopup(e.currentTarget, gatewayKinds.filter(p => p === 'SSH' || p === 'SOCKS5' || enabled.has(p))
      .map(p => `<button data-gadd="${p}">${gatewayTile(p)}${p}</button>`).join('') +
      `<hr><button data-gadd="manage">${bIcon('settings')}${t('管理拓展功能', 'Manage extensions')}</button>`);
    pop.querySelectorAll('[data-gadd]').forEach(b => b.onclick = () => b.dataset.gadd === 'manage' ? openExtensions() : editGateway(b.dataset.gadd));
  };
  $('#bw-gw-search').oninput = e => { bGwQuery = e.target.value; renderGatewayList(); };
  $('.bw-gw-content').onclick = e => {
    const b = e.target.closest('button[data-hop]');
    if (b) selectGateway(Number(b.dataset.hop));
  };
  $('#bgw-edit').onclick = () => editGateway(bGateways[bGwIdx].proto, bGateways[bGwIdx]);
  $('#bgw-more').onclick = e => gatewayMenu(e.currentTarget, bGwIdx);
  $('#bgw-test').onclick = testGateway;

  // MCP service, agent sessions and approval queue
  let mcpPort = 7801, auditHost = '';
  const mcpEndpoint = () => `http://127.0.0.1:${mcpPort}/mcp`;
  const agentName = session => en ? session.clientEn : session.clientZh;
  const agentOps = session => bMcpSessionLogs[session.id].length;
  const agentRunning = session => bMcpOn && session.live;
  const runningLabel = () => t('运行中', 'Running');
  const agentTile = (icon, live) => `<span class="bw-os-tile${live ? ' live' : ''}">${bIcon(icon, 'lg')}</span>`;

  function agentRow(s, compact = false) {
    const running = agentRunning(s);
    const status = running
      ? `<span class="bw-mcp-running">${runningLabel()}</span>`
      : s.unread ? '<i class="bw-agent-unread"></i>' : s.time;
    return `<button class="bw-agent-row" data-msess="${s.id}" aria-pressed="${!compact && s.id === bMcpSession}">
      ${agentTile('square-terminal', running)}
      <span><strong>${s.id}</strong><span>${agentName(s)}</span></span>
      <span>${status}${compact ? '' : `<span>${agentOps(s)}</span>`}</span>
    </button>`;
  }

  function showAgentSessions() {
    if ($('.bw-agent-popup')) return closePopup();
    const popup = showPopup($('#bw-tb-mcp'), `
      <div class="bw-agent-title">
        <strong>${t('AI 会话', 'AI sessions')}</strong>${bMcpSessions.length}
        <button class="bw-mcp-flat" data-msess="all">${t('在 MCP 中打开', 'Open in MCP')}</button>
      </div>
      <div class="bw-agent-list">${bMcpSessions.map(s => agentRow(s, true)).join('')}</div>`);
    popup.classList.add('bw-agent-popup');
    popup.querySelectorAll('[data-msess]').forEach(button => button.onclick = () => selectAgentSession(button.dataset.msess));
  }

  function selectAgentSession(id) {
    bMcpSession = id;
    bMcpTab = 'sessions';
    bMcpSessions.forEach(s => { if (s.id === id || id === 'all') s.unread = false; });
    if (bView === 'mcp') renderBMcp();
    else switchBView('mcp');
  }

  function alignMcpTabs() {
    const tab = $('#bmcp-tabs [aria-pressed="true"]');
    if (!tab?.offsetWidth) return;
    const track = $('#bmcp-tabs');
    track.style.setProperty('--tab-left', tab.offsetLeft + 'px');
    track.style.setProperty('--tab-width', tab.offsetWidth + 'px');
  }
  new ResizeObserver(alignMcpTabs).observe($('#bmcp-tabs'));

  function renderMcpHeader() {
    const keys = bMcpKeys.filter(k => k.on).length;
    const policies = bMcpPolicies.filter(p => p.on).length;
    const sessions = bMcpTab === 'sessions';
    $('#bmcp-sw').setAttribute('aria-pressed', String(bMcpOn));
    $('#bmcp-st').textContent = bMcpOn ? runningLabel() : t('已关闭', 'Off');
    $('#bmcp-st').classList.toggle('ok', bMcpOn);
    $('#bmcp-addr').textContent = `127.0.0.1:${mcpPort}`;
    $('#bmcp-uptime').textContent = bMcpOn
      ? `${Math.floor(bMcpUptimeSec / 3600)}h${Math.floor(bMcpUptimeSec / 60) % 60}m${bMcpUptimeSec % 60}s`
      : '—';
    $('#bmcp-cnt').textContent = bMcpCalls;
    $('#bmcp-blocks').textContent = bMcpBlocks;
    $('#bmcp-tab-keys').textContent = $('#bmcp-active-keys').textContent = keys;
    $('#bmcp-tab-pol').textContent = $('#bmcp-active-policies').textContent = policies;
    $('#bmcp-tab-audit').textContent = bMcpAudit.length;
    $('#bmcp-tab-sess').textContent = $('#bmcp-sess-cnt').textContent = bMcpSessions.length;
    $('#bmcp-tab-pend').textContent = bMcpPending;
    all('#bmcp-tabs [data-mtab]').forEach(b => b.setAttribute('aria-pressed', b.dataset.mtab === bMcpTab));
    $('#bw-mcp-sider').hidden = !sessions;
    $('#bmcp-clear-idle').hidden = !sessions || !bMcpSessions.some(s => !s.live);
    $('#bmcp-new-key').hidden = bMcpTab !== 'keys';
    $('#bmcp-new-policy').hidden = bMcpTab !== 'policies';
    alignMcpTabs();
    syncTitlebarChrome();
    if (bView === 'mcp') syncScene();
  }

  function renderBMcp() {
    renderMcpHeader();
    $('#bmcp-audit-drawer').inert = true;
    const stream = $('#bmcp-stream');
    stream.scrollTop = 0;
    if (bMcpTab === 'sessions') renderAgentStream(stream);
    else if (bMcpTab === 'audit') renderMcpAudit(stream);
    else if (bMcpTab === 'pending') renderApprovalQueue(stream);
    else renderMcpAccess(stream);
  }

  function renderAgentStream(stream) {
    const active = bMcpSessions.filter(agentRunning);
    const recent = bMcpSessions.filter(s => !agentRunning(s));
    const total = bMcpSessions.reduce((n, s) => n + agentOps(s), 0);
    const count = bMcpSessions.length;
    const summary = t(`${count} 个会话 · ${total} 次操作`, `${count} ${count === 1 ? 'session' : 'sessions'} · ${total} operations`);
    const allTitle = t('全部实时动态', 'All live activity');
    const group = (title, list) => list.length
      ? `<div class="bw-agent-group">${title}<span>${list.length}</span></div>${list.map(s => agentRow(s)).join('')}` : '';
    $('#bmcp-sessions-list').innerHTML = `
      <button class="bw-agent-row" data-msess="all" aria-pressed="${bMcpSession === 'all'}">
        ${agentTile('activity', true)}
        <span><strong>${allTitle}</strong><span>${summary}</span></span>
        ${active.length ? `<span><span class="bw-mcp-running">${runningLabel()}</span></span>` : ''}
      </button>
      ${group(t('进行中', 'Active'), active)}
      ${group(t('近期会话', 'Recent'), recent)}`;
    all('#bmcp-sessions-list [data-msess]').forEach(b => b.onclick = () => selectAgentSession(b.dataset.msess));

    const session = bMcpSessions.find(s => s.id === bMcpSession);
    const logs = (session ? [session] : bMcpSessions).flatMap(s =>
      bMcpSessionLogs[s.id].map(log => ({ ...log, host: s.id })));
    if (!session) logs.sort((a, b) => a.time.localeCompare(b.time));
    const running = session ? agentRunning(session) : !!active.length;
    const scheme = activePalette();
    stream.style.setProperty('--feed-bg', scheme.bg);
    stream.style.setProperty('--feed-fg', scheme.fg);
    const details = session
      ? `<code>${session.addr}</code> · ${bIcon('lock', 'xs')} ${t(`由 ${agentName(session)} 操作`, `Operated by ${agentName(session)}`)}
         · ${t(`${agentOps(session)} 次操作`, `${agentOps(session)} ${agentOps(session) === 1 ? 'operation' : 'operations'}`)}`
      : summary;
    const runningBadge = `<span class="bw-mcp-badge live">${runningLabel()}</span>`;
    const copyButton = (i, output) => `<button class="bw-ibtn" data-mcopy${output ? '-out' : ''}="${i}"
      title="${output ? t('复制输出', 'Copy output') : t('复制命令', 'Copy command')}">${bIcon('copy','xs')}</button>`;
    stream.innerHTML = `
      <div class="bw-agent-head">
        ${agentTile(session ? 'square-terminal' : 'activity', running)}
        <div>
          <div><strong>${session ? session.id : allTitle}</strong>${session ? '<code>SSH</code>' : ''}
            ${running ? `<i class="bw-spinning">${bIcon('loader', 'xs')}</i>${runningBadge}` : t('只读', 'Read-only')}
          </div>
          <div>${details}</div>
        </div>
        ${session ? `<button class="bw-btn-ctrl" id="bmcp-go-audit">${bIcon('file-text')}${t('查看关联审计', 'View related audit')}</button>
        <button class="bw-ibtn" id="bmcp-remove" title="${t('清除会话记录', 'Clear session')}" ${session.live ? 'disabled' : ''}>${bIcon('trash')}</button>` : ''}
      </div>
      <div class="bw-scroll bw-tl-list">${logs.map((log, i) => {
        const live = log.live && bMcpOn;
        const tone = live ? 'live' : log.ok ? 'ok' : 'err';
        const result = log.live ? t('已停止', 'Stopped') : en ? log.codeEn : log.codeZh;
        return `<div class="bw-tl-item">
          <span class="bw-tl-dot ${tone}">${live ? `<i class="bw-spinning">${bIcon('loader')}</i>` : bIcon(log.ok ? 'check' : 'circle-alert')}</span>
          <div class="bw-tl-command">
            <div class="bw-cmd-head">
              <strong>${t('命令执行', 'Command execution')}</strong>${session ? '' : `<span class="bw-cmd-host">${esc(log.host)}</span>`} ${log.time}
              <span>${log.ms}</span>${live ? runningBadge : `<span class="bw-mcp-badge ${tone}">${result}</span>`}
            </div>
            <div class="bw-io-wrap ${tone}">
              <div>
                <div class="bw-io-head"><span>${t('输入', 'Input')}</span>${copyButton(i, false)}</div>
                <div class="bw-io-box"><span>$</span> ${esc(log.cmd)}</div>
              </div>
              <div>
                <div class="bw-io-head"><span>${t('输出', 'Output')}</span>${copyButton(i, true)}</div>
                <div class="bw-io-box"${live ? ' id="bmcp-live-output"' : ''}>${esc(log.out)}</div>
              </div>
            </div>
          </div>
        </div>`;
      }).join('')}</div>`;
    if (session) {
      $('#bmcp-go-audit').onclick = () => { auditHost = session.id; bMcpTab = 'audit'; renderBMcp(); };
      $('#bmcp-remove').onclick = () => {
        bMcpSessions = bMcpSessions.filter(s => s !== session);
        selectAgentSession('all');
      };
    }
    stream.querySelectorAll('.bw-cmd-host').forEach(label => { label.title = label.textContent; });
    all('[data-mcopy]').forEach(b => b.onclick = () => copyText(logs[b.dataset.mcopy].cmd));
    all('[data-mcopy-out]').forEach(b => b.onclick = () => copyText(b.closest('.bw-io-head').nextElementSibling.textContent));
    const feed = $('.bw-tl-list');
    feed.scrollTop = feed.scrollHeight;
  }

  // Only replace the live output so the rest of the timeline keeps its focus and scroll position.
  const livePaths = ['/v1/releases', '/v1/metrics', '/v1/projects', '/health', '/v1/events'];
  setInterval(() => {
    const output = $('#bmcp-live-output');
    if (bView !== 'mcp' || !output || mcpMask.classList.contains('open') || document.hidden) return;
    const log = bMcpSessionLogs['atlas-api'].find(x => x.live);
    const path = livePaths[Math.floor(Math.random() * livePaths.length)];
    const ms = 2 + Math.floor(Math.random() * 19);
    const timestamp = new Date().toTimeString().slice(0, 8);
    log.out = `${log.out.split('\n').at(-1)}\natlas-api | ${timestamp} GET ${path.padEnd(12)} 200 ${String(ms).padStart(2)} ms`;
    output.textContent = log.out;
  }, 3200);

  function renderMcpAccess(stream) {
    const keys = bMcpTab === 'keys';
    const items = keys ? bMcpKeys : bMcpPolicies;
    const headings = keys
      ? [t('密钥名称 / ID', 'Key name / ID'), t('授权连接', 'Connections'), t('权限', 'Permissions'), t('启用', 'Enabled')]
      : [t('策略名称', 'Policy name'), t('规则摘要', 'Rules'), t('处理方式', 'Action'), t('启用', 'Enabled')];
    stream.innerHTML = `<table class="bw-mcp-table">
      <thead><tr>${headings.map(h => `<th>${h}</th>`).join('')}</tr></thead>
      <tbody>${items.map((item, i) => {
        const name = esc(en ? item.nameEn : item.nameZh);
        const toggle = keys ? 'ktog' : 'ptog';
        const details = keys
          ? `<code>${item.token}</code><button class="bw-ibtn" data-kcopy="${i}" title="${t('复制地址', 'Copy endpoint')}">${bIcon('copy','xs')}</button>` : '';
        const action = item.action === 'allow' ? t('放行', 'Allow') : item.action === 'deny' ? t('拒绝', 'Deny') : t('人工审批', 'Approval');
        return `<tr><td><strong>${name}</strong><div>${details}</div></td>
          <td><code>${esc(keys ? item.hosts : item.match)}</code></td>
          <td>${keys ? esc(en ? item.scopeEn : item.scopeZh) :
            `<button class="bw-btn-ctrl" data-pact="${i}">${action}${bIcon('refresh-cw','xs')}</button>`}</td>
          <td><button class="bw-switch" data-${toggle}="${i}" aria-label="${t('启用', 'Enable')} ${i+1}" aria-pressed="${item.on}"></button></td>
        </tr>`;
      }).join('')}</tbody>
    </table>`;
    all('[data-ktog], [data-ptog]').forEach(button => button.onclick = () => {
      const item = items[button.dataset.ktog ?? button.dataset.ptog];
      item.on = !item.on;
      button.setAttribute('aria-pressed', item.on);
      if (item.id === 'k1' && !item.on) stopReleaseChecks();
      renderMcpHeader();
    });
    all('[data-kcopy]').forEach(b => b.onclick = () => copyText(mcpEndpoint()));
    all('[data-pact]').forEach(b => b.onclick = () => {
      const policy = bMcpPolicies[b.dataset.pact];
      policy.action = {ask:'allow', allow:'deny', deny:'ask'}[policy.action];
      renderBMcp();
    });
  }

  function renderMcpAudit(stream) {
    const rows = bMcpAudit.filter(a => !auditHost || a.host === auditHost);
    const headings = [t('时间', 'Time'), t('密钥名称', 'Key'), t('目标连接', 'Connection'),
      t('操作类型', 'Action'), t('命令或路径摘要', 'Command or path'), t('状态', 'Status'), t('耗时', 'Duration')];
    stream.innerHTML = `
      ${auditHost ? `<button class="bw-mcp-flat" id="bmcp-filter">${auditHost}${bIcon('x', 'xs')}</button>` : ''}
      <table class="bw-mcp-table">
        <thead><tr>${headings.map(h => `<th>${h}</th>`).join('')}</tr></thead>
        <tbody>${rows.map((a, i) => {
          const result = a.status === 'approved' ? t('人工放行', 'Approved') : a.status === 'deny' ? t('已拒绝', 'Denied') : t('策略放行', 'Allowed');
          return `<tr data-audit="${i}"><td>${a.time}</td><td>${agentName(a)}</td><td>${a.host}</td><td>${t('命令执行', 'Command')}</td>
            <td><button aria-controls="bmcp-audit-drawer"><code>${esc(a.cmd)}</code></button></td><td><span class="bw-mcp-badge ${a.status === 'deny' ? 'err' : 'ok'}">${result}</span></td>
            <td>${a.ms === 'live' ? '—' : a.ms}</td></tr>`;
        }).join('')}</tbody>
      </table>`;
    if (auditHost) $('#bmcp-filter').onclick = () => { auditHost = ''; renderBMcp(); };
    if (!rows.length) stream.insertAdjacentHTML('beforeend', `<p class="bw-mcp-empty">${t('暂无相关记录', 'No matching records')}</p>`);
    all('[data-audit]').forEach(row => row.onclick = () => {
      all('[data-audit]').forEach(r => r.setAttribute('aria-selected', r === row));
      const entry = rows[row.dataset.audit];
      const log = entry.log;
      const related = bMcpSessions.find(s => s.id === entry.host);
      const drawer = $('#bmcp-audit-drawer');
      drawer.innerHTML = `<div>
        <div class="bw-audit-head">
          <strong>${t('操作详情','Operation details')}</strong>
          ${related ? `<button class="bw-ibtn" id="bmcp-reveal" title="${t('查看会话','View session')}">${bIcon('bot')}</button>` : ''}
          <button class="bw-ibtn" id="bmcp-close-audit" title="${t('关闭','Close')}">${bIcon('x')}</button>
        </div>
        <div class="bw-audit-detail">
          <span>${entry.time} · ${agentName(entry)} → ${related?.addr || entry.host}</span>
          <strong>${t('命令原文','Original command')}</strong><code>${esc(log?.cmd || entry.cmd)}</code>
          ${log ? `<strong>${t('输出','Output')}</strong><code>${esc(log.out)}</code>` : ''}
        </div>
      </div>`;
      drawer.inert = false;
      if (related) $('#bmcp-reveal').onclick = () => selectAgentSession(entry.host);
      $('#bmcp-close-audit').onclick = () => {
        drawer.inert = true;
        row.removeAttribute('aria-selected');
        row.querySelector('button').focus({preventScroll:true});
      };
    });
  }

  function renderApprovalQueue(stream) {
    stream.innerHTML = bMcpPending ? `
      <div class="bw-review-row">
        <div><strong>${t('命令执行', 'Command execution')}</strong><div>${t('发布检查', 'Release checks')} → atlas-api</div><small id="bmcp-queue-timer"></small></div>
        <code>${esc(approvalCommand)}</code>
        <button class="bw-btn-ctrl" id="bmcp-btn-trig">${t('审阅', 'Review')}</button>
      </div>` : `
      <div class="bw-mcp-empty">${t('暂无待审批请求', 'No pending requests')}
        <button class="bw-btn-ctrl" id="bmcp-btn-trig">${t('模拟新请求', 'Simulate request')}</button>
      </div>`;
    if (bMcpPending) {
      if (!winEl.inert && bView === 'mcp') approvalDeadline ||= Date.now() + approvalSeconds * 1000;
      renderApTimer();
    }
    $('#bmcp-btn-trig').disabled = !bMcpOn;
    $('#bmcp-btn-trig').onclick = openApprovalModal;
  }

  function stopReleaseChecks() {
    const session = bMcpSessions.find(s => s.id === 'atlas-api');
    if (session) session.live = false;
    for (const log of bMcpSessionLogs['atlas-api']) {
      if (log.live) Object.assign(log, {live:false, codeZh:'已停止', codeEn:'Stopped'});
    }
    if (bMcpPending) resolveApproval(false, approvalBlocked());
  }

  function resolveApproval(allow, reason = '', automatic = false) {
    if (!bMcpPending) return;
    if (allow) {
      reason = approvalBlocked();
      if (approvalDeadline && Date.now() >= approvalDeadline) reason = t('审批已过期', 'Request expired');
      if (restartPolicy() === 'deny') reason = t('策略已拒绝请求','Denied by policy');
      if (reason) allow = false;
    }
    if (mcpMask.classList.contains('open')) dismissMcpDialog();
    const time = new Date().toTimeString().slice(0, 8);
    const ms = allow ? '280ms' : '0ms';
    const out = allow ? '[+] Restarting 1/1 Container atlas-worker  Started' : 'Request denied. Service left running.';
    bMcpPending = approvalDeadline = 0;
    bMcpCalls++;
    if (!allow) bMcpBlocks++;
    const log = {
      time, ms, codeZh: allow ? '退出码 0' : '已拒绝', codeEn: allow ? 'exit 0' : 'Denied',
      ok: allow, cmd: approvalCommand, out
    };
    const session = bMcpSessions.find(s => s.id === 'atlas-api');
    if (session) {
      bMcpSessionLogs[session.id].push(log);
      session.time = time.slice(0, 5);
      session.unread = bView !== 'mcp' || bMcpTab !== 'sessions' || !['atlas-api','all'].includes(bMcpSession);
    } else if (allow) {
      bMcpSessions.unshift({ ...initialDemo.bMcpSessions[0], live:false, unread:true, time:time.slice(0,5) });
      bMcpSessionLogs['atlas-api'] = [log];
    }
    bMcpAudit.unshift({
      time, clientZh: '发布检查', clientEn: 'Release checks', host: 'atlas-api',
      cmd: approvalCommand, status: allow ? (automatic ? 'allow' : 'approved') : 'deny', ms, log
    });
    const approved = automatic ? t('策略已放行并记录','Allowed by policy and logged') : t('已放行并写入审计记录', 'Approved and logged');
    showBToast(reason || (allow ? approved : t('已拒绝本次命令执行', 'Command denied')));
    renderBMcp();
  }

  function editMcpConfig(reopen, title, fields, save) {
    openDemoDialog(title, fields, t('保存', 'Save'), data => {
      if (save(data) === false) return false;
      renderBMcp();
    }, { reopen });
  }

  $('#bmcp-edit').onclick = function editListener() {
    editMcpConfig(editListener, t('编辑监听配置', 'Edit listener'), `
      <label>${t('监听主机', 'Host')}<input value="127.0.0.1" readonly></label>
      <label>${t('监听端口', 'Port')}<input type="number" name="port" min="1" max="65535" value="${mcpPort}" required></label>`,
      data => {
        const port = Number(data.get('port'));
        if (port !== mcpPort && portBusy(port)) {
          showBToast(t('本地端口已被占用','Local port is in use'));
          return false;
        }
        mcpPort = port;
      });
  };
  $('#bmcp-new-key').onclick = function newKey() {
    editMcpConfig(newKey, t('新建密钥', 'New key'), `
      <label>${t('密钥名称', 'Key name')}<input name="label" maxlength="36" required></label>
      <label>${t('只读连接', 'Read-only connection')}<select name="host">${allHosts.map(s => `<option>${s.id}</option>`).join('')}</select></label>`,
      data => bMcpKeys.push({
        nameZh: data.get('label'), nameEn: data.get('label'), token: `demo-${bMcpKeys.length + 1}`,
        hosts: data.get('host'), scopeZh: '只读', scopeEn: 'Read-only', on: true
      }));
  };
  $('#bmcp-new-policy').onclick = function newPolicy() {
    editMcpConfig(newPolicy, t('新建策略', 'New policy'), `
      <label>${t('策略名称', 'Policy name')}<input name="label" maxlength="36" required></label>
      <label>${t('命令规则', 'Command pattern')}<input name="match" maxlength="90" required></label>
      <label>${t('处理方式', 'Action')}<select name="action"><option value="ask">${t('人工审批', 'Approval')}</option><option value="allow">${t('放行', 'Allow')}</option><option value="deny">${t('拒绝', 'Deny')}</option></select></label>`,
      data => bMcpPolicies.push({
        nameZh: data.get('label'), nameEn: data.get('label'), match: data.get('match'), action: data.get('action'), on: true
      }));
  };
  $('#bmcp-config').onclick = () => copyText(JSON.stringify({ mcpServers: { burrow: { url: mcpEndpoint() } } }, null, 2));
  $('#bmcp-copy-addr').onclick = () => copyText(mcpEndpoint());
  $('#bmcp-sw').onclick = () => {
    if (!bMcpOn && portBusy(mcpPort)) {
      showBToast(t('本地端口已被占用','Local port is in use'));
      return;
    }
    bMcpOn = !bMcpOn;
    bMcpUptimeSec = 0;
    if (!bMcpOn) stopReleaseChecks();
    renderBMcp();
  };
  all('#bmcp-tabs [data-mtab]').forEach(b => b.onclick = () => {
    bMcpTab = b.dataset.mtab;
    auditHost = '';
    renderBMcp();
  });
  $('#bmcp-clear-idle').onclick = () => {
    bMcpSessions = bMcpSessions.filter(s => s.live);
    selectAgentSession(bMcpSessions.some(s => s.id === bMcpSession) ? bMcpSession : 'all');
  };
  $('#bap-allow').onclick = () => resolveApproval(true);
  $('#bap-deny').onclick = $('#bap-x').onclick = () => resolveApproval(false);
  $('#bap-copy').onclick = () => copyText(approvalCommand);
  $('#bap-raw').onclick = e => {
    const raw = !$('#bap-command').hidden;
    e.currentTarget.setAttribute('aria-pressed', raw);
    $('#bap-command').hidden = raw;
    $('#bap-text').hidden = !raw;
    $('#bap-text').value = approvalCommand;
  };
  $('#bap-queue').onclick = () => {
    dismissMcpDialog();
    bMcpTab = 'pending';
    renderBMcp();
    $('#bmcp-btn-trig').focus({ preventScroll: true });
  };

  // Settings and terminal color schemes
  function numberField(id, label, value, min, max, step = 1) {
    return `<div class="bw-number">
      <input type="number" id="bset-${id}" aria-label="${label}" value="${value}" min="${min}" max="${max}" step="any" data-step="${step}">
      <div class="bw-stepper">
        <button type="button" id="bset-${id}-inc" aria-label="${t('增大','Increase ')}${label}">${bIcon('chevron-down','xs')}</button>
        <button type="button" id="bset-${id}-dec" aria-label="${t('减小','Decrease ')}${label}">${bIcon('chevron-down','xs')}</button>
      </div></div>`;
  }
  function bindNumberField(id, change) {
    const field = $('#bset-' + id);
    const inc = $('#' + field.id + '-inc'), dec = $('#' + field.id + '-dec');
    const digits = field.dataset.step.split('.')[1]?.length || 0;
    const factor = 10 ** digits;
    // Keep the next focus target mounted when a blur commits a typed value.
    const sync = (value, min = field.min) => {
      field.min = min;
      value = Math.round(value * factor) / factor;
      field.value = field.defaultValue = value.toFixed(digits);
      inc.disabled = value >= Number(field.max);
      dec.disabled = value <= Number(field.min);
    };
    sync(field.valueAsNumber);
    field.onchange = () => {
      if (field.value === '' || !field.validity.valid) {
        field.value = field.defaultValue;
        return;
      }
      sync(field.valueAsNumber);
      change(field.valueAsNumber);
    };
    // Match NumberInput: arrows add a step to the typed value without snapping it to a grid.
    const step = direction => {
      const value = field.value && field.validity.valid ? field.valueAsNumber : Number(field.defaultValue);
      field.value = Math.max(field.min, Math.min(field.max, value + direction * Number(field.dataset.step)));
      field.onchange();
    };
    inc.onclick = () => step(1);
    dec.onclick = () => step(-1);
    field.onkeydown = e => {
      if (e.key !== 'ArrowUp' && e.key !== 'ArrowDown') return;
      e.preventDefault();
      step(e.key === 'ArrowUp' ? 1 : -1);
    };
    return sync;
  }

  function renderSettingsView() {
    const normalize = text => text.toLowerCase().replace(/\s+/g, '');
    const q = normalize(bSetQuery);
    const categories = all('#bw-set-list .bw-set-item');
    categories.forEach(btn => {
      btn.classList.toggle('active', btn.dataset.settab === bSetTab);
    });
    const main = $('#bset-main');
    const nav = $('#bw-set-list');
    const selected = nav.querySelector('.active');
    nav.style.setProperty('--offset', selected.offsetTop + 'px');
    const descriptions = {
      extensions: ['按需启用内置拓展能力，关闭后释放连接并保留配置。', 'Enable built-in extensions as needed. Disabling one disconnects it and keeps its settings.'],
      terminal: ['设置终端的配色、背景、字体与光标。','Choose terminal colors, background, font and cursor.'],
      appearance: ['选择应用的主题和语言。','Choose your theme and language.'],
      transfers: ['管理 SFTP、FTP 和 FTPS 的传输队列。','Manage SFTP, FTP and FTPS queues.'],
      shortcuts: ['在工作区内使用快捷键。部分组合键由浏览器保留。','Shortcuts work inside the workspace. Some keys are reserved by the browser.'],
      about: ['原生远程工作区','Native remote workspace']
    };
    $('#bset-head').innerHTML = q
      ? `<strong>${t('搜索结果', 'Search Results')}</strong>${t('匹配设置名称与说明 · 修改立即生效', 'Matching setting names and descriptions · Changes apply immediately')}`
      : `<strong>${selected.textContent}</strong>${descriptions[bSetTab] ? t(...descriptions[bSetTab]) : ''}`;
    const section = q ? 'search' : bSetTab;
    if (main.dataset.section !== section) {
      main.dataset.section = section;
      main.parentNode.scrollTop = 0;
      if (!reducedMotion.matches) main.animate([{opacity:0,transform:'translateY(var(--space-xs))'},{opacity:1,transform:'none'}],{duration:metric('duration-base'),easing:'ease-out'});
    }

    if (!q) return renderSettingsCategory(main, bSetTab, t);

    // Render the same controls in search results. Match both translations
    // from the labels themselves, so switching languages keeps the results.
    main.replaceChildren();
    const matches = text => normalize(text).includes(q);
    let found = false;
    for (const button of categories) {
      const category = document.createElement('div');
      category.className = 'bw-set-results';
      main.append(category);
      const labels = [];
      renderSettingsCategory(category, button.dataset.settab, (zh, eng) => {
        if (matches(zh) || matches(eng)) labels.push(t(zh, eng));
        return t(zh, eng);
      });
      const whole = descriptions[button.dataset.settab]?.some(matches) ||
        i18nNodes.some(([el, zh, eng]) => button.contains(el) && (matches(zh) || matches(eng)));
      const hit = text => matches(text) || labels.some(label => text.includes(label));
      for (const group of category.querySelectorAll('.bw-set-group')) {
        const rows = [...group.querySelectorAll('.bw-set-row')];
        const heading = group.parentElement.querySelector(':scope > h4');
        const showAll = whole || (heading && hit(heading.textContent));
        for (const row of rows) {
          row.hidden = !showAll && !hit(row.textContent) &&
            ![...row.querySelectorAll('[aria-label]')].some(el => hit(el.getAttribute('aria-label')));
        }
        group.hidden = !rows.some(row => !row.hidden);
        if (group.parentElement.matches('section')) group.parentElement.hidden = group.hidden;
        if (!group.hidden) found = true;
      }
    }
    if (!found) main.innerHTML = `<div class="bw-files-empty">${t('没有匹配的设置', 'No matching settings')}</div>`;
  }

  function renderSettingsCategory(main, tab, t) {
    if (tab === 'shortcuts') {
      const rows = [
        ['⌘N','新建会话','New session'],['⌘W','关闭窗格或标签','Close pane or tab'],['⇧⌘T','重新打开关闭的标签','Reopen closed tab'],
        ['⌘1 – ⌘4','选择窗格或标签','Select pane or tab'],['⌘[ / ⌘]','上一个或下一个窗格','Previous or next pane'],
        ['⌘D','分屏','Split pane'],['⌘\\','显示或隐藏侧栏','Toggle sidebar'],['⌘F','搜索当前页面','Search this page'],['⌘,','设置','Settings']
      ];
      main.innerHTML = `<div class="bw-set-group">${rows.map(([key,zh,eng]) =>
        `<div class="bw-set-row">${t(zh,eng)}<kbd>${shortcutLabel(key)}</kbd></div>`).join('')}</div>`;
      return;
    }

    if (tab === 'extensions') {
      const extensionRow = (id,note) => {
        const count = bGateways.filter(g => g.proto === id).length;
        const info = count ? `<small>${t(count+' 个网关', count+(count === 1 ? ' gateway' : ' gateways'))}</small>` : '';
        return `<div class="bw-set-row">${extensionIcon(id)}
          <div><strong>${id}</strong><small>${note}</small>${info}</div>
          <button class="bw-switch" aria-label="${id}" data-extension="${id}" aria-pressed="${enabled.has(id)}"></button></div>`;
      };
      main.innerHTML = `<section><h4>${t('隧道与组网','Tunnels and networks')}</h4>
        <div class="bw-set-group">${networks.map(([id,,,zh,eng]) => extensionRow(id,t(zh,eng))).join('')}</div></section>
        <section><h4>${t('堡垒机与托管资产','Bastions and managed assets')}</h4>
        <div class="bw-set-group">${extensionRow('JumpServer',t('登录 JumpServer 并访问授权的 SSH、RDP 和 VNC 资产','Sign in to JumpServer to access authorized SSH, RDP and VNC assets'))}</div></section>`;
      all('[data-extension]').forEach(button => button.onclick = function toggleExtension() {
        const id = button.dataset.extension;
        const toggle = () => {
          if (enabled.has(id)) enabled.delete(id);
          else enabled.add(id);
          $(`[data-extension="${id}"]`).setAttribute('aria-pressed', String(enabled.has(id)));
          if (!enabled.has(id)) {
            const matches = hop => hop.proto === id;
            const affected = s => s.host?.protocol === id || s.gatewayRoute.some(matches);
            invalidateGatewayTests(matches);
            workspace.disconnectWhere(affected);
            disconnectFileRoutes(affected);
          }
          if (id === 'JumpServer') renderHostTree();
        };
        if (enabled.has(id) && ((id === 'JumpServer' && workspace.connected.some(s => s.host.protocol === id)) || bGateways.some(g => g.proto === id))) {
          openDemoDialog(t('关闭 ','Disable ') + id + t('？','?'),
            `<p>${t('相关连接会断开，已保存的配置会保留。','Related sessions will disconnect. Saved settings will be kept.')}</p>`,t('关闭','Disable'),toggle, { danger:true, reopen:toggleExtension });
        } else toggle();
      });
      return;
    }


    if (tab === 'terminal') {
      const s = activePalette();
      const cursors = {
        block: t('块状光标', 'Block cursor'), bar: t('竖线光标', 'Bar cursor'), underline: t('下划线光标', 'Underline cursor')
      };
      const curHtml = '<span class="bw-term-cur" aria-hidden="true"></span>';
      const schemeRow = (id, label, current) => `<div class="bw-set-row">
        <label for="bset-${id}-sel">${label}</label>
        <div class="bw-scheme-picker"><i style="background:${bSchemes[current].bg}"></i>
          <select class="bw-select" id="bset-${id}-sel" data-scheme-mode="${id}">
            ${bSchemes.map((sc, i) => `<option value="${i}" ${i === current ? 'selected' : ''}>${sc.name}</option>`).join('')}
          </select>
        </div></div>`;
      const fontSize = t('字号', 'Font size'), lineHeight = t('行高', 'Line height');

      const previewLabel = () => `${s.name} · ${bTermFont} ${bTermSize.toFixed(1)} / ${termLineHeight()} · ${cursors[bTermCursor]}`;
      main.innerHTML =
        `<div class="bw-set-group"><div class="bw-prev-head"><span>${t('预览', 'Preview')}</span><span class="mono">${previewLabel()}</span></div>` +
        `<div id="bset-preview" style="background:${s.bg};color:${s.fg}">` +
        `<span style="color:${s.p2}">deploy@prod-web-01</span><span style="color:${s.p4}">:/srv/app</span>$ git status -sb\n<span style="color:${s.p2}">## main...origin/main</span>\n<span style="color:${s.p1}"> M </span>config/nginx.conf\n<span style="color:${s.p1}">??</span> scripts/backup.sh\n<span style="color:${s.p2}">deploy@prod-web-01</span><span style="color:${s.p4}">:/srv/app</span>$${curHtml}</div></div>` +
        `<div class="bw-set-group"><div class="bw-set-row"><strong>${t('配色方案', 'Color Schemes')}</strong>` +
        `<div class="bw-seg"><button type="button" data-smode="follow" aria-pressed="${bSchemeMode === 'follow'}">${t('跟随应用明暗', 'Follow theme')}</button><button type="button" data-smode="fixed" aria-pressed="${bSchemeMode === 'fixed'}">${t('固定一种', 'Fixed')}</button></div></div>` +
        `<div class="bw-scheme-grid">${bSchemes.map((sc, i) => {
          const bar = sc.ansi.map(c => `<i style="background:${c}"></i>`).join('');
          const badge = bSchemeMode !== 'follow' ? '' : i === bDarkScheme ? t('深色', 'Dark') : i === bLightScheme ? t('浅色', 'Light') : '';
          const isCur = bSchemeMode === 'fixed' ? i === bFixedScheme : !!badge;
          return `<button class="bw-scheme-card" data-bscheme="${i}" aria-pressed="${isCur}">` +
            `<div class="bw-scheme-term" style="background:${sc.bg};color:${sc.fg}"><div><span style="color:${sc.p2}">deploy@web</span>:~$ ls</div><div><span style="color:${sc.p4}">src</span>  <span style="color:${sc.p6}">bin</span>  <span style="color:${sc.p5}">a.js</span></div><div><span style="color:${sc.p3}">WARN</span> <span style="color:${sc.p1}">ERR</span> ok</div></div><div class="bw-ansi-bar">${bar}</div>` +
            `<div class="bw-scheme-meta"><strong>${sc.name}</strong><span>${badge}</span></div></button>`;
        }).join('')}</div>` +
        (bSchemeMode === 'follow'
          ? schemeRow('light', t('浅色外观时', 'In Light Mode'), bLightScheme) +
            schemeRow('dark', t('深色外观时', 'In Dark Mode'), bDarkScheme)
          : schemeRow('fixed', t('配色方案', 'Color Scheme'), bFixedScheme)) +
        `</div>` +
        `<div class="bw-set-group">` +
        `<div class="bw-set-row"><div><strong>${t('终端背景', 'Terminal background')}</strong><small>${t('使用配色自带底色或与窗口卡片融为一体', 'Use palette background or match window card')}</small></div><div class="bw-seg"><button type="button" data-tbg="scheme" aria-pressed="${bTermBgMode === 'scheme'}">${t('配色自带', 'Palette')}</button><button type="button" data-tbg="card" aria-pressed="${bTermBgMode === 'card'}">${t('与卡片一致', 'Match card')}</button></div></div>` +
        `<div class="bw-set-row"><label for="bset-font-sel"><strong>${t('字体', 'Font')}</strong></label>
          <div class="bw-term-options">
            <select class="bw-select" id="bset-font-sel"><option>JetBrains Mono</option><option>SF Mono</option><option>Fira Code</option></select>
            <div><label for="bset-sz">${fontSize}</label>
              ${numberField('sz', fontSize, bTermSize.toFixed(1), metric('terminal-min-font-size'), metric('terminal-max-font-size'), metric('terminal-font-step'))} px</div>
            <div><label for="bset-lh">${lineHeight}</label>
              ${numberField('lh', lineHeight, termLineHeight(), minLineHeight(), metric('terminal-max-line-height'))} px</div>
          </div></div>` +
        `<div class="bw-set-row"><div><strong>${t('光标样式', 'Cursor Style')}</strong></div><div class="bw-seg"><button type="button" data-tcur="block" aria-label="${cursors.block}" aria-pressed="${bTermCursor === 'block'}">${t('块状', 'Block')}</button><button type="button" data-tcur="bar" aria-label="${cursors.bar}" aria-pressed="${bTermCursor === 'bar'}">${t('竖线', 'Bar')}</button><button type="button" data-tcur="underline" aria-label="${cursors.underline}" aria-pressed="${bTermCursor === 'underline'}">${t('下划线', 'Underline')}</button></div></div>` +
        `</div>`;

      all('[data-bscheme]').forEach(b => b.onclick = () => {
        const idx = Number(b.dataset.bscheme);
        if (bSchemeMode === 'fixed') bFixedScheme = idx;
        else if (bSchemes[idx].dark) bDarkScheme = idx;
        else bLightScheme = idx;
        applyBScheme();
      });
      all('[data-smode]').forEach(b => b.onclick = () => {
        if (b.dataset.smode === 'fixed') bFixedScheme = activeSchemeIdx();
        bSchemeMode = b.dataset.smode;
        applyBScheme();
      });
      all('[data-tbg]').forEach(b => b.onclick = () => { bTermBgMode = b.dataset.tbg; applyBScheme(); });
      all('[data-tcur]').forEach(b => b.onclick = () => { bTermCursor = b.dataset.tcur; applyBScheme(); });
      all('[data-scheme-mode]').forEach(picker => picker.onchange = () => {
        const idx = Number(picker.value);
        if (picker.dataset.schemeMode === 'fixed') bFixedScheme = idx;
        else if (picker.dataset.schemeMode === 'light') bLightScheme = idx;
        else bDarkScheme = idx;
        applyBScheme();
      });
      $('#bset-font-sel').value = bTermFont;
      $('#bset-font-sel').onchange = e => { bTermFont = e.target.value; applyBScheme(); };
      const refreshMetrics = () => {
        applyBScheme(false);
        $('.bw-prev-head .mono').textContent = previewLabel();
      };
      const syncLine = bindNumberField('lh', value => { bCustomLineHeight = value; refreshMetrics(); });
      bindNumberField('sz', value => {
        bTermSize = value;
        if (bCustomLineHeight !== null) bCustomLineHeight = Math.max(bCustomLineHeight, minLineHeight());
        syncLine(termLineHeight(), minLineHeight());
        refreshMetrics();
      });
      return;
    }

    if (tab === 'appearance') {
      main.innerHTML =
        `<div class="bw-set-group"><div class="bw-set-row"><div><strong>${t('主题模式', 'Theme Mode')}</strong><small>${t('浅色与深色分别使用独立优化的配色层级', 'Tuned light and dark color hierarchies')}</small></div><div class="bw-seg"><button type="button" data-apptheme="light" aria-pressed="${theme === 'light'}">${t('浅色', 'Light')}</button><button type="button" data-apptheme="dark" aria-pressed="${theme === 'dark'}">${t('深色', 'Dark')}</button></div></div>` +
        `<div class="bw-set-row"><div><strong>${t('界面语言', 'Language')}</strong></div><div class="bw-seg"><button type="button" data-applang="zh" aria-pressed="${!en}">简体中文</button><button type="button" data-applang="en" aria-pressed="${en}">English</button></div></div></div>`;
      all('[data-apptheme]').forEach(b => b.onclick = () => chooseTheme(b.dataset.apptheme));
      all('[data-applang]').forEach(b => b.onclick = () => { en = b.dataset.applang === 'en'; renderAll(false); });
      return;
    }

    if (tab === 'general') {
      const label = t('启动时恢复会话', 'Restore sessions on launch');
      main.innerHTML = `
        <div class="bw-set-group"><div class="bw-set-row"><div><strong>${label}</strong>
          <small>${t('恢复上次的布局，手动连接后继续工作。', 'Restore the layout and reconnect manually.')}</small></div>
          <button class="bw-switch" id="bset-restore" aria-label="${label}" aria-pressed="${bRestoreTabs}"></button>
        </div></div>`;
      $('#bset-restore').onclick = () => { bRestoreTabs = !bRestoreTabs; renderSettingsView(); };
      return;
    }

    if (tab === 'transfers') {
      const modes = {
        ask: t('每次询问', 'Ask every time'), overwrite: t('覆盖', 'Replace'),
        skip: t('跳过', 'Skip'), rename: t('保留两者', 'Keep both')
      };
      main.innerHTML = `<div class="bw-set-group">
        <div class="bw-set-row"><div><strong>${t('最大并发任务数', 'Max concurrent transfers')}</strong>
          <small>${t('限制同时运行的传输任务数', 'Limit simultaneous transfers')}</small></div>
          ${numberField('c', t('最大并发任务数', 'Max concurrent transfers'), bSetMaxConc, 1, 8)}
        </div>
        <div class="bw-set-row"><strong>${t('同名文件冲突', 'On file conflict')}</strong>
          <div class="bw-seg">${Object.entries(modes).map(([key, text]) =>
            `<button data-conflict="${key}" aria-pressed="${conflictMode === key}">${text}</button>`).join('')}</div>
        </div></div>`;
      bindNumberField('c', value => {
        bSetMaxConc = value;
        scheduleTransfers();
      });
      all('[data-conflict]').forEach(button => button.onclick = () => {
        conflictMode = button.dataset.conflict;
        renderSettingsView();
      });
      return;
    }

    if (tab === 'vault') {
      main.innerHTML =
        `<div class="bw-set-group"><div class="bw-set-row"><div><strong>${t('应用启动密码锁', 'Startup master password')}</strong><small>${t('打开 Burrow 时输入主密码解锁本地密钥库', 'Unlock local vault with master password on launch')}</small></div><button class="bw-switch" id="bset-vlock" aria-pressed="${bSetVaultLock}"></button></div>` +
        `<div class="bw-set-row"><div><strong>${t('加密算法', 'Cipher')}</strong></div><span class="mono" style="color:var(--bw-sec)">XChaCha20-Poly1305</span></div>` +
        `<div class="bw-set-row"><div><strong>${t('托管私钥', 'Managed keys')}</strong></div><span class="mono" style="color:var(--bw-sec)">3 keys (ed25519)</span></div></div>`;
      $('#bset-vlock').onclick = () => { bSetVaultLock = !bSetVaultLock; renderSettingsView(); };
      return;
    }

    main.innerHTML =
      `<div class="bw-set-group"><div class="bw-set-row"><span>${t('当前版本', 'Version')}</span><span class="mono">v${release}</span></div>` +
      `<div class="bw-set-row"><span>${t('开源协议', 'License')}</span><span class="mono">MIT</span></div>` +
      `<div class="bw-set-row"><span>GitHub</span><a href="${repo}" style="color:var(--bw-blue-txt)">zeroy1024/Burrow ↗</a></div></div>`;
  }
  all('#bw-set-list .bw-set-item').forEach(btn => btn.onclick = () => {
    bSetQuery = $('#bw-set-search').value = '';
    bSetTab = btn.dataset.settab;
    renderSettingsView();
    syncScene();
  });
  $('#bw-set-search').oninput = e => {
    bSetQuery = e.target.value;
    $('#bset-main').parentNode.scrollTop = 0;
    renderSettingsView();
  };

  // Clone the samples together to preserve shared host, file and upstream gateway references.
  const initialDemo = structuredClone({
    allHosts, desktopHosts, remoteGroups, fileGroups, sidebarWidths, hostForwards,
    bFwdOpen, bStatsOpen, bSiderOpen, bFileSiderOpen, bGwSiderOpen,
    bSysUptimeSec, bNetDown, bNetUp, bFileSite, bFileTabs, localFs, localRoot, remoteFs,
    bSchemeMode, bLightScheme, bDarkScheme, bFixedScheme, bTermBgMode, bTermFont, bTermSize, bTermCursor, bCustomLineHeight,
    bSetTab, bSetVaultLock, bRestoreTabs, bSetMaxConc, enabled, bGateways, bGwIdx, bGwDefaultExit,
    mcpPort, bMcpOn, bMcpTab, bMcpSession, bMcpPending, bMcpCalls, bMcpBlocks, bMcpUptimeSec, approvalDeadline,
    bMcpKeys, bMcpPolicies, bMcpSessions, bMcpSessionLogs, bMcpAudit
  });

  function resetDemo() {
    if (mcpMask.classList.contains('open')) dismissMcpDialog();
    closeDemoDialog();
    ({
      allHosts, desktopHosts, remoteGroups, fileGroups, sidebarWidths, hostForwards,
      bFwdOpen, bStatsOpen, bSiderOpen, bFileSiderOpen, bGwSiderOpen,
      bSysUptimeSec, bNetDown, bNetUp, bFileSite, bFileTabs, localFs, localRoot, remoteFs,
      bSchemeMode, bLightScheme, bDarkScheme, bFixedScheme, bTermBgMode, bTermFont, bTermSize, bTermCursor, bCustomLineHeight,
      bSetTab, bSetVaultLock, bRestoreTabs, bSetMaxConc, enabled, bGateways, bGwIdx, bGwDefaultExit,
      mcpPort, bMcpOn, bMcpTab, bMcpSession, bMcpPending, bMcpCalls, bMcpBlocks, bMcpUptimeSec, approvalDeadline,
      bMcpKeys, bMcpPolicies, bMcpSessions, bMcpSessionLogs, bMcpAudit
    } = structuredClone(initialDemo));
    selectedHost = selectedSite = dragEntry = null;
    bHostQuery = bFileQuery = bGwQuery = bSetQuery = auditHost = '';
    for (const id of ['host', 'file', 'gw', 'set']) $('#bw-' + id + '-search').value = '';
    foldedGateways.clear();
    resetFileSessions();
    resetGatewayTest();
    localOpen = true;
    syncLocalPane();
    if (fileDock.classList.contains('collapsed')) $('#bq-collapse').click();
    fileGrid.style.removeProperty('--file-split');
    fileDock.style.removeProperty('--dock-size');
    $('#bw-fwd-card').style.removeProperty('--dock-size');
    focusFiles('remote');
    winEl.querySelectorAll('.bw-scroll, .bw-tab-list, .bw-stats').forEach(el => el.scrollTo(0, 0));

    switchBView('ssh');
    termSizeObserver.disconnect();
    applyBScheme(false);
    renderHostTree();
    workspace.reset(getHost('atlas-api'), desktopHosts[0]);
    renderTitleTabs();
    renderBFiles();
    renderBQueue();
    renderBGateways();
    renderBMcp();
    renderSettingsView();
    renderApTimer();
    showBToast(t('已重置演示', 'Demo reset'));
  }

  window.addEventListener('keydown', e => {
    if (e.defaultPrevented || (!simFsOpen && !winEl.contains(document.activeElement)) || !demoDialog.hidden || mcpMask.classList.contains('open')) return;
    const cmd = e.metaKey || (e.ctrlKey && e.shiftKey);
    const key = ({Digit1:'1', Digit2:'2', Digit3:'3', Digit4:'4', BracketLeft:'[', BracketRight:']', Backslash:'\\', Comma:','})[e.code] || e.key.toLowerCase();
    if (e.ctrlKey && key === 'tab' && bView === 'ssh') workspace.shortcut(e.shiftKey ? 'prevTab' : 'nextTab');
    else if ((e.metaKey || e.ctrlKey) && e.altKey && ['1','2'].includes(key)) switchBView(key === '1' ? 'ssh' : 'files');
    else if (cmd && key === ',') switchBView('themes');
    else if (cmd && key === '\\' && sidebars[bView]) $('#bw-toggle-sider').click();
    else if (cmd && key === 'f') {
      const target = $({ssh:'#bw-host-search',files:'#bw-file-search',gateway:'#bw-gw-search',themes:'#bw-set-search'}[bView] || '#none');
      if (!target) return;
      closePopup();
      if (target.closest('[inert]')) $('#bw-toggle-sider').click();
      target.focus({preventScroll:true});
      target.select();
    } else if (bView !== 'ssh') return;
    else if ((e.metaKey || e.altKey) && /^[1-4]$/.test(key)) workspace.shortcut(key);
    else if (cmd && (key === '[' || key === ']')) workspace.shortcut(key);
    else if (cmd && key === 'd') workspace.shortcut('split');
    else if (cmd && key === 'w') workspace.shortcut('close');
    else if (cmd && e.shiftKey && key === 't') workspace.shortcut('reopen');
    else if (cmd && key === 'n') connectDialog(false);
    else return;
    e.preventDefault();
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
    for (const area of previewAreas) {
      if (area.hasAttribute('data-nearby')) loadPreview(area);
      else {
        // Don't flash a previously loaded theme or language on a fast scroll.
        area.querySelectorAll('img[src]').forEach(img => img.removeAttribute('src'));
        if (area === wfViewport) wfCurrentSrc = '';
      }
    }
    if (dlg.open) setShot(dlgImg, dlg.dataset.shot, true);
    renderPillars();
    closePopup();
    translateDemoDialog();
    renderHostTree();
    applyBScheme(false);
    workspace.render();
    renderTitleTabs();
    renderBFiles();
    renderBQueue();
    renderBGateways();
    renderBMcp();
    renderSettingsView();
    renderApTimer();
    syncResponsivePanels();
    if (simFsOpen) layoutFsStage();
    requestAnimationFrame(() => { syncAllGlides(); window.BurrowMatrix?.rebuild(); });
    if (retype) startTypewriter();
  }

  $('#lang-btn').onclick = () => { en = !en; renderAll(); };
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
  // Keep the list outside the clipped hero and position it in viewport coordinates.
  document.body.append(pop);
  function closeDownloads() {
    pop.hidden = true;
    more.setAttribute('aria-expanded', 'false');
  }
  function placeDownloads() {
    if (pop.hidden) return;
    const rect = more.closest('.picker').getBoundingClientRect();
    const top = $('#topbar').getBoundingClientRect().bottom + 8;
    const bottom = (window.visualViewport?.height || window.innerHeight) - 12;
    if (rect.bottom <= top || rect.top >= bottom) return closeDownloads();
    const below = bottom - rect.bottom - 8;
    const above = rect.top - top - 8;
    const up = below < pop.scrollHeight + 2 && above > below;
    pop.style.maxHeight = (up ? above : below) + 'px';
    pop.style.top = (up ? rect.top - 8 - pop.offsetHeight : rect.bottom + 8) + 'px';
    pop.style.left = Math.max(12, Math.min(rect.left, root.clientWidth - pop.offsetWidth - 12)) + 'px';
  }
  function openDownloads() {
    pop.hidden = false;
    more.setAttribute('aria-expanded', 'true');
    placeDownloads();
    pop.scrollTop = 0;
  }
  more.onclick = () => pop.hidden ? openDownloads() : closeDownloads();
  pop.onclick = e => { if (e.target.closest('a')) closeDownloads(); };
  function dismissDownloads(e) {
    if (!pop.hidden && !more.contains(e.target) && !pop.contains(e.target)) closeDownloads();
  }
  document.addEventListener('pointerdown', dismissDownloads);
  document.addEventListener('focusin', dismissDownloads);
  window.addEventListener('scroll', placeDownloads, { passive: true });
  window.addEventListener('resize', placeDownloads);
  window.visualViewport?.addEventListener('resize', placeDownloads);
  document.addEventListener('keydown', e => {
    if (pop.hidden) {
      if (e.target !== more || !['ArrowDown', 'ArrowUp'].includes(e.key)) return;
      openDownloads();
    }
    if (e.key === 'Escape') {
      e.preventDefault();
      closeDownloads();
      more.focus({ preventScroll: true });
      return;
    }
    const links = [...pop.querySelectorAll('a')];
    const i = links.indexOf(e.target);
    if (e.key === 'Tab') {
      // Preserve the tab order the links would have inside the picker.
      if (e.target === more && !e.shiftKey) {
        e.preventDefault();
        links[0].focus();
      } else if ((e.shiftKey && i === 0) || (!e.shiftKey && i === links.length - 1)) {
        if (e.shiftKey) e.preventDefault();
        closeDownloads();
        more.focus({ preventScroll: true });
      }
      return;
    }
    const next = { ArrowDown: (i + 1) % links.length, ArrowUp: i <= 0 ? links.length - 1 : i - 1, Home: 0, End: links.length - 1 };
    if (!Object.hasOwn(next, e.key)) return;
    e.preventDefault();
    links[next[e.key]].focus();
  });

  const dlg = $('#lightbox'), dlgImg = $('#dlg-img'), dlgTitle = $('#dlg-title');
  function openBox(key, title) {
    dlg.dataset.shot = key;
    setShot(dlgImg, key, true);
    dlgTitle.textContent = dlgImg.alt = title;
    dlg.showModal();
  }
  $('#wf-viewport').onclick = () => {
    const item = wfData[wfIdx];
    openBox(item.key, t(item.zh, item.en));
  };
  all('[data-zoom]').forEach(btn => btn.onclick = () => openBox(btn.dataset.zoom, btn.querySelector('img').alt));
  $('#dlg-close').onclick = () => dlg.close();
  dlg.onclick = e => { if (e.target === dlg) dlg.close(); };

  resetFileSessions();
  workspace.open(getHost('atlas-api'),desktopHosts[0]);
  renderAll(true);
  syncHeroWithScroll(window.scrollY);
})();
