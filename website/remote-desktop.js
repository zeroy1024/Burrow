(() => {
  const desktops = new WeakMap();
  let nextDesktop = 0;
  const services = [
    { name: 'atlas-api', replicas: 4, rpm: '8,210', latency: 42, time: '09:32' },
    { name: 'atlas-worker', replicas: 3, rpm: '1,480', latency: 28, time: '09:34' },
    { name: 'atlas-web', replicas: 2, rpm: '2,796', latency: 19, time: '09:36' },
  ];
  const points = Array.from({ length: 106 }, (_, i) => {
    const peak = (x, w) => Math.exp(-(((i - x) / w) ** 2));
    const value = 140 - .61 * i - 8 * Math.sin(i * 1.5) - 14 * Math.cos(i / 5) - 7 * Math.cos(i / 3)
      - 31 * peak(72, 8) - 18 * peak(38, 6);
    return `${i * 6},${value.toFixed(1)}`;
  }).join(' ');

  function createDesktop(host) {
    const gradient = 'rd-fill-' + ++nextDesktop;
    host.classList.add('rd-host');
    host.innerHTML = `
      <div class="rd-screen">
        <div class="rd-window">
          <div class="rd-bar"></div>
          <div class="rd-nav"></div>
          <div class="rd-content"></div>
        </div>
        <div class="rd-popup" hidden></div>
        <div class="rd-taskbar"></div>
      </div>`;
    const find = sel => host.querySelector(sel);
    const screen = find('.rd-screen'), win = find('.rd-window'), popup = find('.rd-popup');
    // Measure in local coordinates so the phone's rotated stage keeps the same desktop ratio.
    new ResizeObserver(([{ contentRect: { width, height } }]) => {
      host.style.setProperty('--rd-dpr', window.devicePixelRatio);
      screen.style.transform = `translate(-50%, -50%) scale(${Math.min(width / 710, height / 806)})`;
    }).observe(host);

    // Panning belongs to the local viewport and stays available in view-only mode.
    host.addEventListener('pointerdown', e => {
      if (!host.classList.contains('native-size')) return;
      if (e.button !== 1 && !(e.button === 0 && (e.metaKey || (e.ctrlKey && e.altKey)))) return;
      e.preventDefault();
      host.setPointerCapture(e.pointerId);
      const left = host.scrollLeft, top = host.scrollTop;
      const scale = Number(getComputedStyle(host).getPropertyValue('--win-scale')) || 1;
      const rotated = !!host.closest('.is-rotated');
      host.classList.add('rd-panning');
      host.onpointermove = event => {
        const dx = (event.clientX - e.clientX) / scale, dy = (event.clientY - e.clientY) / scale;
        host.scrollTo(left - (rotated ? dy : dx), top - (rotated ? -dx : dy));
      };
      host.onlostpointercapture = () => {
        host.onpointermove = null;
        host.classList.remove('rd-panning');
      };
    });

    let protocol, en, tab = 0, selected = 0, app = '';
    const t = (zh, english) => en ? english : zh;
    const tabs = () => [t('概览', 'Overview'), t('服务', 'Services'), t('部署', 'Deployments')];
    const apps = () => ({
      start: t('开始', 'Start'), files: t('文件', 'Files'), terminal: t('终端', 'Terminal'),
      atlas: 'Atlas', settings: t('系统信息', 'System information'),
    });
    const button = (key, label, content) =>
      `<button type="button" data-rd="${key}" title="${label}" aria-label="${label}">${content}</button>`;

    function titlebar() {
      find('.rd-bar').innerHTML = `◉ <b>Atlas &nbsp; / &nbsp; ${t('生产环境', 'Production')}</b>
        ${button('min', t('最小化', 'Minimize'), '─')}
        ${win.classList.contains('rd-max') ? button('max', t('还原', 'Restore'), '❐') : button('max', t('最大化', 'Maximize'), '□')}
        ${button('close', t('关闭', 'Close'), '×')}`;
    }

    function chrome() {
      titlebar();
      find('.rd-nav').innerHTML = `
        <svg width="30" height="30" aria-hidden="true"><path d="M0 26 14 2 29 26H21L14 14 7 26Z" fill="var(--rd-blue)"/><path d="M11 26L14 20 18 26Z" fill="#11aaa0"/></svg>
        <b>Atlas</b>${tabs().map((title, i) => button('tab-' + i, title, title)).join('')}`;
      const icons = ['<svg width="24" height="24" aria-hidden="true"><path fill="var(--rd-blue)" d="M0 0h11v11H0zM13 0h11v11H13zM0 13h11v11H0zM13 13h11v11H13z"/></svg>', '▰', '›_', 'A', '⚙'];
      find('.rd-taskbar').innerHTML = Object.entries(apps()).map(([id, label], i) =>
        button(id, label, `<i>${icons[i]}</i>`)).join('') + '<time>09:41<br>2026/12/23</time>';
    }

    function chart() {
      return `<div class="rd-card"><b>${t('请求量 · 近一小时', 'Requests · Last hour')}</b>
        <svg viewBox="0 0 630 210" width="100%" aria-hidden="true">
          <defs><linearGradient id="${gradient}" x2="0" y2="1"><stop stop-color="#3574ed" stop-opacity=".38"/><stop offset="1" stop-color="#3574ed" stop-opacity=".02"/></linearGradient></defs>
          ${[30, 75, 120, 165].map(y => `<path stroke="var(--rd-line)" d="M0 ${y}h630"/>`).join('')}
          <polygon points="0,165 ${points} 630,165" fill="url(#${gradient})"/>
          <polyline fill="none" stroke="var(--rd-blue)" stroke-linejoin="round" stroke-width="3" points="${points}"/>
          ${['08:40', '08:55', '09:10', '09:25', '09:40'].map((x, i) => `<text x="${i * 146}" y="192" fill="var(--rd-muted)">${x}</text>`).join('')}
        </svg></div>`;
    }

    function dashboard() {
      find('.rd-nav').querySelectorAll('button').forEach((b, i) => b.setAttribute('aria-pressed', i === tab));
      const service = services[selected], deploying = tab === 2;
      const heading = tab === 0 ? t('服务状态', 'Service health') : deploying ? t('部署记录', 'Deployment history') : service.name;
      const metrics = deploying
        ? [[t('版本', 'Version'), 'v2.8.4'], [t('已部署', 'Deployed'), '3 / 3'], [t('总耗时', 'Duration'), '4 min']]
        : [[t('每分钟请求', 'Requests / min'), tab ? service.rpm : '12,486'],
          [t('响应时间 P95', 'P95 latency'), (tab ? service.latency : 42) + ' ms'], [t('可用性', 'Uptime'), '99.99%']];
      const rows = services.map(({ name, replicas, time }, i) =>
        `<button type="button" data-rd="service-${i}" aria-pressed="${tab === 1 && i === selected}">
          <i></i><b>${name}</b><span>v2.8.4</span><span>${deploying ? time : `${replicas} / ${replicas}`}</span>
          <strong>${deploying ? t('已完成', 'Complete') : t('运行中', 'Running')}</strong>
        </button>`).join('');
      find('.rd-content').innerHTML = `<div class="rd-page">
        <div class="rd-title">${heading}<small>● &nbsp;${t('全部正常', 'All systems online')}</small></div>
        <div class="rd-numbers">${metrics.map(([label, value]) => `<div class="rd-card">${label}<b>${value}</b></div>`).join('')}</div>
        ${tab === 0 ? chart() : ''}
        <div class="rd-card rd-rows">${rows}</div>
        ${tab === 1 ? `<div class="rd-card rd-rows">${Array.from({ length: service.replicas }, (_, i) =>
          `<div><i></i><b>${service.name}-0${i + 1}</b><span>10.0.${selected}.${21 + i}</span><strong>HTTP 200</strong></div>`).join('')}</div>` : ''}
        ${deploying ? '<pre class="rd-card">$ docker compose up -d\n' + services.map(s => '✓ ' + s.name + '   v2.8.4   healthy').join('\n') + '</pre>' : ''}
      </div>`;
    }

    function taskbar() {
      find('.rd-taskbar').querySelectorAll('button').forEach(b =>
        b.setAttribute('aria-pressed', b.dataset.rd === (app || (win.inert ? '' : 'atlas'))));
      popup.hidden = !app;
      if (!app) { popup.replaceChildren(); return; }
      popup.classList.toggle('rd-console', app === 'terminal');
      const labels = apps();
      popup.innerHTML = `<b>${labels[app]}</b>`;
      if (app === 'start') {
        popup.innerHTML += Object.keys(labels).slice(1).map(id => button(id, labels[id], labels[id])).join('');
      } else {
        popup.appendChild(document.createElement('pre')).textContent = {
          files: 'C:\\Atlas\\\n\ncompose.yaml\nconfig.json\nrelease.log',
          terminal: 'PS C:\\Atlas> docker compose ps\n\n' + services.map(s => s.name.padEnd(16) + 'healthy').join('\n'),
          settings: `${protocol}   ·   1420 × 1612\nAtlas   ·   v2.8.4`,
        }[app];
      }
    }

    screen.addEventListener('click', e => {
      const action = e.target.closest('button')?.dataset.rd;
      const previous = app;
      app = '';
      if (action === 'min' || action === 'close' || action === 'atlas') {
        win.inert = action !== 'atlas' || (!previous && !win.inert);
        if (action === 'close') { tab = selected = 0; win.classList.remove('rd-max'); titlebar(); dashboard(); }
      } else if (action === 'max') {
        win.classList.toggle('rd-max');
        titlebar();
      } else if (action?.startsWith('tab-') || action?.startsWith('service-')) {
        if (action.startsWith('service-')) { selected = Number(action.slice(8)); tab = 1; }
        else tab = Number(action.slice(4));
        dashboard();
      } else if (action && action !== previous) app = action;
      taskbar();
      if (e.detail === 0 && action) {
        const key = win.inert && (action === 'min' || action === 'close') ? 'atlas' : action;
        find(`[data-rd="${key}"]`)?.focus({ preventScroll: true });
      }
    });
    return options => {
      if (options.protocol !== protocol) {
        tab = selected = 0;
        app = '';
        win.inert = false;
        win.classList.remove('rd-max');
      }
      host.classList.toggle('rd-dark', options.theme === 'dark');
      screen.inert = host.classList.contains('view-only');
      const status = host.parentElement.querySelector('.bw-pane-dim');
      const type = options.protocol === 'JumpServer' ? 'RDP' : options.protocol;
      const mode = screen.inert ? (options.en ? ' · View only' : ' · 仅查看') : '';
      status.textContent = type + mode + '　1420 × 1612';
      if (!options.refresh && en === options.en && protocol === options.protocol) return;
      ({ protocol, en } = options);
      chrome();
      dashboard();
      taskbar();
    };
  }

  window.renderRemoteDesktop = (host, options) => {
    if (!desktops.has(host)) desktops.set(host, createDesktop(host));
    desktops.get(host)(options);
  };
})();
