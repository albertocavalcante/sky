const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { execFileSync } = require('node:child_process');

const cache = path.join(os.homedir(), '.cache');
fs.mkdirSync(cache, { recursive: true });
const scratch = fs.mkdtempSync(path.join(cache, 'sky-ci.'));
try {
  // State is available to this action's post step even if a later step fails.
  fs.appendFileSync(process.env.GITHUB_STATE, `scratch=${scratch}\n`);
  if (process.env.INPUT_BAZEL === 'true') {
    fs.appendFileSync(process.env.GITHUB_STATE, 'bazel=true\n');
  }
  const bin = path.join(scratch, 'bin');
  fs.mkdirSync(bin, { mode: 0o700 });
  const probe = path.join(scratch, 'exec-probe');
  fs.writeFileSync(probe, '#!/bin/sh\nexit 0\n', { mode: 0o700 });
  execFileSync(probe);
  fs.unlinkSync(probe);

  const gitConfig = path.join(scratch, 'gitconfig');
  fs.writeFileSync(gitConfig, '', { mode: 0o600 });
  fs.appendFileSync(process.env.GITHUB_ENV, [
    `SKY_CI_SCRATCH=${scratch}`,
    `SKY_CI_BIN=${bin}`,
    `GOTMPDIR=${scratch}`,
    `TMPDIR=${scratch}`,
    `GIT_CONFIG_GLOBAL=${gitConfig}`,
    '',
  ].join('\n'));
  fs.appendFileSync(process.env.GITHUB_PATH, `${bin}\n`);
} catch (error) {
  fs.rmSync(scratch, { recursive: true, force: true });
  throw error;
}
