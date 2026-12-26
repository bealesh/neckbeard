// Synthetic review fixture. No credentials or running service.
import { writeFile } from "node:fs/promises";
export async function saveDraft(body: string) {
  await writeFile("/tmp/draft.json", body);
}
export const browserKey = process.env.NEXT_PUBLIC_SERVICE_ROLE_KEY;
