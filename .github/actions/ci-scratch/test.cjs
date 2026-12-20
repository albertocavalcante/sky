const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawnSync } = require('node:child_process');
const { test } = require('node:test');

function fixture(t) {
  const home = fs.mkdtempSync(path.join(os.tmpdir(), 'sky-scratch-test.'));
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
