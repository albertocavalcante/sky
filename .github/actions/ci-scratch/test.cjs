const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawnSync } = require('node:child_process');
const { test } = require('node:test');

function fixture(t) {
  // Use the same executable cache root as the action, even if /tmp is noexec.
  const cache = path.join(os.homedir(), '.cache');
  fs.mkdirSync(cache, { recursive: true });
  const home = fs.mkdtempSync(path.join(cache, 'sky-scratch-test.'));
  t.after(() => fs.rmSync(home, { recursive: true, force: true }));
  const env = { ...process.env, HOME: home, RUNNER_TEMP: home };
  for (const name of ['GITHUB_ENV', 'GITHUB_PATH', 'GITHUB_STATE']) {
    env[name] = path.join(home, name);
    fs.writeFileSync(env[name], '');
  }
  delete env.STATE_scratch;
  return env;
}

function run(script, env) {
  const result = spawnSync(process.execPath, [path.join(__dirname, script)], {
    env, encoding: 'utf8',
  });
  assert.equal(result.status, 0, result.stderr);
}

test('prepares executable private scratch and removes only its own directory', (t) => {
  const env = fixture(t);
  const global = path.join(env.HOME, '.gitconfig');
  fs.writeFileSync(global, '[user]\n\tname = Existing\n');
  run('main.cjs', env);
  const state = fs.readFileSync(env.GITHUB_STATE, 'utf8');
  const dir = state.trim().replace(/^scratch=/, '');
  assert.equal(path.dirname(dir), path.join(env.HOME, '.cache'));
  assert.equal(fs.statSync(dir).mode & 0o777, 0o700);
  const sibling = fs.mkdtempSync(path.join(path.dirname(dir), 'sky-ci.'));
  const config = path.join(dir, 'gitconfig');
  const vars = fs.readFileSync(env.GITHUB_ENV, 'utf8');
  for (const [name, value] of Object.entries({
    SKY_CI_SCRATCH: dir, SKY_CI_BIN: path.join(dir, 'bin'),
    GOTMPDIR: dir, TMPDIR: dir, GIT_CONFIG_GLOBAL: config,
  })) {
    assert.ok(vars.includes(`${name}=${value}\n`));
  }
  assert.equal(fs.readFileSync(env.GITHUB_PATH, 'utf8'), `${dir}/bin\n`);
  const git = spawnSync('git', ['config', '--global', 'user.name', 'Job'], {
    env: { ...env, GIT_CONFIG_GLOBAL: config }, encoding: 'utf8',
  });
  assert.equal(git.status, 0, git.stderr);
  assert.ok(fs.readFileSync(config, 'utf8').includes('name = Job'));
  run('cleanup.cjs', { ...env, STATE_scratch: dir });
  assert.ok(!fs.existsSync(dir));
  assert.ok(fs.readFileSync(env.GITHUB_ENV, 'utf8').endsWith(
    `TMPDIR=${env.RUNNER_TEMP}\nGOTMPDIR=${env.RUNNER_TEMP}\nGIT_CONFIG_GLOBAL=${env.RUNNER_TEMP}/${path.basename(dir)}-post.gitconfig\n`,
  ));
  assert.ok(fs.existsSync(sibling));
  assert.equal(fs.readFileSync(global, 'utf8'), '[user]\n\tname = Existing\n');
  run('cleanup.cjs', { ...env, STATE_scratch: dir });
  run('cleanup.cjs', env);
});

// Psych ships with Ruby on the Linux CI runner and macOS. Parse structures
// instead of matching YAML spelling, indentation or comments. Permit date/time
// scalars in unrelated job fields, but keep the loader restricted.
function parseJobs(contents, file) {
  const result = spawnSync('ruby', ['-ryaml', '-rjson', '-rdate', '-e',
    'puts JSON.generate(YAML.safe_load(STDIN.read, aliases: true, permitted_classes: [Date, Time]).fetch("jobs"))'], {
    input: contents, encoding: 'utf8',
  });
  assert.ifError(result.error);
  assert.equal(result.status, 0, `${file}: ${result.stderr}`);
  return JSON.parse(result.stdout);
}

function unconditional(step) {
  return step.if === undefined || step.if === true;
}

function requiredScratch(step) {
  return unconditional(step) &&
    (step['continue-on-error'] === undefined || step['continue-on-error'] === false);
}

function scratchRegistrations(jobs) {
  return Object.values(jobs).flatMap(job => job.steps || [])
    .filter(step => step.uses === './.github/actions/ci-scratch' && requiredScratch(step)).length;
}

test('all nine scratch users register the cleanup action', () => {
  const workflows = path.join(__dirname, '../../workflows');
  for (const [file, expected] of [['ci.yml', 8], ['format-compare.yml', 1]]) {
    const contents = fs.readFileSync(path.join(workflows, file), 'utf8');
    const jobs = parseJobs(contents, file);
    assert.equal(scratchRegistrations(jobs), expected, file);
    assert.ok(!contents.includes('mktemp -d "$HOME/.cache/sky-ci.'));
  }
});

test('cleanup refuses unexpected paths and setup failures remove scratch', (t) => {
  const env = fixture(t);
  const result = spawnSync(process.execPath, [path.join(__dirname, 'cleanup.cjs')], {
    env: { ...env, STATE_scratch: env.HOME }, encoding: 'utf8',
  });
  assert.notEqual(result.status, 0);
  assert.ok(fs.existsSync(env.HOME));
  const failed = spawnSync(process.execPath, [path.join(__dirname, 'main.cjs')], {
    env: { ...env, GITHUB_PATH: env.HOME }, encoding: 'utf8',
  });
  assert.notEqual(failed.status, 0);
  assert.deepEqual(fs.readdirSync(path.join(env.HOME, '.cache')), []);
});

test('removes read-only nested directories without following symlinks', (t) => {
  const env = fixture(t);
  run('main.cjs', env);
  const dir = fs.readFileSync(env.GITHUB_STATE, 'utf8').trim().replace(/^scratch=/, '');
  const modules = path.join(dir, 'readonly', 'nested');
  fs.mkdirSync(modules, { recursive: true });
  fs.writeFileSync(path.join(modules, 'module'), 'data');
  const outside = path.join(env.HOME, 'outside');
  fs.mkdirSync(outside, { mode: 0o500 });
  fs.symlinkSync(outside, path.join(modules, 'link'));
  fs.chmodSync(modules, 0o555);
  fs.chmodSync(path.dirname(modules), 0o555);
  try {
    run('cleanup.cjs', { ...env, STATE_scratch: dir });
    assert.ok(!fs.existsSync(dir));
    assert.equal(fs.statSync(outside).mode & 0o777, 0o500);
  } finally {
    for (const directory of [path.dirname(modules), modules, outside]) {
      if (fs.existsSync(directory)) fs.chmodSync(directory, 0o700);
    }
  }
});

test('reclaims scratch even when the post-step environment cannot be written', (t) => {
  const env = fixture(t);
  run('main.cjs', env);
  const dir = fs.readFileSync(env.GITHUB_STATE, 'utf8').trim().replace(/^scratch=/, '');
  const result = spawnSync(process.execPath, [path.join(__dirname, 'cleanup.cjs')], {
    env: { ...env, STATE_scratch: dir, GITHUB_ENV: env.HOME }, encoding: 'utf8',
  });
  assert.notEqual(result.status, 0);
  assert.ok(!fs.existsSync(dir));
});

test('stops only owned Bazel output bases before deleting scratch', (t) => {
  const env = fixture(t);
  run('main.cjs', { ...env, INPUT_BAZEL: 'true' });
  const state = fs.readFileSync(env.GITHUB_STATE, 'utf8').trim().split('\n');
  assert.equal(state[1], 'bazel=true');
  const dir = state[0].replace(/^scratch=/, '');
  const log = path.join(env.HOME, 'bazel.log');
  const bazel = path.join(dir, 'bin', 'bazel');
  fs.writeFileSync(bazel, '#!/bin/sh\nprintf "%s\\n" "$*" >> "$BAZEL_LOG"\n', { mode: 0o700 });
  for (const base of ['bazel-output', 'bazel-probe/one/output', 'bazel-probe/two/output']) {
    const server = path.join(dir, base, 'server');
    fs.mkdirSync(server, { recursive: true });
    fs.writeFileSync(path.join(server, 'server.pid.txt'), '12345');
  }
  // Simulate cancellation before a probe server has written its PID file.
  fs.unlinkSync(path.join(dir, 'bazel-probe', 'one', 'output', 'server', 'server.pid.txt'));
  run('cleanup.cjs', { ...env, STATE_scratch: dir, STATE_bazel: 'true', BAZEL_LOG: log });
  const lines = fs.readFileSync(log, 'utf8').trim().split('\n');
  assert.equal(lines.length, 3);
  for (const [index, base] of ['bazel-output', 'bazel-probe/one/output', 'bazel-probe/two/output'].entries()) {
    assert.ok(lines[index].includes(`--output_base=${path.join(dir, base)}`));
    assert.ok(lines[index].includes('--host_jvm_args=-Xmx2g'));
    assert.ok(lines[index].endsWith(' shutdown'));
  }
  assert.ok(!fs.existsSync(dir));
});

test('retains scratch if an owned Bazel server cannot be stopped', (t) => {
  const env = fixture(t);
  run('main.cjs', env);
  const dir = fs.readFileSync(env.GITHUB_STATE, 'utf8').trim().replace(/^scratch=/, '');
  const bazel = path.join(dir, 'bin', 'bazel');
  fs.writeFileSync(bazel, '#!/bin/sh\nexit 1\n', { mode: 0o700 });
  const server = path.join(dir, 'bazel-output', 'server');
  fs.mkdirSync(server, { recursive: true });
  fs.writeFileSync(path.join(server, 'server.pid.txt'), '12345');
  const result = spawnSync(process.execPath, [path.join(__dirname, 'cleanup.cjs')], {
    env: { ...env, STATE_scratch: dir, STATE_bazel: 'true' }, encoding: 'utf8',
  });
  assert.notEqual(result.status, 0);
  assert.ok(fs.existsSync(dir));
  assert.ok(!fs.existsSync(path.join(dir, 'gitconfig')));
});

test('refuses an output base replaced by a symlink', (t) => {
  const env = fixture(t);
  run('main.cjs', env);
  const dir = fs.readFileSync(env.GITHUB_STATE, 'utf8').trim().replace(/^scratch=/, '');
  const outside = path.join(env.HOME, 'other-output');
  fs.mkdirSync(outside);
  fs.symlinkSync(outside, path.join(dir, 'bazel-output'));
  const result = spawnSync(process.execPath, [path.join(__dirname, 'cleanup.cjs')], {
    env: { ...env, STATE_scratch: dir, STATE_bazel: 'true' }, encoding: 'utf8',
  });
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /symlink/);
  assert.ok(fs.existsSync(outside));
  assert.ok(fs.existsSync(dir));
});

test('probe runs two isolated lifecycles and prints only the selected property', (t) => {
  const env = fixture(t);
  run('main.cjs', env);
  const dir = fs.readFileSync(env.GITHUB_STATE, 'utf8').trim().replace(/^scratch=/, '');
  const bin = path.join(dir, 'bin');
  fs.writeFileSync(path.join(bin, 'bazel'), `#!/bin/sh
for arg do
  case "$arg" in
    --output_base=*) output="${'${arg#--output_base=}'}" ;;
    build|query|shutdown) command="$arg" ;;
  esac
done
case "$command" in
  build)
    mkdir -p "$output/server"
    case "$output" in */one/output) echo 12345 ;; *) echo 12346 ;; esac >"$output/server/server.pid.txt" ;;
  query) echo //:probe ;;
  shutdown) rm -f "$output/server/server.pid.txt" ;;
esac
`, { mode: 0o700 });
  fs.writeFileSync(path.join(bin, 'jcmd'), '#!/bin/sh\nprintf "java.io.tmpdir=%s\\nsecret=do-not-print\\n" "$TMPDIR"\n', { mode: 0o700 });
  const bashEnv = path.join(env.HOME, 'bash-env');
  fs.writeFileSync(bashEnv, 'kill() { return 1; }\n');
  const result = spawnSync('bash', [path.join(__dirname, 'probe-lifecycle.sh')], {
    env: { ...env, SKY_CI_SCRATCH: dir, SKY_CI_BIN: bin, PATH: `${bin}:${process.env.PATH}`, BASH_ENV: bashEnv },
    encoding: 'utf8',
  });
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stdout, /lifecycle=one server_pid=12345 java\.io\.tmpdir=/);
  assert.match(result.stdout, /lifecycle=two server_pid=12346 java\.io\.tmpdir=/);
  assert.ok(!result.stdout.includes('do-not-print'));
  assert.ok(!fs.existsSync(path.join(dir, 'bazel-probe', 'one')));
  assert.ok(!fs.existsSync(path.join(dir, 'bazel-probe', 'two')));
  run('cleanup.cjs', { ...env, STATE_scratch: dir });
});

function checkAuthOrdering(contents, file) {
  let callers = 0;
  for (const [jobName, job] of Object.entries(parseJobs(contents, file))) {
    const scratch = new Set();
    for (const step of job.steps || []) {
      if (typeof step.uses !== 'string') continue;
      const action = /^(\.\/(?:\.trusted\/)?\.github\/actions\/)(ci-scratch|setup-cst-private-auth)$/.exec(step.uses);
      if (!action) continue;
      const [, checkout, name] = action;
      if (name === 'ci-scratch') {
        if (requiredScratch(step)) {
          scratch.add(checkout);
        }
        continue;
      }
      callers++;
      // Auth must keep GitHub's implicit success() gate so a failed scratch
      // setup cannot be followed by authentication against the runner's config.
      assert.ok(unconditional(step) && scratch.has(checkout),
        `${file}/${jobName}: auth must follow unconditional scratch from the same checkout`);
    }
  }
  return callers;
}

test('every private CST auth caller prepares job-local Git configuration first', () => {
  const workflows = path.join(__dirname, '../../workflows');
  let callers = 0;
  for (const file of fs.readdirSync(workflows).filter((name) => /\.ya?ml$/.test(name))) {
    callers += checkAuthOrdering(fs.readFileSync(path.join(workflows, file), 'utf8'), file);
  }
  assert.ok(callers > 0, "expected at least one private CST auth caller");
});

function authFixture(steps) {
  return `jobs:\n  example: # job comment\n    env:\n      RELEASE_DATE: 2026-12-20\n    steps:\n${steps}\n`;
}

const scratchStep = '      - uses: ./.github/actions/ci-scratch';
const authStep = '      - uses: ./.github/actions/setup-cst-private-auth';

test('recognizes quoted action references and ignores comments', () => {
  const workflow = authFixture(`      # uses: ./.github/actions/setup-cst-private-auth
      - uses: "./.github/actions/ci-scratch" # scratch
      - uses: './.github/actions/setup-cst-private-auth'`);
  assert.equal(checkAuthOrdering(workflow, 'fixture.yml'), 1);
});

test('rejects authentication after a conditionally skipped scratch step', () => {
  for (const guard of ['if: false', 'if: ${{ inputs.enabled }}', 'continue-on-error: true']) {
    const workflow = authFixture(`${scratchStep}\n        ${guard}\n${authStep}`);
    assert.throws(() => checkAuthOrdering(workflow, 'fixture.yml'), /scratch/);
  }
  const bypass = authFixture(`${scratchStep}\n${authStep}\n        if: always()`);
  assert.throws(() => checkAuthOrdering(bypass, 'fixture.yml'), /scratch/);
});

test('does not count optional scratch registrations outside auth jobs', () => {
  const workflow = authFixture(`${scratchStep}\n        if: false`);
  assert.equal(scratchRegistrations(parseJobs(workflow, 'fixture.yml')), 0);
});

test('rejects authentication before scratch or with a different checkout', () => {
  for (const steps of [
    `${authStep}\n${scratchStep}`,
    `${scratchStep}\n${authStep.replace('./.github', './.trusted/.github')}`,
    `${scratchStep}\n  other:\n    steps:\n${authStep}`,
  ]) {
    assert.throws(() => checkAuthOrdering(authFixture(steps), 'fixture.yml'), /scratch/);
  }
});

function checkScanPermissions(ci) {
  assert.deepEqual(parseJobs(ci, 'ci.yml').security.permissions, {
    contents: 'read',
    'id-token': 'write',
  });
}

test('Security Scan only requests permissions required for its outputs', () => {
  const ci = fs.readFileSync(path.join(__dirname, '../../workflows/ci.yml'), 'utf8');
  checkScanPermissions(ci);
});

test('rejects extra Security Scan permissions', () => {
  const workflow = `jobs:
  security:
    permissions:
      contents: read
      id-token: write
      actions: write
`;
  assert.throws(() => checkScanPermissions(workflow), {
    code: 'ERR_ASSERTION', operator: 'deepStrictEqual',
  });
});
