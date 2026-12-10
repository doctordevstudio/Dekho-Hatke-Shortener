<?php
// Single-file PHP example. Route /dh/start, /dh/status, /dh/verify to this file (e.g. ?a=start).
$API = getenv('DH_API') ?: 'https://dekhohatke.com/api/v1';
$KEY = getenv('DH_KEY');
function dh($path, $method = 'GET', $body = null) {
  global $API, $KEY;
  $ch = curl_init($API . $path);
  curl_setopt_array($ch, [CURLOPT_RETURNTRANSFER => true, CURLOPT_CUSTOMREQUEST => $method, CURLOPT_TIMEOUT => 30,
    CURLOPT_HTTPHEADER => ['Content-Type: application/json', 'X-API-Key: ' . $KEY],
    CURLOPT_POSTFIELDS => $body ? json_encode($body) : null]);
  $out = curl_exec($ch); curl_close($ch);
  return json_decode($out, true) ?: ['ok' => false, 'error' => 'upstream'];
}
$in = json_decode(file_get_contents('php://input'), true) ?: [];
$ip = $_SERVER['HTTP_CF_CONNECTING_IP'] ?? explode(',', $_SERVER['HTTP_X_FORWARDED_FOR'] ?? $_SERVER['REMOTE_ADDR'])[0];
header('Content-Type: application/json');
switch ($_GET['a'] ?? '') {
  case 'start':
    echo json_encode(dh('/sessions', 'POST', ['code' => $in['code'], 'fingerprint' => $in['fingerprint'], 'fpx' => $in['fpx'] ?? '',
      'ip' => trim($ip), 'user_agent' => $_SERVER['HTTP_USER_AGENT'] ?? '', 'country' => $_SERVER['HTTP_CF_IPCOUNTRY'] ?? ''])); break;
  case 'status':
    echo json_encode(dh('/sessions/' . rawurlencode($in['session_id']))); break;
  case 'verify':
    $r = dh('/sessions/' . rawurlencode($in['session_id']) . '/verify', 'POST', ['fingerprint' => $in['fingerprint']]);
    echo json_encode($r); break; // $r['valid'] === true => grant access / redirect to $r['destination']
  default: http_response_code(404); echo '{}';
}
