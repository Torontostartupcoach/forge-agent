#!/usr/bin/env python3
"""Unattended sustained or accelerated Forge Compose queue verification."""
import argparse
import datetime as dt
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import time

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument('--project', required=True)
parser.add_argument('--port', type=int, default=18880)
parser.add_argument('--duration-seconds', type=int, default=86400)
parser.add_argument('--interval-seconds', type=int, default=300)
parser.add_argument('--min-cycles', type=int, default=6)
parser.add_argument('--output', type=Path, required=True)
parser.add_argument('--cleanup', action='store_true', help="Remove only this dedicated synthetic project's resources on success")
parser.add_argument('--min-free-mib', type=int, default=512)
args = parser.parse_args()
if not re.fullmatch(r'forge-soak-[a-z0-9-]+', args.project):
    parser.error('use a unique project name starting forge-soak-')
if args.duration_seconds < 1 or args.interval_seconds < 1 or args.min_cycles < 6:
    parser.error('positive duration and interval; at least six fault-coverage cycles')
root = Path(__file__).resolve().parent.parent
out = args.output.resolve()
out.mkdir(parents=True, exist_ok=True)
if (out / 'status.json').exists():
    parser.error('output already contains a soak; choose a new directory')
configuration = dict(os.environ, FORGE_LANE_1_MODEL='', FORGE_LANE_2_MODEL='', FORGE_PORT=str(args.port))
compose = ['docker', 'compose', '-p', args.project, '-f', str(root / 'compose.yaml')]
controller_image = configuration.get('FORGE_CONTROLLER_IMAGE', 'forge-controller:local')
worker_image = configuration.get('FORGE_WORKER_IMAGE', 'forge-worker:local')


def utc():
    return dt.datetime.now(dt.timezone.utc).isoformat(timespec='seconds')


def atomic_json(path, obj):
    temporary = path.with_suffix('.tmp')
    temporary.write_text(json.dumps(obj, indent=2) + '\n')
    os.replace(temporary, path)


def append_json(path, obj):
    with path.open('a') as file:
        file.write(json.dumps(obj, separators=(',', ':')) + '\n')
        file.flush()
        os.fsync(file.fileno())


def run(*command, data=None, timeout=120, show=False):
    result = subprocess.run(command, input=data, stdout=None if show else subprocess.PIPE, stderr=None if show else subprocess.PIPE,
                            cwd=root, env=configuration, timeout=timeout, check=False)
    if result.returncode:
        raise RuntimeError(f'{command[0]} command exited {result.returncode}: ' + (result.stderr or b'').decode(errors='replace')[-1000:])
    return result.stdout or b''


def dc(*command, **kwargs):
    return run(*compose, *command, **kwargs)


def inside(service, *command, **kwargs):
    return dc('exec', '-T', service, *command, **kwargs)


def forge(*command):
    return json.loads(inside('controller', 'forge', *command))


def json_input(command, obj):
    return json.loads(inside('controller', 'sh', '-ec', 'f=$(mktemp); trap \'rm -f "$f"\' EXIT; cat > "$f"; forge "$@" "$f"', 'sh', *command, data=json.dumps(obj).encode()))


def healthy():
    dc('up', '-d', '--no-build', '--wait', '--wait-timeout', '120', timeout=150, show=True)


class Soak:
    def __init__(self):
        self.cycles = 0
        self.jobs = {}
        self.counts = {'completed': 0, 'blocked': 0, 'cancelled': 0}
        self.faults = {name: 0 for name in ['rate_limit', 'check_failure', 'idle_timeout', 'cancel', 'graceful_restart', 'abrupt_recovery']}
        self.attempts = 0
        self.verified_proofs = 0
        self.max_data_kib = 0
        self.max_workspace_kib = 0
        self.max_gap = 0.0
        self.minimum_host_free_mib = float('inf')
        self.started = None
        self.started_wall = None
        self.last_sample = time.monotonic()
        self.last_wall = time.time()
        self.images = []
        self.commit = run('git', 'rev-parse', 'HEAD').decode().strip()

    def snapshot(self, state='running', error=None):
        elapsed = round(time.monotonic() - self.started, 2) if self.started is not None else 0
        payload = {'state': state, 'project': args.project, 'source_commit': self.commit, 'image_ids': self.images,
                   'started_utc': self.started_wall, 'updated_utc': utc(), 'target_seconds': args.duration_seconds,
                   'elapsed_seconds': elapsed, 'cycles_finished': self.cycles, 'jobs_accounted': len(self.jobs), 'outcomes': self.counts,
                   'faults': self.faults, 'attempts': self.attempts, 'verified_proofs': self.verified_proofs, 'model_calls': 0,
                   'max_controller_data_kib': self.max_data_kib, 'max_worker_workspace_kib': self.max_workspace_kib,
                   'max_observation_gap_seconds': round(self.max_gap, 2), 'minimum_host_free_mib': self.minimum_host_free_mib if self.minimum_host_free_mib != float('inf') else None,
                   'error': error}
        atomic_json(out / 'status.json', payload)
        if state in ('passed', 'failed'):
            atomic_json(out / 'summary.json', payload)
        return payload

    def heartbeat(self, force=False):
        now, wall = time.monotonic(), time.time()
        if not force and now - self.last_sample < 10:
            return
        gap = max(now - self.last_sample, wall - self.last_wall)
        self.max_gap = max(self.max_gap, gap)
        # A long host suspend or unobserved processing interval must not be silently counted as a successful sustained run.
        if self.started is not None and gap > 180:
            raise RuntimeError(f'observation gap of {gap:.1f}s exceeded 180s')
        self.last_sample, self.last_wall = now, wall
        free = shutil.disk_usage(out).free // (1024 * 1024)
        self.minimum_host_free_mib = min(self.minimum_host_free_mib, free)
        if free < args.min_free_mib:
            raise RuntimeError(f'host free space {free} MiB below configured minimum {args.min_free_mib} MiB')
        self.snapshot()

    def wait_jobs(self, ids, predicate, timeout=120):
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline:
            observed = [forge('status', job_id) for job_id in ids]
            self.heartbeat()
            if all(predicate(j) for j in observed):
                return observed
            time.sleep(.3)
        raise RuntimeError('unexpected job states: ' + str([(j['id'], j['state'], j['current_task'], j['reason']) for j in observed]))

    def fixture(self, name):
        path = '/sources/' + name
        sha = inside('controller', 'sh', '-ec', 'mkdir "$1"; cd "$1"; git init -q -b main; printf "synthetic source\\n" > README.md; git add README.md; git -c user.name=Forge -c user.email=forge@example.invalid commit -qm fixture; git rev-parse HEAD', 'sh', path).decode().strip()
        repo = json_input(['repo', 'add'], {'source': path, 'ref': 'refs/heads/main', 'models': ['fixture/model']})
        return repo['id'], sha, path

    def task(self, task_id, delay=300, outcome='', wrong=False):
        check = 'test -f ' + task_id + '.txt; printf "token=fixture-sensitive-value\\n"'
        if wrong:
            check = 'exit 1'
        return {'id': task_id, 'instructions': 'Write a deterministic synthetic fixture', 'fake_delay_ms': delay, 'fake_outcome': outcome,
                'fake_write': {'path': task_id + '.txt', 'content': task_id + '\n'}, 'verify': [['sh', '-ec', check]]}

    def submit(self, repo, kind, tasks, expected='completed', max_attempts=4):
        repo_id, sha, _ = repo
        key = f'soak-{self.cycles:04d}-{kind}'
        request = {'idempotency_key': key, 'priority': 0, 'plan': {'repository_id': repo_id, 'base_sha': sha, 'approved': True,
                   'simulation': True, 'verified_simulation': True, 'model': 'fixture/model',
                   'budget': {'max_attempts': max_attempts, 'max_requests': 16, 'max_tokens': 1000, 'max_spend_micros': 0, 'max_seconds': 240}, 'tasks': tasks}}
        job = json_input(['submit'], request)
        duplicate = json_input(['submit'], request)
        if duplicate['id'] != job['id'] or job['id'] in self.jobs:
            raise RuntimeError('idempotency or duplicate job identity violated')
        self.jobs[job['id']] = {'expected': expected, 'kind': kind, 'task_count': len(tasks), 'proof_hash': None, 'repo': repo_id}
        append_json(out / 'admissions.jsonl', {'time': utc(), 'job_id': job['id'], 'kind': kind, 'expected': expected, 'plan_hash': job['plan_hash']})
        return job['id']

    def complete(self, ids, checkpoint=None):
        observed = self.wait_jobs(ids, lambda j: j['state'] in ('completed', 'blocked', 'failed', 'cancelled'))
        for j in observed:
            job_id = j['id']; registered = self.jobs[job_id]
            if j['state'] != registered['expected'] or registered['proof_hash'] is not None:
                raise RuntimeError(f'unexpected or duplicate terminal outcome {job_id}: {j["state"]}')
            proof = forge('proof', job_id)
            p = proof['proof']; digest = proof.get('artifact_hash', '')
            if not digest or p['state'] != j['state'] or p['complete'] != (j['state'] == 'completed') or p['spend_micros'] != 0:
                raise RuntimeError(f'proof contract mismatch {job_id}')
            if j['state'] == 'completed' and p['completed_tasks'] != registered['task_count']:
                raise RuntimeError('completed task cursor mismatch')
            if checkpoint and job_id in checkpoint and p['evidence'][0]['commit_sha'] != checkpoint[job_id]:
                raise RuntimeError('restart lost verified checkpoint')
            artifact = inside('controller', 'forge', 'artifact', job_id, digest)
            if hashlib.sha256(artifact).hexdigest() != digest:
                raise RuntimeError('proof digest mismatch')
            logs = forge('logs', job_id)
            attempts = [(a['task_id'], a['ordinal']) for a in logs['attempts']]
            if len(attempts) != len(set(attempts)) or len(attempts) != j['attempt_count']:
                raise RuntimeError('attempt ledger mismatch or duplicate attempt')
            if 'fixture-sensitive-value' in json.dumps(logs):
                raise RuntimeError('unredacted fixture credential in logs')
            intervals = [(a['started_at'], a.get('ended_at','')) for a in logs['attempts']]
            if any(not end for _, end in intervals):
                raise RuntimeError('terminal job has an unfinished attempt')
            registered.update(proof_hash=digest, intervals=intervals, attempts=j['attempt_count'])
            self.counts[j['state']] += 1; self.attempts += j['attempt_count']; self.verified_proofs += 1
            append_json(out / 'jobs.jsonl', {'time': utc(), 'job_id': job_id, 'kind': registered['kind'], 'state': j['state'], 'proof_hash': digest,
                        'attempts': j['attempt_count'], 'checkpoint': j['checkpoint'], 'task_count': p['completed_tasks']})
        self.snapshot()
        return observed

    def measure(self):
        # Let the worker return from Finish and clean the generation directory before sampling.
        deadline = time.monotonic() + 8
        while True:
            sizes = [int(inside(lane, 'du', '-sk', '/work').split()[0]) for lane in ('worker-1','worker-2')]
            entries = [inside(lane, 'sh', '-ec', 'if test -d /work/workspaces; then find /work/workspaces -mindepth 1 -print; fi') for lane in ('worker-1','worker-2')]
            if not any(item.strip() for item in entries):
                break
            if time.monotonic() >= deadline:
                raise RuntimeError('completed worker workspace not reclaimed')
            time.sleep(.3)
        data_size = int(inside('controller','du','-sk','/data').split()[0])
        self.max_data_kib = max(self.max_data_kib,data_size); self.max_workspace_kib = max(self.max_workspace_kib,*sizes)
        if data_size > 65536 or max(sizes) > 16384:
            raise RuntimeError('synthetic soak storage growth exceeded 64 MiB controller or 16 MiB idle worker budget')
        container_ids = dc('ps','-q').decode().split()
        stats = run('docker','stats','--no-stream','--format','{{json .}}',*container_ids,timeout=25).decode().splitlines()
        for container_id in container_ids:
            inspect = json.loads(run('docker','inspect',container_id))[0]
            if inspect['State']['Health']['Status'] != 'healthy' or inspect['HostConfig']['LogConfig']['Config'].get('max-size') != '10m' or inspect['HostConfig']['LogConfig']['Config'].get('max-file') != '3':
                raise RuntimeError('container health or rotating log settings mismatch')
        append_json(out/'resources.jsonl',{'time':utc(),'cycle':self.cycles,'controller_data_kib':data_size,'idle_worker_kib':sizes,'docker_stats':[json.loads(s) for s in stats]})
        self.heartbeat(force=True)

    def assert_serial(self, ids):
        first,second = [self.jobs[j] for j in ids]
        if first['repo'] != second['repo']:
            raise RuntimeError('serial fixture configured incorrectly')
        for a_start,a_end in first['intervals']:
            for b_start,b_end in second['intervals']:
                if a_start < b_end and b_start < a_end:
                    raise RuntimeError('same repository jobs executed overlapping attempts')

    def cycle(self, repos):
        fault = self.cycles % 6
        restart = fault == 4
        delay = 12000 if restart else 600
        a = self.submit(repos[0], 'normal-a', [self.task('first', 400), self.task('second', delay)])
        b = self.submit(repos[1], 'normal-b', [self.task('first', 400), self.task('second', delay, outcome='retry_once' if not restart else '')])
        c = self.submit(repos[0], 'competing-a', [self.task('competing', 300)])
        if restart:
            jobs = self.wait_jobs([a,b], lambda j: j['state'] == 'running' and j['current_task'] == 1 and j['attempt_count'] == 2)
            preserved = {j['id']:j['checkpoint'] for j in jobs}
            dc('stop',show=True); healthy(); self.complete([a,b,c],preserved); self.faults['graceful_restart'] += 1
        else:
            self.complete([a,b,c])
        self.assert_serial([a,c])
        if fault in (0,1,2):
            name = ['rate_limit','check_failure','idle_timeout'][fault]
            job = self.submit(repos[2],name,[self.task('fault',100,outcome=name if fault!=1 else '',wrong=fault==1)],'blocked',2)
            result = self.complete([job])[0]
            if result['attempt_count'] != 2:
                raise RuntimeError('fault did not exhaust bounded retry allowance')
            self.faults[name] += 1
        elif fault == 3:
            job = self.submit(repos[2],'cancel',[self.task('cancel',15000)],'cancelled')
            self.wait_jobs([job],lambda j:j['state']=='running' and j['attempt_count']==1)
            forge('jobs','cancel',job); self.complete([job]); self.faults['cancel'] += 1
        elif fault == 5:
            dc('stop','worker-2',show=True)
            job = self.submit(repos[2],'crash',[self.task('crash',10000)])
            self.wait_jobs([job],lambda j:j['state']=='running' and j['attempt_count']==1)
            dc('kill','-s','SIGKILL','worker-1',show=True); dc('stop','worker-1',show=True)
            self.wait_jobs([job],lambda j:j['state']=='blocked' and j['error_class']=='lease_expired',timeout=30)
            # The harness has just stopped the dedicated fixture container; no automatic recovery of an uncertain real worker is attempted.
            forge('jobs','recover',job,'--confirm-stopped'); healthy(); self.complete([job]); self.faults['abrupt_recovery'] += 1
        self.cycles += 1; self.measure(); print(json.dumps(self.snapshot()),flush=True)

    def main(self):
        if dc('ps','-a','-q').strip():
            raise RuntimeError('refusing to use existing Compose project; choose a fresh name')
        for image in (controller_image,worker_image):
            info=json.loads(run('docker','image','inspect',image))[0]
            self.images.append({'name':image,'id':info['Id'],'architecture':info['Architecture'],'revision':(info['Config'].get('Labels') or {}).get('org.opencontainers.image.revision')})
        self.snapshot('starting')
        healthy()
        repos=[self.fixture('soak-'+letter) for letter in 'abc']
        self.started=time.monotonic(); self.started_wall=utc(); self.last_sample=self.started; self.last_wall=time.time()
        self.measure()
        deadline=self.started+args.duration_seconds
        while time.monotonic()<deadline or self.cycles<args.min_cycles:
            cycle_start=time.monotonic(); self.cycle(repos)
            if time.monotonic()>=deadline and self.cycles>=args.min_cycles:
                break
            next_start=min(deadline,cycle_start+args.interval_seconds) if self.cycles>=args.min_cycles else cycle_start+args.interval_seconds
            while time.monotonic()<next_start:
                time.sleep(min(5,next_start-time.monotonic())); self.heartbeat()
        actual=forge('jobs','list')
        if len(actual)!=len(self.jobs) or {j['id'] for j in actual}!=set(self.jobs) or not all(self.faults.values()):
            raise RuntimeError('lost/duplicate jobs or missing fault coverage')
        # Prove controller recreation retains every terminal manifest, not just the latest jobs.
        dc('restart','controller',show=True); healthy()
        for j in actual:
            if forge('proof',j['id'])['artifact_hash'] != self.jobs[j['id']]['proof_hash']:
                raise RuntimeError('final restart proof hash mismatch')
            self.heartbeat()
        for repo in repos:
            if inside('controller','git','-C',repo[2],'status','--porcelain'):
                raise RuntimeError('synthetic source changed')
        self.measure()
        if time.monotonic()-self.started<args.duration_seconds:
            raise RuntimeError('duration gate unmet')
        print(json.dumps(self.snapshot('passed')),flush=True)
        if args.cleanup:
            dc('down','-v',show=True)
        else:
            dc('stop',show=True)


soak=Soak()
try:
    soak.main()
except Exception as exc:
    print(json.dumps(soak.snapshot('failed',str(exc))),flush=True)
    raise
