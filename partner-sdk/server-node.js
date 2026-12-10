// Express example for your partner website. npm i express
// Env: DH_API=https://dekhohatke.com/api/v1   DH_KEY=dhk_xxx (created in admin panel -> Settings -> Partner API keys)
const express = require('express');
const app = express();
app.use(express.json());
const API = process.env.DH_API, KEY = process.env.DH_KEY;
const dh = (path, method, body) => fetch(API + path, { method, headers: { 'Content-Type': 'application/json', 'X-API-Key': KEY }, body: body ? JSON.stringify(body) : undefined }).then(r => r.json());
const ip = (req) => (req.headers['cf-connecting-ip'] || req.headers['x-forwarded-for'] || req.socket.remoteAddress || '').split(',')[0].trim();

app.post('/dh/start', async (req, res) => {
  const { code, fingerprint, fpx } = req.body;
  const r = await dh('/sessions', 'POST', { code, fingerprint, fpx, ip: ip(req), user_agent: req.headers['user-agent'], country: req.headers['cf-ipcountry'] || '' });
  res.json(r); // contains session_id, search_url, search_query, expires_in_ms
});
app.post('/dh/status', async (req, res) => res.json(await dh('/sessions/' + encodeURIComponent(req.body.session_id), 'GET')));
app.post('/dh/verify', async (req, res) => {
  const r = await dh('/sessions/' + encodeURIComponent(req.body.session_id) + '/verify', 'POST', { fingerprint: req.body.fingerprint });
  // r.valid === true  -> give the user access. r.destination is the redirect link you set in the admin panel.
  res.json(r);
});
app.listen(3000);
