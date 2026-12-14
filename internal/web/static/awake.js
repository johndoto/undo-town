// In public mode the recorder ends a live stream after a while with a "bye", so
// that pages left open with nobody looking don't keep their place for ever (there
// are only so many). whenSomebodyIsThere decides when to open the next one: at
// once if somebody has used the page lately, and otherwise as soon as somebody
// touches it or comes back to the tab. Locally no stream ever says bye.

const SIGNS = ['pointerdown', 'pointermove', 'keydown', 'wheel', 'touchstart', 'focus'];

let lastSeen = Date.now();
if (globalThis.document) {
  for (const e of SIGNS) addEventListener(e, () => (lastSeen = Date.now()), { passive: true, capture: true });
}

// lately: how recently the page must have been used to count as watched.
export function whenSomebodyIsThere(then, lately) {
  if (!document.hidden && Date.now() - lastSeen < lately) {
    then();
    return;
  }
  const wake = () => {
    if (document.hidden) return;
    for (const e of SIGNS) removeEventListener(e, wake, true);
    document.removeEventListener('visibilitychange', wake);
    then();
  };
  for (const e of SIGNS) addEventListener(e, wake, { passive: true, capture: true });
  document.addEventListener('visibilitychange', wake);
}

export const DOZING = 'Dozing. Move the mouse to watch live.';
