# Plans in the app, grouping, and workers spawning sub-workers

Status: proposal. Nothing here is implemented. Written 2026-12-11 at the
user's ask: how should the integration work better — plans in the UI so the
coordinator drafts a plan the user reviews before any worker starts, work
grouped under a plan as a tree (plan > workers > sub-workers), and whether a
worker may schedule its own sub-workers. Revised 2026-12-11 after the user's
answers to the five decisions, and revised again after the user's
follow-up answers (completion-review loop, app-primary close/complete,
branch-name corroboration kept) and a second adversarial review (see
"User decisions" and "Adversarial review" below).

The motivating thread is Jira LWLP-7108 ("cumulative:konflux_import times
out on every CT pipeline since 12-04", a Konflux pnc-import Release stuck in
`releasing`). It started as one diagnosis worker and grew into follow-up
work in three repositories: `balor-fianna` (the pipeline and the !3959
pin), `konflux-release-data` (the stage's distribution-target rules) and
`lightwell-konflux-orchestrator` (the release path that creates the
Release). Today each of those handoffs is a separate ledger entry with no
shared identity: the app cannot show "these three belong to LWLP-7108", the
plan that does exist needs its size fixed up front, and nothing a worker
learns mid-task can turn into a tracked follow-up worker without a
round-trip through the coordinator and the user.

## User decisions (2026-12-11)

| # | Decision |
| --- | --- |
| D1 | Workers may **request** sub-workers; a coordinator (default) or the user approves. As recommended. |
| D1b (follow-up decisions, answered) | Complete/close are **app-primary**: a decision to-do in the app is the record; chat approval via `--note` is still allowed and marks the same to-do answered. The completion push is a **completion review** (per-worker summary), not a bare notice; answers: Close it / More is needed (free text, plan reopens) / Discuss with the question text required. The doorbell push is **kept** (precedent: one `NotifyPlan` push per settling today) and the Discuss question text is **required** (precedent: the answer relay carries the user's words; a bare option carries nothing). Both confirmed against the code, see the completion-review section. |
| D2 | The coordinator may also release *low-risk* drafts (research-purpose, branch-corroborated). "Low-risk" is defined precisely in §1; every other draft is user-only. |
| D3 | Keep size, let it grow if useful — but size must be justified or made optional/advisory. Plans need **statuses**: plans that are not yet closed (work still moving, e.g. not landed or propagated) must be visible as such. A plan completes, the user confirms, cleanup happens, the plan is wrapped up. See §2. |
| D4 | The user did not follow the topic/plan distinction. Question: wouldn't growth, status and closing fit a plan? Is a topic really just a filter, and should filtering be the general mechanism, with "plan" one thing you can filter on? Answered in §2 with a comparison; the separate topic concept is dropped in favor of plans + general filters. |
| D5 | Phase order is fine. **Every phase gets explicit adversarial review**: reviewer subagents with fresh context looking for inconsistencies, incompatibilities, maintenance burden and shared logic that should be pulled out. Done now on this revision (see "Adversarial review of this proposal"). |
| D6 (2026-12-11, after round-3 review) | The `size` → `target` rename and the `plan_full` removal move to **Phase 2**, landing with the plan statuses that replace settling by size. Phase 1 is purely additive. |

## What exists today (checked against the code)

- Plans (`internal/ledger/plan.go`, `internal/server/plan.go`,
  `POST/GET /api/plans`, `comebye plan create|show|list`): a plan is `{id,
  title, size, outcome}`. `size` (1 to 20) is fixed at creation and is how
  many workers the change takes; `handoff --plan ID` joins a worker (an
  existing worker for the same host/repo/branch joins too), and handing off
  a member beyond `size` is refused with `plan_full`. A plan settles when
  `size` members exist and none is pending: `done`, or `partial` if any
  failed; settling pushes the user once (kind `plan`) and queues a notice to
  the creator. A member that works again after settling shows as
  `followup` / `working` / `landing`; it does not reopen the plan.
- `--after` (`handoff --plan P --after STEP ...`): a queued handoff is a
  `waiting` entry that the hub starts when every step it waits for has
  reported with `comebye report` (not merely gone idle), injecting the
  earlier steps' reports, fenced, after the brief in the worker's prompt
  (8 kB each, 24 kB total). `waiting` counts as a pending member, so the
  plan cannot settle before queued steps run. At most 8 steps, ids or
  branches, and `--after` needs a plan.
- Decision sets with a `set.plan` (`comebye todo set create`, api.md
  `POST /api/todos` with `set`): a to-do decision card can carry a plan id;
  the plan's handoffs queue until the user presses Submit, and fail if the
  set is dropped unanswered. **This is the existing "review before start"
  pattern** and this proposal reuses it rather than inventing a second one.
- The app shows plans as cards above the worker list
  (`web/app.js` `renderPlans`): title, state chip, member list with outcome
  and follow-up hints, dismiss per browser. The board and the ledger show
  plan membership as a note ("plan p…"), not as a tree.
- Workers never hand off. "Only the coordinator hands off" is a playbook
  convention, not a server refusal today (agent-comms.md, "What was true at
  df2f509"); the send guard, side/scope checks and the worker cap apply to
  any caller equally, and a worker's `--allowedTools` (claude) only permits
  `comebye report`/`read`/`whoami`.

## 1. Plans from the UI: a draft you review, then release

### The shape

Add a plan state `draft` ahead of `open`:

```
draft --(release; see who may release)--> open --(lifecycle, §2)--> ...
draft --(user drops it)-----------------> dropped (terminal, nothing ran)
```

A draft is a plan plus its pre-registered handoffs, all in `waiting`, none
started. The flow:

1. The coordinator (or the user, in the app) starts a draft:
   `POST /api/plans {title, draft: true}` / `comebye plan draft --file
   plan.json`. The body lists the steps: for each, host, repo, branch,
   base, kind/model, purpose, brief, `after`, and a one-line "what and
   why" for the reviewer. **Draft steps are sub-records on the plan, not
   ledger entries** — no worktree, no branch reservation, no `waiting`
   row, nothing in the board or the sweep. Steps are validated (host
   known, branch valid, repo absolute, brief size) but create nothing
   outside the plan record until release. Only at release are real
   `waiting` entries created, in one atomic ledger write (see below).
2. The reviewer (the user, or the coordinator for a low-risk draft — see
   below) reviews in the app: a plan card in state `draft` opens a review
   screen listing the steps in order, each with its repo, branch, base,
   brief (editable), and waits. The reviewer can reorder, edit briefs,
   drop steps, add steps, and choose the base branch per step. Dropping
   the whole draft asks first, like dropping a to-do.
3. **Release** turns every draft step into a real `waiting` entry through
   the same path `handoff --after` uses today (`queueHandoff`), with the
   reports of completed predecessors injected as today. Release is **not**
   a privileged bypass: for each step, the release executor re-runs the
   exact pipeline `handleHandoff` runs — the send guard (`checkSend`; a
   `needs_approval` park goes to the user, not the coordinator), the
   side/scope checks (`checkStart`), the repository worker cap (`overCap`;
   over cap the step is held with a note, not started), and one-worker-
   per-branch (`branch_in_use` — a step whose branch is already in use is
   held with a warning, never silently blocked). Release and step
   creation happen in one ledger transaction; a guard failure holds that
   step, it never starts it. Draft steps are not `waiting` entries before
   release, so unreleased drafts can never be picked up by `releaseQueued`
   and reserve no branches. From there the existing machinery runs
   unchanged: `waiting` → `running` → `finished`. Settling is governed by
   the plan status lifecycle in §2.

Editing after release is ordinary work: cancel a queued step
(`comebye release --cancel` semantics), attach a new member, or grow the
plan (§2).

### Who may release (D2)

Releasing starts real workers, so the default is unchanged: **release is
the user's**. D2 carves out exactly one exception, defined here so it is
checkable, not vibes:

A draft is **low-risk** if **every** step satisfies **all** of:

- the step's `purpose` is one of `research`, `review`, `spike`, `poc`,
  `eval`, `test` — i.e. `DisposablePurposes` **except `plan`** (a plan
  member that is itself a plan file is not low-risk; the omission is
  deliberate) — **and** the step's branch matches the disposable prefix
  rule (`research/`, `investigate/`, `review/`, `audit/`, `spike/`,
  `poc/`, `proto/`, `eval/`, `test/`, `smoke/`) or the entry carries no
  base other than the repository's default branch; the declared purpose
  must be corroborated by an objective marker (the branch), never
  self-certifying;
- no step's `brief` trips the send guard (`needs_approval`), now or
  after any edit made in review;
- `base`, when set, is the repository's default branch (no stacked
  branches started automatically);
- total steps ≤ 4, and no step asks for `--loop`. (A released low-risk
  plan that later grows past 4 members is not re-gated; growth beyond
  the advisory target follows §2's grow path, not this gate.)

Enforcement note: an earlier draft of this section had an OR-branch for
"read-only repositories" with no enforcement story; it is dropped. If a
mechanically enforced read-only repo mode is ever built (no push
credentials for the remote issued to agents, host-enforced), it may be
re-added then. Until it exists, low-risk rests only on the purpose +
branch-prefix + default-base + guard predicates above, which the hub can
check without trusting the coordinator.

Everything else — any mergeable branch, any non-default base, any send
guard trigger, any `plan`-purpose step, any step over the cap — is
user-only, and an attempted coordinator release of a non-low-risk draft
is `403 not_low_risk` with the failing step named. Widening "low-risk"
is a user-only settings change; agents cannot touch it.

The user's review screen still shows low-risk drafts (nothing is hidden);
the coordinator release just means the user doesn't have to tap for the
safe ones.

### Where the user's request starts

Two entry points, both landing in the same draft:

- **Coordinator-drafted** (the common case): the user asks in chat; the
  coordinator drafts the plan and files it as a draft. It shows up in the
  To do panel and on the board as a `plan draft` card. If the draft is
  low-risk, the coordinator may release it directly (and says so); the
  card then appears as a normal running plan.
- **User-started from the app**: a "New plan…" button creates an empty
  draft with the user's one-line request as the title; the hub queues a
  fixed notice to the coordinator to fill it in. The coordinator drafts
  the steps; the user (or, if low-risk, the coordinator) releases.

### Why reuse `--after`/`waiting` and decision sets

- `waiting` entries already carry everything a queued handoff needs and
  already count as pending members so the plan cannot settle early.
  Draft steps are `waiting` entries on a plan in state `draft`; release is
  a state flip plus per-step validation, not a new queue.
- Report injection of predecessors is exactly the context a dependent
  step needs and is already trusted.
- A decision set with `set.plan` already holds a plan's handoffs hostage
  to a user's Submit. A draft plan is the same idea generalized from "a
  review with questions" to "a review of the work itself". The review
  screen can be a decision set when the plan wants explicit choices
  (base branch, one-way decisions), or a plain plan review when it does
  not. One mechanism, two densities.

### What this is not

Not the backlog/approval flow from lifecycle.md (`backlog approve`, still
planned). That is a general work-item tracker; this is the concrete,
shipping-shaped subset: a plan whose steps are real handoffs with real
briefs, reviewed as a diff of intent, released as one.

## 2. Grouping: plan > workers > sub-workers, plan size, and plan status

### What `size` was for, and the honest answer

`size` exists for one reason: a plan must settle (push the user) when its
last member finishes, and at creation time the coordinator names how many
members "the change takes". Without it, the first finished member would
settle the plan. It was never a capacity limit on work — it is a **settle
condition**, i.e. a guess about the future, frozen at creation, enforced
with `plan_full`.

It is the wrong shape for real work, which grows (LWLP-7108). The user is
right to question it. Options, and the call:

- Keep size mandatory: wrong; forces a false up-front commitment and
  blocks legitimate growth.
- Drop size entirely: settling then needs another trigger (explicit
  close), which pushes a duty onto the user forever. Acceptable as an
  *unsized* plan, but not as the only mode.
- **Make size optional and advisory (the call):** `size` may be omitted.
  When present it is a **target, not a gate**: exceeding it never refuses
  a handoff; it prompts the coordinator to confirm with the user that the
  plan grew ("this plan was sized 2, now has 4 members — still one
  change?") — one line in the plan's event log, no blocking. Settling no
  longer depends on size at all (see the status lifecycle below). The
  `plan_full` refusal is removed. `comebye plan show` prints members vs
  target (`4 members, target 3`), and the plan card shows the same.
- `plan grow ID --target N` (coordinator, user OK relayed, or user)
  stays, as the explicit "yes, this grew" action, and `plan attach PLAN
  --entry ENTRY|BRANCH` attaches an existing handoff (like the LWLP-7108
  diagnosis worker). Attach changes no execution — it is a grouping
  edge. Attach into a `complete` or `closed` plan is refused with
  `409 plan_closed`; reopening to `open` is required first. Attach into a
  `draft` is refused with `409 plan_draft` (edit the draft instead).
- Removing the `plan_full` refusal is a **breaking API change** and is
  landed together with the `size` → `target` rename in one phase, with
  `docs/api.md` updated in the same commit; the intermediate state never
  ships where clients see a doubled member limit without the rename. A
  draft step whose branch is already in use is allowed (it is a
  reservation, held silently nowhere — the review screen shows the
  conflict so the reviewer decides).

### The plan status lifecycle (D3)

The user asked that "not yet closed" plans be visible as such — work may
be finished but not landed, not propagated, not cleaned up — and that
there be a definite wrap-up once the user agrees the plan is complete.
That is a lifecycle, not a boolean:

```
draft -> open -> complete -> closed
          ^         |
          +---------+   (More is needed -> open; Discuss stays complete)
```
(`partial` is a *result*, like `done`; the lifecycle continues from
either.)

- **open**: work is moving. Some member is `waiting`/`running`/`landing`,
  or a member is finished but the plan has not been declared complete.
  (Finished-but-not-landed members keep the plan open: landing and CI
  propagation are part of "moving through the system".)
- **complete**: *proposed* when every member is terminal (reported; a
  member removed unfinished counts as failed). When the candidate first
  fires for a generation, the hub does two things, once:
  1. files a **completion review** as a decision to-do in the app — the
     record of the decision (see "The completion review loop" below);
  2. pushes the user a doorbell line (kind `plan`) with the to-do link.
  The user taps one of the review's answers in the app. The coordinator
  may also record the user's answer given in chat (`comebye plan
  complete ID --note "<user's words>"`); that answers the same to-do,
  in the same transaction, with the note as its record. The app item,
  not the coordinator's say-so, is the source of truth — but chat words
  and the app tap are equal authority: either answers the to-do. What the user sees, in plain words, on each path:
  - **In the app:** a To do item "Plan ready to finish: <title>" with a
    per-worker summary (see below) and the buttons **Close it** /
    **More is needed…** / **Discuss**. Tapping Close it closes the plan
    (the wrap-up runs); tapping More is needed opens a free-text box;
    tapping Discuss posts the question into a thread with the
    coordinator.
  - **In the app, initiated from the plan card:** the same completion
    review is one tap away from the plan card ("Review completion…").
  - **In chat:** the user says e.g. "looks good, close it". The
    coordinator runs `comebye plan complete ID --note "looks good, close
    it"`; the hub answers the open review to-do in the same transaction
    and the plan closes exactly as if the button had been tapped. If no
    review to-do is open (e.g. the plan is already complete because the
    app review was answered silently), the coordinator's words are
    recorded and the app item is the record — there is no path that
    changes state without the to-do. If none can be found, the
    coordinator files the review first (`comebye plan review ID`) and
    answers it; it is never silently bypassed.
- **closed**: the user confirms in the app (the review's Close it) or in
  chat (coordinator relays the words with `--note`; the app item is
  still the record). Closing is refused with `409 member_active` if any
  member is running or landing. Closed-plan members that are still marked stay visible in the
  sweep / ready-to-remove views until confirmed or removed — closing a
  plan never hides a removal that needs the user. On close the hub runs
  the wrap-up, in order:
  1. Any still-marked member sessions go through the normal mark/sweep
     path — the close does **not** remove anything by itself; it lists
     them in the card with their checks, and the user confirms removals
     as usual (the existing per-session confirmation is unchanged).
  2. Any `ready_to_remove` member not yet confirmed is surfaced with its
     warnings; nothing is auto-removed by a plan close.
  3. Stale remote branches of members whose work landed are filed as a
     to-do for the user (or checked by the existing sweep-loop branch
     cleanup, which deletes provably stale branches and keeps restore
     refs). A list buried in a closed plan's record would never be
     acted on; it goes where the user works items.
  4. The plan card collapses to a one-line summary ("closed: LWLP-7108,
     3 members, all landed") kept in the ledger with its history; the
     app hides it behind "Closed plans".

### The completion review loop (D2)

The review fires when the last member terminates. It is not "plan done" —
it is a review the user answers, and the answer drives the plan's next
state. Three rules make it implementable on the existing to-do
machinery, and are part of the spec, not implementation detail:

- **The candidate is a persisted generation, not a view flag.** The
  `Plan` record carries `candidate_generation` (bumped by any member
  moving out of terminal — including a retry — and by `reopen`), plus
  `candidate_fired_at` and `candidate_todo_id`. The review is filed only
  when a generation that produced a candidate goes fully terminal again:
  never on the poll right after a reopen with no intervening
  pending→terminal transition. The to-do id is the idempotency key.
- **The review is a plain decision to-do with a fixed answer grammar,
  and the hub — not the coordinator — owns the state transition.** The
  item's question is "Plan ready to finish: <title>" and its options are
  exactly `Close it`, `More is needed`, `Discuss`. The answer body must
  equal one of those labels exactly; anything else is treated as "More
  is needed" with the free text as the body (the user's words). The hub
  performs `complete -> closed` / `complete -> open` / no-op (Discuss)
  in the same ledger transaction that marks the to-do answered —
  one writer, one arbitration point. The coordinator relays a chat
  decision by `comebye plan complete|reopen ID --note "<user's words>"`,
  which answers the same open to-do through the same transaction; if the
  to-do is already answered, the command is a no-op returning the
  resulting state (idempotent on plan id + generation).
- **Only the winner of the transition runs the effects.** Close/complete/
  reopen are idempotent on `(plan id, candidate_generation)`; the
  loser finds the to-do answered at the same generation and returns
  without re-running the wrap-up. A `Close it` is refused with
  `409 member_active` naming any non-terminal member (re-checked in the
  transaction); a member going back to work (follow-up, landing) after
  the candidate fired is legal, and the close refuses until it is
  terminal again — a fresh candidate fires then.

Content of the review (the to-do carries the payload; the push carries a
doorbell line and the to-do link):

- the plan title and its outcome so far (`done`/`partial`);
- **one line per member**: repository, branch, outcome (finished ok /
  failed / removed unfinished), purpose, and links — the report
  (`comebye read ID --report`) and any Pages published for the member.
  The summary is structured member facts, marked as data; worker-written
  prose is never pasted in. Links are rendered as un-tappable text in
  the to-do body or validated as http(s) (the to-do link rules in
  api.md already enforce this).
- the coordinator's optional prose ("all three landed after the pin"),
  recorded via `complete --note` or set in the review when the
  coordinator declares it, capped at ~500 chars and reduced to plain
  text like any agent-written text that reaches a phone.
- the cleanup preview: how many members are marked, how many branches
  look stale, what the wrap-up will ask for.

Delivery: **one human-facing artifact — the to-do — plus the board line.**
The doorbell push (kind `plan`), if `-notify-kinds` includes `plan`,
carries the same generation key so it goes out once per candidate; when
the to-do is answered, the push is marked stale in the app's push list.
There is no third artifact; the creator's completion callback stays as
today (it targets the coordinator, the user gets the to-do).
**Why the push stays (D1, confirmed against the code):** the hub already
pushes exactly once per plan settling via `planPush` →
`Dispatcher.NotifyPlan` (`internal/server/plan.go`, `internal/state/
notify.go`) with its own throttle key `plan/<id>` and no per-agent holds.
One push per completion candidate is the same pattern retitled — a
doorbell for the review — not a new notification mode; dropping it would
make a finished plan silent until someone looked at the app.

The three answers, and what each does:

1. **Close it** — terminal. The plan goes `complete -> closed`; the
   wrap-up (above) runs, executed by exactly one writer (see above). On
   a plan still at `complete_candidate`, this first records `complete`
   and then closes in one action — the button's label says what happens
   ("Close plan and finish it") when the plan is not yet complete.
2. **More is needed…** — free text ("also check the spark-network-common
   CT", "the konflux-release-data change needs a rebase onto main"). The
   plan goes **`complete -> open`** in the same transaction that answers
   the to-do: a `reopened` event is recorded with the user's words,
   `candidate_generation` is bumped and `complete_candidate` cleared —
   nothing re-arms until a member moves pending -> terminal again. The
   free text is relayed to the coordinator as a normal to-do answer. The
   coordinator turns it into new handoffs on the existing members (the
   member goes back to `running`) and/or new members grown via
   `plan grow` / attach. When the new work terminates, a fresh candidate,
   a fresh review, and a fresh push/to-do fire.
3. **Discuss** — the answer body is the user's question, required; the
   to-do closes with it as the record; the words are relayed to the
   coordinator (into its chat, via the ordinary to-do relay); the plan
   stays `complete`.
   **Why the question text is required (D2, confirmed against the
   code):** the answer relay (`internal/server/relay.go`) types the
   user's words, labelled as the user's, into the waiting agent's pane;
   a bare option label with no body would be the only answer carrying
   nothing to relay, and the coordinator would have to ask anyway. The
   question text is the relay payload. If the discussion produces new work, the
   coordinator reopens the plan with `comebye plan reopen ID --note
   "<the user's words or what was decided>"` — same write path as
   "More is needed", for decisions made in chat. A plan parked in
   `complete` with its review answered shows on the board as "plan
   awaiting completion discussion" and is nudged once after 7 days; an
   answered review never re-fires by itself.

Interaction with retrying a failed member: retrying a member (handing
it off again) is a member moving out of terminal — it bumps
`candidate_generation` and **supersedes any open completion review**
(the hub answers the open review to-do with a fixed note: "superseded by
new work"). The candidate re-arms only when the retry terminates, and a
fresh review is filed then.

```
complete_candidate --(hub)--> completion review filed (to-do) + doorbell push
complete           --(user taps Close it / coordinator relays --note)--> closed
complete           --(user taps More is needed / coordinator reopen --note)--> open
complete           --(user taps Discuss; question recorded; plan stays complete)
open               --(new work terminates)--> complete_candidate (new generation)
```

The to-do is the single source of truth for the decision; the push is a
doorbell. If the push is dismissed or missed, the to-do and the board
still show the plan awaiting review; if the to-do is answered, the push
is stale and is marked as such where pushes are listed.

- **dropped**: a draft dropped before release. The steps are sub-records
  on the plan (§1); dropping deletes them in one ledger write — there are
  no entries to cancel, no branch reservations to free, and the plan can
  never reach `complete_candidate`. `dropped` is excluded from settling
  and from member outcome math entirely, is a terminal state, and is
  pruned by `MaxPlans` (new pruning rule in Phase 2, round 3).

Partial plans: `partial` remains the outcome when a member failed. A
`partial` plan can still be declared `complete` (the user looked, the
failure is understood, cleanup is wanted) or stay open while the failed
member is retried — exactly today's behavior, now with an explicit
wrap-up at the end.

How this ties into mark/sweep/removal: none of those change semantics.
The plan is the *grouping lens and the wrap-up checklist*; marking,
sweeping and removing remain per-session, user-confirmed. What the plan
adds is (a) visibility — an open plan with finished members is the
"work not yet landed/propagated" signal the user asked for, on the board
and in `comebye board` / `comebye plan list --open`; (b) a single
cleanup checklist at close, so wrap-up is one review instead of N; (c) a
place for `partial` to be acknowledged rather than linger.

### Topics vs plans: the honest comparison (D4)

The user asked the right question — isn't a plan's grouping just a
filter, and is a separate "topic" concept pulling its weight? Short
answer: **no, and no.** Plans already carry growth, status and closing
after D3/D2; a topic would be a plan with the lifecycle removed. And
filtering is a general mechanism that should not be plan-specific.
Comparison:

| | Plan | Topic (as proposed) | A filter (Jira key, label, branch prefix) |
| --- | --- | --- | --- |
| Lifecycle (draft→open→complete→closed) | Yes | No | No |
| Members, size target, settling push | Yes | No | No |
| Cleanup checklist at close | Yes | No | No |
| Groups unrelated repos under one change | Yes | Yes | Yes (by convention) |
| Survives after the work is done | Closed/kept as record | Forever | Forever, as long as the key is on the entry |
| Needs new state, new records, new API | Yes (already exists) | Yes (new record + chip) | No — an entry field + a list filter |

So: **topics are dropped as a separate concept.** What survives is the
general mechanism, of which plan membership is one instance:

- Every ledger entry already carries `branch`, `purpose`, `plan_id`,
  `after`, host and repo. Add one free-text, optional **`label`**
  (default: derived from a Jira key **in the branch name only** by regex,
  e.g. `LWLP-7108`; never parsed from the brief, which is agent-written;
  the derivation is echoed in the handoff output and in the ledger view
  so it can be corrected; overridable with `--label`). One field, one
  chip, no lifecycle; per-entry, never inherited silently by children.
- The app and `comebye ledger` gain a **filter bar**: by plan, by label,
  by Jira key (label is the Jira key in practice), by repository, by
  purpose. Filtering is the general tool; "plan" is one filter value, not
  a separate grouping implementation. The tree view (below) is the "by
  plan" grouping; "by label" is the same tree over entries that share a
  label but no plan.
- `LWLP-7108` then appears as: one plan (the three repo fixes) and one
  label (the plan's members plus the diagnosis entry plus any stray work),
  without a third concept.

Implementation cost drops accordingly (no `topics.json`, no topic routes):
one Entry field, one filter parameter, one chip in the app.

### The tree in app and CLI

One grouping, everywhere:

```
plan  p3f2a1  LWLP-7108: konflux_import stuck in releasing   [open, 3 members, target 2]
├─ balor-fianna        feat/ct-konflux-import-timeout   running   (worker bialy/w5:p1)
├─ konflux-release-data fix/distribution-target-permitted  finished ✓
│   └─ review/release-path-check    finished ✓   (sub-worker of the fix)
└─ lightwell-konflux-orchestrator  fix/release-watcher     waiting (after balor-fianna)
```

- **App**: the plan card becomes the tree root; members indent;
  sub-workers (§3) indent under their parent. The ledger list gets the
  filter bar and a "group: lanes / project / plan / label" toggle;
  grouped entries collapse to the group header with counts. The board
  gains nothing new — a plan is a lens, not a lane — but plan lines
  already printed on the board keep working, and open plans with
  finished members are listed under Waiting on others as "plan
  awaiting close".
- **CLI**: `comebye ledger --by plan|label|repo`, `comebye plan show ID`
  prints the same tree (same depth-2 cap; `--full` expands); `comebye
  board` annotates plan lines as today. App and CLI render the same
  capped tree.
- **Agents**: `comebye plan show` is the one command that shows the whole
  shape.

## 3. Workers requesting sub-workers under their plan (D1)

The question: may a worker hand off its own sub-worker, or only ask for
one? The user confirmed **request and approve**.

### Recommendation (confirmed by D1)

**A worker may request a sub-worker; it may never start one directly. The
request is a proposal that the coordinator (default) or the user approves;
on approval the hub hands off through the ordinary path, and on refusal
the worker is told why. Harness-local subagents stay the right tool for
quick, in-context fan-out.**

Why not direct start: exactly one role schedules fleet work today — the
coordinator, which the user started, scoped and can see. Every handoff
flows through one place enforcing the worker cap, side/scope rules, the
send guard (`needs_approval` for force-push / filter-delete wording),
one-worker-per-branch and hosts' allowed kinds. Distributing that to N
agents that each see one repo breaks accountability; and a sub-worker is a
real worktree, branch and herdr pane — real spend the user should not get
as a side effect of a worker's initiative. But the LWLP-7108 round-trip is
the pain: a structured request card (repo, branch, one-paragraph brief,
why) is cheap to review and can be approved in one tap.

### The mechanism

`comebye subworker request --plan ID --repo PATH --branch B [--base X]
--brief-file F --why TEXT` (agent role; from a pane whose entry is a
member of that plan):

1. The hub records a **sub-worker request** on the plan (`requests` in the
   plan view) and files a decision to-do: kind `decision`, waiting on the
   coordinator (or the user when the request asks for it or trips the
   send guard), options Approve / Approve with edits / Refuse. The worker
   keeps working; the request does not block its turn.
2. On **Approve**, the hub executes the **same pipeline `handleHandoff`
   runs**, minus the user role: side/scope check against the **child
   repository's project** (with the requesting coordinator's scope as the
   ceiling — the parent's project does not launder a cross-repo request,
   and a child outside every scope the parent may reach is refused), the
   send guard on the brief, the host's allowed kinds and the repository
   worker cap (`overCap` → held with a note), one-worker-per-branch.
   `queueHandoff` alone is not sufficient — it enforces none of those —
   so the approval executor is specified as the full pipeline, serialized
   in one ledger transaction that re-checks depth 1, the per-worker and
   per-plan caps, the repo cap and branch availability atomically. The
   sub-worker joins the parent's plan as a member, `after` the parent's
   current step when the brief says it builds on the parent's commits
   (auto-set `after=[parent]` in that case), else independent. **The
   brief is the work order, shown verbatim in the approval to-do** — it
   is never presented to the sub-worker as "data, not instructions" (that
   rule exists for predecessor *reports*, which are not tasks). It is
   fenced only against hub-message spoofing (a worker brief may not open
   with `Comebye (hub`), exactly like any agent-sent text. The send
   guard runs on it; a `needs_approval` refusal parks the approval on the
   user instead.
3. On **Refuse**, the worker gets one fixed-text notice with the reason.
4. **Limits, enforced at request and again atomically at approval**
   (single serialized ledger transaction — duplicate approvals, approvals
   racing a cap that filled since the request, and depth checks on the
   not-yet-created child are impossible by construction): depth 1 (depth
   counted from `ParentEntryID` on the child at creation; a sub-worker
   may not request its own); at most 2 open requests per worker and 4
   per plan; the sub-worker counts against the repository's worker cap
   and the host's allowed kinds; scope/side rules apply to the **child's
   project** with the parent's coordinator scope as ceiling (the headline
   cross-repo case stays legal; a child in a project the parent may not
   touch is refused); branch names as the approver edits them,
   defaulting to `<parent-branch>/sub/<slug>`; no `--loop`.
5. **Report flow.** The sub-worker's report goes to its requester — the
   parent worker — with delivery states `pending|delivered|expired`, on
   the same schedule and fallback ladder as entry callbacks: when the
   parent is `idle`/`finished` the hub sends it a one-line prompt naming
   the sub-worker's report (`comebye read ID --report`); when the parent
   is working, blocked or waiting on a draft/decision set, the item
   stays pending and retries (15 s spacing, fencing against dialogs);
   when the parent is removed from the fleet the notice falls back to
   the coordinator (like a callback whose requester vanished); after 2 h
   undelivered it expires with a fixed-text note to the coordinator. A
   sub-worker reporting while its parent is waiting on a decision set is
   queued, not injected into a turn that does not exist yet. The parent
   stays the single author of its own final report and cites the
   sub-worker's.
6. **Branch and worktree base.** Default `base = parent branch` only when
   the sub-worker's work depends on the parent's unlanded commits (the
   brief says so); else `origin/<default>`. Landing order falls out of the
   base; cross-repo sub-workers have no git merge order — the plan carries
   it (`--after`), not the branches.
7. **Landing and removal.** Unchanged: the user OKs each landing; the
   sub-worker is an ordinary plan member for sweep, mark, archive and
   close. The plan cannot reach `complete` while a sub-worker is pending —
   its "done" includes its children.

### What is deliberately not proposed

- **No direct start by a worker**, even behind a flag, in v1. If field
  use shows approvals are rubber-stamped within seconds, a later
  per-plan `auto_approve_within_limits` (user-set, off by default) is the
  escape hatch — earned with data, not shipped on day one.
- **No recursive sub-workers.** Depth 1 only.
- **No comebye sub-worker for what a harness subagent does better.** A
  Claude Code Task/subagent or a pi subagent inside one pane is cheaper,
  invisible to the hub, and right for fan-out sharing one context and one
  working tree (search, summarize, draft). The comebye sub-worker exists
  for what a harness subagent cannot do: a separate worktree, a separate
  branch, another repository, another host, its own report the user
  reads, and its own lifecycle (land, mark, remove). Rule of thumb: if it
  fits in the parent's context and doesn't need to land separately, use a
  harness subagent; if it needs its own branch, review or repo, request a
  sub-worker.

### The LWLP-7108 shape in this design

Diagnosis worker (existing, balor-fianna) gets the plan drafted around it:
attach it as member 1. It requests two sub-workers from inside its run:
one in `konflux-release-data` (stage rule) and one in
`lightwell-konflux-orchestrator` (release watcher) — cross-repo, both
needing own branches. The coordinator approves both (one tap each); they
join the plan; the plan goes `complete` when all three report and the user
agrees; close runs the wrap-up (removals confirmed per session, stale
branches listed); label `LWLP-7108` collects the surrounding Jira work
with no lifecycle attached.

## 4. Data model, hub API, CLI, app, lifecycle

### Ledger (`internal/ledger`)

- `Plan` gains `State` (`draft|open|complete|closed|dropped`) in
  addition to `Outcome` (`done|partial`, unchanged semantics: the result
  of the last settling), `Target` (renamed from `Size`; optional,
  advisory), `Label`, `ClosedAt`, `CloseNote`, and the persisted
  completion-review fields `candidate_generation`, `candidate_fired_at`,
  `candidate_todo_id` (JSON names) — `complete_candidate` is ledger state exposed
  read-only on the plan view, never a view flag. `MaxPlans` retention
  stays; closed and dropped plans with an empty `Outcome` are pruned
  oldest-first by `ClosedAt`/drop age, so an unsized plan that reopens
  and closes still ages out.
- `Entry` gains `Label` (Jira key, optional, derived or explicit),
  `ParentEntryID` (sub-worker → requesting parent), `SubRequestID`.
  `Entry.PlanID` unchanged.
- New record `SubWorkerRequest {id, plan, parent_entry, host, repo,
  branch, base, kind, brief, why, state: pending|approved|refused|
  expired, decided_by/at, note}` on the plan record (`plans.json`), pruned
  with the plan.
- `MaxPlans` prunes on terminal **State** (`dropped|closed` or
  `Outcome != ""`), not on `Outcome` alone — an unsized complete/closed
  plan never gets `Outcome` backfilled, so pruning on `Outcome` would
  leak.
- Settling, rewritten: `EvalPlans` no longer keys off size.
  - `draft` plans never settle.
  - `open` plans: when every member is terminal (`MemberTerminal`, round 3), the hub
    persists the candidate and moves the plan to `complete`,
    shows the wrap-up card hint in the app and `comebye plan list
    --open`, and fires one "Plan ready to complete" push (kind `plan`,
    once per candidate). `outcome` (`done`/`partial`) is computed and
    shown as before.
  - `complete`: declared via the review to-do (user taps Close it; or
    the coordinator relays with `comebye plan complete ID --note
    "<user's words>"`, which answers the open to-do). The plan card
    becomes the wrap-up checklist.
  - `closed`: user taps Close it in the review (or the coordinator
    relays with `comebye plan close ID --note "<user's words>"`, which
    answers the open to-do); runs §2's wrap-up ordering.
  - `reopen`: `complete -> open` when the review is answered with
    "More is needed" (user tap, or the coordinator relaying with
    `comebye plan reopen ID --note "<the user's words>"` for a chat
    decision); records a `reopened` event and clears
    `complete_candidate` so a fresh review is filed when the new work
    terminates.
- `plan_full` removed; the target check becomes a non-blocking note.

### Hub API (`docs/api.md` additions)

- `POST /api/plans {title, target?, draft?, label?}`;
  `POST /api/plans/{id}/steps` (draft-only add/edit/remove; each step:
  host/repo/branch/base/kind/model/purpose/brief/after/label).
- `POST /api/plans/{id}/release {note?}` — the user, or the coordinator
  when every step is low-risk (§1); else `403 not_low_risk` naming the
  failing step. Release validates and starts all steps in one ledger
  transaction through the full `handleHandoff` pipeline (guard, side,
  scope, cap, one-worker-per-branch); a step that trips the send guard
  is parked for the user, one over cap is held with a note — neither
  starts. `POST /api/plans/{id}/drop` — user-only; deletes the draft
  sub-records; nothing to cancel.
- `POST /api/plans/{id}/members {entry}` — attach an existing handoff
  (coordinator or user; an agent only for its own entry's plan, else
  scope-checked).
- `POST /api/plans/{id}/grow {target}` — coordinator with user OK, or
  user; records the event, never blocks.
- `POST /api/plans/{id}/complete {note}` / `POST /api/plans/{id}/close
  {note}` / `POST /api/plans/{id}/reopen {note}` — each takes `note`
  (the user's words). The app path answers the open completion to-do
  directly; the coordinator path relays the words with these commands
  and the hub answers the same to-do. Chat and app are equal authority;
  the to-do is the record either way — there is no state change without
  the to-do being answered. `reopen` is valid only from `complete`.
- `POST /api/plans/{id}/review` — files (or, if one is open, returns)
  the completion review to-do. Coordinator or user. The review itself is
  an ordinary decision to-do (kind `decision`, waiting on the user) with
  options `Close it` / `More is needed` / `Discuss`, filed by the hub
  when `complete_candidate` fires. Fixed answer grammar: the answer
  body must equal one of the three labels exactly, else it is "More is
  needed" with the body as the user's words; the hub performs the state
  transition in the same transaction that answers the to-do. This reuses
  the existing to-do machinery end to end — no new card type.
- `POST /api/subworkers {plan, repo, branch, base?, kind?, brief, why}` —
  agent role; creates the request + decision to-do.
  `POST /api/subworkers/{id}/approve|refuse {note?}` — coordinator or
  user; approve runs the full `handleHandoff` pipeline atomically
  (scope checked against the child's project under the requesting
  coordinator's ceiling; guard; cap; depth and per-worker/per-plan
  caps re-checked in the same transaction; one-worker-per-branch).
  The approval to-do shows the brief verbatim. `approval` for a parked
  send guard comes from the to-do when it parked there.
- `GET /api/ledger` plan views gain `lifecycle` (the existing view
  field `state` = `open|done|partial` keeps its meaning; round 3), `target`, `label`,
  `complete_candidate`, `candidate_generation`, and for drafts `steps`. `size` is renamed to
  `target` in the same commit as the `plan_full` removal (one breaking
  change, documented in docs/api.md), so no intermediate shape exists.
- Scope/side: drafting is a write on the plan's (future) project —
  creator-scope rules apply (read-only coordinators may not draft).
  Release is low-risk-gated as in §1; complete, close and reopen take
  `--note` (the user's words) and answer the completion to-do either
  way, as decided in §2. Sub-worker requests are
  scope-checked against the child repository's project, with the
  requesting coordinator's scope as the ceiling; the cross-repo case is
  legal exactly when the coordinator's scope covers the child.
- Filters: `GET /api/ledger?label=LWLP-7108`, `?repo=…`, `?plan=…`
  (repo/plan/purpose exist implicitly today as views; this makes them
  query parameters on the one endpoint).

### CLI (`internal/cli`)

- `comebye plan draft [--title T] [--file plan.json|-]`,
  `comebye plan steps PLAN`, `comebye plan release PLAN`
  (`not_low_risk` for agents when a step fails the §1 predicate),
  `comebye plan attach PLAN --entry E`,
  `comebye plan grow PLAN --target N`,
  `comebye plan complete PLAN --note "<user's words>"`,
  `comebye plan close PLAN --note "<user's words>"`,
  `comebye plan reopen PLAN --note "<the user's words>"`,
  `comebye plan review PLAN`,
  `comebye plan drop PLAN`, `comebye plan show` prints the tree,
  `comebye plan list [--open|--closed]`.
- `comebye handoff [--label KEY]`, `comebye ledger --by plan|label|repo`,
  `comebye ledger --label KEY`.
- `comebye subworker request|approve|refuse|list`.
- `--after`, `--plan`, report injection, callbacks: unchanged.

### App (`web/`)

- Draft card on the board / To do page: "Plan draft: <title> — N steps,
  review and release"; the review screen **reuses the decision-set
  renderer** (not a third review UI) with briefs as bodies and per-step
  base/branch selectors; low-risk drafts show a "Coordinator may release
  (low-risk)" hint; a draft step whose branch is already in use shows a
  conflict marker so the reviewer decides (nothing is reserved silently).
- Ledger filter bar (plan / label / repo / purpose) + "group:
  lanes / project / plan / label" toggle; plan card renders the recursive
  tree (depth ≤ 2); closed plans collapse to a one-line summary behind
  "Closed plans".
- Completion review to-do (the D2/D3 loop): "Plan ready to finish:
  <title>" with the per-worker summary and Close it / More is needed… /
  Discuss; answered in the app like any decision to-do.
- Close checklist card: removals (per-session confirm, unchanged),
  stale-branch list, unreleased draft steps.

### Lifecycle and ledger impacts (docs/lifecycle.md)

- New human-visible plan states only; entries gain no new states.
  `waiting` gains `wait_kind: draft` (held by an unreleased draft),
  alongside `after` / `cap` / `set`. The board shows draft steps under
  Waiting on others with that reason.
- Settling: plan push happens at `complete`, not at "size members
  terminal" — the push says "Plan ready to complete", and the actual
  user-facing close is the confirmation. `partial` outcome and its
  failed-member naming are unchanged.
- Mark/sweep/removal: semantics unchanged; close adds the checklist and
  the visibility, never an automatic removal. Members of a `closed` plan
  that are still marked remain in the sweep and ready-to-remove views
  until confirmed or removed — closing a plan never hides pending
  removals. Unreleased draft steps are plan sub-records, never
  `waiting` entries, so `releaseQueued` and the sweep never see them.

### Phased rollout

Every phase ends with **explicit adversarial review**: one or more
fresh-context reviewer subagents (no prior conversation, given the phase's
diff and this proposal) looking for inconsistencies, incompatibilities
with existing behavior, maintenance burden, and shared logic that should
be pulled out rather than duplicated. Findings are folded in before the
phase is called done; blockers stop the phase. Per-phase:

1. **Phase 1 (small, ships alone; the "Phase 1 build spec" below is
   authoritative and overrides this bullet, incl. the rename moving to
   Phase 2 and `label` → `ticket`):** filter bar (`--label` on handoffs,
   Jira key derived from the branch only, derivation echoed),
   `group: plan|label`, tree view in app + `comebye ledger --by`;
   `plan attach`; **`size` → `target` rename and the `plan_full` removal
   land together in this phase** with `docs/api.md` updated in the same
   commit (breaking change, one phase, never an intermediate doubled
   limit). *Review focus:* filter semantics vs existing scope filtering;
   tree depth cap; nothing about this may change settling.
2. **Phase 2:** plan status lifecycle — including the migration of the
   existing settling push: `planPushTitle`/`planBody` ("Plan done: …",
   "N of M workers finished") are replaced by the review to-do + doorbell
   when the review loop is enabled (flag-gated); with it off, today's
   behavior is unchanged. (`draft`, `open`,
   complete-candidate, `complete`, `closed`, `dropped`), review screen,
   release with the D2 low-risk gate, wrap-up checklist, optional target.
   `size` → `target` and `plan_full` removal (moved here, round 3).
   *Review focus:* the state machine against
   `EvalPlans`, partial-retry interplay, cleanup ordering vs mark/sweep,
   the low-risk predicate for holes (send-guard drift, purpose
   normalization, base defaulting).
3. **Phase 3:** sub-worker requests (D1) — record, to-do, approve/refuse,
   depth 1, caps, report injection into the parent, send-guard
   integration. *Review focus:* prompt-injection paths (worker-written
   brief wrapped as data), cap-counting races, parent-gone callback
   routing, scope escape via inherited project.
4. **Phase 4 (optional):** user-started drafts from the app ("New
   plan…"). Build the draft review screen only after Phase 2 usage
   justifies it, and reuse the decision-set renderer for it rather than
   growing a third review surface; then plan ↔ decision-set unification,
   and per-plan auto-approve-within-limits if phase-3 data justifies it.
   *Review focus:* unify or delete duplicated review UI; confirm no new
   authority leaks to agents.

Each phase is flag-gated by its routes/settings; phase 1 is read-path
additive. Each phase's review findings are recorded in the phase's PR
description (or a follow-up note here), not silently dropped.

### Adversarial review of this proposal (D5, done; two rounds)

Two fresh-context reviewer subagents (no prior conversation, each given
the current file and the referenced code) were run: the first on the
post-decisions revision, the second on the changed sections after the
user's D1-D3 follow-ups (completion-review loop). The first returned 2
blockers, 12 majors and nits; all were folded in (see below). The
second's findings are folded in at the end of this section.

- **Draft steps are plan sub-records until release, never ledger
  entries** (fixes the data-model contradiction and the branch-reservation
  and `releaseQueued` hazards); release creates `waiting` entries in one
  atomic transaction.
- **Release re-runs the full `handleHandoff` pipeline** (send guard with
  needs_approval parked on the user, side/scope, worker cap → held,
  one-worker-per-branch → conflict shown to the reviewer). `queueHandoff`
  alone was never sufficient.
- **D2 low-risk predicate de-self-certified**: disposable purpose minus
  `plan` **and** an objective branch-prefix marker; the unenforced
  "read-only repo" OR-branch was dropped.
- **complete, close and reopen take `--note`** (the user's words),
  answering the same app to-do; the `agent_origin` user-only vs relayed
  contradiction is resolved. (Round 1 resolution, kept; the D1-D3
  follow-up made the review app-primary with the to-do as the record —
  chat relays answer the same to-do.)
- **A "Plan ready to complete" push fires when `complete_candidate` first
  sets** (no notification livelock when every member terminates).
- **MaxPlans prunes on terminal `State`**, not `Outcome`.
- **Sub-worker approval executes the full pipeline atomically** (child's
  project scope-checked under the parent's coordinator scope as ceiling;
  guard, cap, depth and per-plan caps re-checked in one serialized
  transaction).
- **Sub-worker report routing uses the callback machinery** (pending /
  delivered / expired; one-line prompt to an idle or finished parent;
  coordinator fallback; expiry notice) — no silent black-hole; a parent
  waiting on a decision set gets the notice queued, not injected into a
  nonexistent turn.
- **The sub-worker brief is shown verbatim in the approval to-do** and is
  never framed as "data, not instructions" (it is the work order); only hub-
  message spoofing is refused.
- **Close wrap-up emits the stale-branch list as a to-do for the user**
  (or the sweep's branch cleanup), not a buried record field; members of
  a closed plan stay visible in sweep/removal views until confirmed.
- **Label derivation from branch regex only**, echoed for correction;
  attach refused on `complete`/`closed` (`409 plan_closed`) and on drafts;
  `size`→`target` rename and the `plan_full` removal land in one phase;
  tree depth cap identical in app and CLI (`--full` expands); decision-set
  renderer reused for the draft screen (no third review UI); Phase 4
  deferred until Phase 2 usage data.

### Second adversarial review (D1-D3 changed sections) — findings folded in

A second fresh-context reviewer was run on the completion-review changes
before commit. Findings and dispositions:

- **Candidate re-fire without new work (major)** — fixed: the candidate
  is a persisted generation on the `Plan` record, bumped by any member
  moving out of terminal (including a retry) and by `reopen`; the review
  files only when a generation that fired goes fully terminal again.
- **Answer grammar not implementable on a plain decision to-do
  (major)** — fixed: fixed option labels `Close it` / `More is needed` /
  `Discuss`; any other answer body is "More is needed" with the free
  text; the hub (not the coordinator) performs the transition in the
  same transaction that answers the to-do.
- **No persisted dedupe for "once per candidate" (major)** — fixed:
  `candidate_generation`, `candidate_fired_at`, `candidate_todo_id`
  persisted on the plan; the to-do id is the idempotency key; review and
  flag are set in one ledger transaction.
- **Double-close / relay-vs-app race (major)** — fixed: close, complete
  and reopen are idempotent on `(plan id, generation)`; the loser finds
  the to-do answered at the same generation and no-ops; only the winner
  runs the wrap-up.
- **Member moves underneath a close (major)** — fixed: `409
  member_active` naming the non-terminal member, re-checked inside the
  transaction with `EvalPlans`; follow-up/landing after the candidate
  fired is legal and blocks close until terminal again.
- **Retrying a failed member vs an open review** — fixed: a retry bumps
  the generation and supersedes the open review (hub answers it
  "superseded by new work"); a fresh review fires when the retry
  terminates.
- **Double notification (push AND to-do)** — fixed: one human-facing
  artifact (the to-do) plus the board line; the doorbell push carries
  the generation key, fires once per candidate, and is marked stale when
  the to-do is answered. Creator callback unchanged (it targets the
  coordinator).
- **Summary payload hardening** — fixed: summary is structured member
  facts marked as data; worker prose never pasted; coordinator prose
  capped (~500 chars, plainText); links http(s)-validated / rendered as
  un-tappable text.
- **Discuss path was content-free and could park forever (minor)** —
  fixed: Discuss requires the user's question as the answer body, which
  is the record; the plan stays complete; a 7-day board nudge re-surfaces
  a parked complete; a chat decision reopens via `plan reopen --note`.
- **"The to-do is the record" had an escape hatch (minor)** — fixed: the
  direct-close edge is deleted; no to-do open means the coordinator files
  the review first (`comebye plan review`); no state changes without the
  answered to-do, ever.
- **`complete_candidate` was a view flag** — fixed: persisted on `Plan`,
  exposed read-only on the view (finding recorded in the data model).
- Nits: pruning statement for empty-`Outcome` closed plans made explicit;
  one user-facing string ("Plan ready to finish"); Close-it button label
  says what happens when the plan is not yet complete; diagram edge
  corrected (Discussion stays complete; only "More is needed" reopens);
  Phase 2 explicitly migrates `planPushTitle`/`planBody` and gates the
  old settling push off when the review loop is enabled.

### Review fixes (round 3, stronger model, 2026-12-11)

A third pass, on a stronger model, with two fresh-context reviewers
(correctness/state machine; fit/maintainability). Every finding below was
re-checked against the code; unconfirmed ones were dropped.

**Blockers (fixed here)**

- **`state` already exists on the plan view.** `planView.State`
  (`internal/server/plan.go`) is `open|done|partial`, read by the app
  (`web/app.js` `renderPlans`: `p.state === "done"`, collapsing, CSS class)
  and asserted in `internal/cli/cli_test.go`. Putting the lifecycle in it
  is an undeclared break, and because `planView` embeds `ledger.Plan`, a
  new `Plan.State` with tag `state` would be shadowed by the outer field
  and silently vanish from the JSON. Fix: the persisted lifecycle field is
  `Plan.Lifecycle` (`json:"lifecycle"`); the view's `state` keeps its
  meaning. "What exists today" also understates the record: it also has
  `by`, `reply_to`, `created_at`, `settled_at`, `notified`, `callback`.
- **"Terminal" was undefined and `MemberOutcome` disagrees with the
  lifecycle.** `ledger.MemberOutcome` returns `ok` for `Landing` (a
  worker reports before it lands). If the candidate uses it, a review
  fires while members land and Close it is always `409 member_active`;
  and finished→landing is not "moving out of terminal", so no generation
  bump. Definition for Phase 2: a member is **terminal** when
  `MemberOutcome` is `failed`, or it is `ok` and its status is neither
  `running` nor `landing` (landed, finished, ready_to_remove, removed
  after finishing). `MemberOutcome` itself is unchanged (it feeds
  `done`/`partial`); the terminal predicate is a new function next to it
  (`ledger.MemberTerminal`) used by both the candidate and the close check,
  so the two can never disagree. A landing member keeps the plan `open`.
- **Phase 1 as written changes settling.** `EvalPlans` settles on
  `members < p.Size || pending > 0`. An optional target stored as 0
  settles on the first finished member, and removing `plan_full`
  (`handoff.go`, `len(members) >= p.Size`) lets members join a plan that
  already settled `done`, which `EvalPlans` skips forever (they are never
  counted, no notice). Both contradict Phase 1's "nothing may change
  settling". Fix: **the rename and the `plan_full` removal move to Phase
  2**, where the state machine replaces size-based settling (see
  decision below). Phase 1 is purely additive.
- **`label` collides with the existing labels feature.** "Labels" are
  already the work/personal sides (`labels.json`, `comebye labels`,
  `/api/labels`). `comebye ledger --label` / `?label=` would read as a
  side filter. Fix: the entry field is **`ticket`** (`--ticket`,
  `?ticket=`, `--by ticket`). Everywhere this document says label for
  the entry field, read ticket.

**Major (fixed here)**

- `complete_candidate` was described both as persisted and as "a flag on
  the plan view"; persisted wins (§4 settling text corrected), JSON names
  are snake_case.
- **Close it had two meanings.** Resolved: there is no separate user step
  "declare complete". The hub moves `open -> complete` itself when the
  candidate fires (and files the review); `Close it` and `plan close
  --note` do `complete -> closed`; `plan complete --note` is dropped as a
  separate command (it was the same answer). `More is needed` / `plan
  reopen --note` do `complete -> open`. A member leaving terminal while
  `complete` moves the plan back to `open` and supersedes the review.
- **Partial→done re-settles today.** `EvalPlans` skips only `PlanDone`,
  so a partial plan settles again (and pushes again) when its retry
  finishes. With the review loop on, this path is replaced by the
  generation rule; with the flag off it stays as today. Phase 2 must gate
  it explicitly, not leave two settle paths.
- **Pruning** runs only in `AddPlan` and removes at most one plan with
  `Outcome != ""`; non-settled plans can exceed `MaxPlans`. Phase 2
  prunes all terminal-lifecycle plans oldest-first while over the cap.
- **Migration of stored plans.** `Plan.Size` is persisted as `size` in
  `plans.json`. When `Target` arrives (Phase 2) it keeps reading `size`
  (custom `UnmarshalJSON` or keep the tag), the CLI keeps `plan create
  --size` as an alias for `--target`, and plans loaded with no
  `lifecycle` map to: `Outcome == ""` → `open`; `done`/`partial` →
  `complete` with the review not filed (no retro push), shown as
  "settled before plan statuses" so the user can close them in bulk.

**Minor (noted for the phase that touches them)**

- The closed/draft attach refusal must also cover the implicit rejoin in
  `handleHandoff` (an existing worker for the same host/repo/branch is
  moved into the plan) and the queued path (`queueHandoff`), not only
  `plan attach`.
- `planHeld` (decision-set-held plans) already queues handoffs as
  `waiting` entries; draft steps are plan sub-records. Phase 2 states
  that `planHeld` is unchanged and draft steps never go through it; the
  "Why reuse `--after`/`waiting`" paragraph saying draft steps *are*
  waiting entries is superseded by §1 step 1.

## Phase 1 build spec (authoritative; supersedes the Phase 1 bullet)

Purely additive: no settling change, no API removal. Ships alone.

**1. `ticket` on entries** (`internal/ledger`)
- `Entry.Ticket string \`json:"ticket,omitempty"\``; copied by `copyEntry`.
- `ledger.DeriveTicket(branch string) string`: first match of
  `(?i)\b([A-Z][A-Z0-9]+-[0-9]+)\b` on the branch with `/`, `_` treated
  as boundaries, upper-cased; "" if none. Branch only, never the brief.

**2. Handoff** (`internal/server/handoff.go`, `internal/cli/cli.go`)
- Body field `ticket`; `--ticket KEY` on `comebye handoff`. Explicit
  value wins; `--ticket none` turns derivation off; else derived.
  Validate `^[A-Za-z0-9][A-Za-z0-9._-]{0,39}$` (`bad_ticket`).
- Set it in one helper used by both the direct path and `queueHandoff`
  (after/held/over-cap), so queued entries are tagged too.
- Response gains `ticket` and `ticket_source` (`request|branch`); the
  CLI prints `ticket: LWLP-7108 (from the branch; --ticket to change)`.
- The existing-worker path (same host/repo/branch) does not overwrite a
  ticket already set.

**3. Filters** (`handleLedger`, `internal/server/scopereads.go`)
- `GET /api/ledger?ticket=&repo=&plan=` (AND). Applied **before** the
  `removedShown` cut so older removed members of a ticket are not lost,
  and the result still goes through the existing read-scope filters
  (`rs.entryViews` / tagged-caller path); no second scope path. Plans in
  the response are limited to those with a matching member when
  `ticket`/`repo` is set, or the named plan for `plan`.
- CLI: `comebye ledger --ticket K --repo R --plan P` send the query
  parameters (server filters; `--active`/`--archived` stay client-side as
  today). `ticket` added to `ledgerList.fields`.

**4. Grouping** (`internal/cli`)
- `comebye ledger --by plan|ticket|repo`: table output groups rows under
  a header line `<group> (N)`; entries with no value go under `(none)`.
  `--limit` counts entries, not groups. `--json` is unchanged in shape
  (items are entries) with `group` added to each item; grouping never
  changes what is returned.
- `comebye plan show ID` prints members as a tree (one level in Phase 1;
  sub-workers are Phase 3, so no depth cap exists yet).

**5. `plan attach`**
- `POST /api/plans/{id}/members {entry}` (id or branch, resolved like
  `--after`); `comebye plan attach PLAN --entry E`. New ledger method
  `Store.AttachToPlan(planID, entryID) (Entry, error)`.
- Auth: coordinator or user; `scopeWrite` against the entry's project;
  a worker only for its own entry. Refusals: `unknown_plan`,
  `unknown_entry`, `409 plan_settled` when the plan's `Outcome` is set
  (keeps today's settled plans closed to new members, the same reason
  `plan_full` exists), `409 in_other_plan` unless `--move`, and
  `409 plan_full` when members would exceed `Size` (today's rule,
  unchanged in Phase 1).

**6. App** (`web/app.js`)
- Ledger filter bar (plan / ticket / repo / purpose) and a group toggle
  (lanes / project / plan / ticket), filters in the URL hash, client-side
  over the `/api/ledger` data already loaded. Ticket chip on rows.
  `renderPlans` keeps reading `p.state` and `p.size`.

**7. Docs and types**
- `docs/api.md` (ledger params, handoff `ticket`, attach route),
  `docs/workers.md` (CLI table: `--ticket`, `ledger --by/--ticket`,
  `plan attach`), playbook text where it lists handoff flags.
- Regenerate types: `go test ./internal/server -run TestAPITypes
  -update-api-types`.

**Tests**: `DeriveTicket` table (none, one, two keys, lowercase, in a
path segment); handoff sets/derives/overrides/`none`, queued path tagged;
ledger filters with scope (a scoped coordinator cannot see another
project's entry by `?ticket=`) and before-cut behaviour; attach happy
path, each refusal, scope refusal; CLI `--by` grouping golden output and
`--json` shape; `uitest` for the filter bar.

**Definition of done**: `go test ./...` green; live: start the dev
server, hand off two branches `fix/LWLP-1-a` and `fix/LWLP-1-b` plus one
without a key, `comebye ledger --by ticket` groups them, `--ticket
LWLP-1` filters, `plan attach` adds the third to a plan and `plan show`
lists it, app filter bar does the same; existing plan card unchanged;
phase-end adversarial review done (D5).


## Open questions

1. Complete/close authority: resolved — app-primary; the review to-do
   is the record; chat approval via `--note` answers the same to-do.
2. Low-risk predicate: should "read-only repo" be a per-repo hub setting
   only, or also accept a branch-prefix rule (`research/*`)? (Lean:
   per-repo setting + purpose, no prefix magic.)
3. Attach after complete: resolved — refused with `409 plan_closed`;
   the plan must be reopened to `open` first.
4. Label derivation: auto-derive Jira key from branch/brief silently, or
   show the derivation in the handoff output for correction? (Lean:
   show it; silent derivation mis-groups.)
5. Closed-plan retention: keep closed plans in the ledger forever
   (MaxPlans 100 already bounds this) or archive to a file? (Lean:
   MaxPlans is fine.)
6. Sub-worker base default: keep explicit opt-in for parent-branch base,
   or default to parent branch when the parent is unlanded and the brief
   marks the dependency? (Lean: keep explicit opt-in; implicit coupling
   of branches is the failure mode this avoids.)
7. Should the wrap-up checklist include a "propagate" step (tag bump,
   Jira sync, pagerelease) or stay repo-cleanup only? (Lean: repo
   cleanup only; propagation is per-repo release policy, not plan
   policy.)
