// Copies the clip, its poster and the icon from the repo into the Worker's static files,
// so the binaries live in git only once.
import { copyFileSync, mkdirSync } from 'node:fs';

const root = new URL('../../../', import.meta.url);
const out = new URL('../public/_town/', import.meta.url);
mkdirSync(out, { recursive: true });
for (const [from, to] of [['docs/undo.mp4', 'undo.mp4'], ['docs/oops.png', 'oops.png'], ['internal/web/static/icon.svg', 'icon.svg']]) {
  copyFileSync(new URL(from, root), new URL(to, out));
}
