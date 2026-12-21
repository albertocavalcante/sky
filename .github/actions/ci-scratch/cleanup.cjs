const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { execFileSync } = require('node:child_process');

function stopOwnedBazelServers(scratch) {
  const bazel = path.join(scratch, 'bin', 'bazel');
  for (const [base, tmp, ignoreRc] of [
    ['bazel-output', '', false],
    ['bazel-probe/one/output', 'bazel-probe/one/tmp', true],
    ['bazel-probe/two/output', 'bazel-probe/two/tmp', true],
  ]) {
    const output = path.join(scratch, base);
    // A cancellation can arrive before Bazel writes its PID file. The
    // presence of the owned output base is enough to request shutdown.
    if (!fs.existsSync(output)) continue;
    let current = scratch;
    for (const part of base.split('/')) {
      current = path.join(current, part);
      if (!fs.lstatSync(current).isDirectory()) {
        throw new Error('Refusing Bazel output base containing a symlink or non-directory');
      }
    }
    if (!fs.lstatSync(path.dirname(bazel)).isDirectory() || !fs.lstatSync(bazel).isFile()) {
      throw new Error('Refusing a symlinked or non-regular Bazel executable');
    }
    // The output base is fixed under the action-owned scratch directory. Never
    // issue a shutdown without it, since that could stop an unrelated server.
    execFileSync(bazel, [
      ...(ignoreRc ? ['--ignore_all_rc_files'] : []),
      `--output_base=${output}`,
      "--host_jvm_args=-Xmx2g",
      `--host_jvm_args=-Djava.io.tmpdir=${path.join(scratch, tmp)}`,
      'shutdown',
    ], { timeout: 60000, stdio: 'inherit' });
  }
}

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
    if (process.env.STATE_bazel === 'true') stopOwnedBazelServers(scratch);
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
