const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');

function makeDirectoriesWritable(directory) {
  // lstat avoids following links to paths outside the scratch tree.
  const info = fs.lstatSync(directory, { throwIfNoEntry: false });
  if (!info?.isDirectory()) return;
  fs.chmodSync(directory, info.mode | 0o700);
  for (const entry of fs.readdirSync(directory, { withFileTypes: true })) {
    if (entry.isDirectory()) makeDirectoriesWritable(path.join(directory, entry.name));
  }
}

const scratch = process.env.STATE_scratch;
if (scratch) {
  const cache = path.join(os.homedir(), '.cache');
  if (path.dirname(scratch) !== cache || !/^sky-ci\.[a-zA-Z0-9]{6}$/.test(path.basename(scratch))) {
    throw new Error('Refusing to remove a path outside the private CI scratch pattern');
  }

  // Reclaim credentials and scratch before writing to the environment file,
  // which itself can fail when a job has filled the disk.
  const info = fs.lstatSync(scratch, { throwIfNoEntry: false });
  if (info?.isDirectory()) {
    fs.chmodSync(scratch, info.mode | 0o700);
    fs.rmSync(path.join(scratch, 'gitconfig'), { force: true });
    makeDirectoriesWritable(scratch);
  }
  fs.rmSync(scratch, { recursive: true, force: true });

  // Earlier actions (notably checkout) can still have post steps pending.
  const runnerTemp = process.env.RUNNER_TEMP;
  fs.appendFileSync(process.env.GITHUB_ENV, [
    `TMPDIR=${runnerTemp}`,
    `GOTMPDIR=${runnerTemp}`,
    `GIT_CONFIG_GLOBAL=${path.join(runnerTemp, `${path.basename(scratch)}-post.gitconfig`)}`,
    '',
  ].join('\n'));
}
