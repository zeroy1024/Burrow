// Each tab owns a binary split tree. Leaves retain their terminal or desktop
// element when moved, so a drag never reconnects a session or erases input.
window.createSessionWorkspace = function ({ win, t, metric, gutter, beginResize, icon, point, popup, content, refresh, tabStrip, onFocus, chooseHost, openFiles,
  canConnect, captureRoute, confirmClose, onSessionsChanged, shortcutLabel }) {
  const panes = win.querySelector('#bw-panes');
  const view = panes.closest('.bw-view');
  const {list:tabs, reveal:revealTab} = tabStrip;
  const strip = win.querySelector('.bw-titlebar');
  const minWidth = metric('size-pane-min-width'), minHeight = metric('size-pane-min-height');
  const previewInset = metric('size-preview-inset');
  const dividerStep = metric('divider-keyboard-step');
  const grabX = metric('size-drag-grab-x'), grabY = metric('size-drag-grab-y');
  const pillOffset = metric('space-lg'), pillFlipOffset = metric('space-md');
  const scrollZone = metric('size-auto-scroll-zone');
  const enter = metric('duration-pane-enter');
  const durations = { enter, close: enter, zoom: metric('duration-zoom'), drop: metric('duration-drop') };
  const items = [], closed = [];
  const reduced = matchMedia('(prefers-reduced-motion: reduce)');
  const coarse = matchMedia('(pointer: coarse)');
  const leaves = node => !node ? [] : node.host ? [node] : [...leaves(node.a), ...leaves(node.b)];
  const connected = () => items.flatMap(tab => leaves(tab.root));
  const branch = (a, b, stacked = false, ratio = .5) => ({ a, b, stacked, ratio });
  const leaf = host => ({ host, gatewayRoute: captureRoute(host), cwd: host.id === 'lab-mini' ? '~/Projects/Burrow' : '/srv/app',
    history: [], histIdx: 0, extra: [], cleared: false });
  let active, cancelDrag, layoutTimer, pendingFocus;

  // A cancelled drag must leave divider positions and session elements intact.
  function remap(node, visit) {
    if (node.host) return visit(node);
    const a = remap(node.a, visit), b = remap(node.b, visit);
    if (a === node.a && b === node.b) return node;
    return a && b ? branch(a, b, node.stacked, node.ratio) : a || b;
  }

  function tabFor(root) {
    return { root, focus: leaves(root)[0], zoom: false };
  }

  function open(host, sibling) {
    if (!canConnect(host) || (sibling && !canConnect(sibling))) return false;
    active = tabFor(sibling ? branch(leaf(host), leaf(sibling), false, sibling.protocol ? .39 : .505) : leaf(host));
    items.push(active);
    render('enter', true);
    // The initial example pair must not take focus from the rest of the page.
    if (!sibling) focusCurrent();
    return true;
  }

  function select(tab) {
    active = tab;
    render();
    focusCurrent();
  }

  function remove(tab, session) {
    tab.root = session === tab.root ? null : remap(tab.root, s => s === session ? null : s);
    tab.zoom = false;
    if (!tab.root) {
      const i = items.indexOf(tab);
      items.splice(i, 1);
      if (active === tab) active = items[Math.min(i, items.length - 1)];
    } else if (tab.focus === session) tab.focus = leaves(tab.root)[0];
  }

  function close(tab, session = tab.root) {
    const whole = tab.root === session;
    confirmClose(whole, () => {
      if (whole) {
        const { host, gatewayRoute } = tab.focus;
        closed.push({ host, gatewayRoute });
        if (closed.length > 20) closed.shift();
      }
      remove(tab, session);
      render('close', true);
      focusCurrent();
    });
  }

  function split(s) {
    if (leaves(active.root).length >= 4 || !s.bounds || !canConnect(s.host)) return;
    // A maximized pane must fit the new split after restoring its old bounds.
    let stacked = !active.root.host && s.bounds.h > s.bounds.w;
    if (!canSplit(s.bounds, stacked)) stacked = !stacked;
    if (!canSplit(s.bounds, stacked)) return;
    const child = leaf(s.host);
    active.root = remap(active.root, node => node === s ? branch(s, child, stacked) : node);
    active.zoom = false;
    active.focus = s;
    render('enter', true);
    focusCurrent();
    if (reduced.matches) focus(child, true);
    else pendingFocus = child;
  }

  function zoom(s) {
    if (active.root.host) return;
    active.zoom = !active.zoom;
    active.focus = s;
    render('zoom');
    focusCurrent();
  }

  function focusCurrent() {
    const session = active?.focus;
    const apply = () => {
      if (session !== active?.focus || !panes.clientWidth || panes.closest('[inert], [hidden]')) return;
      const terminal = session && !session.host.protocol && !coarse.matches;
      const target = terminal ? session.el.querySelector('input') : session?.el || win;
      target.focus({ preventScroll: true });
    };
    // A new session can be opened from a form that still owns keyboard focus.
    if (panes.closest('[inert]')) requestAnimationFrame(apply);
    else apply();
  }

  function focus(s, keyboard = false) {
    pendingFocus = null;
    if (active.focus !== s) {
      active.focus = s;
      if (active.zoom) render('zoom');
      else syncFocus();
    }
    if (keyboard) focusCurrent();
  }

  // An explicit selection or new input wins over the split's delayed focus.
  win.addEventListener('pointerdown', () => { pendingFocus = null; }, true);
  win.addEventListener('keydown', () => { pendingFocus = null; }, true);

  function syncFocus() {
    for (const s of leaves(active?.root)) s.el.classList.toggle('focused', active.focus === s);
    renderTabs();
    onFocus(active?.focus);
  }

  function tabMenu(el, tab) {
    const group = !tab.root.host;
    const splitUp = group ? `<button data-unpack>${icon('layout-grid')}${t('取消会话分组','Ungroup sessions')}</button>` : '';
    const files = !group && !tab.root.host.protocol && !tab.root.host.temporary ? `<button data-files>${icon('folder-sync')}${t('文件传输', 'File transfer')}</button>` : '';
    const menu = popup(el, splitUp + files + `<button data-close>${icon('x')}${t('关闭标签', 'Close tab')}</button>`);
    menu.querySelector('[data-close]').onclick = () => close(tab);
    if (files) menu.querySelector('[data-files]').onclick = () => openFiles(tab.root.host.id);
    if (group) menu.querySelector('[data-unpack]').onclick = () => {
      const next = leaves(tab.root).map(tabFor);
      items.splice(items.indexOf(tab), 1, ...next);
      if (tab === active) active = next.find(x => x.focus === tab.focus);
      render('enter');
      focusCurrent();
    };
  }

  function renderTabs() {
    const hadFocus = tabs.contains(document.activeElement);
    const previous = items.map(tab => tab.button?.isConnected ? tab.button.offsetLeft : null);
    const names = items.map(tab => tab.focus.host.id);
    const counts = new Map();
    tabs.replaceChildren();
    for (const tab of items) {
      const { id, ip, label } = tab.focus.host;
      const peers = leaves(tab.root).filter(s => s !== tab.focus);
      const shared = names.indexOf(id) !== names.lastIndexOf(id);
      const partner = shared && peers.length ? peers[0].host.id : '';
      const extra = peers.length - (partner ? 1 : 0);
      const name = partner ? `${id} · ${partner}` : id;
      const count = (counts.get(name) || 0) + 1;
      counts.set(name, count);
      const button = tab.button ||= document.createElement('button');
      button.className = 'bw-tab';
      button.setAttribute('role','tab');
      button.dataset.btab = id;
      button.title = [`${id} · ${label || ip}`, ...peers.map(s => `${s.host.id} · ${s.host.label || s.host.ip}`)].join('\n');
      button.setAttribute('aria-selected', String(tab === active));
      button.innerHTML = (peers.length ? icon('layout-grid','sm') : '<span class="bw-dot-on"></span>') +
        '<strong></strong>' + (partner ? '<span class="bw-tab-peer"></span>' : '') +
        (extra ? `<span>+${extra}</span>` : '') + (count > 1 ? `<small>(${count})</small>` : '') +
        `<span class="bw-tab-x" title="${t('关闭标签','Close tab')}">${icon('x','sm')}</span>`;
      button.querySelector('strong').textContent = id;
      if (partner) button.querySelector('.bw-tab-peer').textContent = '· ' + partner;
      button.onclick = e => e.target.closest('.bw-tab-x') ? close(tab) : select(tab);
      button.oncontextmenu = e => { e.preventDefault(); tabMenu(button,tab); };
      button.onauxclick = e => { if (e.button === 1) close(tab); };
      button.onpointerdown = e => {
        if (!peers.length && !e.target.closest('.bw-tab-x')) startDrag(e, tab, tab.root);
      };
      tabs.append(button);
    }
    revealTab();
    if (hadFocus && active && tabs.clientWidth) active.button.focus({ preventScroll: true });
    if (reduced.matches || !tabs.clientWidth) return;
    const easing = getComputedStyle(win).getPropertyValue('--displace').trim();
    items.forEach(({ button }, i) => {
      const x = previous[i];
      if (x === null) {
        button.animate([{ opacity: 0, transform: 'scale(.94)' }, { opacity: 1, transform: 'none' }], { duration: metric('duration-collapse'), easing: 'ease-out' });
      } else if (x !== button.offsetLeft) {
        button.animate([{ transform: 'translateX(' + (x - button.offsetLeft) + 'px)' }, { transform: 'none' }], { duration: metric('duration-displace'), easing });
      }
    });
  }

  function makePane(s) {
    const el = document.createElement('section');
    s.el = el;
    el.className = 'bw-pane';
    el.tabIndex = -1;
    el.innerHTML = `<div class="bw-pane-head">
      <div class="bw-pane-left"><span class="bw-kbd"></span><strong></strong><span class="mono bw-pane-addr"></span></div>
      <div class="bw-pane-acts"><button data-split>${icon('columns-2')}</button><button data-max></button><button data-close>${icon('x')}</button></div>
    </div>`;
    el.querySelector('strong').textContent = s.host.id;
    el.querySelector('.bw-pane-addr').textContent = s.host.label || s.host.ip + ':22';
    const header = el.querySelector('.bw-pane-left');
    header.onpointerdown = e => startDrag(e, active, s);
    header.ondblclick = () => zoom(s);
    el.querySelector('[data-split]').onclick = () => split(s);
    el.querySelector('[data-max]').onclick = () => zoom(s);
    el.querySelector('[data-close]').onclick = () => close(active, s);
    el.addEventListener('click', e => {
      if (e.target.closest('.bw-pane-acts')) return;
      const textSelection = getSelection().toString();
      focus(s, !textSelection && (s.host.protocol ? !s.el.contains(document.activeElement) : !coarse.matches));
    });
    el.onfocusin = e => { if (e.target.matches('input')) focus(s); };
    content(s);
  }

  // Use native pane minimums until the whole demo becomes smaller than them.
  const minSize = (node, y) => node.host ? (y ? minHeight : minWidth) : node.stacked === y
    ? minSize(node.a,y) + minSize(node.b,y) + gutter : Math.max(minSize(node.a,y), minSize(node.b,y));
  function rect(el,x,y,w,h) {
    Object.assign(el.style, { left:x+'px', top:y+'px', width:w+'px', height:h+'px' });
  }

  function divider(node) {
    const bar = document.createElement('div');
    bar.className = 'bw-split-handle';
    bar.tabIndex = 0;
    const y = node.stacked;
    const resize = value => {
      const next = splitSize(node, node.total, value);
      if (next === node.size) return;
      node.ratio = next / node.total;
      layout();
    };
    bar.setAttribute('role', 'separator');
    bar.setAttribute('aria-orientation', y ? 'horizontal' : 'vertical');
    bar.ondblclick = () => {
      node.ratio = .5;
      layout();
    };
    bar.onpointerdown = e => {
      beginResize(e);
      bar.classList.add('dragging');
      const axis = y ? 'y' : 'x';
      const start = point(e)[axis], initial = node.size;
      bar.onpointermove = ev => resize(initial + point(ev)[axis] - start);
      bar.onlostpointercapture = () => { bar.onpointermove = null; bar.classList.remove('dragging'); };
    };
    bar.onkeydown = e => {
      const step = y ? { ArrowUp:-dividerStep, ArrowDown:dividerStep } : { ArrowLeft:-dividerStep, ArrowRight:dividerStep };
      if (!step[e.key]) return;
      e.preventDefault();
      resize(node.size + step[e.key]);
    };
    return bar;
  }

  function splitSize(node, total, value) {
    const left = minSize(node.a, node.stacked), right = minSize(node.b, node.stacked);
    return total < left + right ? Math.round(total * left / (left + right))
      : Math.max(left, Math.min(total - right, Math.round(value)));
  }

  function canSplit(bounds, stacked) {
    return stacked ? bounds.h >= 2 * minHeight + gutter && bounds.w >= minWidth
      : bounds.w >= 2 * minWidth + gutter && bounds.h >= minHeight;
  }

  function arrange(node, x, y, w, h, visit, splitBar) {
    if (node.host) {
      visit(node, { x, y, w, h });
      return;
    }
    const vertical = node.stacked;
    const total = (vertical ? h : w) - gutter;
    const size = splitSize(node, total, total * node.ratio);
    if (splitBar) splitBar(node, size, total, x, y, w, h);
    if (vertical) {
      arrange(node.a, x, y, w, size, visit, splitBar);
      arrange(node.b, x, y+size+gutter, w, total-size, visit, splitBar);
    } else {
      arrange(node.a, x, y, size, h, visit, splitBar);
      arrange(node.b, x+size+gutter, y, total-size, h, visit, splitBar);
    }
  }

  function layout() {
    const w = panes.clientWidth, h = panes.clientHeight;
    if (!active || !w || !h) return;
    const full = leaves(active.root).length >= 4;
    arrange(active.root, 0, 0, w, h, (s, bounds) => {
      s.bounds = bounds;
      if (active.zoom && active.focus === s) rect(s.el, 0, 0, w, h);
      else rect(s.el, bounds.x, bounds.y, bounds.w, bounds.h);
      s.el.querySelector('[data-split]').disabled = full || (!canSplit(bounds, true) && !canSplit(bounds, false));
    }, (node, size, total, x, y, width, height) => {
      if (active.zoom) return;
      node.total = total;
      node.size = size;
      const bar = node.divider ||= divider(node);
      if (!bar.isConnected) panes.append(bar);
      bar.title = t('拖动调整分屏比例，双击重置','Drag to resize panes, double-click to reset');
      bar.setAttribute('aria-valuenow', Math.round(100 * size / total));
      if (node.stacked) rect(bar, x, y+size, width, gutter);
      else rect(bar, x+size, y, gutter, height);
    });
  }

  new ResizeObserver(layout).observe(panes);

  function render(motion, changed = false) {
    cancelDrag?.();
    pendingFocus = null;
    const sessions = leaves(active?.root);
    for (const el of [...panes.children]) {
      if (sessions.some(s => s.el === el)) continue;
      if (motion === 'close' && el.classList.contains('bw-pane') && !reduced.matches) {
        el.removeAttribute('id');
        el.querySelectorAll('[id]').forEach(child => child.removeAttribute('id'));
        el.inert = true;
        el.classList.add('closing');
        setTimeout(() => el.remove(),metric('duration-pane-close'));
      } else el.remove();
    }
    view.style.setProperty('--min-pane-w', (active ? minSize(active.root, false) : minWidth) + 'px');
    view.style.setProperty('--min-pane-h', (active ? minSize(active.root, true) : minHeight) + 'px');
    panes.classList.toggle('single', sessions.length === 1);
    clearTimeout(layoutTimer);
    const duration = durations[motion];
    panes.classList.toggle('moving', !!duration && !reduced.matches);
    if (duration && !reduced.matches) {
      panes.style.setProperty('--pane-duration', duration + 'ms');
      layoutTimer = setTimeout(() => {
        panes.classList.remove('moving');
        if (pendingFocus && active.focus.el.contains(document.activeElement)) focus(pendingFocus, true);
        pendingFocus = null;
      }, duration);
    }
    if (!sessions.length) {
      panes.innerHTML = `<button class="bw-empty">${icon('plus')}${t('新建会话','New session')}</button>`;
      panes.firstChild.onclick = e => chooseHost(e.currentTarget);
    }
    sessions.forEach((s,i) => {
      if (!s.el) makePane(s);
      const el = s.el;
      el.id = 'bw-pane-' + (i+1);
      el.classList.toggle('entering', !el.isConnected && !!motion);
      el.inert = active.zoom && active.focus !== s;
      el.classList.toggle('zoomed',active.zoom);
      el.classList.toggle('concealed',active.zoom && active.focus !== s);
      el.querySelector('.bw-kbd').textContent = shortcutLabel('⌘' + (i+1));
      el.querySelector('.bw-pane-left').title = t('拖到窗格中央交换，拖到边缘分屏，双击放大或还原',
        'Drag to the center to swap, to an edge to split, or double-click to zoom');
      const max = el.querySelector('[data-max]');
      max.innerHTML = icon(active.zoom ? 'restore' : 'maximize-2');
      max.title = active.zoom ? t('还原窗格','Restore pane') : t('最大化窗格','Maximize pane');
      el.querySelector('[data-split]').title = t('分屏','Split pane') + '  ' + shortcutLabel('⌘D');
      el.querySelector('[data-close]').title = t('关闭窗格','Close pane') + '  ' + shortcutLabel('⌘W');
      if (!el.isConnected) panes.append(el);
      refresh(s,i);
    });
    layout();
    if (changed) onSessionsChanged(connected());
    syncFocus();
  }

  function insert(root, target, session, edge) {
    const before = edge === 'left' || edge === 'top';
    const pair = branch(before ? session : target, before ? target : session, edge === 'top' || edge === 'bottom');
    return remap(root, s => s === target ? pair : s);
  }

  function sameLayout(a, b) {
    return a === b || (!a.host && !b.host && a.stacked === b.stacked &&
      sameLayout(a.a, b.a) && sameLayout(a.b, b.b));
  }

  // Pane headers can swap in the central 40%. A host or tab can only add a
  // split, so a drop must never displace an existing connection.
  function planDrop(target, local, rx, ry) {
    const center = Math.abs(rx-.5) <= .2 && Math.abs(ry-.5) <= .2;
    if (local && center) return { edge: 'swap' };
    let area = target.bounds;
    let remaining = active.root;
    if (local) {
      remaining = remap(active.root, s => s === local ? null : s);
      arrange(remaining, 0, 0, panes.clientWidth, panes.clientHeight, (s, bounds) => {
        if (s === target) area = bounds;
      });
    } else if (leaves(active.root).length >= 4) return null;
    // A new connection dropped near the middle of a narrow column can
    // still split vertically. Keep explicit edge choices directional.
    let stacked = Math.abs(ry-.5) > Math.abs(rx-.5);
    if (center && !canSplit(area, stacked)) stacked = !stacked;
    if (!canSplit(area, stacked)) return local ? { edge: 'swap' } : null;
    const edge = stacked ? (ry < .5 ? 'top' : 'bottom') : (rx < .5 ? 'left' : 'right');
    if (!local) return { edge };
    const root = insert(remaining, target, local, edge);
    return sameLayout(active.root, root) ? null : { edge, root };
  }

  // The local point conversion also handles the rotated phone stage.
  function startDrag(e, source, session, host) {
    if (e.button !== 0 || !e.isPrimary) return;
    cancelDrag?.();
    const handle = e.currentTarget;
    const pointer = e.pointerId;
    const from = point(e);
    const scrollTabs = e.pointerType === 'touch' && tabs.contains(handle) && tabs.scrollWidth > tabs.clientWidth;
    const controller = new AbortController();
    const { signal } = controller;
    let ghost, drop, target, plan, index, scrollFrame;
    function pillPosition(pos, size, limit) {
      return pos + pillOffset + size + gutter <= limit ? pos + pillOffset : Math.max(gutter, pos - size - pillFlipOffset);
    }
    function move(ev) {
      if (ev.pointerId !== pointer) return;
      cancelAnimationFrame(scrollFrame);
      const p = point(ev);
      if (!ghost) {
        if (Math.hypot(p.x - from.x, p.y - from.y) < previewInset) return;
        // Pan along the strip, drag toward a pane. Both axes are local to the rotated stage.
        if (scrollTabs && Math.abs(p.x - from.x) >= Math.abs(p.y - from.y)) return finish();
        handle.setPointerCapture(pointer);
        ghost = document.createElement('div');
        ghost.className = host ? 'bw-ghost host' : 'bw-ghost';
        const h = host || session.host;
        ghost.innerHTML = icon(h.protocol ? 'laptop' : 'square-terminal') + '<strong></strong>';
        ghost.lastChild.textContent = h.id;
        drop = document.createElement('div');
        drop.className = 'bw-drop';
        win.append(ghost, drop);
        handle.classList.add('lifted');
      }
      const gx = host ? pillPosition(p.x, ghost.offsetWidth, win.clientWidth) : p.x - grabX;
      const gy = host ? pillPosition(p.y, ghost.offsetHeight, win.clientHeight) : p.y - grabY;
      const lift = host || reduced.matches ? '' : ' rotate(-.6deg) scale(1.03)';
      ghost.style.transform = `translate(${gx}px,${gy}px)${lift}`;
      const over = document.elementFromPoint(ev.clientX,ev.clientY);
      target = index = null;
      drop.hidden = true;
      if (strip.contains(over) && !over.closest('.bw-lights, .bw-tb-right, #bw-toggle-sider')) {
        const x = point(ev, tabs).x;
        const direction = x < scrollZone ? -1 : x > tabs.clientWidth - scrollZone ? 1 : 0;
        if (direction && tabs.scrollWidth > tabs.clientWidth) {
          const before = tabs.scrollLeft;
          tabs.scrollLeft += direction * 9;
          if (tabs.scrollLeft !== before) scrollFrame = requestAnimationFrame(() => move(ev));
        }
        const next = items.find(tab => x < tab.button.offsetLeft - tabs.scrollLeft + tab.button.offsetWidth/2);
        index = next ? items.indexOf(next) : items.length;
        const left = (next ? next.button.offsetLeft : tabs.scrollWidth) - tabs.scrollLeft;
        const tabHeight = metric('size-control');
        rect(drop, tabs.parentElement.offsetLeft + left - 2, (strip.offsetHeight - tabHeight) / 2, metric('size-divider-width'), tabHeight);
      } else {
        const s = leaves(active?.root).find(x => x.el.contains(over));
        if (!s || s === session || !s.bounds) return;
        const box = point(ev, s.el);
        const w = s.el.offsetWidth, h = s.el.offsetHeight;
        plan = planDrop(s, source === active ? session : null, box.x / w, box.y / h);
        if (!plan) return;
        target = s;
        const vertical = plan.edge === 'top' || plan.edge === 'bottom';
        const horizontal = plan.edge === 'left' || plan.edge === 'right';
        const x0 = p.x-box.x + (plan.edge === 'right' ? (w+gutter)/2 : 0);
        const y0 = p.y-box.y + (plan.edge === 'bottom' ? (h+gutter)/2 : 0);
        rect(drop, x0+previewInset, y0+previewInset, (horizontal ? (w-gutter)/2 : w)-2*previewInset, (vertical ? (h-gutter)/2 : h)-2*previewInset);
      }
      drop.hidden = false;
    }

    function finish(ev) {
      if (ev && ev.pointerId !== pointer) return;
      if (ghost && ev?.type === 'pointerup') move(ev);
      cancelAnimationFrame(scrollFrame);
      controller.abort();
      cancelDrag = null;
      if (!ghost) return;
      handle.classList.remove('lifted');
      if (handle.hasPointerCapture(pointer)) handle.releasePointerCapture(pointer);
      const suppress = click => { click.stopImmediatePropagation(); click.preventDefault(); };
      win.addEventListener('click', suppress, true);
      setTimeout(() => win.removeEventListener('click', suppress, true), 0);
      const cancel = ev?.type !== 'pointerup' || (index == null && !target) || (host && !canConnect(host));
      const end = cancel ? {x:from.x-grabX,y:from.y-grabY} : {x:drop.offsetLeft,y:drop.offsetTop};
      if (reduced.matches) ghost.remove();
      else ghost.animate([{transform:ghost.style.transform,opacity:getComputedStyle(ghost).opacity},
        {transform:`translate(${end.x}px,${end.y}px) scale(1)`,opacity:0}],
        {duration:cancel ? metric('duration-cancel') : durations.drop,easing:getComputedStyle(win).getPropertyValue('--ease-pane').trim(),fill:'forwards'}).onfinish = () => ghost.remove();
      drop.remove();
      if (cancel) return;
      const moving = session || leaf(host);
      if (index != null) {
        if (source && source.root === moving) {
          const old = items.indexOf(source);
          items.splice(old,1);
          items.splice(index > old ? index-1 : index,0,source);
          active = source;
        } else {
          if (source) remove(source,moving);
          active = tabFor(moving);
          items.splice(index,0,active);
        }
      } else {
        if (plan.edge === 'swap') {
          active.root = remap(active.root, s => s === moving ? target : s === target ? moving : s);
        } else if (plan.root) active.root = plan.root;
        else {
          if (source) remove(source, moving);
          active.root = insert(active.root, target, moving, plan.edge);
        }
        active.focus = moving;
        active.zoom = false;
      }
      render('drop', !!host);
      focusCurrent();
    }
    cancelDrag = () => finish();
    window.addEventListener('pointermove', move, {signal});
    window.addEventListener('pointerup', finish, {signal});
    window.addEventListener('pointercancel', finish, {signal});
    window.addEventListener('blur', cancelDrag, {signal});
    handle.addEventListener('lostpointercapture', finish, {signal});
    window.addEventListener('keydown', key => {
      if (key.key === 'Escape') {
        key.preventDefault();
        cancelDrag();
      }
    }, {signal, capture:true});
  }

  function shortcut(key) {
    cancelDrag?.();
    if (key === 'reopen') {
      const last = closed.at(-1);
      if (last && open(last.host)) closed.pop();
    } else if (active) {
      if (key === 'close') close(active,active.focus);
      else if (key === 'split') split(active.focus);
      else {
        const cycleTabs = key === 'prevTab' || key === 'nextTab';
        const multiple = !cycleTabs && !active.root.host;
        const choices = multiple ? leaves(active.root) : items;
        const pos = choices.indexOf(multiple ? active.focus : active);
        const step = key === '[' || key === 'prevTab' ? -1 : 1;
        const index = cycleTabs || key === '[' || key === ']'
          ? (pos + step + choices.length) % choices.length : Number(key) - 1;
        if (choices[index]) multiple ? focus(choices[index],true) : select(choices[index]);
      }
    }
  }

  return {
    open, render, shortcut, focusCurrent,
    cancelDrag() { cancelDrag?.(); },
    reset(host, sibling) {
      items.length = closed.length = 0;
      active = null;
      open(host, sibling);
    },
    get connected() { return connected(); },
    get current() { return active?.focus; },
    get sessions() { return leaves(active?.root); },
    dragHost(e,host) { startDrag(e,null,null,host); },
    showPair(left,right) {
      const tab = items.find(tab => tab.root.a?.host === left && tab.root.b?.host === right);
      if (!tab) return open(left, right);
      tab.focus = tab.root.a;
      tab.zoom = false;
      select(tab);
      return true;
    },
    disconnectWhere(predicate) {
      for (const tab of [...items]) {
        for (const s of leaves(tab.root)) if (predicate(s)) remove(tab,s);
      }
      for (let i = closed.length - 1; i >= 0; i--) if (predicate(closed[i])) closed.splice(i,1);
      render(undefined, true);
    }
  };
};
