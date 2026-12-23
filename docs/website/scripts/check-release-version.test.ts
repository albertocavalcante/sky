import { expect, test } from 'bun:test';
import { writtenVersions } from './check-release-version';

const versions = (text: string) => writtenVersions(text).map(({ version }) => version);

test.each([
	['a pre-release', 'newer than v0.1.0-rc.1.', ['v0.1.0-rc.1']],
	['a pre-release without v', 'Sky 0.1.0-rc.1', ['0.1.0-rc.1']],
	['a download', 'BASE=https://github.com/albertocavalcante/sky/releases/download/v0.2.0', ['v0.2.0']],
	['a link', '[x](https://github.com/albertocavalcante/sky/releases/tag/v1.0.0)', ['v1.0.0']],
	['two on one line', '`v0.1.0-rc.0` and `v0.1.0-rc.1`', ['v0.1.0-rc.0', 'v0.1.0-rc.1']],
])('finds %s', (_, text, found) => expect(versions(text)).toEqual(found));

test.each([
	'https://github.com/albertocavalcante/sky/releases/download/LATEST_RELEASE',
	'https://github.com/albertocavalcante/sky/releases',
	'https://github.com/mvdan/sh/releases/download/v3.14.1/shfmt',
	'go1.27.5, Bazel 9.0.0 and rules_go v0.60.0',
])('leaves %s', (text) => expect(versions(text)).toEqual([]));

test('gives the line', () => expect(writtenVersions('a\nv0.1.0-rc.1')[0].line).toBe(2));
