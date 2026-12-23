// Each tab owns a binary split tree. Leaves retain their terminal or desktop
// element when moved, so a drag never reconnects a session or erases input.
window.createSessionWorkspace = function ({ win, t, icon, point, popup, content, refresh, onFocus, chooseHost, openFiles }) {
  const panes = win.querySelector('#bw-panes');
  const tabs = win.querySelector('#bw-tabs');
  const strip = win.querySelector('.bw-titlebar');
  const items = [];
  const reduced = matchMedia('(prefers-reduced-motion: reduce)');
  const leaves = node => !node ? [] : node.host ? [node] : [...leaves(node.a), ...leaves(node.b)];
  const branch = (a, b, stacked = false, ratio = .5) => ({ a, b, stacked, ratio });
  const leaf = host => ({ host, cwd: host.id === 'lab-mini' ? '~/Projects/Burrow' : '/srv/app',
    history: [], histIdx: 0, extra: [], cleared: false });
  let active, lastClosed, layoutTimer;

  function replace(root, target, next) {
    if (root === target) return next;
    if (root.host) return root;
    root.a = replace(root.a, target, next);
    root.b = replace(root.b, target, next);
    return root.a && root.b ? root : root.a || root.b;
  }

  function tabFor(root) {
    return { root, focus: leaves(root)[0], zoom: false };
  }

  function open(host, sibling) {
    active = tabFor(sibling ? branch(leaf(host), leaf(sibling), false, sibling.protocol ? .39 : .505) : leaf(host));
    items.push(active);
    render('enter');
  }

  function select(tab) {
    active = tab;
    render();
  }

  function remove(tab, session) {
    tab.root = replace(tab.root, session, null);
    tab.zoom = false;
    if (!tab.root) {
      const i = items.indexOf(tab);
      items.splice(i, 1);
      if (active === tab) active = items[Math.min(i, items.length - 1)];
    } else if (tab.focus === session) tab.focus = leaves(tab.root)[0];
  }

  function close(tab, session = tab.root) {
    lastClosed = tabFor(session);
    remove(tab, session);
    render('close');
  }

  function split(s) {
    if (leaves(active.root).length >= 4) return;
    const { offsetWidth: w, offsetHeight: h } = s.el;
    const stacked = w < 568 || (!active.root.host && h > w);
    if (stacked && h < 328) return;
    active.root = replace(active.root, s, branch(s, leaf(s.host), stacked));
    active.zoom = false;
    active.focus = s;
    render('enter');
  }

  function zoom(s) {
    active.zoom = !active.zoom;
    active.focus = s;
    render('zoom');
  }

  function focus(s, keyboard = false) {
    if (active.focus !== s) {
      active.focus = s;
      if (active.zoom) render('zoom');
      else syncFocus();
    }
    if (s.host.protocol && document.activeElement?.matches('.bw-cmd-in')) document.activeElement.blur();
    if (keyboard && !s.host.protocol) s.el.querySelector('input').focus({ preventScroll: true });
  }

  function syncFocus() {
    for (const s of leaves(active?.root)) s.el.classList.toggle('focused', active.focus === s);
    renderTabs();
    onFocus(active?.focus);
  }

  function tabMenu(el, tab) {
    const group = !tab.root.host;
    const splitUp = group ? `<button data-unpack>${icon('layout-grid')}${t('取消会话分组','Ungroup sessions')}</button>` : '';
    const files = !group && !tab.root.host.protocol ? `<button data-files>${icon('folder-sync')}${t('文件传输', 'File transfer')}</button>` : '';
    const menu = popup(el, splitUp + files + `<button data-close>${icon('x')}${t('关闭标签', 'Close tab')}</button>`);
    menu.querySelector('[data-close]').onclick = () => close(tab);
    if (files) menu.querySelector('[data-files]').onclick = () => openFiles(tab.root.host.id);
    if (group) menu.querySelector('[data-unpack]').onclick = () => {
      const next = leaves(tab.root).map(tabFor);
      items.splice(items.indexOf(tab), 1, ...next);
      if (tab === active) active = next.find(x => x.focus === tab.focus);
      render('enter');
    };
  }

  function renderTabs() {
    const hadFocus = tabs.contains(document.activeElement);
    const previous = items.map(tab => tab.button?.isConnected ? tab.button.offsetLeft : null);
    tabs.replaceChildren();
    for (const tab of items) {
      const { id, ip } = tab.focus.host;
      const extra = leaves(tab.root).length - 1;
      const button = tab.button ||= document.createElement('button');
      button.className = 'bw-tab';
      button.dataset.btab = id;
      button.title = ip;
      button.setAttribute('aria-selected', String(tab === active));
      button.innerHTML = (extra ? icon('layout-grid','sm') : '<span class="bw-dot-on"></span>') +
        '<strong></strong>' + (extra ? `<span>+${extra}</span>` : '') +
        `<span class="bw-tab-x" title="${t('关闭标签','Close tab')}">${icon('x','sm')}</span>`;
      button.querySelector('strong').textContent = id;
      button.onclick = e => e.target.closest('.bw-tab-x') ? close(tab) : select(tab);
      button.oncontextmenu = e => { e.preventDefault(); tabMenu(button,tab); };
      button.onauxclick = e => { if (e.button === 1) close(tab); };
      button.onpointerdown = e => {
        if (!e.target.closest('.bw-tab-x')) startDrag(e, tab, tab.root);
      };
      tabs.append(button);
    }
    const add = document.createElement('button');
    add.id = 'bw-add-btab';
    add.className = 'bw-ibtn';
    add.title = t('新建会话','New session');
    add.innerHTML = icon('plus','sm');
    add.onclick = () => chooseHost(add);
    tabs.append(add);
    revealTab();
    if (hadFocus) (active?.button || add).focus({ preventScroll: true });
    if (reduced.matches || !tabs.clientWidth) return;
    const easing = getComputedStyle(win).getPropertyValue('--displace').trim();
    items.forEach(({ button }, i) => {
      const x = previous[i];
      if (x === null) {
        button.animate([{ opacity: 0, transform: 'scale(.94)' }, { opacity: 1, transform: 'none' }], { duration: 180, easing: 'ease-out' });
      } else if (x !== button.offsetLeft) {
        button.animate([{ transform: 'translateX(' + (x - button.offsetLeft) + 'px)' }, { transform: 'none' }], { duration: 400, easing });
      }
    });
  }

  function revealTab() {
    const current = tabs.querySelector('[aria-selected=true]');
    if (!current || !tabs.clientWidth) return;
    const x = current.offsetLeft - tabs.scrollLeft;
    if (x < 0) tabs.scrollLeft += x;
    else if (x + current.offsetWidth > tabs.clientWidth) tabs.scrollLeft += x + current.offsetWidth - tabs.clientWidth;
  }
  new ResizeObserver(revealTab).observe(tabs);
  tabs.addEventListener('wheel', e => {
    if (tabs.scrollWidth <= tabs.clientWidth || Math.abs(e.deltaX) >= Math.abs(e.deltaY)) return;
    e.preventDefault();
    tabs.scrollLeft += e.deltaY;
  }, { passive: false });

  function makePane(s) {
    const el = document.createElement('section');
    s.el = el;
    el.className = 'bw-pane';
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
      focus(s, !e.target.closest('button') && !getSelection().toString() && !matchMedia('(pointer:coarse)').matches);
    });
    el.onfocusin = e => { if (e.target.matches('input')) focus(s); };
    content(s);
  }

  // Use native pane minimums until the whole demo becomes smaller than them.
  const minSize = (node, y) => node.host ? (y ? 160 : 280) : node.stacked === y
    ? minSize(node.a,y) + minSize(node.b,y) + 8 : Math.max(minSize(node.a,y), minSize(node.b,y));
  function rect(el,x,y,w,h) {
    Object.assign(el.style, { left:x+'px', top:y+'px', width:w+'px', height:h+'px' });
  }

  function divider(node) {
    const bar = document.createElement('div');
    bar.className = 'bw-split-handle';
    bar.tabIndex = 0;
    const y = node.stacked;
    bar.setAttribute('role', 'separator');
    bar.setAttribute('aria-orientation', y ? 'horizontal' : 'vertical');
    bar.title = t('拖动调整分屏比例','Drag to resize panes');
    bar.onpointerdown = e => {
      e.preventDefault();
      bar.setPointerCapture(e.pointerId);
      bar.classList.add('dragging');
      const axis = y ? 'y' : 'x';
      const start = point(e)[axis], initial = node.size;
      bar.onpointermove = ev => {
        node.ratio = (initial + point(ev)[axis] - start) / node.total;
        layout();
        node.ratio = node.size / node.total;
      };
      bar.onlostpointercapture = () => { bar.onpointermove = null; bar.classList.remove('dragging'); };
    };
    bar.onkeydown = e => {
      const step = y ? { ArrowUp:-8, ArrowDown:8 } : { ArrowLeft:-8, ArrowRight:8 };
      if (!step[e.key]) return;
      e.preventDefault();
      node.ratio = (node.size + step[e.key]) / node.total;
      layout();
    };
    return bar;
  }

  function layout() {
    if (!active || !panes.clientWidth || !panes.clientHeight) return;
    function place(node,x,y,w,h) {
      if (node.host) {
        rect(node.el,x,y,w,h);
        node.el.querySelector('[data-split]').disabled = leaves(active.root).length === 4 || (w < 568 && h < 328);
        return;
      }
      const vertical = node.stacked;
      const total = (vertical ? h : w) - 8;
      const left = minSize(node.a,vertical), right = minSize(node.b,vertical);
      const size = total < left + right ? Math.round(total * left / (left + right))
        : Math.max(left, Math.min(total - right, Math.round(total * node.ratio)));
      node.total = total;
      node.size = size;
      if (!node.divider) node.divider = divider(node);
      if (!node.divider.isConnected) panes.append(node.divider);
      node.divider.setAttribute('aria-valuenow', Math.round(100 * size / total));
      if (vertical) {
        place(node.a,x,y,w,size);
        rect(node.divider,x,y+size,w,8);
        place(node.b,x,y+size+8,w,total-size);
      } else {
        place(node.a,x,y,size,h);
        rect(node.divider,x+size,y,8,h);
        place(node.b,x+size+8,y,total-size,h);
      }
    }
    place(active.zoom ? active.focus : active.root,0,0,panes.clientWidth,panes.clientHeight);
  }
  new ResizeObserver(layout).observe(panes);

  function render(motion) {
    const hadFocus = panes.contains(document.activeElement);
    const sessions = leaves(active?.root);
    for (const el of [...panes.children]) {
      if (sessions.some(s => s.el === el)) continue;
      if (motion === 'close' && el.classList.contains('bw-pane') && !reduced.matches) {
        el.removeAttribute('id');
        el.querySelectorAll('[id]').forEach(child => child.removeAttribute('id'));
        el.inert = true;
        el.classList.add('closing');
        setTimeout(() => { if (el.classList.contains('closing')) el.remove(); },160);
      } else el.remove();
    }
    panes.classList.toggle('single', sessions.length === 1);
    panes.classList.toggle('moving', !!motion);
    clearTimeout(layoutTimer);
    if (motion) layoutTimer = setTimeout(() => panes.classList.remove('moving'), 320);
    if (!sessions.length) {
      panes.innerHTML = `<button class="bw-empty">${icon('plus')}${t('新建会话','New session')}</button>`;
      panes.firstChild.onclick = e => chooseHost(e.currentTarget);
    }
    sessions.forEach((s,i) => {
      if (!s.el) makePane(s);
      const el = s.el;
      el.id = 'bw-pane-' + (i+1);
      el.classList.remove('closing');
      el.classList.toggle('entering',!el.isConnected && !!motion);
      el.inert = active.zoom && active.focus !== s;
      el.classList.toggle('zoomed',active.zoom);
      el.classList.toggle('concealed',active.zoom && active.focus !== s);
      el.querySelector('.bw-kbd').textContent = '⌘' + (i+1);
      const max = el.querySelector('[data-max]');
      max.innerHTML = icon(active.zoom ? 'restore' : 'maximize-2');
      max.title = active.zoom ? t('还原窗格','Restore pane') : t('最大化窗格','Maximize pane');
      el.querySelector('[data-split]').title = t('分屏','Split pane') + '  ⌘D';
      el.querySelector('[data-close]').title = t('关闭窗格','Close pane') + '  ⌘W';
      if (!el.isConnected) panes.append(el);
      refresh(s,i);
    });
    layout();
    syncFocus();
    if (hadFocus && document.activeElement === document.body) win.focus({ preventScroll: true });
  }

  // The local point conversion also handles the rotated phone stage.
  function startDrag(e, source, session, host) {
    if (e.button !== 0) return;
    const handle = e.currentTarget;
    const pointer = e.pointerId;
    const from = point(e);
    let ghost, drop, target, edge, index;
    function move(ev) {
      if (ev.pointerId !== pointer) return;
      const p = point(ev);
      if (!ghost) {
        if (Math.hypot(p.x - from.x, p.y - from.y) < 8) return;
        handle.setPointerCapture(ev.pointerId);
        ghost = document.createElement('div');
        ghost.className = 'bw-ghost';
        const h = host || session.host || source.focus.host;
        ghost.innerHTML = icon(h.protocol ? 'laptop' : 'square-terminal') + '<strong></strong>';
        ghost.lastChild.textContent = h.id;
        drop = document.createElement('div');
        drop.className = 'bw-drop';
        win.append(ghost, drop);
        handle.classList.add('lifted');
      }
      ghost.style.transform = `translate(${p.x-30}px,${p.y-18}px) rotate(-.6deg) scale(1.03)`;
      const over = document.elementFromPoint(ev.clientX,ev.clientY);
      target = null;
      index = null;
      drop.hidden = true;
      if (strip.contains(over)) {
        const next = [...tabs.querySelectorAll('.bw-tab')].find(b => p.x < tabs.offsetLeft + b.offsetLeft - tabs.scrollLeft + b.offsetWidth/2);
        index = next ? [...tabs.children].indexOf(next) : items.length;
        rect(drop, tabs.offsetLeft + (next || tabs.lastChild).offsetLeft - tabs.scrollLeft - 2, 8, 3, 28);
      } else if (session?.host || host) {
        const s = leaves(active?.root).find(x => x.el.contains(over));
        if (!s || s === session || (source !== active && leaves(active.root).length >= 4)) return;
        const box = point(ev,s.el);
        const w = s.el.offsetWidth, h = s.el.offsetHeight;
        const rx = box.x / w, ry = box.y / h;
        const y = (Math.abs(ry - .5) > Math.abs(rx - .5) || w < 568) && h >= 328;
        if (!y && w < 568) return;
        edge = y ? (ry < .5 ? 'top' : 'bottom') : (rx < .5 ? 'left' : 'right');
        target = s;
        const x0 = p.x-box.x + (edge === 'right' ? w/2 : 0);
        const y0 = p.y-box.y + (edge === 'bottom' ? h/2 : 0);
        rect(drop,x0+4,y0+4,(y ? w : w/2)-8,(y ? h/2 : h)-8);
      }
      drop.hidden = index == null && !target;
    }
    function finish(ev) {
      if (ev.pointerId !== pointer) return;
      window.removeEventListener('pointermove',move);
      window.removeEventListener('pointerup',finish);
      window.removeEventListener('pointercancel',finish);
      if (!ghost) return;
      handle.classList.remove('lifted');
      const suppress = e => { e.stopImmediatePropagation(); e.preventDefault(); };
      handle.addEventListener('click', suppress, true);
      setTimeout(() => handle.removeEventListener('click', suppress, true), 0);
      const cancel = ev.type === 'pointercancel' || (index == null && !target);
      const end = cancel ? {x:from.x-30,y:from.y-18} : {x:drop.offsetLeft,y:drop.offsetTop};
      if (reduced.matches) ghost.remove();
      else ghost.animate([{transform:ghost.style.transform,opacity:1},
        {transform:`translate(${end.x}px,${end.y}px) scale(1)`,opacity:0}],
        {duration:cancel ? 300 : 320,easing:'cubic-bezier(.2,.8,.2,1)',fill:'forwards'}).onfinish = () => ghost.remove();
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
        if (source) remove(source,moving);
        const before = edge === 'left' || edge === 'top';
        const pair = branch(before ? moving : target, before ? target : moving, edge === 'top' || edge === 'bottom');
        active.root = replace(active.root,target,pair);
        active.focus = moving;
        active.zoom = false;
      }
      render('drop');
    }
    window.addEventListener('pointermove',move);
    window.addEventListener('pointerup',finish);
    window.addEventListener('pointercancel',finish);
  }

  function shortcut(key) {
    if (key === 'reopen' && lastClosed) {
      items.push(lastClosed);
      select(lastClosed);
      lastClosed = null;
    } else if (active) {
      if (key === 'close') close(active,active.focus);
      else if (key === 'split') split(active.focus);
      else {
        const multiple = !active.root.host;
        const choices = multiple ? leaves(active.root) : items;
        const pos = choices.indexOf(multiple ? active.focus : active);
        const index = key === '[' || key === ']' ? (pos + (key === '[' ? -1 : 1) + choices.length) % choices.length : Number(key) - 1;
        if (choices[index]) multiple ? focus(choices[index],true) : select(choices[index]);
      }
    }
  }

  return {
    open, render, shortcut,
    reset(host, sibling) {
      items.length = 0;
      lastClosed = null;
      open(host, sibling);
    },
    get connected() { return items.flatMap(tab => leaves(tab.root)); },
    get current() { return active?.focus; },
    get sessions() { return leaves(active?.root); },
    dragHost(e,host) { startDrag(e,null,null,host); },
    showPair(left,right) {
      const tab = items.find(tab => tab.root.a?.host === left && tab.root.b?.host === right);
      if (!tab) return open(left,right);
      tab.focus = tab.root.a;
      tab.zoom = false;
      select(tab);
    },
    disconnectManaged() {
      for (const tab of [...items]) {
        for (const s of leaves(tab.root)) if (s.host.protocol === 'JumpServer') remove(tab,s);
      }
      if (lastClosed && leaves(lastClosed.root).some(s => s.host.protocol === 'JumpServer')) lastClosed = null;
      render();
    }
  };
};
