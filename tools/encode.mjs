// Turns frames from the browser's screencast into a GIF and an MP4 with ffmpeg.
// Shared by clip.mjs and flowclip.mjs. Set FFMPEG to the path of ffmpeg if it isn't
// on the PATH.
import { spawnSync } from 'node:child_process';
import { writeFileSync } from 'node:fs';
import { join } from 'node:path';

// screencast starts recording every frame the page paints, with its time, into folder.
// It returns the list of frames, which grows until stop() is called.
export async function screencast(page, folder) {
  const shots = [];
  page.on('Page.screencastFrame', ({ data, metadata, sessionId }) => {
    const file = join(folder, `f${String(shots.length).padStart(5, '0')}.png`);
    writeFileSync(file, Buffer.from(data, 'base64'));
    shots.push({ file, at: metadata.timestamp });
    page.call('Page.screencastFrameAck', { sessionId }).catch(() => {});
  });
  await page.call('Page.startScreencast', { format: 'png', everyNthFrame: 1 });
  return shots;
}

// encode writes gif (and mp4, if given). Each frame lasts until the next one came.
export function encode({ shots, folder, gif, mp4, width, gifWidth = 960, fps = 15 }) {
  if (shots.length < 20) throw new Error(`only ${shots.length} frames came`);
  const list = shots.map((s, i) => `file '${s.file.replaceAll('\\', '/')}'\nduration ${((shots[i + 1]?.at ?? s.at + 0.5) - s.at).toFixed(4)}`);
  list.push(`file '${shots.at(-1).file.replaceAll('\\', '/')}'`);
  writeFileSync(join(folder, 'list.txt'), list.join('\n'));
  const run = (...a) => {
    const r = spawnSync(process.env.FFMPEG || 'ffmpeg', ['-hide_banner', '-loglevel', 'error', '-y', '-f', 'concat', '-safe', '0', '-i', join(folder, 'list.txt'), ...a], { stdio: 'inherit', windowsHide: true });
    if (r.status !== 0) throw new Error(`ffmpeg failed${r.error ? `: ${r.error.message}` : ''}`);
  };
  const scaled = `scale=${gifWidth}:-2:flags=lanczos`;
  run('-vf', `fps=${fps},${scaled},split[a][b];[a]palettegen=max_colors=192:stats_mode=full[p];[b][p]paletteuse=dither=bayer:bayer_scale=5`, '-loop', '0', gif);
  if (mp4) run('-vf', `fps=30,scale=${width}:-2:flags=lanczos,format=yuv420p`, '-c:v', 'libx264', '-crf', '20', '-preset', 'slow', '-movflags', '+faststart', '-an', mp4);
  return `${shots.length} frames over ${(shots.at(-1).at - shots[0].at).toFixed(1)} s`;
}
