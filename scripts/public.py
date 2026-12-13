"""Short public relay pilot. No engine, payment connector or admin port."""
import argparse
import os
import json
import fcntl
from pathlib import Path
import re
import signal
import subprocess as sp
import queue
import sys
import threading
import time

base = Path(__file__).resolve().parent
binary = str(base.parent / 'bin' / 'weightlink-v2')
status = base.parent / 'Relay Status.html'
marker = base.parent / '.stop-relays'
lock = base.parent / '.public-relay.lock'
children = []
session = None
def update(origins=None, deadline=0):
    template = (base/'relay_status.html').read_text(encoding='utf-8')
    payload = None if origins is None else dict(origins=origins,seen=time.time(),end=deadline)
    tmp = status.with_suffix('.tmp')
    tmp.write_text(template.replace('/*STATUS*/null',json.dumps(payload)),encoding='utf-8')
    os.replace(tmp,status)

events = queue.Queue()

def spawn(*args):
    p = sp.Popen(args, stdin=sp.DEVNULL, stdout=sp.PIPE, stderr=sp.STDOUT,
                 text=True, errors='replace', start_new_session=True)
    children.append(p)
    return p

def watch(tunnel, idx):
    for line in tunnel.stdout:
        match = re.search(r'tunneled with tls termination, https://([a-z0-9.-]+\.lhr\.life)\b', line)
        if match:
            events.put((idx, 'wss://' + match[1]))
    events.put((idx, None))

def start(idx, minutes):
    relay = spawn(binary, 'public-relay', '--listen', '127.0.0.1:0', '--lifetime', str(minutes)+'m')
    first = relay.stdout.readline().strip()
    m = re.fullmatch(r'Weightlink public relay 127\.0\.0\.1:(\d+)', first)
    if not m:
        raise RuntimeError('Could not start isolated relay.')
    tunnel = spawn('ssh', '-F', '/dev/null', '-T', '-o', 'IdentityAgent=none', '-o', 'IdentityFile=none',
                   '-o', 'BatchMode=yes', '-o', 'UserKnownHostsFile=' + '"' + str(base / 'public-hosts') + '"',
                   '-o', 'GlobalKnownHostsFile=/dev/null', '-o', 'HostKeyAlgorithms=ssh-ed25519',
                   '-o', 'StrictHostKeyChecking=yes', '-o', 'ConnectTimeout=8', '-o', 'ExitOnForwardFailure=yes',
                   '-o', 'ServerAliveInterval=30', '-o', 'ServerAliveCountMax=3',
                   '-R', '80:127.0.0.1:' + m[1], 'nokey@localhost.run')
    threading.Thread(target=watch, args=(tunnel,idx), daemon=True).start()
    return relay, tunnel

def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--minutes', type=int, default=120)
    parser.add_argument('--count', type=int, choices=(1,2), default=2)
    parser.add_argument('--stop', action='store_true')
    args = parser.parse_args()
    global session
    handle = open(lock,'a')
    try:
        fcntl.flock(handle, fcntl.LOCK_EX|fcntl.LOCK_NB)
    except BlockingIOError:
        if args.stop:
            marker.touch()
            print('Stop requested.')
            return
        raise RuntimeError('Relays already running. Open Relay Status.html for current addresses.')
    if args.stop:
        print('No active relay launcher in this folder.')
        return
    session = handle
    if marker.exists():
        marker.unlink()
    if not 1 <= args.minutes <= 360:
        parser.error('Select 1 to 360 minutes.')
    print('Public test relays via localhost.run. No verifier gate. Ctrl-C closes all tunnels.')
    print('Addresses may rotate or expire early. Time limit:', args.minutes, 'minutes.', flush=True)
    end = time.monotonic() + args.minutes*60
    awaiting = time.monotonic() + 65
    deadline = time.time()+args.minutes*60
    update({},deadline)
    last_update = time.monotonic()
    pairs = [start(i,args.minutes) for i in range(args.count)]
    origins = {}
    while time.monotonic() < end:
        if marker.exists():
            marker.unlink()
            return
        if time.monotonic()-last_update>10:
            update(origins,deadline)
            last_update=time.monotonic()
        if any(p.poll() is not None for pair in pairs for p in pair):
            raise RuntimeError('Relay or tunnel disconnected. Restart for fresh addresses.')
        if len(origins) != len(pairs) and time.monotonic() > awaiting:
            raise RuntimeError('Could not establish public origins. Check network and SSH host pin.')
        try:
            idx, origin = events.get(timeout=0.75)
        except queue.Empty:
            continue
        if not origin:
            raise RuntimeError('The free tunnel service disconnected.')
        if origins.get(idx) == origin:
            continue
        origins.pop(idx,None)
        update(origins,deadline)
        for attempt in range(5):
            if marker.exists():
                return
            try:
                if sp.run([binary,'list','--relay',origin], timeout=10, stdout=sp.DEVNULL,
                          stderr=sp.DEVNULL).returncode == 0:
                    break
            except sp.TimeoutExpired:
                pass
            time.sleep(1.5)
        else:
            raise RuntimeError('Public directory check failed. Try again later.')
        origins[idx] = origin
        update(origins,deadline)
        print('Relay', idx+1, origin, flush=True)
        print('Health', origin.replace('wss:', 'https:')+'/healthz', flush=True)
    print('Time limit reached.')

def stop(*_):
    raise KeyboardInterrupt

if __name__ == '__main__':
    signal.signal(signal.SIGTERM, stop)
    signal.signal(signal.SIGHUP, stop)
    try:
        main()
    except (RuntimeError, OSError) as error:
        print(str(error), file=sys.stderr)
        sys.exit(1)
    except KeyboardInterrupt:
        pass
    finally:
        for p in reversed(children):
            if p.poll() is None:
                p.terminate()
        for p in children:
            try:
                p.wait(timeout=3)
            except sp.TimeoutExpired:
                p.kill()
                p.wait()
        if session is not None:
            update()
            session.close()
            print('Public relays closed.', flush=True)
