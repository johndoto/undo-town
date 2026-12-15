// In public mode the recorder ends a live stream after a while with a "bye", so
// that pages left open with nobody looking don't keep their place for ever (there
// are only so many). whenSomebodyIsThere decides when to open the next one: at
// once if somebody has used the page lately, and otherwise as soon as somebody
// touches it or comes back to the tab. Locally no stream ever says bye.
//
// While a page dozes like that, or its tab is hidden, it asks the recorder for
// nothing by itself: no timeline every few seconds, no checks for a fresh town,
// no loading the next town after a fresh start. Each of those would wake the
// townsfolk, or keep the small public container from sleeping, for nobody.
// away() says when that is; whatever needs the recorder then waits for
// whenSomebodyIsThere.

const SIGNS = ['pointerdown', 'pointermove', 'keydown', 'wheel', 'touchstart', 'focus'];

let lastSeen = Date.now();
if (globalThis.document && globalThis.addEventListener) {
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

let dozing = false;

// dozeOff is for a stream the recorder ended with its bye: unless somebody used
// the page lately, the page dozes until somebody is there, and then calls then
// (which opens the next stream).
export function dozeOff(then, lately) {
  dozing = true;
  whenSomebodyIsThere(() => {
    dozing = false;
    then();
  }, lately);
}

// away says that nobody is there: the page is dozing, or its tab is hidden.
export function away() {
  return dozing || Boolean(globalThis.document?.hidden);
}

export const DOZING = 'Dozing. Move the mouse to watch live.';
