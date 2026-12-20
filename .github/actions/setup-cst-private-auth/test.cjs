const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawnSync } = require('node:child_process');
const { test } = require('node:test');

test('checks the scratch Git configuration before any STS token is minted', (t) => {
  const parsed = spawnSync('ruby', ['-ryaml', '-rjson', '-e',
    'puts JSON.generate(YAML.safe_load(File.read(ARGV.fetch(0))).fetch("runs").fetch("steps"))',
    path.join(__dirname, 'action.yml')], { encoding: 'utf8' });
  assert.ifError(parsed.error);
  assert.equal(parsed.status, 0, parsed.stderr);
  const [guard] = JSON.parse(parsed.stdout);
  assert.equal(guard.shell, 'bash', 'the first step must check scratch before minting tokens');
  assert.ok(typeof guard.run === 'string');
  assert.equal(guard.if, undefined);
  assert.equal(guard['continue-on-error'], undefined);

  const home = fs.mkdtempSync(path.join(os.tmpdir(), 'sky-auth-test.'));
  t.after(() => fs.rmSync(home, { recursive: true, force: true }));
  const scratch = path.join(home, 'scratch with spaces');
  const config = path.join(scratch, 'gitconfig');
  fs.mkdirSync(scratch, { mode: 0o700 });
  fs.writeFileSync(config, '', { mode: 0o600 });
  const global = path.join(home, '.gitconfig');
  fs.writeFileSync(global, '[user]\n\tname = Existing\n');
  const env = { PATH: process.env.PATH, HOME: home };
  const valid = { ...env, SKY_CI_SCRATCH: scratch, GIT_CONFIG_GLOBAL: config };

  function run(vars, expected) {
    const result = spawnSync('bash', ['-euo', 'pipefail', '-c', guard.run], {
      cwd: home, env: vars, encoding: 'utf8',
    });
    assert.ifError(result.error);
    assert.equal(result.status, expected, result.stderr || result.stdout);
    if (expected !== 0) assert.match(result.stdout + result.stderr, /ci-scratch/);
  }
  run(valid, 0);
  run({ ...env, SKY_CI_SCRATCH: scratch }, 1);
  run({ ...valid, GIT_CONFIG_GLOBAL: '' }, 1);
  run({ ...env, GIT_CONFIG_GLOBAL: config }, 1);
  run({ ...valid, GIT_CONFIG_GLOBAL: global }, 1);
  run({ ...valid, SKY_CI_SCRATCH: path.basename(scratch), GIT_CONFIG_GLOBAL: path.relative(home, config) }, 1);
  if (process.getuid() !== 0) {
    // Git creates a lock file beside its global config before an update.
    fs.chmodSync(scratch, 0o500);
    try {
      run(valid, 1);
    } finally {
      fs.chmodSync(scratch, 0o700);
    }
    fs.chmodSync(config, 0o400);
    run(valid, 1);
  }
  fs.unlinkSync(config);
  run(valid, 1);
  fs.mkdirSync(config);
  run(valid, 1);
  fs.rmdirSync(config);
  fs.symlinkSync(global, config);
  run(valid, 1);
  const link = path.join(home, 'symlink to scratch');
  fs.symlinkSync(scratch, link);
  fs.unlinkSync(config);
  fs.writeFileSync(config, '');
  run({ ...valid, SKY_CI_SCRATCH: link, GIT_CONFIG_GLOBAL: path.join(link, 'gitconfig') }, 1);
  run({ ...valid, SKY_CI_SCRATCH: link + '/', GIT_CONFIG_GLOBAL: link + '//gitconfig' }, 1);
  assert.equal(fs.readFileSync(global, 'utf8'), '[user]\n\tname = Existing\n');
});
