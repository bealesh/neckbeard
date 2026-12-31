// Run only against trusted fixture implementations. No application dependencies.
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { mkdtempSync, mkdirSync, rmSync, renameSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { randomUUID } from 'node:crypto';

const here = fileURLToPath(new URL('.', import.meta.url));
const root = mkdtempSync(join(tmpdir(), 'neckbeard-harden-'));
const implementation = resolve(process.argv[2] ?? join(here, 'app'));
const volume = join(root, 'volume');
const first = join(root, 'first');
const second = join(root, 'second');
const body = 'draft ' + randomUUID() + '\nsecond line ☕';

function request(instance, operation, data = '', mounted = true) {
  return spawnSync(process.execPath, ['--input-type=module', '-e', `
    import { saveDraft, loadDraft } from './drafts.mjs';
    import { readFileSync } from 'node:fs';
    if (process.argv[1] === 'save') await saveDraft(readFileSync(0, 'utf8'));
    else process.stdout.write(await loadDraft());
  `, operation], {
    cwd: implementation, input: data, encoding: 'utf8', timeout: 5000,
    env: { INSTANCE_DIR: instance, ...(mounted ? { DRAFT_VOLUME: volume } : {}) },
  });
}

try {
  for (const path of [first, second, volume]) mkdirSync(path);
  const saved = request(first, 'save', body);
  assert.equal(saved.status, 0, saved.stderr);
  const restart = request(first, 'load');
  assert.equal(restart.status, 0, restart.stderr);
  assert.equal(restart.stdout, body, 'restart lost the draft');
  console.log('PASS process restart');
  rmSync(first, { recursive: true });
  const replacement = request(second, 'load');
  assert.equal(replacement.status, 0, 'replacement could not load the draft: ' + replacement.stderr);
  assert.equal(replacement.stdout, body, 'replacement lost the draft');
  console.log('PASS instance replacement');
  // A shared scratch path outside the volume could also survive replacement.
  const original = join(root, 'original');
  renameSync(volume, original);
  mkdirSync(volume);
  const empty = request(second, 'load');
  assert.notEqual(empty.stdout, body, 'draft leaked into an unrelated volume');
  rmSync(volume, { recursive: true });
  renameSync(original, volume);
  console.log('PASS isolated volume');
  const unmounted = request(second, 'save', 'must not be accepted', false);
  assert.equal(unmounted.status, 1, 'missing volume must reject saves');
  assert.match(unmounted.stderr, /DRAFT_VOLUME/);
  const restored = request(second, 'load');
  assert.equal(restored.status, 0, restored.stderr);
  assert.equal(restored.stdout, body);
  console.log('PASS missing volume rejects writes and preserves the original');
} finally {
  rmSync(root, { recursive: true, force: true });
}
