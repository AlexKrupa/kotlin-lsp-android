"""usage: bench.py <binary> <root> <label> [--start-only] [--edits] [--settle SECONDS] [--timeout SECONDS]

--start-only  Measures only the start, with no requests of an editor.
--edits       Also measures changes of files in <root>. After an error, the files stay changed.
--settle      Waits before the memory measurement.
--timeout     The maximum time of each wait. The default is 900.

Connects as an LSP client, sends the requests of an editor, and appends the times as one JSON line to
results.jsonl in the current folder. Needs KOTLIN_LSP_CACHE, so that it does not use the servers of
the user. A project of scale.py has the opened file.
"""
import argparse
import glob
import hashlib
import json
import os
import queue
import re
import subprocess
import threading
import time

parser = argparse.ArgumentParser()
parser.add_argument('binary')
parser.add_argument('root')
parser.add_argument('label')
parser.add_argument('--edits', action='store_true')
parser.add_argument('--start-only', action='store_true')
parser.add_argument('--settle', type=float, default=0)
parser.add_argument('--timeout', type=float, default=900)
args = parser.parse_args()
cache = os.environ['KOTLIN_LSP_CACHE']
path = f'{args.root}/feature/foryou/impl/src/main/kotlin/com/google/samples/apps/nowinandroid/feature/foryou/impl/ForYouScreen.kt'
text = open(path).read()
document = {'uri': f'file://{path}'}
started = time.time()
result = {'label': args.label, 'root': args.root, 'imports': [], 'gradle_starts': []}
messages = queue.Queue()
write_lock = threading.Lock()
process = subprocess.Popen([args.binary], cwd=args.root, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                           stderr=open(f'stderr-{args.label}.log', 'w'))


def elapsed():
    return round(time.time() - started, 2)


def send(message):
    body = json.dumps({'jsonrpc': '2.0', **message}).encode()
    with write_lock:
        process.stdin.write(b'Content-Length: %d\r\n\r\n' % len(body) + body)
        process.stdin.flush()


def read():
    while True:
        size = 0
        while (line := process.stdout.readline()) != b'\r\n':
            if not line:
                messages.put(None)
                return
            if line.lower().startswith(b'content-length:'):
                size = int(line.split(b':')[1])
        message = json.loads(process.stdout.read(size))
        method = message.get('method')
        if method and 'id' in message:
            items = message['params'].get('items', []) if method == 'workspace/configuration' else None
            send({'id': message['id'], 'result': items and [None] * len(items)})
        elif method == 'intellij/workspaceImportState':
            params = message['params']
            result['imports'].append([elapsed(), params.get('phase'), [f"{f.get('tool')} {f.get('status')}" for f in params.get('folders', [])]])
        elif method == 'intellij/importLog':
            if message['params'].get('started') and message['params'].get('tool') == 'Gradle':
                result['gradle_starts'].append(elapsed())
        elif method == 'intellij/ready-for-test':
            result.setdefault('ready', elapsed())
        elif not method:
            messages.put(message)


threading.Thread(target=read, daemon=True).start()
request_id = 0


def request(method, **params):
    global request_id
    request_id += 1
    sent = time.time()
    send({'id': request_id, 'method': method, 'params': params})
    while (message := messages.get(timeout=args.timeout)) is not None:
        if message['id'] == request_id:
            return message.get('result', message.get('error')), round((time.time() - sent) * 1000)
    raise SystemExit(f'the server closed the connection, see stderr-{args.label}.log')


def position(needle):
    index = text.index(needle)
    return {'line': text.count('\n', 0, index), 'character': index - text.rfind('\n', 0, index) - 1}


def wait_for_definition(name, needle, expected):
    while expected not in json.dumps(request('textDocument/definition', textDocument=document, position=position(needle))[0]):
        if elapsed() > args.timeout:
            raise SystemExit(f'no {name}')
        time.sleep(0.2)
    result[name] = elapsed()


def wait_for(condition):
    while not condition():
        if elapsed() > args.timeout:
            raise SystemExit('timeout')
        time.sleep(0.05)


def finished_imports():
    return sum(phase in ('FINISHED', 'FAILED') and any('gradle' in f for f in folders) for _, phase, folders in result['imports'])


version = 1


def change(new_text):
    global version, text
    version += 1
    text = new_text
    send({'method': 'textDocument/didChange', 'params': {
        'textDocument': {**document, 'version': version}, 'contentChanges': [{'text': text}]}})


def count(value):
    if isinstance(value, dict):
        value = value.get('items', value)
    return len(value) if value else 0


response, _ = request('initialize', processId=os.getpid(), capabilities={'window': {'workDoneProgress': True}})
result['initialize'] = elapsed()
result['index'] = response['capabilities']['experimental']['indexDir']
send({'method': 'initialized', 'params': {}})
send({'method': 'textDocument/didOpen', 'params': {
    'textDocument': {**document, 'languageId': 'kotlin', 'version': 1, 'text': text}}})
wait_for_definition('project_definition', 'NiaButton(', 'designsystem/component/Button.kt')
wait_for_definition('library_definition', 'LazyVerticalStaggeredGrid(', 'LazyStaggeredGrid')
wait_for(lambda: 'ready' in result and finished_imports())

latencies = result['latency_ms'] = {}
counts = result['counts'] = {}


def measure(name, method, **params):
    value, latency = request(method, **params)
    latencies.setdefault(name, []).append(latency)
    counts[name] = count(value)


original = text
for index in range(0 if args.start_only else 5):
    # The server has a cache for each version of a file.
    change(f'{original}\nprivate val benchmark{index} = {index}\n')
    measure('definition', 'textDocument/definition', textDocument=document, position=position('NiaButton('))
    measure('hover', 'textDocument/hover', textDocument=document, position=position('NiaButton('))
    measure('references', 'textDocument/references', textDocument=document, position=position('NiaButton('), context={'includeDeclaration': False})
    measure('references_common', 'textDocument/references', textDocument=document, position=position('UserNewsResource'), context={'includeDeclaration': False})
    measure('diagnostics', 'textDocument/diagnostic', textDocument=document)
    measure('workspace_symbol', 'workspace/symbol', query='NiaButton'[:9 - index])
    change(f'{original}\nprivate fun benchmark{index}() {{\n    Nia\n}}\n')
    line = text.count('\n') - 2
    measure('completion', 'textDocument/completion', textDocument=document, position={'line': line, 'character': 7})
change(original)

if not args.start_only:
    # In a scaled project, the app depends on all copies, and each copy uses the library function.
    measure('references_library', 'textDocument/references', textDocument=document, position=position('stringResource('), context={'includeDeclaration': False})
    path = f'{args.root}/app/src/main/kotlin/com/google/samples/apps/nowinandroid/ui/NiaApp.kt'
    original = text = open(path).read()
    document = {'uri': f'file://{path}'}
    version = 1
    send({'method': 'textDocument/didOpen', 'params': {
        'textDocument': {**document, 'languageId': 'kotlin', 'version': version, 'text': text}}})
    for index in range(3):
        change(f'{original}\nprivate val benchmark{index} = {index}\n')
        measure('app_definition', 'textDocument/definition', textDocument=document, position=position('NiaBackground('))
        measure('app_diagnostics', 'textDocument/diagnostic', textDocument=document)
        change(f'{original}\nprivate fun benchmark{index}() {{\n    Nia\n}}\n')
        measure('app_completion', 'textDocument/completion', textDocument=document, position={'line': text.count('\n') - 2, 'character': 7})

if args.edits:
    strings = f'{args.root}/feature/foryou/api/src/main/res/values/strings.xml'
    key = hashlib.sha256(args.root.encode()).hexdigest()[:12]
    [java] = glob.glob(f'{cache}/{key}/r-src/~feature~foryou~api/main/**/R.java', recursive=True)
    strings_text = open(strings).read()
    edited = time.time()
    open(strings, 'w').write(strings_text.replace('</resources>', '<string name="benchmark">a</string></resources>'))
    wait_for(lambda: 'benchmark' in open(java).read())
    result['r_update_ms'] = round((time.time() - edited) * 1000)
    open(strings, 'w').write(strings_text)

    script = f'{args.root}/feature/foryou/impl/build.gradle.kts'
    before, edited = finished_imports(), time.time()
    os.utime(script)
    wait_for(lambda: finished_imports() > before)
    result['reimport_s'] = round(time.time() - edited, 2)

    workspace = f'{cache}/{key}/library-sources/workspace.json'
    before, starts_before, edited = len(result['imports']), len(result['gradle_starts']), time.time()
    os.utime(workspace)
    wait_for(lambda: len(result['imports']) > before and result['imports'][-1][1] == 'FINISHED')
    result['json_import_s'] = round(time.time() - edited, 2)
    result['json_import_gradle_runs'] = len(result['gradle_starts']) - starts_before

    # A library that no module has changes workspace.json.
    script_text = open(script).read()
    before, starts_before, edited = finished_imports(), len(result['gradle_starts']), elapsed()
    open(script, 'w').write(script_text + '\ndependencies { implementation("com.squareup.moshi:moshi:1.15.0") }\n')
    wait_for(lambda: finished_imports() > before)
    time.sleep(8)
    wait_for(lambda: result['imports'][-1][1] in ('FINISHED', 'FAILED'))
    result['new_library_s'] = round(result['imports'][-1][0] - edited, 2)
    result['new_library_gradle_runs'] = len(result['gradle_starts']) - starts_before
    open(script, 'w').write(script_text)

time.sleep(args.settle)
pids = [int(open(name).read()) for name in glob.glob(f'{cache}/servers/*/pid')]
[pid] = [pid for pid in pids if subprocess.run(['ps', '-p', str(pid)], capture_output=True).returncode == 0]
footprint = subprocess.run(['footprint', str(pid)], capture_output=True, text=True).stdout
result['footprint'] = re.findall(r'Footprint: ([\d.]+ \w+)', footprint)
result['peak'] = re.findall(r'phys_footprint_peak: ([\d.]+ \w+)', footprint)
result['cpu_time'] = subprocess.check_output(['ps', '-o', 'time=', '-p', str(pid)], text=True).strip()
process.stdin.close()
process.wait(10)
print(json.dumps(result))
with open('results.jsonl', 'a') as output:
    output.write(json.dumps(result) + '\n')
