(() => {
  const field = document.querySelector('#landscape');
  const pulse = document.querySelector('#pulse');
  const signal = document.querySelector('#signal');
  const motion = document.querySelector('#motion');
  const reduced = matchMedia('(prefers-reduced-motion: reduce)');
  const c = pulse.getContext('2d');
  const tau = Math.PI * 2;
  const { sin, cos, exp, abs, PI } = Math;
  let day, scale, ratio, cx, cy;
  let stars, links;
  let playing = !reduced.matches, visible = false;
  let time = .24, last = 0, frame = 0, ping = -2;
  let mx = 0, my = 0, dx = 0, dy = 0;

  function glow(ctx,x,y,rx,ry,color) {
    const gradient = ctx.createRadialGradient(0,0,0,0,0,1);
    gradient.addColorStop(0,color);
    gradient.addColorStop(1,color.slice(0,7)+'00');
    ctx.save();
    ctx.translate(x,y);
    ctx.scale(rx,ry);
    ctx.fillStyle = gradient;
    ctx.fillRect(-1,-1,2,2);
    ctx.restore();
  }

  function dot(ctx,x,y,r,color) {
    ctx.fillStyle = color;
    ctx.beginPath();
    ctx.arc(x,y,r,0,tau);
    ctx.fill();
  }

  // Use the splash artwork's coordinates, with the bottom of the head at (512,706).
  const unit = 140/206, baseline = 116, headY = -5;
  const chin = 18;
  const ears = [
    {
      side:-1, x:436, y:555, tipX:377, tipY:313,
      outer:new Path2D('M389 564 328 324c-8-29 9-54 36-60 28-7 55 10 62 39l56 244Z'),
      inner:new Path2D('M411 552 355 319c-3-12 4-24 17-27 13-3 24 5 27 18l53 237Z')
    },
    {
      side:1, x:593, y:558, tipX:634, tipY:341,
      outer:new Path2D('M545 546 584 332c5-28 30-46 58-41 29 5 47 30 42 58l-43 221Z'),
      inner:new Path2D('m575 547 36-209c2-13 14-21 27-19 13 2 21 14 18 28l-38 211Z')
    }
  ];
  const dome = new Path2D('M306 706c0-104 92-186 206-186s206 82 206 186');
  dome.ellipse(512,706,206,chin,0,0,PI);
  const chevron = new Path2D('M419 579 462 614 419 649');
  let head, spacing;
  const cursor = c.createLinearGradient(0,569,0,659);
  cursor.addColorStop(0,'#42b5ff');
  cursor.addColorStop(.55,'#0985ff');
  cursor.addColorStop(1,'#0763e7');

  // Rasterize the halftone layers only when the size or theme changes.
  function surface(x,y,w,h,paint) {
    const canvas = document.createElement('canvas');
    // Keep the cache close to the display resolution to avoid moiré on downscaling.
    const res = Math.ceil(2*ratio*scale*unit)/2;
    canvas.width = w*res;
    canvas.height = h*res;
    const ctx = canvas.getContext('2d');
    ctx.setTransform(res,0,0,res,-x*res,-y*res);
    paint(ctx);
    return () => c.drawImage(canvas,(x-512)*unit,(y-706)*unit,w*unit,h*unit);
  }

  function buildEar(ear) {
    const {x,y,tipX,tipY,outer,inner} = ear;
    const angle = Math.atan2(tipX-x,y-tipY);
    const length = Math.hypot(tipX-x,y-tipY);

    ear.draw = surface(Math.min(x,tipX)-55,tipY-55,180,312,ctx=>{
      ctx.clip(outer);
      const rx = 50*cos(angle), ry = 50*sin(angle);
      const shell = ctx.createLinearGradient(tipX-rx,tipY-ry,tipX+rx,tipY+ry);
      shell.addColorStop(0,day?'#88b1ed':'#42c9ff');
      shell.addColorStop(.16,day?'#eef9ff':'#a2dcff');
      shell.addColorStop(.4,day?'#ffffff':'#78bcff');
      shell.addColorStop(.78,day?'#e8f4ff':'#4089d3');
      shell.addColorStop(1,day?'#81a9e9':'#1c80df');
      ctx.fillStyle = shell;
      ctx.fill(outer);

      function dots(size,color,opacity) {
        ctx.save();
        ctx.translate(tipX,tipY);
        ctx.rotate(angle);
        ctx.globalAlpha = opacity;
        const step = 4.6*spacing;
        const cols = Math.ceil(50/step);
        for(let row=0;row*step<length+58;row++){
          for(let j=-cols;j<=cols;j++){
            dot(ctx,(j+(row%2)*.5)*step,row*step-50,size*spacing,color);
          }
        }
        ctx.restore();
      }
      if(!day)dots(1.68,'#e3fbff',.86);

      const innerBlue = ctx.createLinearGradient(0,tipY-22,0,y);
      innerBlue.addColorStop(0,day?'#64c4ff':'#176bd4');
      innerBlue.addColorStop(.57,day?'#1f88ff':'#0d449e');
      innerBlue.addColorStop(1,day?'#1259c6':'#0a3075');
      ctx.fillStyle = innerBlue;
      ctx.fill(inner);
      ctx.save();
      ctx.clip(inner);
      dots(1.18,day?'#dcf6ff':'#71caff',day ? .34 : .54);
      ctx.restore();
      glow(ctx,x,y,133,103,day?'#2164c94d':'#011947a3');
      ctx.strokeStyle = day?'#85b9f85e':'#86eaffba';
      ctx.lineWidth = 3;
      ctx.stroke(outer);
    });
  }

  function paintHead(ctx) {
    ctx.save();
    ctx.clip(dome);
    const fill = ctx.createRadialGradient(453,566,6,512,634,219);
    fill.addColorStop(0,day?'#ffffff':'#a3deff');
    fill.addColorStop(.54,day?'#f4faff':'#5ca6e9');
    fill.addColorStop(.85,day?'#c9e3ff':'#185ab9');
    fill.addColorStop(1,day?'#84b7ff':'#0c387b');
    ctx.fillStyle = fill;
    ctx.fill(dome);
    glow(ctx,449,587,183,132,day?'#ffffff':'#d5f7ff7d');
    const reflection = ctx.createLinearGradient(0,627,0,706+chin);
    reflection.addColorStop(0,day?'#247aff00':'#034ac000');
    reflection.addColorStop(.84,day?'#247aff46':'#013186a9');
    reflection.addColorStop(1,day?'#1179ff8a':'#05205e');
    ctx.fillStyle = reflection;
    ctx.fill(dome);

    // Curve the rows with the surface, but keep a minimum spacing at the rim.
    const rows = Math.round(49/spacing), cols = Math.round(53/spacing);
    for(let row=0;row<rows;row++){
      const t = (row+.5)/rows;
      const up = .58*cos(t*PI/2)+.42*(1-t);
      const r2 = 1-up*up;
      for(let j=-cols;j<=cols;j++){
        const u = (j+.5*(row%2))/cols;
        const x = .68*u+.32*sin(u*PI/2);
        if(x*x>=r2)continue;
        const z = Math.sqrt(r2-x*x);
        const y = 706-186*up+chin*z;
        const light = .55+.34*up-.16*x;
        ctx.globalAlpha = day ? .063+.49*t**3+.09*x**4 : .43+.55*light;
        const radius = (.80+.57*Math.sqrt(z))*spacing;
        dot(ctx,512+206*x,y,day?radius:radius*1.31,day?'#247ff9':'#d3f5ff');
      }
    }
    ctx.restore();
    ctx.strokeStyle = day?'#86b8ef80':'#79eaffb0';
    ctx.lineWidth = 1.7;
    ctx.stroke(dome);
  }

  function buildRabbit() {
    // Avoid aliasing on small displays when adjacent dots would be less than three pixels apart.
    spacing = Math.max(1,3/(4.6*ratio*unit*scale));
    for(const ear of ears)buildEar(ear);
    head = surface(302,516,420,218,paintHead);
  }

  function drawRabbit() {
    const t = time-ping;
    const bounce = t<1 ? sin(t*PI)*exp(-t*2)*48 : 0;
    const lift = sin(time*1.6)*3 - bounce;
    const flick = Math.pow(Math.max(0,cos(time*1.08)),42)*sin(time*14);
    c.save();
    c.translate(dx*8,lift+dy*3+headY);
    for(const ear of ears){
      const {side} = ear;
      c.save();
      c.translate(side*51,-83);
      // The logo paths already include the resting tilt.
      c.rotate(side*bounce*.008+dx*.045+(side<0 ? flick*.135 : .019*sin(time*1.8)));
      c.translate(-side*51,83);
      ear.draw();
      c.restore();
    }
    head();
    c.translate(dx*14,dy*8);
    c.scale(unit,unit);
    c.translate(-512,-706);
    c.lineCap = c.lineJoin = 'round';
    c.lineWidth = 32;
    c.strokeStyle = day?'#101f3d':'#041737';
    c.stroke(chevron);
    const blink = (time+.1)%5.1;
    const h = blink<.18 ? 7+83*abs(1-blink/.09) : 90;
    const top = 614-h/2;
    c.fillStyle = cursor;
    c.beginPath();
    c.roundRect(562,top,48,h,12);
    c.fill();
    c.lineWidth = 3;
    c.strokeStyle = day?'#e2f5ff':'#a3f7ff';
    c.stroke();
    if(h>22){
      c.fillStyle = '#ffffff80';
      c.beginPath();
      c.roundRect(569,top+6,34,6,3);
      c.fill();
    }
    c.restore();
  }

  // The connection field is static. Resize and theme changes rebuild it once.
  function paintField(width) {
    let seed = 1077;
    const random = () => (seed = seed*16807 % 2147483647)/2147483647;
    const ctx = field.getContext('2d');
    const compact = width<=840;
    const left = -cx/scale, right = (width-cx)/scale;
    ctx.setTransform(ratio*scale,0,0,ratio*scale,ratio*cx,ratio*cy);
    const ink = day ? '#2470e8' : '#419dff';
    const hot = day ? '#3370ea' : '#72e7ff';
    glow(ctx,22,-83,510,327,day?'#b3dbffb0':'#064ac358');
    glow(ctx,0,-46,286,262,day?'#86c6ff6b':'#0265ef4a');
    glow(ctx,0,5,443,99,day?'#409bff57':'#006eff7b');
    glow(ctx,0,3,253,43,day?'#70daffcb':'#1ccaff8c');
    const reach = compact ? -left : Math.min(486,(cx-width*.4)/scale);
    const fade = x => Math.min(1,Math.max(0,(x+reach)/115),(655-x)/155);
    stars = [];
    for(let i=0;i<1150;i++){
      const x = random()*1190-640, y=random()*417-352;
      const r = .36+random()**4*1.16;
      ctx.globalAlpha = random()*.66*fade(x);
      if(r>1.18 && fade(x)>.5)stars.push({x,y,r,phase:random()*tau});
      else dot(ctx,x,y,r,random()<.3?hot:ink);
    }

    // Curved rows converge on the portal. The two ridges carry the signal.
    function ridge(x,s) {
      const d = abs(x);
      const height = x>0 ? 134 : 84;
      return 12 - height*exp(-((d-363+s*110)**2)/11900)
        + sin(d*.016+s*4)*24 + s*72;
    }
    for(let row=0;row<46;row++){
      const s = row/45;
      const step = 4.3+s*3.2;
      for(let x=-reach;x<Math.min(655,right);x+=step){
        const y=ridge(x,s);
        const depth = Math.min(1,Math.max(0,(abs(x)-94)/129));
        ctx.globalAlpha = (1-s*.84)*depth*fade(x)*(.42+random()*.55);
        dot(ctx,x,y,.66+s*.54,row<4 ? hot : ink);
      }
    }
    links = [];
    for(const side of [-1,1]){
      const span = side>0 ? Math.min(655,right) : reach;
      const line = [];
      for(let x=141;x<span;x++){
        const y=ridge(side*x,0);
        line.push([side*x,y]);
      }
      if(!line.length)continue;
      links.push(line);
      ctx.globalAlpha=.68;
      const pathInk = ctx.createLinearGradient(0,0,side*span,0);
      pathInk.addColorStop(0,hot);
      pathInk.addColorStop(.72,hot);
      pathInk.addColorStop(1,hot+'00');
      ctx.strokeStyle = pathInk;
      ctx.lineWidth = .8;
      ctx.beginPath();
      for (const point of line)ctx.lineTo(...point);
      ctx.stroke();
      const [x,y] = line[Math.min(Math.floor(line.length*.69),side<0 ? 208 : 161)];
      ctx.globalAlpha=1;
      glow(ctx,x,y,24,24,day?'#70bbff':'#1682ff');
      dot(ctx,x,y,3.1,day?'#0d60d9':'#d2fdff');
      ctx.strokeStyle=hot;
      ctx.strokeStyle=hot;
      ctx.beginPath();
      ctx.arc(x,y,8,0,tau);
      ctx.stroke();
    }
    ctx.globalAlpha = 1;
    for(let i=0;i<8;i++){
      const r = 178+12*i+i*i*2.1;
      ctx.strokeStyle = ink;
      ctx.globalAlpha = .7/(i+1);
      ctx.lineWidth = 1;
      ctx.beginPath();
      ctx.ellipse(0,0,r,r*.173,0,0,tau);
      ctx.stroke();
    }
    ctx.globalAlpha=1;
    if(day){
      const portal = ctx.createLinearGradient(0,-27,0,30);
      portal.addColorStop(0,'#429bfa');
      portal.addColorStop(.7,'#0749a4');
      portal.addColorStop(1,'#2184ee');
      ctx.fillStyle = portal;
    }else{
      ctx.fillStyle = '#031332';
    }
    ctx.beginPath();
    ctx.ellipse(0,0,177,29,0,0,tau);
    ctx.fill();
    ctx.strokeStyle = day ? '#f1ffff' : hot;
    ctx.lineWidth = 2.6;
    ctx.shadowColor = ink;
    ctx.shadowBlur = 14*ratio;
    ctx.stroke();
  }

  function draw() {
    c.clearRect(0,0,pulse.width,pulse.height);
    c.save();
    c.setTransform(ratio*scale,0,0,ratio*scale,ratio*cx,ratio*cy);
    const ink = day ? '#005ecc' : '#98dcff';
    for(const {x,y,r,phase} of stars) {
      c.globalAlpha=.45+.38*sin(time*1.6+phase);
      dot(c,x,y+4*sin(time+phase),r,ink);
    }
    c.globalAlpha=1;
    const t = time-ping;
    for(const points of links){
      const u = t<1.3 ? t/1.3 : (time*.24+.28)%1;
      const [x,y] = points[Math.floor(u*points.length)];
      glow(c,x,y,16,16,day?'#409aff':'#42bdff');
      dot(c,x,y,2.5,day?'#005ecc':'white');
    }
    if(t<1.3){
      c.globalAlpha=1-t/1.3;
      c.strokeStyle=ink;
      c.lineWidth=2;
      c.beginPath();
      c.ellipse(0,0,178+t*175,30+t*33,0,0,tau);
      c.stroke();
      c.globalAlpha=1;
    }
    for(let i=0;i<3;i++){
      const a = time*.7+tau*i/3;
      c.beginPath();
      c.ellipse(0,0,192,33,0,a-.68,a);
      c.strokeStyle=ink;
      c.lineWidth=1.3;
      c.stroke();
      const x=192*cos(a),y=33*sin(a);
      glow(c,x,y,13,13,day?'#409aff':'#42bdff');
      dot(c,x,y,2.2,day?'#005ecc':'#fff');
    }
    drawRabbit();
    c.restore();
  }

  function rebuild() {
    const box = field.getBoundingClientRect();
    const target = signal.getBoundingClientRect();
    ratio = Math.min(2,devicePixelRatio);
    scale = Math.min(target.width/346,target.height/382);
    cx = target.x-box.x+target.width/2;
    cy = target.y-box.y+target.height/2+scale*baseline;
    day = document.documentElement.dataset.theme==='light';
    for(const canvas of [field,pulse]){
      canvas.width = Math.round(box.width*ratio);
      canvas.height = Math.round(box.height*ratio);
    }
    buildRabbit();
    paintField(box.width);
    draw();
  }

  function tick(now) {
    frame = requestAnimationFrame(tick);
    if(now-last<32)return;
    time += Math.min(60,now-last)/1000;
    last = now;
    dx += (mx-dx)*.14;
    dy += (my-dy)*.14;
    draw();
  }
  function update() {
    cancelAnimationFrame(frame);
    motion.ariaPressed=String(playing);
    if(visible && !document.hidden && playing){
      last=performance.now();
      frame=requestAnimationFrame(tick);
    }
  }
  motion.onclick=()=>{
    playing=!playing;
    update();
  };
  signal.onclick=()=>{
    ping=time;
    if(!playing){
      time+=.32;
      draw();
    }
  };
  document.querySelector('#tabs').addEventListener('click',()=>{
    if(playing && visible)ping=time;
  });
  field.parentElement.onpointermove=e=>{
    const box=signal.getBoundingClientRect();
    const limit=v=>Math.max(-1,Math.min(1,v));
    mx=limit((e.clientX-box.x)/box.width*2-1);
    my=limit((e.clientY-box.y)/box.height*2-1);
  };
  field.parentElement.onpointerleave=()=>{mx=my=0};
  reduced.onchange=()=>{
    playing=!reduced.matches;
    update();
  };
  new IntersectionObserver(([entry])=>{
    visible=entry.isIntersecting;
    update();
  }).observe(field);
  document.addEventListener('visibilitychange',update);
  const resize=new ResizeObserver(rebuild);
  resize.observe(field);
  resize.observe(signal);
  new MutationObserver(rebuild).observe(document.documentElement,{attributes:true,attributeFilter:['data-theme']});
})();
