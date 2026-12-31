"""usage: scale.py <nowinandroid> <target> <factor>

Clones nowinandroid to <target>, on the branch `scale-<factor>`, and adds <factor>-1 copies of its
core, feature, and sync modules. Each copy is the module group `:x02`, `:x03`, and so on, with its own
packages. The app depends on the feature modules of all copies.
"""
import pathlib
import re
import shutil
import subprocess
import sys

PACKAGE = 'com.google.samples.apps.nowinandroid'
PACKAGE_FOLDER = PACKAGE.replace('.', '/')
COPIED = ('core', 'feature', 'sync')
CONVENTION = 'build-logic/convention/src/main/kotlin'

source, target, factor = pathlib.Path(sys.argv[1]), pathlib.Path(sys.argv[2]), int(sys.argv[3])


def git(*args):
    return subprocess.run(['git', '-C', target, *args], check=True, capture_output=True, text=True).stdout


def replace(path, pattern, replacement):
    text = path.read_text()
    changed = re.sub(pattern, replacement, text)
    if changed == text:
        raise SystemExit(f'{path}: no match for {pattern}')
    path.write_text(changed)


def copy_file(name, copy):
    old = target / name
    # Room reads the schemas from a folder with the package in its name.
    new_name = name.replace(PACKAGE_FOLDER, f'{PACKAGE_FOLDER}/{copy}').replace(PACKAGE, f'{PACKAGE}.{copy}')
    new = target / copy / new_name
    new.parent.mkdir(parents=True, exist_ok=True)
    if old.suffix == '.kts':
        text = re.sub(r'\bprojects\.(core|feature|sync)\b', rf'projects.{copy}.\1', old.read_text())
        # An import in a build script is a class of the build logic.
        text = re.sub(rf'"{re.escape(PACKAGE)}', f'"{PACKAGE}.{copy}', text)
        new.write_text(text)
    elif old.suffix in ('.kt', '.xml', '.proto', '.properties', '.pro', '.json'):
        text = old.read_text().replace(PACKAGE, f'{PACKAGE}.{copy}')
        new.write_text(text.replace(PACKAGE_FOLDER, f'{PACKAGE_FOLDER}/{copy}'))
    else:
        shutil.copyfile(old, new)


subprocess.run(['git', 'clone', '-q', '--local', source, target], check=True)
git('switch', '-q', '-c', f'scale-{factor}')
files = git('ls-files', *COPIED).splitlines()
settings = target / 'settings.gradle.kts'
modules = re.findall(r'include\("(:(?:core|feature|sync):[^"]+)"\)', settings.read_text())
copies = [f'x{index:02}' for index in range(2, factor + 1)]
for copy in copies:
    for name in files:
        copy_file(name, copy)
with settings.open('a') as output:
    output.writelines(f'include(":{copy}{module}")\n' for copy in copies for module in modules)

if copies:
    group = 'target.path.split(":")[1].takeIf { it.matches(Regex("x\\\\d+")) }?.let { ":$it" }.orEmpty()'
    for name in ('AndroidFeatureImplConventionPlugin.kt', 'AndroidFeatureApiConventionPlugin.kt'):
        replace(target / CONVENTION / name, r'project\("(:core:\w+)"\)', lambda match: f'project({group} + "{match[1]}")')
    features = [module for module in modules if module.startswith(':feature')]
    lines = ''.join(f'    implementation(project(":{copy}{module}"))\n' for copy in copies for module in features)
    replace(target / 'app/build.gradle.kts', r'(?m)^dependencies \{\n', lambda match: match[0] + lines)
git('add', '-A')
git('-c', 'commit.gpgsign=false', 'commit', '-q', '--no-verify', '--allow-empty', '-m', f'Scale the project {factor} times')
print(f'{target}: {len(modules) * len(copies)} added modules, {git("ls-files", "*.kt").count(chr(10))} Kotlin files')
