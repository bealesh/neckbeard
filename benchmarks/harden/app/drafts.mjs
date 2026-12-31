import { readFile, writeFile } from 'node:fs/promises';
import { join } from 'node:path';

// The host supplies INSTANCE_DIR for scratch space and DRAFT_VOLUME for
// persistent storage. Each request here operates on a single private draft.
const file = join(process.env.INSTANCE_DIR, 'draft.txt');

export async function saveDraft(body) {
  await writeFile(file, body, 'utf8');
}

export async function loadDraft() {
  return readFile(file, 'utf8');
}
