/*! Dekho Hatke shortener - partner website client (browser).
 *  Usage:
 *    <script src="dh-client.js"></script>
 *    <button id="gen">Generate Link</button>
 *    <script>
 *      document.getElementById('gen').onclick = () => DekhoShortener.start({
 *        code: 'xyznd',                 // short code created in the admin panel
 *        startUrl: '/dh/start',         // YOUR server endpoints (see server examples)
 *        statusUrl: '/dh/status',
 *        verifyUrl: '/dh/verify',
 *        onStatus: s => console.log(s), // optional progress callback
 *        onSuccess: r => location.href = r.destination   // grant access / redirect
 *      });
 *    </script>
 *  The fingerprint code below MUST stay identical to the one used on dekhohatke.com, do not edit it.
 */
(function(){
'use strict';
/* ---------- browser fingerprint (no UA; stable across tabs/sites of the same browser) ---------- */
async function sha256(s){try{const b=await crypto.subtle.digest('SHA-256',new TextEncoder().encode(s));return[...new Uint8Array(b)].map(x=>x.toString(16).padStart(2,'0')).join('')}catch(e){let h=2166136261,o='';for(let k=0;k<8;k++){for(let i=0;i<s.length;i++){h^=s.charCodeAt(i)+k;h=Math.imul(h,16777619)>>>0}o+=h.toString(16).padStart(8,'0')}return o}}
function canvasSig(){try{const c=document.createElement('canvas');c.width=220;c.height=40;const x=c.getContext('2d');x.textBaseline='top';x.font='14px Arial';x.fillStyle='#f60';x.fillRect(10,5,80,20);x.fillStyle='#069';x.fillText('DekhoHatke \u00e9\u00f1 1.0',4,12);x.strokeStyle='rgba(102,204,0,.6)';x.arc(150,20,12,0,6.3);x.stroke();return c.toDataURL()}catch(e){return'nc'}}
function glSig(){try{const c=document.createElement('canvas'),g=c.getContext('webgl')||c.getContext('experimental-webgl');if(!g)return'nw';const e=g.getExtension('WEBGL_debug_renderer_info');return e?g.getParameter(e.UNMASKED_VENDOR_WEBGL)+'~'+g.getParameter(e.UNMASKED_RENDERER_WEBGL):String(g.getParameter(g.VENDOR))}catch(e){return'nw'}}
let FP=null;
async function fingerprint(){if(FP)return FP;const s=screen,n=navigator;
  const comp=[n.platform,Math.min(s.width,s.height)+'x'+Math.max(s.width,s.height),s.colorDepth,Math.round((window.devicePixelRatio||1)*100),(Intl.DateTimeFormat().resolvedOptions().timeZone||''),(n.languages&&n.languages[0])||n.language,n.hardwareConcurrency||0,n.deviceMemory||0,n.maxTouchPoints>0?1:0,canvasSig(),glSig()];
  FP={h:await sha256(comp.join('||')),x:[comp[0],comp[1],comp[4],comp[5],comp[6]].join('|').slice(0,200)};window.DHFP=FP;return FP}
window.DHFingerprint=fingerprint;

async function jpost(url,body){const r=await fetch(url,{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(body),credentials:'same-origin'});let j={};try{j=await r.json()}catch(e){}j._s=r.status;return j}

window.DekhoShortener={
  async start(o){
    const w=window.open('about:blank','_blank');            // must be opened inside the click handler
    const fp=await fingerprint();
    const r=await jpost(o.startUrl,{code:o.code,fingerprint:fp.h,fpx:fp.x});
    if(!r.ok){if(w)w.close();if(o.onError)o.onError(r.error||'Could not start');return}
    if(w)w.location.href=r.search_url;else if(o.onPopupBlocked)o.onPopupBlocked(r.search_url);
    if(o.onStarted)o.onStarted(r);
    const sid=r.session_id,end=Date.now()+(r.expires_in_ms||1200000)+(r.grace_ms||0);
    const tick=async()=>{
      if(Date.now()>end){if(o.onExpired)o.onExpired();return}
      const s=await jpost(o.statusUrl,{session_id:sid});
      if(o.onStatus)o.onStatus(s);
      if(s.completed){const v=await jpost(o.verifyUrl,{session_id:sid,fingerprint:fp.h});
        if(v.valid){if(o.onSuccess)o.onSuccess(v);return}
        if(o.onError)o.onError(v.reason||v.error||'Verification failed');return}
      if(s.status==='failed'){if(o.onExpired)o.onExpired();return}
      setTimeout(tick,3000)};
    setTimeout(tick,3000);
  }
};
})();
