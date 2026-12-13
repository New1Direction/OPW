"""Test an encrypted public round trip to one disposable simulation provider."""
from pathlib import Path
import os
import re
import subprocess as sp
import sys
import time

exe = str(Path(__file__).resolve().parent.parent / 'bin' / ('weightlink-v2-linux-amd64' if sys.platform.startswith('linux') else 'weightlink-v2'))
origins = sys.argv[1:]
if not 1 <= len(origins) <= 8 or any(not re.fullmatch(r'wss://[a-z0-9.-]+', u) for u in origins):
    sys.exit('Supply one to eight wss://domain origins.')
args = [field for origin in origins for field in ('--relay',origin)]
p = sp.Popen([exe, 'provide','--sim','--name','Weightlink synthetic probe',*args],
             stdout=sp.PIPE, text=True, stdin=sp.DEVNULL)
try:
    line = p.stdout.readline().split()
    if len(line) != 2 or line[0] != 'Provider':
        sys.exit('Failed to start simulator.')
    pin = line[1]
    for origin in origins:
        for _ in range(12):
            ls = sp.run([exe, 'list','--relay',origin,'--include-sim','--provider',pin],
                        timeout=12, stdout=sp.PIPE, text=True)
            if ls.returncode == 0 and pin in ls.stdout:
                break
            time.sleep(1)
        else:
            sys.exit('Could not confirm registration at ' + origin)
        msg = 'Public simulation probe '+os.urandom(5).hex()
        reply = sp.run([exe,'ask','--relay',origin,'--include-sim','--model','sim/echo-v2',
                        '--provider',pin],input=msg,timeout=30,capture_output=True,text=True)
        if reply.returncode or reply.stdout.strip() != 'Simulated response. No model was run.' or 'simulation true' not in reply.stderr:
            sys.exit('Failed to verify simulation at '+origin+' '+reply.stderr[:160])
        print(origin, reply.stderr.strip(),flush=True)
finally:
    p.terminate()
    try:
        p.wait(timeout=8)
    except sp.TimeoutExpired:
        p.kill()
        p.wait()
