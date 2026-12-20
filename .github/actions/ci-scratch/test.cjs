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

test('all nine scratch users register the cleanup action', () => {
  const workflows = path.join(__dirname, '../../workflows');
  const ci = fs.readFileSync(path.join(workflows, 'ci.yml'), 'utf8');
  const compare = fs.readFileSync(path.join(workflows, 'format-compare.yml'), 'utf8');
  assert.equal((ci.match(/uses: \.\/\.github\/actions\/ci-scratch/g) || []).length, 8);
  assert.equal((compare.match(/uses: \.\/\.github\/actions\/ci-scratch/g) || []).length, 1);
  assert.ok(!ci.includes('mktemp -d "$HOME/.cache/sky-ci.'));
  assert.ok(!compare.includes('mktemp -d "$HOME/.cache/sky-ci.'));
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

// TODO(#257): Parse workflow YAML to cover quoted and conditional steps.
test('every private CST auth caller prepares job-local Git configuration first', () => {
  const workflows = path.join(__dirname, '../../workflows');
  let callers = 0;
  for (const file of fs.readdirSync(workflows).filter((name) => /\.ya?ml$/.test(name))) {
    const contents = fs.readFileSync(path.join(workflows, file), 'utf8');
    for (const job of contents.split(/^  [\w-]+:[ \t]*(?:#.*)?$/m)) {
      const uses = [...job.matchAll(/^ +(?:- )?uses: (\.\/(?:\.trusted\/)?\.github\/actions\/)(ci-scratch|setup-cst-private-auth)[ \t]*(?:#.*)?$/gm)];
      const scratch = new Set();
      for (const [, checkout, action] of uses) {
        if (action === 'ci-scratch') {
          scratch.add(checkout);
          continue;
        }
        callers++;
        assert.ok(scratch.has(checkout), `${file}: auth must follow scratch from the same checkout`);
      }
    }
  }
  assert.equal(callers, 10);
});

// TODO(#257): Check only the parsed permissions mapping.
test('Security Scan only requests permissions required for its outputs', () => {
  const ci = fs.readFileSync(path.join(__dirname, '../../workflows/ci.yml'), 'utf8');
  const security = ci.split(/^  security:\s*$/m)[1].split(/^  [\w-]+:\s*$/m)[0];
  assert.match(security, /contents: read/);
  assert.match(security, /id-token: write/);
  assert.doesNotMatch(security, /^\s*security-events\s*:/m);
});
