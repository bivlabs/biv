---
name: backend-build
description: "Pick when building or changing the server side of a product: stored data and changes to it, API endpoints, sign-in and permissions, background jobs, checked through the real endpoint. Not for work with no server side: use code-craft."
---

# Backend build

Use this for work behind an API: endpoints, the rules they apply, stored data, sign-in and jobs. The general rules for changing code still come from code-craft.

## 1. Start small

- In an existing project, find the framework, the database and how the code reaches it, the migration tool, the sign-in library and how settings and secrets load. Follow one endpoint from route to storage and back, and copy its shape.
- For a new product, take the stack and storage from the study in the brief. Without one, pick the simplest that fits the stated size and say which in one line.
- No queues, caches or extra services unless a stated need calls for them.

## 2. Edge, core, storage

Keep three jobs apart, whatever the project calls them:

- **Edge** (route, handler): validate input against a schema, check who is calling, call the core, turn the result into a response. No business rules here.
- **Core** (service): the rules, with plain inputs and outputs, easy to test.
- **Storage** (repository, queries): reads, writes and transactions; no business decisions.

Contract rules:

- One error shape and consistent status codes everywhere. Lists are paged; every query and payload has a limit.
- A response shape others use is a promise: add fields freely, rename or remove only with a plan for old callers.
- A retried write does no harm twice: a unique constraint or a request key.

Data rules:

- Constraints live in the database (not null, unique, foreign keys); checks in code alone race.
- Only parameterized queries. Load related rows in one query, not one query per row.
- Multi-step writes share one short transaction.
- One migration per change, reversible when the tool allows; never edit one that has already run. On a big table, add the column first and tighten it after the backfill.
- Before a migration or script changes existing data, make a copy that can be restored and say where it is; with the copy in place, go ahead. Only when no copy is possible is it a step that cannot be undone: then ask the person once, saying what could be lost.

## 3. Sign-in, effects and the real endpoint

- Check who the caller is at the edge and whether they own the record in the core. A missing ownership check is the most common serious bug.
- Passwords use the project's slow hash. Tokens, passwords and personal data never reach logs. Secrets come from settings or the environment, never from code; a missing secret stops with a clear error.
- Emails, webhooks and other outward effects go out after the transaction commits. A job can run twice safely and records progress so a crash can resume.
- Tests cover the core rules, and each new route gets one test through the real endpoint, against a real database when the project has one.
- Start the server in the background, call the route the way a client would and read the real response. Run new migrations forward and back. Stop the server when done.
- A stand-in or simulated result is labeled as one and never reported as real.

## Pitfalls

- Business rules leaking into handlers or SQL.
- Trusting an ID from the client without an ownership check.
- Catching a database error and returning success.
- A migration that locks a big table while it runs.
