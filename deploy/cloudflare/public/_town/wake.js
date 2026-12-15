// Wakes the town on a click, then reloads into it. Only a click wakes it: that keeps bots from paying for it.
const button = document.getElementById('wake');
const news = document.getElementById('news');

button?.addEventListener('click', async () => {
  button.disabled = true;
  news.textContent = 'Waking the town…';
  try {
    const response = await fetch('/_town/wake', { method: 'POST' });
    if (response.ok) {
      news.textContent = 'Awake. Opening the town…';
      location.reload();
      return;
    }
    const body = await response.json().catch(() => ({}));
    news.textContent = response.status === 429
      ? `The town has used up its waking hours this month. It can be woken again from ${new Date(body.resumes).toLocaleDateString()}.`
      : 'The town would not wake. Try again in a minute.';
  } catch {
    news.textContent = 'Could not reach the town. Check your connection and try again.';
  }
  button.disabled = false;
});
