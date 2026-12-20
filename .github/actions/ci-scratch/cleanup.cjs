const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');

const scratch = process.env.STATE_scratch;
if (scratch) {
  const cache = path.join(os.homedir(), '.cache');
  if (path.dirname(scratch) !== cache || !/^sky-ci\.[a-zA-Z0-9]{6}$/.test(path.basename(scratch))) {
    throw new Error('Refusing to remove a path outside the private CI scratch pattern');
  }
  // Earlier actions (notably checkout) can still have post steps pending.
  // Point them at runner-managed temporary paths before removing our directory.
  const runnerTemp = process.env.RUNNER_TEMP;
  fs.appendFileSync(process.env.GITHUB_ENV, [
    `TMPDIR=${runnerTemp}`,
    `GOTMPDIR=${runnerTemp}`,
    `GIT_CONFIG_GLOBAL=${path.join(runnerTemp, `${path.basename(scratch)}-post.gitconfig`)}`,
    '',
  ].join('\n'));
  fs.rmSync(scratch, { recursive: true, force: true });
}
