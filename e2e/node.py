"""Installed binary smoke test. Local synthetic mode only, no detection or models."""
import json
from pathlib import Path
import subprocess as sp
import time
import urllib.error
import urllib.request
import re

binary = str(Path(__file__).resolve().parents[1]/'bin'/'weightlink-v2')
p = sp.Popen([binary,'node'],stdout=sp.PIPE,stdin=sp.DEVNULL,text=True)
try:
    p.stdout.readline()
    link = p.stdout.readline().strip()
    match = re.fullmatch(r'(http://127\.0\.0\.1:\d+)/#([A-Za-z0-9_-]{43})',link)
    if not match:
        raise RuntimeError('No local console URL.')
    origin, secret = match.groups()
    local = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    def request(path,body=None,token=secret):
        headers={'X-Weightlink-Node':token,'Origin':origin,'Content-Type':'application/json'}
        req=urllib.request.Request(origin+'/'+path,headers=headers,
                                   data=json.dumps(body).encode() if body is not None else None)
        with local.open(req,timeout=3) as response:
            return json.load(response)
    try:
        request('state',token="wrong")
        raise RuntimeError('Unauthenticated controls.')
    except urllib.error.HTTPError as e:
        assert e.code==403
    assert request('state')['Running'] is False
    assert request('start',{'mode':'simulation'})
    for _ in range(100):
        v=request('state')
        if v['Status']=='Online' and v['Served']==1:
            break
        time.sleep(.1)
    else:
        raise RuntimeError('Missing verified simulation')
    assert v['Mode']=='simulation' and v['Errors']==0 and v['Earned']==0
    assert request('stop',{})
    for _ in range(50):
        if not request('state')['Running']:
            break
        time.sleep(.1)
    else:
        raise RuntimeError('Session did not stop.')
    print('PASS · private controls, simulation, verified reply, zero credit, shutdown.')
finally:
    p.terminate()
    try:
        p.wait(timeout=6)
    except sp.TimeoutExpired:
        p.kill()
        p.wait()
