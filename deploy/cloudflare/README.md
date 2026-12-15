# Undo Town on Cloudflare

This folder puts the [public demo](../../README.md#run-it-as-a-public-demo) on
<https://undo-town.johndoto.com>: the one-container image from `Dockerfile.demo`, in public mode, behind a
small Cloudflare Worker.

```
visitor ──► undo-town.johndoto.com ──► Worker ──► the Town Durable Object ──► the container
                                                  (one for everybody: is the town awake,
                                                   and how long has it been awake this month)
```

- **One town for everybody.** Every visitor reaches the same Durable Object, named `town`, and through it the
  same container. `max_instances: 1` means a second one can never start.
- **Woken by a click, never by a request.** While the town sleeps, the Worker answers by itself: people get a
  page with the clip and a **Wake the town** button, scripts get a `503`. Only a `POST /_town/wake` from a page
  on this site (the browser's `Sec-Fetch-Site`, or `Origin`) starts the container, so bots and forgotten tabs
  can't keep it awake.
- **Asleep after six minutes of nothing.** A page left open closes its live stream after `STREAM_IDLE` (5
  minutes); a minute after the last request the container stops. Its disk is thrown away, so the next wake is a
  fresh town, and nothing is kept between visits.
- **A monthly allowance.** The Durable Object adds up the time the container is awake each month (UTC). Once it
  reaches `AWAKE_HOURS_PER_MONTH` (20), the container is stopped and the page says the town is resting until the
  1st. On the `basic` instance (¼ vCPU, 1 GiB, 4 GB disk), 20 hours is 20 GiB-hours of memory, inside the 25 that
  Workers Paid includes each month, so the town shouldn't cost more than the plan.
- **No internet from the container.** `enableInternet` is off; the town needs nothing from outside.

| File | What it does |
| --- | --- |
| `src/index.ts` | The Worker and the `Town` Durable Object: routing, waking, the allowance |
| `src/plan.ts` | The decisions, with no Cloudflare in them, tested by `tests/plan.test.ts` |
| `src/pages.ts` | The sleeping page |
| `public/_town/` | Its script and styles. `npm run media` copies the clip, its poster and the icon in from `docs/` |
| `scripts/smoke.mjs` | Checks a running Worker from outside, and wakes the town unless told not to |
| `wrangler.jsonc` | The Worker, its container, the domain and the allowance |

## Deploying

A merge to `main` that touches the town or this folder deploys by itself
([`.github/workflows/cloudflare.yml`](../../.github/workflows/cloudflare.yml)). Pull requests are tested first,
with no secrets: the workflow runs the Worker and the real container on Linux, wakes the town and strikes a
disaster through the Worker.

The deploy job reads `CLOUDFLARE_API_TOKEN` and `CLOUDFLARE_ACCOUNT_ID` from the GitHub environment
`production`, which only `main` may use. Afterwards it checks the live site without waking it. Cloudflare's
bot protection may challenge GitHub's runners instead of letting the check through; the check then says so
and passes (`--allow-challenge`), and the deploy still counts.

**By hand**, from this folder, with Docker running:

```
npm ci
npm run login     # once: signs Wrangler in to your Cloudflare account in the browser
npm run deploy    # builds the image, uploads it, and sets up the Worker and the domain
npm run smoke -- --base https://undo-town.johndoto.com --asleep-only
```

The first deploy creates `undo-town.johndoto.com` (its DNS record and certificate) by itself, because
`johndoto.com` is on the same Cloudflare account.

## Locally

`npm test` and `npm run typecheck` run anywhere. `npm run dev` runs the Worker and the container together, but
Wrangler can only run containers on Linux or macOS (or WSL), not on Windows. `npm run check` builds everything a
deploy would, without deploying.

## Changing things

- **The allowance:** `AWAKE_HOURS_PER_MONTH` in `wrangler.jsonc`.
- **How soon it sleeps:** `sleepAfter` in `src/index.ts`, with `STREAM_IDLE` a minute shorter.
- **What the town allows:** the environment variables in `envVars` (see the main README's table).
