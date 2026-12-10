# Flask example.  pip install flask requests
import os, requests
from flask import Flask, request, jsonify
app = Flask(__name__)
API = os.environ.get("DH_API", "https://dekhohatke.com/api/v1")
H = {"X-API-Key": os.environ["DH_KEY"], "Content-Type": "application/json"}

def client_ip():
    return (request.headers.get("CF-Connecting-IP") or request.headers.get("X-Forwarded-For", request.remote_addr)).split(",")[0].strip()

@app.post("/dh/start")
def start():
    d = request.get_json(force=True)
    r = requests.post(f"{API}/sessions", headers=H, timeout=30, json={
        "code": d["code"], "fingerprint": d["fingerprint"], "fpx": d.get("fpx", ""),
        "ip": client_ip(), "user_agent": request.headers.get("User-Agent", ""), "country": request.headers.get("CF-IPCountry", "")})
    return jsonify(r.json())

@app.post("/dh/status")
def status():
    sid = request.get_json(force=True)["session_id"]
    return jsonify(requests.get(f"{API}/sessions/{sid}", headers=H, timeout=30).json())

@app.post("/dh/verify")
def verify():
    d = request.get_json(force=True)
    r = requests.post(f"{API}/sessions/{d['session_id']}/verify", headers=H, timeout=30, json={"fingerprint": d["fingerprint"]}).json()
    # r["valid"] is True -> grant access; r["destination"] is the redirect link
    return jsonify(r)
