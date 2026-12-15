// The page a visitor sees while the town sleeps. Its script and styles are static files in public/_town/,
// so the page can forbid inline code.

const escape = (text: string) => text.replace(/[&<>"]/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' })[c]!);

/** `resumes` is set when this month's waking hours are used up. */
export function sleepingPage(resumes: string | null): string {
  const tired = resumes !== null;
  return `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Undo Town is asleep</title>
<meta name="description" content="A pixel town in a real Postgres database, where one click undoes any change. Wake it up and try.">
<link rel="icon" href="/_town/icon.svg">
<link rel="stylesheet" href="/_town/wake.css">
<script src="/_town/wake.js" defer></script>
</head>
<body>
<main>
  <h1>Undo Town</h1>
  <p class="lede">A small pixel town that lives in a real Postgres database, with every change to it on record.
  Do something terrible to it, and one click on <strong>Undo</strong> puts it right.</p>
  <video src="/_town/undo.mp4" poster="/_town/oops.png" autoplay muted loop playsinline
    aria-label="The big red button runs DELETE FROM buildings and the town falls down. One click on Undo brings every house back."></video>
  ${tired
    ? `<p class="asleep" data-resumes="${escape(resumes)}">The town has been awake for all its hours this month and is resting until the 1st.
  The clip above shows what it does.</p>`
    : `<p>The town sleeps when nobody is visiting. Waking it takes a few seconds, and everyone who visits while it is
  awake shares the same town. It starts afresh every half hour.</p>
  <button id="wake" type="button">Wake the town</button>
  <p id="news" role="status"></p>`}
  <p class="links"><a href="https://github.com/johndoto/undo-town">The code on GitHub</a></p>
</main>
</body>
</html>
`;
}
