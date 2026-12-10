(function(){
'use strict';
const $=(s,r=document)=>r.querySelector(s), app=$('#app');
let TZ='Asia/Kolkata', ME='';
const esc=s=>String(s==null?'':s).replace(/[&<>"']/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
const n=v=>(v||0).toLocaleString('en-IN');
const dt=ms=>ms?new Date(ms).toLocaleString('en-IN',{timeZone:TZ,day:'2-digit',month:'short',hour:'2-digit',minute:'2-digit',second:'2-digit'}):'—';
const dur=s=>{s=Math.max(0,Math.round(s));return s>=60?Math.floor(s/60)+'m '+(s%60)+'s':s+'s'};
function toast(m){const d=document.createElement('div');d.textContent=m;$('#toast').appendChild(d);setTimeout(()=>d.remove(),3500)}
async function api(path,opt={}){
  const o={method:opt.method||'GET',credentials:'same-origin',headers:{'X-DH-Admin':'1'}};
  if(opt.body){o.body=JSON.stringify(opt.body);o.headers['Content-Type']='application/json'}
  const r=await fetch('/admin/api'+path,o);let j={};try{j=await r.json()}catch(e){}
  if(r.status===401&&path!=='/login'){showLogin();throw new Error('login')}
  if(!r.ok||j.ok===false){throw new Error(j.error||('HTTP '+r.status))}
  return j;
}
const qs=o=>Object.entries(o).filter(([k,v])=>v!==''&&v!=null).map(([k,v])=>k+'='+encodeURIComponent(v)).join('&');
async function fp(){try{const c=[navigator.userAgent,navigator.language,screen.width+'x'+screen.height,Intl.DateTimeFormat().resolvedOptions().timeZone,navigator.hardwareConcurrency].join('|');const b=await crypto.subtle.digest('SHA-256',new TextEncoder().encode(c));return[...new Uint8Array(b)].map(x=>x.toString(16).padStart(2,'0')).join('')}catch(e){return''}}

// ---------- login ----------
function showLogin(msg){
  app.innerHTML=`<div class="login"><h2 style="margin-top:0">Shortener Admin</h2><p class="muted">Sign in to continue. Attempts are rate-limited and logged.</p>
  <label>Username</label><input id="u" autocomplete="username"><label>Password</label><input id="p" type="password" autocomplete="current-password">
  <p id="e" style="color:#fca5a5;min-height:20px">${esc(msg||'')}</p><button class="btn" id="go" style="width:100%">Login</button></div>`;
  const go=async()=>{$('#go').disabled=true;try{await api('/login',{method:'POST',body:{username:$('#u').value,password:$('#p').value,fp:await fp()}});boot()}catch(e){$('#e').textContent=e.message;$('#go').disabled=false}};
  $('#go').onclick=go;$('#p').onkeydown=e=>{if(e.key==='Enter')go()};
}

// ---------- range picker ----------
let R=JSON.parse(sessionStorage.getItem('R')||'{"range":"today"}');
function rangeBar(onChange){
  const o=[['today','Today'],['yesterday','Yesterday'],['7d','7 days'],['30d','30 days'],['all','All time'],['custom','Custom']];
  const d=document.createElement('div');d.className='chips';
  d.innerHTML=o.map(([k,l])=>`<span class="chip ${R.range===k?'on':''}" data-k="${k}">${l}</span>`).join('')+
    `<span ${R.range==='custom'?'':'hidden'} class="row" style="flex:none;gap:6px"><input type="date" id="rf" value="${R.from||''}" style="width:150px"><input type="date" id="rt" value="${R.to||''}" style="width:150px"><button class="btn s" id="rg">Apply</button></span>`;
  d.onclick=e=>{const k=e.target.dataset.k;if(k){R.range=k;if(k!=='custom'){sessionStorage.setItem('R',JSON.stringify(R));onChange()}else{const t=new Date().toLocaleDateString('en-CA',{timeZone:TZ});R.from=R.from||t;R.to=R.to||t;sessionStorage.setItem('R',JSON.stringify(R));onChange(true)}}
    if(e.target.id==='rg'){R.from=$('#rf',d).value;R.to=$('#rt',d).value;if(!R.from||!R.to)return toast('Pick both dates');sessionStorage.setItem('R',JSON.stringify(R));onChange()}};
  return d;
}
const rq=()=>qs({range:R.range,from:R.from,to:R.to});

// ---------- charts ----------
const COL={created:'#6366f1',started:'#0ea5e9',completed:'#22c55e',failed:'#ef4444',hit_org:'#f59e0b',hit_sh:'#10b981'};
function chart(series,keys){
  const mx=Math.max(1,...series.map(s=>Math.max(...keys.map(k=>s[k]||0))));
  const bars=series.map(s=>`<div title="${s.d}\n${keys.map(k=>k+': '+(s[k]||0)).join('\n')}" style="flex-direction:row;align-items:flex-end;gap:1px">${keys.map(k=>`<i style="flex:1;height:${Math.max(1,(s[k]||0)/mx*148)}px;background:${COL[k]||'#888'}"></i>`).join('')}</div>`).join('');
  return `<div class="bars">${bars}</div><div class="muted" style="display:flex;justify-content:space-between;font-size:11px"><span>${series[0]?.d||''}</span><span>max ${n(mx)}</span><span>${series[series.length-1]?.d||''}</span></div>
  <div class="leg">${keys.map(k=>`<span><i style="background:${COL[k]}"></i>${k.replace('_',' ')}</span>`).join('')}</div>`;
}
function hbars(obj,top=8){
  const e=Object.entries(obj||{}).sort((a,b)=>b[1]-a[1]).slice(0,top),m=Math.max(1,...e.map(x=>x[1]));
  return e.length?e.map(([k,v])=>`<div class="hb"><span style="width:60px">${esc(k.toUpperCase())}</span><div style="width:${v/m*60}%"></div><b>${n(v)}</b></div>`).join(''):'<span class="muted">No data</span>';
}
const kpi=(l,v,s)=>`<div class="kpi"><span>${l}</span><b>${v}</b>${s?`<span>${s}</span>`:''}</div>`;
const tag=s=>`<span class="tag ${esc(s)}">${esc(s)}</span>`;
function statGrid(t,live){
  return `<div class="grid">${kpi('Sessions created',n(t.created))}${kpi('Users arrived',n(t.started),'opened your website')}${kpi('Completed',n(t.completed),(t.rate_pct||0)+'% rate')}${kpi('Pending',n(t.pending),(live!=null?live+' live now':'in progress'))}${kpi('Failed (expired)',n(t.failed),n(t.fail_started)+' left mid-way')}${kpi('Avg completion',dur(t.avg_sec||0))}${kpi('Redeemed',n(t.redeemed))}${kpi('Shortener visitors',n(t.uv_sh),n(t.hit_sh)+' page views')}${kpi('Organic visitors',n(t.uv_org),n(t.hit_org)+' page views')}</div>`;
}

// ---------- generic paged table ----------
function paged(el,fetcher,cols,rowFn){
  let stack=[''],i=0;
  async function load(){
    el.innerHTML='<p class="muted">Loading…</p>';
    try{const j=await fetcher(stack[i]);
      el.innerHTML=`<div class="tw"><table><thead><tr>${cols.map(c=>`<th>${c}</th>`).join('')}</tr></thead><tbody>${j.items.map(rowFn).join('')||`<tr><td colspan="${cols.length}" class="muted">No records</td></tr>`}</tbody></table></div>
      <div class="pager"><span class="muted">Page ${i+1}</span><button class="btn g s" id="pv" ${i?'':'disabled'}>← Newer</button><button class="btn g s" id="nx" ${j.next?'':'disabled'}>Older →</button></div>`;
      $('#pv',el).onclick=()=>{i--;load()};$('#nx',el).onclick=()=>{stack[i+1]=j.next;i++;load()};
    }catch(e){el.innerHTML='<p style="color:#fca5a5">'+esc(e.message)+'</p>'}
  }
  load();
}
const sessRow=s=>`<tr><td><a href="#/session/${s.id}" class="mono">${s.id.slice(13,21)}</a></td><td>${dt(s.created)}</td><td><a href="#/link/${s.link}">/${esc(s.code)}</a></td><td>${tag(s.status)}</td><td>${s.step}/${s.pages}</td><td>${esc(s.src)}${s.partner?' · '+esc(s.partner):''}</td><td class="mono">${esc(s.ip)} ${esc(s.cc)}</td><td class="mono">${esc(s.fp)}</td><td>${s.finished&&s.started?dur((s.finished-s.started)/1000):'—'}</td><td>${s.ip_mis?'⚠ IP':''}${s.redeemed?' ✔':''}</td></tr>`;
const sessCols=['ID','Created','Link','Status','Step','Source','IP','Fingerprint','Took','Flags'];

// ---------- views ----------
const V={};
V.dashboard=async el=>{
  el.innerHTML=head('Dashboard')+'<div id="b"></div>';$('.top',el).appendChild(rangeBar(()=>V.dashboard(el)));
  const j=await api('/dashboard?'+rq());const t=j.totals,b=j.breakdown;
  $('#b',el).innerHTML=`<p class="muted">${j.all?'All time (chart: last 60 days)':j.from+' → '+j.to} · visitor numbers for multi-day ranges are unique visitors per day, added together.</p>${statGrid(t,j.live)}
  <div class="card"><b>Shortener sessions</b>${chart(j.series,['created','started','completed','failed'])}</div>
  <div class="card"><b>Website traffic</b>${chart(j.series,['hit_org','hit_sh'])}</div>
  <div class="grid" style="grid-template-columns:repeat(auto-fit,minmax(220px,1fr))"><div class="card"><b>Device</b>${hbars(b.dev)}</div><div class="card"><b>Top countries</b>${hbars(b.cc)}</div><div class="card"><b>Source</b>${hbars(b.src)}</div><div class="card"><b>Hour of day (page views)</b>${hbars(b.hr,24)}</div></div>`;
};
function head(t,extra=''){return `<div class="top"><h2>${t}</h2>${extra}</div>`}

V.links=async el=>{
  el.innerHTML=head('Shortener links','<button class="btn" id="nw">+ New link</button>')+'<div class="card" id="t"></div>';
  $('#nw',el).onclick=()=>linkModal();
  paged($('#t',el),c=>api('/links?'+qs({cursor:c,limit:15})),['Link','Title','Redirect to','Pages/Sec','Created','Completed','Pending','Failed','Visitors','On'],l=>{const s=l.stats||{};
    return `<tr><td><a href="#/link/${l.id}" class="mono">/${esc(l.code)}</a> <a href="#" data-c="${esc(l.short_url)}" class="cp">copy</a></td><td>${esc(l.title)}</td><td class="mono" title="${esc(l.dest)}">${esc(l.dest.slice(0,34))}</td><td>${l.pages}/${l.min_sec}s</td><td>${n(s.created)}</td><td>${n(s.completed)}</td><td>${n(s.pending)}</td><td>${n(s.failed)}</td><td>${n(s.uv_sh)}</td><td>${l.active?'✔':'✖'}</td></tr>`});
  el.onclick=e=>{if(e.target.classList.contains('cp')){e.preventDefault();navigator.clipboard.writeText(e.target.dataset.c);toast('Copied')}};
};
function linkModal(l){
  const m=document.createElement('div');m.className='modal';const tg=l&&l.tg||{};
  m.innerHTML=`<div><h3 style="margin-top:0">${l?'Edit link':'Create shortener link'}</h3>
  <label>Redirect link (final destination)</label><input id="d" placeholder="https://example.com/file" value="${esc(l?l.dest:'')}">
  <div class="row"><div><label>Title (for you)</label><input id="ti" value="${esc(l?l.title:'')}"></div><div><label>Custom code (optional)</label><input id="co" placeholder="auto e.g. xyznd" ${l?'disabled value="'+esc(l.code)+'"':''}></div></div>
  <div class="row"><div><label>Number of pages (steps, 1-8)</label><input id="pg" type="number" min="1" max="8" value="${l?l.pages:3}"></div><div><label>Minimum seconds (server-side total)</label><input id="ms" type="number" min="0" max="900" value="${l?l.min_sec:45}"></div></div>
  <label>Search phrase override (optional)</label><input id="q" value="${esc(l?l.query:'')}" placeholder="default: from Settings">
  <label>Note</label><input id="no" value="${esc(l?l.note:'')}">
  <div class="row"><label style="display:flex;gap:8px;align-items:center"><input type="checkbox" id="ac" style="width:auto" ${!l||l.active?'checked':''}>Active</label>
  <label style="display:flex;gap:8px;align-items:center"><input type="checkbox" id="di" style="width:auto" ${!l||l.direct?'checked':''}>Direct short link (opens website)</label></div>
  <label style="display:flex;gap:8px;align-items:center"><input type="checkbox" id="te" style="width:auto" ${tg.enabled?'checked':''}>Telegram notifications for this link (optional)</label>
  <div id="tb" ${tg.enabled?'':'hidden'}><div class="row"><div><label>Bot token</label><input id="tt" value="${esc(tg.token||'')}" placeholder="123456:ABC..."></div><div><label>Chat ID</label><input id="tc" value="${esc(tg.chat_id||'')}" placeholder="-100123… or 123456"></div></div><button class="btn g s" id="tx" style="margin-top:8px">Send test</button></div>
  <p id="er" style="color:#fca5a5"></p><div class="row" style="justify-content:flex-end"><button class="btn g" id="cx" style="flex:none">Cancel</button><button class="btn" id="sv" style="flex:none">${l?'Save':'Create'}</button></div></div>`;
  document.body.appendChild(m);
  $('#te',m).onchange=e=>$('#tb',m).hidden=!e.target.checked;$('#cx',m).onclick=()=>m.remove();
  $('#tx',m).onclick=async()=>{try{const j=await api('/telegram/test',{method:'POST',body:{token:$('#tt',m).value.startsWith('••')?'':$('#tt',m).value,chat_id:$('#tc',m).value}});toast(j.results.join(' | '))}catch(e){toast(e.message)}};
  $('#sv',m).onclick=async()=>{
    const body={dest:$('#d',m).value,title:$('#ti',m).value,pages:+$('#pg',m).value,min_sec:+$('#ms',m).value,query:$('#q',m).value,note:$('#no',m).value,active:$('#ac',m).checked,direct:$('#di',m).checked,code:l?undefined:$('#co',m).value,
      tg:{enabled:$('#te',m).checked,token:$('#tt',m).value,chat_id:$('#tc',m).value}};
    try{const j=await api(l?'/links/'+l.id:'/links',{method:l?'PUT':'POST',body});m.remove();
      if(!l){const u=j.link.short_url;const r=document.createElement('div');r.className='modal';r.innerHTML=`<div><h3 style="margin-top:0">Link created ✔</h3><p>Give this short link to your users:</p><input id="su" readonly value="${esc(u)}"><div class="row" style="margin-top:12px"><button class="btn" id="cu">Copy</button><button class="btn g" id="ok">Close</button></div></div>`;document.body.appendChild(r);$('#cu',r).onclick=()=>{navigator.clipboard.writeText(u);toast('Copied')};$('#ok',r).onclick=()=>{r.remove();route()}}else{toast('Saved');route()}
    }catch(e){$('#er',m).textContent=e.message}};
}
V.link=async(el,id)=>{
  el.innerHTML=head('Link')+'<div id="b"></div>';$('.top',el).appendChild(rangeBar(()=>V.link(el,id)));
  const j=await api('/links/'+id+'?'+rq()),l=j.link;
  $('h2',el).textContent=l.title+'  /'+l.code;
  $('#b',el).innerHTML=`<div class="card"><div class="row"><div><span class="muted">Short URL</span><br><a href="${esc(l.short_url)}" target="_blank" rel="noopener">${esc(l.short_url)}</a></div><div><span class="muted">Redirects to</span><br><span class="mono">${esc(l.dest)}</span></div><div><span class="muted">Rules</span><br>${l.pages} pages · ≥${l.min_sec}s · ${l.active?'active':'disabled'}${l.direct?' · direct':''}${l.tg&&l.tg.enabled?' · Telegram on':''}</div></div>
  <div style="margin-top:10px"><button class="btn s" id="ed">Edit</button> <button class="btn g s" id="ex">Export CSV</button> <span class="muted">${j.live} live now</span></div></div>
  ${statGrid(j.totals,j.live)}<div class="card"><b>Sessions per day</b>${chart(j.series,['created','started','completed','failed'])}</div>
  <div class="grid" style="grid-template-columns:repeat(auto-fit,minmax(220px,1fr))"><div class="card"><b>Device</b>${hbars(j.breakdown.dev)}</div><div class="card"><b>Countries</b>${hbars(j.breakdown.cc)}</div></div>
  <div class="card"><b>Pages that got traffic from this link</b><div class="tw"><table><thead><tr><th>Page</th><th>Views</th><th>Unique</th></tr></thead><tbody>${j.pages.filter(p=>p.sh).slice(0,30).map(p=>`<tr><td>${esc(p.path)}</td><td>${n(p.sh)}</td><td>${n(p.ush)}</td></tr>`).join('')||'<tr><td class="muted">No data</td></tr>'}</tbody></table></div></div>
  <div class="card"><b>Sessions</b><div id="ss"></div></div>`;
  $('#ed',el).onclick=()=>linkModal(l);$('#ex',el).onclick=()=>location.href='/admin/api/export/sessions?'+qs({link:id,from:R.range==='custom'?R.from:'',to:R.range==='custom'?R.to:''});
  const fromTo=R.range==='custom'?{from:R.from,to:R.to}:R.range==='today'||R.range==='yesterday'?{from:j.from,to:j.to}:{};
  paged($('#ss',el),c=>api('/sessions?'+qs({link:id,cursor:c,limit:15,...fromTo})),sessCols,sessRow);
};
V.sessions=async el=>{
  el.innerHTML=head('Sessions')+`<div class="card"><div class="row"><div><label>Status</label><select id="st"><option value="">All</option><option>pending</option><option>active</option><option>completed</option><option>failed</option></select></div><div><label>From</label><input type="date" id="f"></div><div><label>To</label><input type="date" id="t"></div><div style="flex:none;align-self:end"><button class="btn" id="ap">Filter</button> <button class="btn g" id="ex">CSV</button></div></div></div><div class="card" id="tb"></div>`;
  const run=()=>{const f={status:$('#st',el).value,from:$('#f',el).value&&$('#t',el).value?$('#f',el).value:'',to:$('#f',el).value&&$('#t',el).value?$('#t',el).value:''};paged($('#tb',el),c=>api('/sessions?'+qs({...f,cursor:c,limit:25})),sessCols,sessRow)};
  $('#ap',el).onclick=run;$('#ex',el).onclick=()=>location.href='/admin/api/export/sessions?'+qs({from:$('#f',el).value,to:$('#t',el).value});run();
};
V.session=async(el,id)=>{
  const j=await api('/sessions/'+id),s=j.session;
  el.innerHTML=head('Session '+id.slice(13,21),'<a href="#/sessions" class="btn g s">← back</a>')+`<div class="card"><div class="row"><div>${tag(s.status)}<br><span class="muted">Link</span> <a href="#/link/${s.link}">/${esc(s.code)}</a></div><div><span class="muted">Created</span><br>${dt(s.created)}</div><div><span class="muted">Arrived</span><br>${dt(s.started)}</div><div><span class="muted">Finished</span><br>${dt(s.finished)}</div><div><span class="muted">Took</span><br>${s.finished&&s.started?dur((s.finished-s.started)/1000):'—'}</div></div>
  <p><span class="muted">IP</span> <span class="mono">${esc(s.ip)} ${esc(s.cc)}</span> ${s.ip2&&s.ip2!==s.ip?'→ <span class="mono">'+esc(s.ip2)+'</span> ⚠':''} · <span class="muted">Source</span> ${esc(s.src)} ${esc(s.partner||'')} · step ${s.step+1}/${s.pages} · views ${s.views} · ${s.no_ts?'⚠ no Turnstile':''}</p>
  <p class="mono" style="word-break:break-all">FP: ${esc(s.fp)}<br>${esc(s.ua)}${s.ua2&&s.ua2!==s.ua?'<br>site UA: '+esc(s.ua2):''}<br>${esc(s.fpx||'')}</p>
  <p><button class="btn r s" id="bi">Block IP</button> <button class="btn r s" id="bf">Block fingerprint</button></p></div>
  <div class="card"><b>Steps</b><div class="tl">${(s.steps||[]).map((p,i)=>{const d=(s.done||[]).find(x=>x.i===i);return `<div>${i+1}. <span class="mono">${esc(p||'(landing page)')}</span> ${d?'<span class="tag completed">done in '+dur((d.out-d.in)/1000)+'</span>':i===s.step&&s.status==='active'?'<span class="tag active">current</span>':''}</div>`}).join('')}</div></div>
  <div class="card"><b>Event timeline</b><div class="tl">${(j.events||[]).map(e=>`<div><span class="muted">${dt(e.t)}</span> <b>${esc(e.ty)}</b> <span class="mono muted">${esc(JSON.stringify(e.d||{}))}</span></div>`).join('')}</div></div>`;
  const blk=async(t,v)=>{try{await api('/blocks',{method:'POST',body:{type:t,value:v,reason:'from session '+id.slice(13,21)}});toast('Blocked')}catch(e){toast(e.message)}};
  $('#bi',el).onclick=()=>confirm('Block '+s.ip+'?')&&blk('ip',s.ip);$('#bf',el).onclick=()=>confirm('Block this fingerprint?')&&blk('fp',s.fp);
};
V.traffic=async el=>{
  el.innerHTML=head('Website traffic')+'<div id="sm"></div><div class="card"><div class="row"><div><label>Type</label><select id="ty"><option value="">All</option><option value="org">Organic</option><option value="sh">Via shortener</option></select></div><div><label>Search path</label><input id="q" placeholder="/tools/"></div><div id="rb" style="flex:2"></div></div><div id="tb"></div></div>';
  const s=await api('/traffic/summary');const c=(l,m)=>kpi(l,n(m.uv_org)+' / '+n(m.uv_sh),n(m.hit_org)+' / '+n(m.hit_sh)+' views');
  $('#sm',el).innerHTML=`<p class="muted">Unique visitors (by browser fingerprint): <b>organic / via shortener</b></p><div class="grid">${c('Today',s.today)}${c('Yesterday',s.yesterday)}${c('All time',s.all)}</div>`;
  $('#rb',el).appendChild(rangeBar(()=>load()));let pg=1;
  async function load(){const j=await api('/traffic?'+rq()+'&'+qs({type:$('#ty',el).value,q:$('#q',el).value,page:pg,per:20}));
    $('#tb',el).innerHTML=`<p class="muted">${n(j.total)} pages · organic views ${n(j.sum_org)} · shortener views ${n(j.sum_sh)}</p><div class="tw"><table><thead><tr><th>Page</th><th>Organic views</th><th>Organic unique</th><th>Shortener views</th><th>Shortener unique</th></tr></thead><tbody>${j.items.map(p=>`<tr><td>${esc(p.path)}</td><td>${n(p.org)}</td><td>${n(p.uorg)}</td><td>${n(p.sh)}</td><td>${n(p.ush)}</td></tr>`).join('')}</tbody></table></div><div class="pager"><span class="muted">Page ${j.page} / ${Math.max(1,Math.ceil(j.total/j.per))}</span><button class="btn g s" id="pv" ${pg>1?'':'disabled'}>Prev</button><button class="btn g s" id="nx" ${pg*j.per<j.total?'':'disabled'}>Next</button></div>`;
    $('#pv',el).onclick=()=>{pg--;load()};$('#nx',el).onclick=()=>{pg++;load()}}
  $('#ty',el).onchange=()=>{pg=1;load()};$('#q',el).onchange=()=>{pg=1;load()};load();
};
V.live=async el=>{
  el.innerHTML=head('Live sessions','<button class="btn g s" id="rf">Refresh</button>')+'<div class="card" id="t"></div>';
  const load=async()=>{const j=await api('/live');$('#t',el).innerHTML=`<div class="tw"><table><thead><tr><th>ID</th><th>Link</th><th>Status</th><th>Step</th><th>IP</th><th>Last seen</th><th>Expires in</th></tr></thead><tbody>${j.items.map(s=>`<tr><td><a href="#/session/${s.id}" class="mono">${s.id.slice(13,21)}</a></td><td>/${esc(s.code)}</td><td>${tag(s.status)}</td><td>${s.step}/${s.pages}</td><td class="mono">${esc(s.ip)} ${esc(s.cc)}</td><td>${dt(s.last_seen)}</td><td>${dur(s.expires_ms/1000)}</td></tr>`).join('')||'<tr><td colspan="7" class="muted">No open sessions</td></tr>'}</tbody></table></div>`};
  $('#rf',el).onclick=load;load();
};
V.logs=async el=>{
  el.innerHTML=head('Event log')+`<div class="card"><div class="row"><div><label>Type</label><select id="ty"><option value="">All events</option>${['sess_create','sess_arrive','step_view','step_advance','step_early','finish_early','finish_captcha_fail','sess_complete','sess_expire','redeem_direct','redeem_api','verify_fail','api_auth_fail','gate_ip_mismatch','link_create','link_update','settings_update','apikey_create','admin_login_ok','admin_login_fail','block_add'].map(x=>`<option>${x}</option>`).join('')}</select></div><div style="flex:none;align-self:end"><button class="btn" id="ap">Apply</button></div></div></div><div class="card" id="tb"></div>`;
  const run=()=>paged($('#tb',el),c=>api('/events?'+qs({type:$('#ty',el).value,cursor:c,limit:30})),['Time','Event','Session','IP','Fingerprint','Details'],e=>`<tr><td>${dt(e.t)}</td><td><b>${esc(e.ty)}</b></td><td>${e.sid?`<a class="mono" href="#/session/${e.sid}">${e.sid.slice(13,21)}</a>`:''}</td><td class="mono">${esc(e.ip)}</td><td class="mono">${esc((e.fp||'').slice(0,10))}</td><td class="mono muted" style="white-space:normal;max-width:420px">${esc(JSON.stringify(e.d||{}))}</td></tr>`);
  $('#ap',el).onclick=run;run();
};
V.logins=async el=>{
  el.innerHTML=head('Admin login attempts')+'<div class="card" id="tb"></div>';
  paged($('#tb',el),c=>api('/logins?'+qs({cursor:c,limit:30})),['Time','User','Result','Reason','IP','Fingerprint','Browser'],e=>`<tr><td>${dt(e.t)}</td><td>${esc(e.user)}</td><td>${e.ok?'<span class="tag completed">ok</span>':'<span class="tag failed">failed</span>'}</td><td>${esc(e.reason)}</td><td class="mono">${esc(e.ip)}</td><td class="mono">${esc((e.fp||'').slice(0,10))}</td><td class="muted" style="max-width:260px;overflow:hidden;text-overflow:ellipsis">${esc(e.ua)}</td></tr>`);
};
V.security=async el=>{
  el.innerHTML=head('Security — blocked IPs & fingerprints')+`<div class="card"><div class="row"><div style="flex:none;min-width:120px"><label>Type</label><select id="ty"><option value="ip">IP</option><option value="fp">Fingerprint</option></select></div><div style="flex:3"><label>Value</label><input id="v"></div><div style="flex:2"><label>Reason</label><input id="r"></div><div style="flex:none;align-self:end"><button class="btn r" id="ad">Block</button></div></div></div><div class="card" id="tb"></div>`;
  const load=async()=>{const j=await api('/blocks');$('#tb',el).innerHTML=`<div class="tw"><table><thead><tr><th>Type</th><th>Value</th><th>Reason</th><th>Added</th><th>By</th><th></th></tr></thead><tbody>${j.items.map(b=>`<tr><td>${esc(b.type)}</td><td class="mono">${esc(b.value)}</td><td>${esc(b.reason)}</td><td>${dt(b.created)}</td><td>${esc(b.by)}</td><td><button class="btn s ${b.active?'g':'v'}" data-id="${b.id}" data-a="${b.active?0:1}">${b.active?'Unblock':'Re-block'}</button></td></tr>`).join('')||'<tr><td colspan="6" class="muted">Nothing blocked. Records are never deleted — unblock just turns them off.</td></tr>'}</tbody></table></div>`};
  $('#ad',el).onclick=async()=>{try{await api('/blocks',{method:'POST',body:{type:$('#ty',el).value,value:$('#v',el).value,reason:$('#r',el).value}});toast('Blocked');load()}catch(e){toast(e.message)}};
  el.onclick=async e=>{const id=e.target.dataset.id;if(id){await api('/blocks/'+id+'/active',{method:'POST',body:{active:e.target.dataset.a==='1'}});load()}};load();
};
V.settings=async el=>{
  const j=await api('/settings'),s=j.settings;let bots=s.bots||[];
  el.innerHTML=head('Settings')+`<div class="card"><h3 style="margin-top:0">Session & flow</h3><div class="row"><div><label>Session minutes</label><input id="sm" type="number" value="${s.session_min}"></div><div><label>Grace minutes (if user already started)</label><input id="gm" type="number" value="${s.grace_min}"></div><div><label>Default pages</label><input id="dp" type="number" value="${s.def_pages}"></div><div><label>Default min seconds</label><input id="ds" type="number" value="${s.def_min_sec}"></div><div><label>Max open sessions per IP</label><input id="mo" type="number" value="${s.max_open_per_ip}"></div></div>
  <div class="row"><div><label>Search phrase (opened in new tab)</label><input id="sq" value="${esc(s.search_query)}"></div><div><label>Search engine</label><select id="se">${['google','bing','duckduckgo'].map(x=>`<option ${s.search_engine===x?'selected':''}>${x}</option>`).join('')}</select></div><div><label>Website URL</label><input id="su" value="${esc(s.site_url)}"></div></div>
  <label style="display:flex;gap:8px;align-items:center"><input type="checkbox" id="si" style="width:auto" ${s.strict_ip?'checked':''}>Strict IP match (reject if the IP on your website differs from the IP at session creation — can break mobile users)</label>
  <label>Step pages (one path per line — random ones are assigned to each session)</label><textarea id="sp" rows="7">${esc((s.step_pages||[]).join('\n'))}</textarea></div>
  <div class="card"><h3 style="margin-top:0">Cloudflare Turnstile ${j.turnstile_env?'<span class="muted">(env keys present)</span>':''}</h3><div class="row"><div><label>Site key</label><input id="ts" value="${esc(s.turnstile_site)}"></div><div><label>Secret key</label><input id="tk" value="${esc(s.turnstile_secret)}"></div></div><p class="muted">Without a secret key the last check is skipped and sessions are flagged “no Turnstile”.</p></div>
  <div class="card"><h3 style="margin-top:0">Telegram notifications</h3><div id="bl"></div><button class="btn g" id="ab">+ Add bot</button></div>
  <button class="btn" id="save">Save settings</button><div id="ex"></div>`;
  const drawBots=()=>{$('#bl',el).innerHTML=bots.map((b,i)=>`<div class="card" style="background:var(--p2)"><div class="row"><div><label>Name</label><input data-i="${i}" data-f="name" value="${esc(b.name)}"></div><div><label>Bot token</label><input data-i="${i}" data-f="token" value="${esc(b.token)}"></div></div>
    <label>Admin chat IDs (comma separated — add several)</label><input data-i="${i}" data-f="chat_ids" value="${esc((b.chat_ids||[]).join(', '))}">
    <label>Notify on</label><div class="chips">${[['start','Session started'],['arrive','User arrived'],['complete','Completed'],['fail','Failed']].map(([k,l])=>`<label style="margin:0;display:flex;gap:5px"><input type="checkbox" style="width:auto" data-i="${i}" data-ev="${k}" ${(b.events||[]).includes(k)?'checked':''}>${l}</label>`).join('')}</div>
    <div class="row" style="margin-top:10px;justify-content:space-between"><label style="display:flex;gap:6px;align-items:center;margin:0"><input type="checkbox" style="width:auto" data-i="${i}" data-f="active" ${b.active?'checked':''}>Active</label><span style="flex:none"><button class="btn g s" data-t="${i}">Test</button> <button class="btn r s" data-x="${i}">Remove</button></span></div></div>`).join('')||'<p class="muted">No bots yet.</p>'};
  drawBots();
  el.oninput=e=>{const d=e.target.dataset;if(d.i==null)return;const b=bots[+d.i];if(d.f==='chat_ids')b.chat_ids=e.target.value.split(',').map(x=>x.trim()).filter(Boolean);else if(d.f==='active')b.active=e.target.checked;else if(d.f)b[d.f]=e.target.value;else if(d.ev){b.events=(b.events||[]).filter(x=>x!==d.ev);if(e.target.checked)b.events.push(d.ev)}};
  el.onclick=async e=>{const d=e.target.dataset;if(d.x!=null){bots.splice(+d.x,1);drawBots()}if(d.t!=null){try{const b=bots[+d.t];const r=await api('/telegram/test',{method:'POST',body:b.id?{bot_id:b.id}:{token:b.token,chat_id:(b.chat_ids||[])[0]}});toast(r.results.join(' | '))}catch(x){toast(x.message)}}};
  $('#ab',el).onclick=()=>{bots.push({id:'',name:'Bot '+(bots.length+1),token:'',chat_ids:[],events:['start','complete'],active:true});drawBots()};
  $('#save',el).onclick=async()=>{const body={session_min:+$('#sm',el).value,grace_min:+$('#gm',el).value,def_pages:+$('#dp',el).value,def_min_sec:+$('#ds',el).value,max_open_per_ip:+$('#mo',el).value,search_query:$('#sq',el).value,search_engine:$('#se',el).value,site_url:$('#su',el).value,strict_ip:$('#si',el).checked,step_pages:$('#sp',el).value.split('\n'),turnstile_site:$('#ts',el).value,turnstile_secret:$('#tk',el).value,bots};
    try{await api('/settings',{method:'PUT',body});toast('Saved');V.settings(el)}catch(e){toast(e.message)}};
  // api keys + admins
  const ex=$('#ex',el);ex.innerHTML=`<div class="card" style="margin-top:14px"><h3 style="margin-top:0">Partner API keys</h3><div class="row"><input id="kn" placeholder="Key name e.g. my-download-site" style="flex:3"><button class="btn v" id="kc" style="flex:none">Create key</button></div><div id="kl"></div></div>
  <div class="card"><h3 style="margin-top:0">Admin users</h3><div class="row"><input id="au" placeholder="username"><input id="ap" type="password" placeholder="password (10+ chars)"><button class="btn v" id="ac" style="flex:none">Add admin</button></div><div id="al"></div></div>`;
  const loadK=async()=>{const k=await api('/apikeys');$('#kl',el).innerHTML=`<div class="tw"><table><thead><tr><th>Name</th><th>Prefix</th><th>Created</th><th>Last used</th><th></th></tr></thead><tbody>${k.items.map(x=>`<tr><td>${esc(x.name)}</td><td class="mono">${esc(x.prefix)}…</td><td>${dt(x.created)}</td><td>${dt(x.last_used)}</td><td><button class="btn s ${x.active?'g':'v'}" data-k="${x.id}" data-a="${x.active?0:1}">${x.active?'Revoke':'Enable'}</button></td></tr>`).join('')}</tbody></table></div>`};
  const loadA=async()=>{const a=await api('/admins');$('#al',el).innerHTML=`<div class="tw"><table><thead><tr><th>User</th><th>Last login</th><th>Last IP</th><th></th></tr></thead><tbody>${a.items.map(x=>`<tr><td>${esc(x.username)}${x.disabled?' <span class="tag failed">disabled</span>':''}</td><td>${dt(x.last_login)}</td><td class="mono">${esc(x.last_ip)}</td><td><button class="btn g s" data-pw="${esc(x.username)}">Set password</button> <button class="btn s ${x.disabled?'v':'r'}" data-dis="${esc(x.username)}" data-d="${x.disabled?0:1}">${x.disabled?'Enable':'Disable'}</button></td></tr>`).join('')}</tbody></table></div>`};
  loadK();loadA();
  $('#kc',el).onclick=async()=>{try{const r=await api('/apikeys',{method:'POST',body:{name:$('#kn',el).value}});prompt('Copy this API key now — it will not be shown again:',r.key);$('#kn',el).value='';loadK()}catch(e){toast(e.message)}};
  $('#ac',el).onclick=async()=>{try{await api('/admins',{method:'POST',body:{username:$('#au',el).value,password:$('#ap',el).value}});toast('Admin added');$('#ap',el).value='';loadA()}catch(e){toast(e.message)}};
  ex.onclick=async e=>{const d=e.target.dataset;try{if(d.k){await api('/apikeys/'+d.k+'/active',{method:'POST',body:{active:d.a==='1'}});loadK()}
    if(d.pw){const p=prompt('New password for '+d.pw+' (10+ chars)');if(p){await api('/admins/'+d.pw+'/password',{method:'POST',body:{password:p}});toast('Password changed')}}
    if(d.dis){await api('/admins/'+d.dis+'/disabled',{method:'POST',body:{disabled:d.d==='1'}});loadA()}}catch(x){toast(x.message)}};
};

// ---------- shell / router ----------
const NAV=[['dashboard','📊 Dashboard'],['links','🔗 Links'],['sessions','🧾 Sessions'],['live','🟢 Live'],['traffic','🌐 Traffic'],['logs','📜 Event log'],['logins','🔐 Login log'],['security','🛡 Security'],['settings','⚙ Settings']];
function shell(){
  app.innerHTML=`<div class="shell"><aside class="side"><h1>Dekho Hatke · Shortener</h1>${NAV.map(([k,l])=>`<a href="#/${k}" data-k="${k}">${l}</a>`).join('')}<a href="#" id="lo" style="margin-top:14px">⎋ Logout (${esc(ME)})</a></aside><main class="main" id="mn"></main></div>`;
  $('#lo').onclick=async e=>{e.preventDefault();await api('/logout',{method:'POST',body:{}});showLogin()};
}
let timer=null;
async function route(){
  const h=(location.hash||'#/dashboard').slice(2).split('/'),name=h[0]||'dashboard',el=$('#mn');if(!el)return;
  document.querySelectorAll('.side a[data-k]').forEach(a=>a.classList.toggle('on',a.dataset.k===name||(name==='link'&&a.dataset.k==='links')||(name==='session'&&a.dataset.k==='sessions')));
  clearInterval(timer);
  try{await (V[name]||V.dashboard)(el,h[1]);if(name==='live')timer=setInterval(()=>$('#rf')&&$('#rf').click(),8000)}catch(e){if(e.message!=='login')el.innerHTML='<div class="card" style="color:#fca5a5">'+esc(e.message)+'</div>'}
}
async function boot(){try{const m=await api('/me');TZ=m.tz||TZ;ME=m.user;shell();route()}catch(e){showLogin()}}
window.addEventListener('hashchange',route);boot();
})();
