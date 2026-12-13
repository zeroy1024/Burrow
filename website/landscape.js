(() => {
  const poster = document.querySelector('#poster');
  const canvas = document.querySelector('#matrix');
  const crosshair = document.querySelector('#crosshair');
  const artSlot = document.querySelector('.hero-art-meta');
  if (!poster || !canvas) return;

  const ctx = canvas.getContext('2d');
  const reduced = matchMedia('(prefers-reduced-motion: reduce)');
  const root = document.documentElement;

  const pLeftEarOuter = new Path2D('M389 564 328 324c-8-29 9-54 36-60 28-7 55 10 62 39l56 244Z');
  const pLeftEarInner = new Path2D('M411 552 355 319c-3-12 4-24 17-27 13-3 24 5 27 18l53 237Z');
  const pRightEarOuter = new Path2D('M545 546 584 332c5-28 30-46 58-41 29 5 47 30 42 58l-43 221Z');
  const pRightEarInner = new Path2D('m575 547 36-209c2-13 14-21 27-19 13 2 21 14 18 28l-38 211Z');
  const pHead = new Path2D('M306 706c0-104 92-186 206-186s206 82 206 186Z');
  const pPrompt = new Path2D('m419 579 43 35-43 35');
  const bayer4 = [
    [0, 8, 2, 10],
    [12, 4, 14, 6],
    [3, 11, 1, 9],
    [15, 7, 13, 5]
  ];
  const palettes = {
    light: {
      primary: ['#a8c7e6', '#7ba7d4', '#4d80b6', '#2e5c8f', '#1d436e'],
      flow: ['#d8e7f6', '#b2cee9', '#89b2db'],
      accent: '#c24d34',
      prompt: '#1d3552'
    },
    dark: {
      primary: ['#2c435f', '#42668f', '#5f8ec2', '#86b5e6', '#b7d7f7'],
      flow: ['#202e40', '#2f4663', '#476a91'],
      accent: '#e0765b',
      prompt: '#e8f3ff'
    }
  };

  let grid = [];
  let cw = 0, ch = 0, dpr = 1, step = 8.0;
  let playing = !reduced.matches;
  let visible = true;
  let mx = -9999, my = -9999, pointerIn = false;
  let ripples = [];
  let animId = 0, t = 0, lastTs = 0;
  let disperse = 0, scrollY = 0;

  function build() {
    const rect = poster.getBoundingClientRect();
    cw = Math.max(320, Math.round(rect.width));
    ch = Math.max(460, Math.round(rect.height));
    dpr = Math.min(2, window.devicePixelRatio || 1);
    canvas.width = Math.round(cw * dpr);
    canvas.height = Math.round(ch * dpr);
    step = cw < 640 ? 7.2 : (cw > 1500 ? 8.8 : 8.0);

    const cols = Math.floor(cw / step);
    const rows = Math.floor(ch / step);
    const off = document.createElement('canvas');
    off.width = cols;
    off.height = rows;
    const octx = off.getContext('2d', { willReadFrequently: true });

    const compact = cw < 960;
    let rScale, rx, ry, clearAboveRows = 0;
    if (compact && artSlot) {
      const slot = artSlot.getBoundingClientRect();
      const slotTop = Math.max(0, slot.top - rect.top);
      const slotLeft = Math.max(0, slot.left - rect.left);
      const slotW = Math.max(200, slot.width);
      const slotH = Math.max(180, slot.height);
      const slotCols = slotW / step;
      const slotRows = slotH / step;
      // Rabbit artwork bbox around center (512, 520): ~670w x 520h (ears up to y~260, rings down to y~780)
      rScale = Math.min(slotCols / 660, slotRows / 540) * 0.92;
      rx = (slotLeft + slotW * 0.5) / step;
      ry = (slotTop + slotH * 0.5) / step;
      clearAboveRows = Math.max(0, (slotTop - 8) / step);
    } else {
      rScale = Math.min(cols / 1120, rows / 660) * 0.92;
      rx = cols * 0.705;
      ry = rows * 0.52;
    }

    octx.save();
    octx.globalCompositeOperation = 'lighter';
    if (compact) {
      const flowTop = Math.max(rows * 0.52, clearAboveRows);
      const g1 = octx.createLinearGradient(cols * 0.15, flowTop, cols * 1.0, rows * 0.96);
      g1.addColorStop(0, 'rgba(0,0,0,0)');
      g1.addColorStop(0.4, 'rgba(0,140,0,0.42)');
      g1.addColorStop(0.8, 'rgba(0,200,0,0.62)');
      g1.addColorStop(1, 'rgba(0,150,0,0.48)');
      octx.fillStyle = g1;
      octx.beginPath();
      octx.moveTo(0, rows * 0.96);
      octx.bezierCurveTo(cols * 0.35, rows * 0.88, cols * 0.7, flowTop + (rows - flowTop) * 0.35, cols, flowTop);
      octx.lineTo(cols, rows * 0.96);
      octx.closePath();
      octx.fill();

      octx.globalCompositeOperation = 'destination-out';
      if (clearAboveRows > 0) {
        octx.fillStyle = 'rgba(0,0,0,1)';
        octx.fillRect(0, 0, cols, clearAboveRows);
      }
      octx.fillStyle = 'rgba(0,0,0,1)';
      octx.fillRect(0, rows * 0.94, cols, rows * 0.08);
    } else {
      const g1 = octx.createLinearGradient(cols * 0.50, rows * 0.56, cols * 1.0, rows * 0.94);
      g1.addColorStop(0, 'rgba(0,0,0,0)');
      g1.addColorStop(0.35, 'rgba(0,140,0,0.48)');
      g1.addColorStop(0.75, 'rgba(0,200,0,0.72)');
      g1.addColorStop(1, 'rgba(0,150,0,0.55)');
      octx.fillStyle = g1;
      octx.beginPath();
      octx.moveTo(cols * 0.42, rows * 0.94);
      octx.bezierCurveTo(cols * 0.60, rows * 0.80, cols * 0.82, rows * 0.62, cols, rows * 0.46);
      octx.lineTo(cols, rows * 0.94);
      octx.closePath();
      octx.fill();

      octx.globalCompositeOperation = 'destination-out';
      const clrL = octx.createLinearGradient(cols * 0.42, 0, cols * 0.58, 0);
      clrL.addColorStop(0, 'rgba(0,0,0,1)');
      clrL.addColorStop(1, 'rgba(0,0,0,0)');
      octx.fillStyle = clrL;
      octx.fillRect(0, 0, cols * 0.58, rows);
      octx.fillStyle = 'rgba(0,0,0,1)';
      octx.fillRect(0, rows * 0.92, cols, rows * 0.10);
    }
    octx.restore();

    octx.save();
    octx.translate(rx, ry);
    octx.scale(rScale, rScale);
    octx.translate(-512, -520);

    octx.save();
    octx.globalCompositeOperation = 'destination-out';
    octx.fillStyle = 'rgba(0,0,0,0.9)';
    octx.beginPath();
    octx.ellipse(512, 540, 268, 290, 0, 0, Math.PI * 2);
    octx.fill();
    octx.restore();

    octx.strokeStyle = 'rgb(200,0,0)';
    octx.lineWidth = 10;
    octx.beginPath();
    octx.ellipse(512, 712, 230, 32, 0, 0, Math.PI * 2);
    octx.stroke();

    octx.strokeStyle = 'rgb(120,0,0)';
    octx.lineWidth = 6.5;
    octx.beginPath();
    octx.ellipse(512, 719, 282, 44, 0, 0, Math.PI * 2);
    octx.stroke();

    octx.strokeStyle = 'rgb(75,0,0)';
    octx.lineWidth = 4.5;
    octx.beginPath();
    octx.ellipse(512, 726, 334, 54, 0, 0, Math.PI * 2);
    octx.stroke();

    function paintEar(outer, inner, gx1, gy1, gx2, gy2) {
      const g = octx.createLinearGradient(gx1, gy1, gx2, gy2);
      g.addColorStop(0, 'rgb(155,0,0)');
      g.addColorStop(0.5, 'rgb(88,0,0)');
      g.addColorStop(1, 'rgb(145,0,0)');
      octx.fillStyle = g;
      octx.fill(outer);
      octx.strokeStyle = 'rgb(235,0,0)';
      octx.lineWidth = 13;
      octx.stroke(outer);
      const gi = octx.createLinearGradient(0, gy1, 0, gy2);
      gi.addColorStop(0, 'rgb(240,0,0)');
      gi.addColorStop(1, 'rgb(175,0,0)');
      octx.fillStyle = gi;
      octx.fill(inner);
    }
    paintEar(pLeftEarOuter, pLeftEarInner, 330, 270, 445, 560);
    paintEar(pRightEarOuter, pRightEarInner, 640, 290, 560, 560);

    const hg = octx.createRadialGradient(488, 598, 22, 512, 648, 215);
    hg.addColorStop(0, 'rgb(24,0,0)');
    hg.addColorStop(0.52, 'rgb(78,0,0)');
    hg.addColorStop(0.84, 'rgb(185,0,0)');
    hg.addColorStop(1, 'rgb(240,0,0)');
    octx.fillStyle = hg;
    octx.fill(pHead);
    octx.strokeStyle = 'rgb(240,0,0)';
    octx.lineWidth = 13;
    octx.stroke(pHead);

    octx.lineCap = octx.lineJoin = 'round';
    octx.lineWidth = 32;
    octx.strokeStyle = 'rgb(0,0,255)';
    octx.stroke(pPrompt);
    octx.fillStyle = 'rgb(0,0,255)';
    octx.beginPath();
    octx.roundRect(560, 568, 50, 92, 12);
    octx.fill();
    octx.restore();

    const data = octx.getImageData(0, 0, cols, rows).data;
    grid = [];
    const ox = (cw - cols * step) * 0.5 + step * 0.5;
    const oy = (ch - rows * step) * 0.5 + step * 0.5;
    const cpx = ox + rx * step;
    const cpy = oy + (ry + 25 * rScale) * step;
    let seed = 4242;
    const rand = () => (seed = (seed * 16807) % 2147483647) / 2147483647;

    for (let row = 0; row < rows; row++) {
      for (let col = 0; col < cols; col++) {
        const i = (row * cols + col) * 4;
        const r = data[i] / 255;
        const g = data[i + 1] / 255;
        const b = data[i + 2] / 255;
        if (r < 0.04 && g < 0.06 && b < 0.35) continue;
        const thr = (bayer4[row & 3][col & 3] + 0.5) / 16;
        let kind = 0, density = 0;
        if (b > 0.38) {
          kind = col < rx ? 2 : 3;
          density = Math.min(1, 0.45 + b * 0.55);
        } else if (r >= g * 0.85 && r > 0.06) {
          if (r < 0.24 && r * 3.8 < thr) continue;
          kind = 1;
          density = r;
        } else if (g > 0.08) {
          const gd = g + Math.sin(col * 0.2 - row * 0.15) * 0.14;
          if (gd < 0.14 || (gd < 0.52 && gd * 1.85 < thr)) continue;
          kind = 0;
          density = Math.min(1, gd);
        } else {
          continue;
        }
        const px = ox + col * step;
        const py = oy + row * step;
        const dx = px - cpx;
        const dy = py - cpy;
        const dist = Math.hypot(dx, dy) || 1;
        const ang = Math.atan2(dy, dx) + (rand() - 0.5) * 0.52;
        const spd = (220 + rand() * 360 + dist * 0.5) * (kind === 0 ? 0.78 : 1.18);
        grid.push({
          x: px, y: py, col, row, kind, density,
          vx: Math.cos(ang) * spd,
          vy: Math.sin(ang) * spd + (rand() - 0.35) * 85,
          phase: (col * 0.37 + row * 0.53) % 6.283
        });
      }
    }
  }

  function draw() {
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    ctx.clearRect(0, 0, cw, ch);
    const pal = palettes[root.dataset.theme === 'dark' ? 'dark' : 'light'];
    const maxR = step * 0.44;
    const blinkOn = Math.sin(t * 2.1) > -0.78;
    const easeDisp = disperse * disperse * (3 - 2 * disperse);
    ripples = ripples.filter(rp => t - rp.born < 1.9);

    for (let i = 0; i < grid.length; i++) {
      const p = grid[i];
      let x = p.x, y = p.y;
      let d = p.density + (p.kind === 0
        ? Math.sin(p.col * 0.14 - p.row * 0.09 - t * 1.25) * 0.14
        : Math.sin(p.phase + t * 1.1) * 0.04);

      let dispAlpha = 1, dispScale = 1;
      if (easeDisp > 0.001) {
        x += p.vx * easeDisp;
        y += p.vy * easeDisp + scrollY * 0.50;
        dispAlpha = easeDisp < 0.55 ? 1 : Math.max(0, 1 - (easeDisp - 0.55) / 0.45);
        dispScale = 1 + Math.sin(easeDisp * Math.PI) * 0.16 - easeDisp * 0.32;
        if (dispAlpha <= 0.01) continue;
      }

      let boost = 0;
      if (pointerIn && easeDisp < 0.25) {
        const dx = x - mx, dy = y - my, d2 = dx * dx + dy * dy;
        if (d2 < 16900) {
          const dist = Math.sqrt(d2), k = 1 - dist / 130;
          boost += k * k * (0.28 + (Math.sin(dist * 0.12 - t * 6.5) * 0.5 + 0.5) * 0.36);
          if (dist > 1) {
            x += (dx / dist) * k * k * 3.8;
            y += (dy / dist) * k * k * 3.8;
          }
        }
      }

      for (let j = 0; j < ripples.length; j++) {
        const rp = ripples[j], age = t - rp.born, rad = age * 360;
        const dx = x - rp.x, dy = y - rp.y, dist = Math.hypot(dx, dy), band = Math.abs(dist - rad);
        if (band < 68) {
          const env = Math.cos((band / 68) * Math.PI * 0.5) * Math.max(0, 1 - age / 1.9);
          boost += env * 0.55;
          if (dist > 1) {
            x += (dx / dist) * env * 4.2;
            y += (dy / dist) * env * 4.2;
          }
        }
      }

      const finalD = Math.max(0.08, Math.min(1.18, d + boost));
      let radius = maxR * (0.28 + finalD * 0.72) * dispScale;
      let color;
      if (p.kind === 2) {
        color = pal.prompt;
        radius = maxR * (0.86 + boost * 0.25) * dispScale;
      } else if (p.kind === 3) {
        color = pal.accent;
        radius = maxR * ((blinkOn ? 0.88 : 0.34) + boost * 0.22) * dispScale;
      } else if (p.kind === 1) {
        color = pal.primary[Math.min(pal.primary.length - 1, Math.max(0, Math.floor(finalD * pal.primary.length)))];
      } else {
        color = pal.flow[Math.min(pal.flow.length - 1, Math.max(0, Math.floor(finalD * pal.flow.length)))];
        radius *= 0.88;
      }

      ctx.globalAlpha = dispAlpha;
      ctx.fillStyle = color;
      ctx.beginPath();
      ctx.arc(x, y, Math.max(0.5, Math.min(step * 0.48, radius)), 0, Math.PI * 2);
      ctx.fill();
    }
    ctx.globalAlpha = 1;
  }

  function tick(ts) {
    animId = requestAnimationFrame(tick);
    if (ts - lastTs < 20) return;
    const dt = lastTs ? Math.min(0.05, (ts - lastTs) / 1000) : 0.016;
    lastTs = ts;
    t += dt;
    draw();
  }

  function updateLoop() {
    cancelAnimationFrame(animId);
    lastTs = 0;
    if (visible && !document.hidden && playing) {
      animId = requestAnimationFrame(tick);
    } else {
      draw();
    }
  }

  poster.addEventListener('pointermove', e => {
    if (e.pointerType === 'touch') return;
    const r = poster.getBoundingClientRect();
    mx = e.clientX - r.left;
    my = e.clientY - r.top;
    pointerIn = true;
    if (crosshair) {
      crosshair.style.left = mx + 'px';
      crosshair.style.top = my + 'px';
      crosshair.classList.add('active');
    }
    if (!playing) draw();
  });
  poster.addEventListener('pointerleave', () => {
    pointerIn = false;
    if (crosshair) crosshair.classList.remove('active');
    if (!playing) draw();
  });
  poster.addEventListener('click', e => {
    const r = poster.getBoundingClientRect();
    ripples.push({ x: e.clientX - r.left, y: e.clientY - r.top, born: t });
    if (!playing) {
      t += 0.14;
      draw();
    }
  });

  reduced.addEventListener('change', () => {
    playing = !reduced.matches;
    updateLoop();
  });
  document.addEventListener('visibilitychange', updateLoop);
  new IntersectionObserver(([entry]) => {
    visible = entry.isIntersecting;
    updateLoop();
  }).observe(poster);
  const ro = new ResizeObserver(() => { build(); draw(); });
  ro.observe(poster);
  if (artSlot) ro.observe(artSlot);
  new MutationObserver(() => draw()).observe(root, { attributes: true, attributeFilter: ['data-theme'] });

  window.BurrowMatrix = {
    setScroll(nextDisperse, nextScrollY) {
      disperse = nextDisperse;
      scrollY = nextScrollY;
      draw();
    },
    rebuild() {
      build();
      draw();
    }
  };

  build();
  updateLoop();
})();
