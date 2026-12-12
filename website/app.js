(() => {
  const $ = s => document.querySelector(s);
  const all = s => [...document.querySelectorAll(s)];
  const root = document.documentElement;
  const icons = {
    play:'<path d="M7 4v16l13-8Z" fill="currentColor"/>',
    pause:'<path d="M8 5v14M16 5v14" stroke-width="3"/>',
    lock:'<rect x="4" y="10" width="16" height="12" rx="3"/><path d="M7 10V7a5 5 0 0 1 10 0v3m-5 5v2"/>',
    source:'<path d="m7 6-6 6 6 6m10-12 6 6-6 6M14 3l-4 18"/>',
    globe: '<circle cx="12" cy="12" r="9.4"/><path d="M3 12h18M12 2.6c-5.6 4.6-5.6 14.2 0 18.8 5.6-4.6 5.6-14.2 0-18.8Z"/>',
    sun: '<circle cx="12" cy="12" r="4.3"/><path d="M12 1.5V4M12 20v2.5M1.5 12H4M20 12h2.5M4.6 4.6l1.8 1.8m11.2 11.2 1.8 1.8m0-14.8-1.8 1.8M6.4 17.6l-1.8 1.8"/>',
    moon:'<path d="M21 14A9.4 9.4 0 0 1 10 3a9.2 9.2 0 1 0 11 11Z"/>',
    apple:'<path stroke="none" fill="currentColor" d="M17.1.9c.1 1.4-.45 2.88-1.34 3.97-.95 1.09-2.36 1.94-3.76 1.83-.16-1.36.5-2.9 1.34-3.86.93-1.09 2.5-1.87 3.76-1.94ZM20.31 8.6c-3.98 2.31-3.35 7.56.61 9.04-.43 1.36-1.1 2.62-2.04 3.89-1 1.4-1.98 2.26-3.54 1.88-1.57-.41-2.62-1.35-5.52-.14-1.73.72-2.89.04-4.17-1.59-2.23-2.76-3.78-7.55-2.44-11.12.82-2.28 2.8-3.69 5.02-3.73 1.76-.03 3.17 1.06 4.12 1.06 1.7 0 5.25-2.95 7.96.71Z"/>',
    windows:'<path fill="currentColor" stroke="none" d="m2 4.1 8-1.1v8H2zm9.4-1.3L22 1.3V11H11.4zM2 12.4h8V21l-8-1.1zm9.4 0H22v10.3l-10.6-1.5z"/>',
    github:'<path fill="currentColor" stroke="none" d="M12 .7A11.55 11.55 0 0 0 8.35 23.2c.58.11.79-.25.79-.55v-2.16c-3.22.7-3.9-1.37-3.9-1.37-.52-1.33-1.28-1.69-1.28-1.69-1.05-.72.08-.71.08-.71 1.16.08 1.77 1.19 1.77 1.19 1.03 1.76 2.7 1.25 3.36.96.1-.74.4-1.25.73-1.54-2.56-.29-5.25-1.28-5.25-5.71 0-1.26.45-2.29 1.19-3.1-.12-.3-.51-1.47.11-3.06 0 0 .98-.31 3.18 1.19a11.14 11.14 0 0 1 5.8 0c2.21-1.5 3.18-1.19 3.18-1.19.63 1.59.23 2.76.11 3.06a4.44 4.44 0 0 1 1.19 3.1c0 4.44-2.7 5.41-5.27 5.7.42.36.79 1.06.79 2.14v3.19c0 .3.21.66.8.55A11.55 11.55 0 0 0 12 .7Z"/>',
    external:'<path d="M6 18 18 6M6 6h12v12"/>',down:'<path d="m6 9 6 6 6-6"/>',right:'<path d="m9 6 6 6-6 6"/>',
    left:'<path d="m15 6-6 6 6 6"/>',menu:'<path d="M3 7h18M3 17h18"/>',x:'<path d="m6 6 12 12M6 18 18 6"/>',
    download:'<path d="M12 3v12m-5-5 5 5 5-5M4 15v4a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-4"/>',
    expand:'<path d="M4 10V4h6M14 4h6v6M20 14v6h-6M10 20H4v-6"/>',
    terminal:'<rect x="2" y="4" width="20" height="16" rx="3"/><path d="m6 9 3 3-3 3m6 0h5"/>',
    folder:'<path d="M2 18V6a2 2 0 0 1 2-2h5l3 3h8a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2ZM2 10h20"/>',
    route:'<circle cx="5" cy="6" r="2.8"/><circle cx="19" cy="18" r="2.8"/><path d="M8 6h10a3 3 0 0 1 0 6H6a3 3 0 0 0 0 6h10"/>',
    bot:'<rect x="3.5" y="7" width="17" height="13" rx="3"/><path d="M9 3h3v4m-3 6v2m6-2v2m-13.5-3v4m21-4v4"/>',
    settings:'<path d="M3 6h4m6 0h8M3 18h9m6 0h3"/><circle cx="10" cy="6" r="3"/><circle cx="15" cy="18" r="3"/>',
    forward:'<path d="M2.5 7h18l-4-4m4 4-4 4M21 17H3l4-4m-4 4 4 4"/>',
    reset:'<path d="M3 3v6h6M3 9a9 9 0 1 1 .6 7"/>',
    check:'<path d="m4 12 5 5L20 6" stroke-width="2.25"/>',
    shield:'<path d="m12 2 8 3v6q0 7-8 11-8-4-8-11V5Z"/><path d="M12 8v4m0 4h.01"/>',
    laptop:'<rect x="4" y="4" width="16" height="13" rx="2"/><path d="M4 17 2 20h20l-2-3"/>',
    server:'<rect x="3" y="3" width="18" height="7" rx="2"/><rect x="3" y="14" width="18" height="7" rx="2"/><path d="M7 6.5h.2m-.2 11h.2"/>',
  };
  const icon = id => '<svg class="i" aria-hidden="true" viewBox="0 0 24 24">' + icons[id] + '</svg>';
  all('[data-icon]').forEach(i=>i.outerHTML=icon(i.dataset.icon));
  for (const bunny of all('.bunny')) {
    bunny.innerHTML = ['left-ear','right-ear','head','prompt','cursor'].map(part=>'<img alt="" src="../assets/splash/'+part+'.svg">').join('');
  }
  const repo = 'https://github.com/zeroy1024/Burrow';
  const release = $('.release .version').textContent.slice(1);
  const systems = [
    ['apple','macOS', 'Apple Silicon · macOS 13+', 'burrow-'+release+'-arm64.dmg'],
    ['windows','Windows', 'x64 · Intel / AMD', 'burrow-setup-'+release+'-amd64.exe'],
    ['windows','Windows', 'ARM64', 'burrow-setup-'+release+'-arm64.exe']
  ];
  const params = new URLSearchParams(location.search);
  let en = !(params.get('lang') || navigator.language).startsWith('zh');
  let light = params.get('theme') === 'light';
  const t = (zh,english) => en ? english : zh;
  const copy = all('[data-en]').map(el=>[el,el.innerHTML,el.dataset.en]);
  const labels = all('[data-label]').map(el=>[el,el.ariaLabel,el.dataset.label]);
  const menu = $('#menu-button'), more = $('#more'), packages = $('#packages');

  function renderDownloads() {
    const platform = navigator.userAgent;
    const index = /Windows/.test(platform) ? (/arm64|aarch64/i.test(platform) ? 2 : 1)
      : /Macintosh/.test(platform) && navigator.maxTouchPoints < 2 ? 0 : -1;
    const url = system => repo+'/releases/download/v'+release+'/'+system[3];
    const primary = $('#primary');
    if(index===-1){
      primary.innerHTML=icon('download')+t('选择安装包','Choose platform');
      primary.href='#download';
    } else {
      const os=systems[index];
      primary.innerHTML=icon(os[0])+'<span>'+t('下载 '+os[1]+' 版','<span class="download-prefix">Download for </span>'+os[1])+'</span>';
      primary.title=os[2];
      primary.href=url(os);
    }
    const buttons = systems.map(os=>'<a href="'+url(os)+'">'+icon(os[0])+'<span>'+os[1]+'<small>'+os[2]+'</small></span>'+icon('download')+'</a>').join('');
    packages.innerHTML=buttons+'<a href="#download">'+t('所有平台与安装说明','All platforms & install notes')+icon('right')+'</a>';
    $('#platforms').innerHTML=buttons;
  }
  function setMenu(open){
    $('.bar').classList.toggle('open',open);
    menu.innerHTML=icon(open?'x':'menu');
    menu.ariaExpanded=String(open);
  }
  function setPicker(open){
    more.ariaExpanded=String(open);
    packages.hidden=!open;
  }
  menu.onclick=()=>setMenu(menu.ariaExpanded!=='true');
  more.onclick=()=>setPicker(packages.hidden);
  document.addEventListener('click',e=>{
    if(!e.target.closest('#more'))setPicker(false);
    if(!e.composedPath().includes(menu) && menu.ariaExpanded==='true')setMenu(false);
  });
  more.onkeydown=e=>{
    if(e.key==='ArrowDown'){
      e.preventDefault();
      setPicker(true);
      packages.querySelector('a').focus();
    }
  };
  document.addEventListener('focusin', e=>{
    if(!e.target.closest('.picker'))setPicker(false);
    if(!e.target.closest('.bar') && menu.ariaExpanded==='true')setMenu(false);
  });
  document.addEventListener('keydown',e=>{
    if(e.key==='Escape'){
      if(!packages.hidden){setPicker(false);more.focus()}
      if(menu.ariaExpanded==='true'){setMenu(false);menu.focus()}
    }
  });

  const scenes = [
    [{dark:'ssh-dark', light:'ssh-light'},'terminal','分屏终端','Terminal','并排查看 API 日志和数据库会话，侧栏跟踪当前主机的实时负载。','Watch API logs and database sessions side by side, with live metrics for the active host.'],
    [{dark:'files-dark', light:'files'},'folder','文件传输','Files','在本地与远端之间拖放文件，通过底部队列管理传输进度。','Drag files between local and remote folders. Follow every transfer in the queue.'],
    [{dark:'forward', light:'forward-light'},'forward','端口转发','Port forwarding','在终端下方管理本地端口转发与 SOCKS5 代理。','Manage local port forwarding and SOCKS5 proxies right below the terminal.'],
    [{dark:'gateway-dark', light:'gateway'},'route','连接网关','Gateways','在连接前检查从本机到内网主机的完整路径。','Trace the path to a private host before you connect.'],
    [{dark:'mcp', light:'mcp-light'},'bot','AI 会话','AI sessions','在只读会话视图中跟踪 AI 客户端执行的命令、输出和退出状态。','Follow each command, its output, and exit status in a read-only view.'],
    [{dark:'themes-dark', light:'themes'},'settings','终端配色','Themes','为明暗外观分别选择终端配色，自定义字体和光标样式。','Pair light and dark terminal themes and customize your font and cursor.']
  ];
  const imagePath = i => '../docs/screenshots/readme/'+(en?'en/':'')+scenes[i][0][root.dataset.theme]+'.png';
  const sceneName = i => t(scenes[i][2],scenes[i][3]);
  let active = 0, zoomIndex = 0, step = 0;
  const viewer=$('#viewer'), preview=$('#shot');
  const tabs=scenes.map((s,i)=>{
    const button=document.createElement('button');
    button.onclick=()=>select(i);
    $('#tabs').append(button);
    return button;
  });
  $('#tabs').onkeydown = e => {
    if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return;
    e.preventDefault();
    select((active + (e.key === 'ArrowRight' ? 1 : -1) + tabs.length) % tabs.length);
    tabs[active].focus();
  };
  function setImage(el,index) {
    const path=imagePath(index);
    if(el.getAttribute('src')!==path){
      el.classList.remove('changed');
      // Browsers may keep painting the old image while the new theme loads.
      if(el.dataset.appearance!==root.dataset.theme)el.style.opacity='0';
      el.dataset.appearance=root.dataset.theme;
      el.onload=()=>{
        el.style.opacity='';
        el.classList.add('changed');
      };
      el.src=path;
    }
    el.alt='Burrow · '+sceneName(index);
  }
  function select(i){
    active=i;
    setImage(preview,i);
    tabs.forEach((btn,index)=>btn.setAttribute('aria-pressed',String(index===i)));
    $('#shot-desc').textContent=t(scenes[i][4],scenes[i][5]);
  }
  function showLarge(i) {
    zoomIndex=(i+scenes.length)%scenes.length;
    viewer.classList.remove('magnified');
    setImage($('#large'),zoomIndex);
    $('#view-title').textContent=sceneName(zoomIndex)+'  ·  '+(zoomIndex+1)+' / '+scenes.length;
    if(!viewer.open)viewer.showModal();
    $('.viewer-scroller').scrollTo(0,0);
  }
  $('#open-gallery').onclick=()=>showLarge(active);
  $('#focus-shot').onclick=()=>showLarge(step);
  $('#prev').onclick=()=>showLarge(zoomIndex-1);
  $('#next').onclick=()=>showLarge(zoomIndex+1);
  $('#close').onclick=()=>viewer.close();
  viewer.onclick=e=>{
    if(e.target===viewer || e.target.classList.contains('viewer-scroller'))viewer.close();
  };
  const zoom=()=>{
    const box=$('.viewer-scroller');
    viewer.classList.toggle('magnified');
    box.scrollTo((box.scrollWidth-box.clientWidth)/2,(box.scrollHeight-box.clientHeight)/2);
  };
  $('#large').onclick=zoom;
  $('#zoom').onclick=zoom;
  viewer.onkeydown=e=>{
    if(e.key==='ArrowLeft')showLarge(zoomIndex-1);
    if(e.key==='ArrowRight')showLarge(zoomIndex+1);
  };

  const articles=all('.steps article');
  function showStep(i) {
    step=i;
    articles.forEach((el,k)=>el.querySelector('button').setAttribute('aria-pressed',String(k===i)));
    $('.focus-stage').dataset.step=i;
    setImage($('#focus-shot img'),i);
    $('#focus-count').textContent='0'+(i+1)+' / 03';
  }
  articles.forEach((item,i)=>item.querySelector('button').onclick=()=>showStep(i));
  const compact=matchMedia('(max-width: 840px)');
  function scrollPage(){
    $('.bar').classList.toggle('scrolled',window.scrollY>14);
    if(compact.matches)return;
    const box=$('.steps').getBoundingClientRect();
    const position=(innerHeight*.54-box.top)/box.height;
    if(position>=0&&position<1) {
      const current = Math.floor(position*articles.length);
      if(current!==step)showStep(current);
    }
  }
  window.addEventListener('scroll',scrollPage,{passive:true});
  scrollPage();

  let state = 'waiting';
  function review(next) {
    state=next;
    const waiting=state==='waiting';
    const status={
      waiting:t('重启服务需要你的审批','Service restart needs approval'),
      allowed:t('已批准本次请求 · 模拟重启完成','Approved once · Simulated restart complete'),
      denied:t('已拒绝 · 服务保持运行','Denied · Service left running')
    };
    $('#state').textContent=status[state];
    $('#decision').dataset.state=state;
    $('.verdict svg').outerHTML=icon(waiting?'shield':state==='allowed'?'check':'x');
    $('#deny').hidden=$('#allow').hidden=!waiting;
    $('#again').hidden=waiting;
  }
  $('#allow').onclick=()=>review('allowed');
  $('#deny').onclick=()=>review('denied');
  function replay() {
    review('waiting');
    if(matchMedia('(prefers-reduced-motion: reduce)').matches)return;
    const rows=all('.log > *, .decision');
    rows.forEach((el,i)=>el.animate([
      {opacity:0,transform:'translateY(4px)'},
      {opacity:1,transform:'none'}
    ],{duration:240,delay:200*i,fill:'backwards'}));
    $('#reset').disabled=$('#allow').disabled=$('#deny').disabled=true;
    setTimeout(()=>{$('#reset').disabled=$('#allow').disabled=$('#deny').disabled=false},1000);
  }
  $('#reset').onclick=$('#again').onclick=replay;
  const routes=[
    [['多跳','Multi-hop'],['SSH','SOCKS5']],
    [['直连','Direct'],[]],
    [['SSH','SSH'],['SSH']],
    [['SOCKS5','SOCKS5'],['SOCKS5']],
    [['WireGuard','WireGuard'],['WireGuard']]
  ];
  let route=0;
  const routeButtons=routes.map((entry,i)=>{
    const button=document.createElement('button');
    button.onclick=()=>drawRoute(i);
    $('#routes').append(button);
    return button;
  });
  function drawRoute(i){
    route=i;
    routeButtons.forEach((el,j)=>{
      el.setAttribute('aria-pressed',String(i===j));
      el.textContent=t(...routes[j][0]);
    });
    const hops=routes[i][1];
    const nodes=[
      ['laptop',t('本机','Local'),'Mac'],
      ...hops.map(type=>[type==='SSH'?'terminal':'route',type,{'SSH':'edge-west','SOCKS5':'Atlas LAN','WireGuard':'wg-01'}[type]]),
      ['server',t('目标主机','Target'),'atlas-api']
    ];
    $('#hop-label').textContent=hops.length?t(hops.length+' 个网关',hops.length+(hops.length>1?' gateways':' gateway')):t('直接连接','Direct');
    $('#route-text').textContent=nodes.map(n=>n[2]).join(' → ');
    $('#map').ariaLabel=nodes.map(n=>n[1]+' ('+n[2]+')').join(' → ');
    const points=nodes.map((node,index)=>{
      const x=66+index*(468/(nodes.length-1));
      const y=index===0||index===nodes.length-1?143:67;
      return [x,y];
    });
    const legs=points.slice(1).map(([x,y],k)=>{
      const [prev,py]=points[k], mid=(prev+x)/2;
      const path='M'+prev+' '+py+' C'+[mid,py,mid,y,x,y].join(' ');
      return '<g style="--hop:'+k+'"><path d="'+path+'"/><path class="packet" pathLength="100" d="'+path+'"/></g>';
    });
    const stations=nodes.map(([glyph,title,sub],k)=>
      '<div class="node" style="--hop:'+k+';left:'+points[k][0]/6+'%;top:'+points[k][1]/2.44+'%"><span>'+icon(glyph)+'</span><b>'+title+'</b><small>'+sub+'</small></div>'
    );
    $('#map').innerHTML='<svg viewBox="0 0 600 244" preserveAspectRatio="none">'+legs.join('')+'</svg>'+stations.join('');
  }
  $('#trace').onclick=()=>drawRoute(route);
  new IntersectionObserver(([entry],observer)=>{
    if(entry.intersectionRatio<.5)return;
    $('#map').classList.add('connected');
    observer.disconnect();
  },{threshold:.5}).observe($('#map'));

  function render(){
    root.lang=t('zh-Hans','en');
    root.dataset.theme=light?'light':'dark';
    const file=name=>repo+'/blob/main/'+name+(en?'.md':'.zh.md');
    const docs={
      readme:file('README')+t('#使用文档','#guides'),
      mcp:file('docs/mcp'),storage:file('docs/storage'),platform:file('docs/platform-support'),
      gateway:file('docs/session-settings')+t('#连接网关','#connection-gateways'),
      architecture:file('README')+t('#项目架构','#architecture')
    };
    document.title=t('Burrow — 原生 SSH 工作区','Burrow — Native SSH workspace');
    for(const [el,zh,english] of copy)el.innerHTML=t(zh,english);
    for(const [el,zh,english] of labels)el.ariaLabel=t(zh,english);
    for(const link of all('[data-doc]'))link.href=docs[link.dataset.doc];
    $('#theme').innerHTML=icon(light?'moon':'sun');
    tabs.forEach((b,i)=>b.innerHTML=icon(scenes[i][1])+sceneName(i));
    renderDownloads();
    select(active);
    showStep(step);
    review(state);
    drawRoute(route);
  }
  function typeIntro(){
    const reduced=matchMedia('(prefers-reduced-motion: reduce)');
    if(reduced.matches)return;
    const pitch=$('.pitch');
    const runs=[];
    // Keep the untyped text in flow so wrapping and button positions stay fixed.
    const lines=[[$('.pitch h1'),90],[$('.tagline'),t(48,24)],[$('.lede'),t(27,15)]];
    for(const [line,delay] of lines){
      for(const node of [...line.childNodes]){
        if(node.nodeType!==Node.TEXT_NODE)continue;
        const text=node.data;
        const tail=document.createElement('span');
        tail.className='untyped';
        tail.textContent=text;
        node.data='';
        node.after(tail);
        runs.push({node,text,tail,delay});
      }
    }
    pitch.classList.add('typing');
    const events=new AbortController();
    let timer;
    function finish(){
      clearTimeout(timer);
      events.abort();
      for(const {node,text,tail} of runs){
        node.data=text;
        tail.remove();
      }
      pitch.classList.remove('typing');
    }
    const options={signal:events.signal,capture:true};
    for(const button of all('#motion, #language, #theme'))button.addEventListener('click',finish,options);
    reduced.addEventListener('change',finish,options);
    function type(index,count){
      const {node,text,tail,delay}=runs[index];
      if(count===1){
        runs[index-1]?.tail.classList.remove('at-cursor');
        tail.classList.add('at-cursor');
      }
      node.data=text.slice(0,count);
      tail.textContent=text.slice(count);
      if(count<text.length)timer=setTimeout(type,delay,index,count+1);
      else if(index+1<runs.length)timer=setTimeout(type,140,index+1,1);
      else finish();
    }
    type(0,1);
  }
  $('#theme').onclick=()=>{light=!light;render()};
  $('#language').onclick=()=>{en=!en;render()};
  render();
  typeIntro();
})();
