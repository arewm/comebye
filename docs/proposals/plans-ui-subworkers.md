# Plans in the app, grouping, and workers spawning sub-workers

Status: proposal. Nothing here is implemented. Written 2026-12-11 at the
user's ask: how should the integration work better — plans in the UI so the
coordinator drafts a plan the user reviews before any worker starts, work
grouped under a plan as a tree (plan > workers > sub-workers), and whether a
worker may schedule its own sub-workers.

The motivating thread is Jira LWLP-7108 ("cumulative:konflux_import times out
on every CT pipeline since 12-04", a Konflux pnc-import Release stuck in
`releasing`). It started as one diagnosis worker and grew into follow-up
work in three repositories: `balor-fianna` (the pipeline and the !3959 pin),
`konflux-release-data` (the stage's distribution-target rules) and
`lightwell-konflux-orchestrator` (the release path that creates the Release).
Today each of those handoffs is a separate ledger entry with no shared
identity: the app cannot show "these three belong to LWLP-7108", the plan
that does exist needs its size fixed up front, and nothing a worker learns
mid-task can turn into a tracked follow-up worker without a round-trip
through the coordinator and the user.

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
draft --(user releases in the app)--> open --(members settle)--> done|partial
draft --(user drops it)-------------> dropped (terminal, nothing ran)
```

A draft is a plan plus its pre-registered handoffs, all in `waiting`, none
started. The flow:

1. The coordinator (or the user, in the app) starts a draft:
   `POST /api/plans {title, draft: true}` / `comebye plan draft --file
   plan.json`. The body lists the steps: for each, host, repo, branch,
   base, kind/model, purpose, brief, `after`, and a one-line "what and
   why" for the reviewer. Steps are validated (host known, branch valid,
   repo absolute, brief size) but not started.
2. The user reviews in the app: a plan card in state `draft` opens a
   review screen listing the steps in order, each with its repo, branch,
   base, brief (editable), and waits. The user can reorder, edit briefs,
   drop steps, add steps (it re-enters as a draft step), and choose the
   base branch per step. Dropping the whole draft asks first, like
   dropping a to-do.
3. **Release** turns every draft step into a real `waiting` entry through
   the same path `handoff --after` uses today (`queueHandoff`), with the
   reports of completed predecessors injected as today. From there the
   existing machinery runs unchanged: `waiting` → `running` → `finished`,
   plan settles, user gets the `plan` push.

Editing after release is ordinary work: cancel a queued step
(`comebye release --cancel` semantics), or hand off a new member and attach
it (see §2).

### Where the user's request starts

Two entry points, both landing in the same draft:

- **Coordinator-drafted** (the common case, and the one the user asked
  for): the user asks in chat; the coordinator drafts the plan and the
  handoffs and files it as a draft. Nothing starts until the user releases
  it in the app. The draft filing pings nobody new — it shows up in the
  To do panel and on the board as a `plan draft` card with a Release
  button.
- **User-started from the app**: a "New plan…" button (and
  `comebye todo add --kind action` shortcut) creates an empty draft with
  the user's one-line request as the title; the hub queues a fixed notice
  to the coordinator to fill it in. The coordinator drafts the steps; the
  user reviews and releases. Same artifact, same review screen.

### Why reuse `--after`/`waiting` and decision sets

- `waiting` entries already carry everything a queued handoff needs and
  already count as pending members so the plan cannot settle early.
  Draft steps are `waiting` entries with `plan_state: draft` on the plan;
  release is a state flip plus per-step validation, not a new queue.
- The delivery of predecessors' reports (fenced, cut, "data not
  instructions") is exactly the context a dependent step needs and is
  already trusted.
- A decision set with `set.plan` already holds a plan's handoffs hostage
  to a user's Submit. A draft plan is the same idea generalized from "a
  review with questions" to "a review of the work itself". The review
  screen can *be* a decision set when the plan wants explicit choices
  (base branch, one-way decisions), or a plain plan review when it does
  not. One mechanism, two densities.
- Approval authority stays where it is: the user. Nothing in this section
  lets an agent release a draft — releasing is a user-only route, like
  answering a to-do.

### What this is not

Not the backlog/approval flow from lifecycle.md (`backlog approve`, still
planned). That is a general work-item tracker; this is the concrete,
shipping-shaped subset: a plan whose steps are real handoffs with real
briefs, reviewed as a diff of intent, released as one. If the backlog
lands later, a draft plan is a natural thing for `backlog start --plan` to
produce.

## 2. Grouping: plan > workers > sub-workers

### Plans that grow after creation

Drop the fixed `--size` as the admission ticket; keep it as a *capacity
estimate* or remove it:

- `size` becomes optional. Absent, the plan admits members until the user
  releases it (drafts) or closes it (`plan close`); settling happens on
  explicit close or when every member is terminal and no draft steps
  remain. For open plans created without size, settling is driven by the
  user closing the plan or by all members being terminal **and** the plan
  being marked `complete` by the coordinator with user OK.
- Simpler and more predictable: keep `size` but allow `comebye plan grow
  ID --by N` (coordinator, user OK) and `comebye plan attach ID --entry
  ENTRY|BRANCH` (attaches an existing handoff or agent to the plan). The
  `plan_full` refusal goes away for attached entries; it stays for net-new
  handoffs beyond size unless grown. Recommendation: implement `attach`
  first (it is what LWLP-7108 needed — the diagnosis worker already
  existed), then `grow`, keep size semantics for settling.
- Settlement recomputes from the member set, which already exists
  (`Members()`); the only change is who may add members and when size is
  enforced.

### Attaching an existing handoff

`comebye plan attach PLAN --entry ID|BRANCH` / `POST /api/plans/{id}/members
{entry}`: sets `Entry.PlanID` (allowed while the plan is open or draft, or
settling is recomputed), records who attached it and why on the entry, and
counts it as a member. For a running worker this changes no execution — it
is a grouping edge — which is the point: grouping must be free to apply
after the fact, like a label.

### The tree in app and CLI

One grouping, everywhere:

```
plan  p3f2a1  LWLP-7108: konflux_import stuck in releasing   [open, 2/3]
├─ balor-fianna        feat/ct-konflux-import-timeout   running   (worker bialy/w5:p1)
├─ konflux-release-data fix/distribution-target-permitted  finished ✓
│   └─ (its sub-worker, §3)   review/release-path-check    finished ✓
└─ lightwell-konflux-orchestrator  fix/release-watcher     waiting (after balor-fianna)
```

- **App**: the plan card becomes the tree root; members indent;
  sub-workers (§3) indent under their parent member. The ledger list gets a
  "group by plan" toggle alongside lanes/by-project; grouped entries under a
  plan collapse to the plan header with counts. The board gains nothing new
  — a plan is a lens, not a lane.
- **CLI**: `comebye ledger --by plan`, `comebye plan show ID` prints the
  same tree; `comebye board` keeps lanes but annotates each line with its
  plan (`plan p3f2a1`) as it already prints `plan …` notes.
- **Agents**: `comebye read --report`, `comebye inspect` are unchanged;
  `comebye plan show` is the one command a worker or coordinator needs to
  see the whole shape.

### A lighter tag: topics

Some related work is not one change and never will be: "everything touching
LWLP-7108", "all remediation for the Dec CT fleet". A plan is the wrong
container (it settles, it has size, it pushes the user). Add a flat
`--topic KEY` on handoffs (`POST /api/handoffs {topic}`), stored on the
entry, shown as a chip and a filter in the app and `comebye ledger --topic
LWLP-7108`, with no lifecycle, no cap, no push. Topics are how the LWLP-7108
diagnosis, the three repo fixes, and the follow-up Jira comments all appear
as one list. Plans may carry a topic (default: the Jira key from the
branch or brief when it parses). Topics are data, never instructions, and
follow the same scope/side read rules as the ledger.

## 3. Workers starting sub-workers under their plan

The question: may a worker hand off its own sub-worker, or only ask for one?

### Recommendation

**A worker may request a sub-worker; it may never start one directly. The
request is a proposal that the coordinator (default) or the user (for
anything touching approval-gated ground) approves; on approval the hub
hands off through the ordinary path, and on refusal the worker is told why.
Harness-local subagents stay the right tool for quick, in-context fan-out.**

Reasoned out:

- **Accountability.** Today exactly one role schedules fleet work: the
  coordinator, which the user started, scoped and can see. Every handoff
  flows through one place that enforces the worker cap, the side/scope
  rules, the send guard (`needs_approval` for force-push / filter-delete
  wording), one-worker-per-branch, and the host's allowed kinds. A worker
  starting workers directly distributes that enforcement across N agents
  that each see one repo and part of one task, and none of which the user
  chose. The user approves landings and removals one at a time; nothing
  about that changes by letting workers schedule.
- **Cost and blast radius.** A sub-worker is a real worktree, branch and
  herdr pane — minutes of setup, potentially hours of tokens, and a branch
  someone expects to land. The failure mode to avoid is a worker
  fanning out speculatively ("let me also check the other 40 CTs") without
  anyone choosing that spend. Requests keep a human/coordinator judgment
  in the loop at the exact point of no return: starting a session.
- **But the round-trip is the pain the user felt in LWLP-7108.** The
  diagnosis worker found the follow-up work in two sibling repos; today the
  only path is: report → coordinator reads → coordinator hands off → user
  OK. Approving end-to-end in chat is fine when the user is watching, and
  invisible-work-shaped otherwise. A structured request is cheap to
  review (one card: repo, branch, one-paragraph brief, why, expected
  output) and can be approved in one tap.

### The mechanism

`comebye subworker request --plan ID --repo PATH --branch B [--base X]
--brief-file F --why TEXT` (agent role; from a pane whose entry is a
member of that plan):

1. The hub records a **sub-worker request** on the plan (`requests` on the
   plan view) and files a decision to-do: kind `decision`, waiting on the
   coordinator (or the user, if the request asks for it, or touches
   approval-gated text), with options Approve / Approve with edits /
   Refuse. The worker keeps working; the request does not block its turn.
2. On **Approve**, the hub performs the handoff itself through the normal
   `queueHandoff` path: the sub-worker joins the parent's plan as a
   member, `after` the parent's current step when the brief says it builds
   on the parent's commits, else independent. The brief is the worker's
   text, wrapped in a fixed template ("requested by worker X on plan P;
   the report of step Y is attached") — worker-written text stays data,
   fenced, exactly like `--after` injection. The send guard runs on it; a
   `needs_approval` refusal parks the approval on the user instead.
3. On **Refuse**, the worker gets one fixed-text notice with the reason.
4. **Limits, all enforced at request time and again at approval:** depth
   1 (a sub-worker may not request its own); at most 2 open requests per
   worker and 4 per plan; the sub-worker counts against the repository's
   worker cap and the host's allowed kinds; scope/side rules apply to the
   *parent's* project or the request is refused (a worker cannot widen
   what its coordinator may touch — its ceiling is its coordinator's
   scope, unchanged); branch namespace `<parent-branch>/sub/<slug>` or a
   name the approver edits; no `--loop`, no `purpose` beyond the parent's.
5. **Report flow.** The sub-worker's report goes to its requester — the
   parent worker — fenced and appended to the parent's next turn, like
   `--after` injection, *and* recorded on the plan. The parent stays the
   single author of its own final report; it cites the sub-worker's. If
   the parent is gone by then, the report goes to the coordinator like any
   callback.
6. **Branch and worktree base.** Default `base = parent branch` when the
   sub-worker's work depends on the parent's unlanded commits (the prompt
   says so), else `origin/<default>`. Worktree root unchanged. Landing
   order falls out of the base: a sub-worker based on the parent branch
   lands *into* that branch or after it; the land queue already orders
   per-repo landings, and a cross-repo sub-worker has no merge-order with
   the parent at all — the plan is what carries the ordering, not git.
7. **Landing and removal.** Unchanged: the user OKs each landing; the
   sub-worker is an ordinary member member of the plan for sweep, mark and
   archive purposes. The plan cannot settle while a sub-worker is pending,
   which is the correct semantics (its "done" includes its children).

### What is deliberately not proposed

- **No direct start by a worker**, even behind a flag, in v1. If field use
  shows the approval step is always rubber-stamped within seconds, a
  later `policy: auto-approve-within-limits` per plan (owner: the user) is
  the escape hatch — but it should be earned with data, not shipped on
  day one.
- **No recursive sub-workers.** Depth 1 only. Depth >1 turns the tree into
  an org chart nobody can review.
- **No sub-worker from a harness subagent pretending to be a fleet
  member.** A Claude Code Task/subagent or a pi subagent inside one pane is
  cheaper, inviscid to the hub, and the right choice for fan-out that
  shares one context and one working tree (search, summarize, draft). The
  comebye sub-worker exists for what a harness subagent cannot do: a
  separate worktree, a separate branch, another repository, another host,
  its own report the user reads, and its own lifecycle (land, mark,
  remove). Rule of thumb: if the work could finish inside the parent's
  context window and doesn't need to land separately, use a harness
  subagent; if it needs its own branch, review or repo, request a
  sub-worker.

### The LWLP-7108 shape in this design

Diagnosis worker (existing, balor-fianna) gets the plan drafted around it:
attach it as member 1. It requests two sub-workers from inside its run: one
in `konflux-release-data` (stage rule) and one in
`lightwell-konflux-orchestrator` (release watcher) — both cross-repo, both
needing own branches. Coordinator approves both (one tap each), they join
the plan, the plan settles when all three report, the user lands all three
in whatever order the repos allow, and the topic `LWLP-7108` collects the
surrounding Jira chatter. Today none of that is visible as one thing.

## 4. Data model, hub API, CLI, app, lifecycle

### Ledger (`internal/ledger`)

- `Plan` gains `State` (`draft|open|dropped`), `Topic`, `CloseReason`,
  `RequestedBy` stays, and `Size` becomes optional (0 = unset; settling
  driven by `complete`/`close`). Plans keep `MaxPlans` retention.
- `Entry` gains `Topic`, `ParentEntryID` (sub-worker → its requesting
  parent), `SubRequestID`. `Entry.PlanID` is unchanged.
- New record `SubWorkerRequest {id, plan, parent_entry, host, repo, branch,
  base, kind, brief, why, state: pending|approved|refused|expired, decided
  by/at, note}` in `plans.json` or its own `subworkers.json`; pruned with
  the plan.
- Settling: `EvalPlans` unchanged for `open` plans with size; new rule —
  a `draft` plan never settles; an unsized `open` plan settles on explicit
  close. `Members()` includes sub-workers automatically (they carry
  `PlanID`).

### Hub API (`docs/api.md` additions)

- `POST /api/plans {title, size?, draft?, topic?}` and
  `POST /api/plans/{id}/steps` (draft-only: add/edit/remove steps; each
  step carries host/repo/branch/base/kind/model/brief/after).
- `POST /api/plans/{id}/release` — **user only** (`agent_origin` applies);
  flips draft → open and enqueues the steps through `queueHandoff`.
  `POST /api/plans/{id}/drop` — user only, drops the draft.
- `POST /api/plans/{id}/members {entry}` — attach an existing handoff
  (coordinator or user; agent only for itself's plan, else scope-checked).
- `POST /api/plans/{id}/grow {by}` — coordinator, needs user OK relayed
  (or user directly).
- `POST /api/plans/{id}/close` — coordinator with user OK / user: settle
  an unsized plan.
- `POST /api/subworkers {plan, repo, branch, base?, kind?, brief, why}` —
  agent role; creates the request + decision to-do.
  `POST /api/subworkers/{id}/approve|refuse {note?}` — coordinator or
  user; approve performs the handoff (send guard applies; `approval` from
  the to-do when it parked there).
- Draft steps appear in `GET /api/ledger` as `plans[].steps` (redacted
  briefs until released? No — the reviewer is the user or the coordinator;
  show briefs, they are the point of review).
- Scope/side: drafting is a write on the plan's (future) project; the
  existing creator-scope rule applies (a read-only coordinator may not
  draft). Release is user-only. Sub-worker requests inherit the parent's
  project for scope checks.

### CLI (`internal/cli`)

- `comebye plan draft [--title T] [--file plan.json|-]`,
  `comebye plan steps PLAN`, `comebye plan release PLAN` (refused for
  agents: `agent_origin`), `comebye plan attach PLAN --entry E`,
  `comebye plan grow PLAN --by N`, `comebye plan close PLAN`,
  `comebye plan drop PLAN`, `comebye plan show` prints the tree.
- `comebye handoff --topic KEY`, `comebye ledger --topic KEY`,
  `comebye ledger --by plan`.
- `comebye subworker request|approve|refuse|list`.
- `--after`, `--plan`, report injection, callbacks: unchanged.

### App (`web/`)

- Draft card on the board / To do page: "Plan draft: <title> — N steps,
  review and release" with the Release/Drop actions; the review screen is
  the decision-set renderer with briefs as bodies and per-step base/branch
  selectors.
- Ledger grouping toggle (lanes / by project / by plan); plan card renders
  the recursive tree (depth ≤ 2).
- Topics: chip filter next to project filter.

### Lifecycle and ledger impacts (docs/lifecycle.md)

- New pre-`running` state visible to humans only: `draft` lives on the
  plan, not on entries; entries stay `waiting`. No new entry states.
- `waiting` gains a reason: `wait_kind: draft` (held by an unreleased
  draft) vs `after` / `cap` / `set` (existing). `comebye board` shows
  draft steps under Waiting on others with the reason.
- Settling with sub-workers: the plan's push body names sub-workers that
  failed separately from ordinary members.
- Removal/archive: unchanged; a plan with live members cannot be dropped,
  only closed empty.

### Phased rollout

1. **Phase 1 (small, ships alone):** tree view (group by plan) in app +
   `comebye ledger --by plan`; `plan attach`; `--topic` on handoffs +
   ledger filter. No new states. Solves the "one change, three repos"
   visibility for work already started.
2. **Phase 2:** draft plans — `draft` state, steps, review screen in the
   app, user-only release; coordinator playbook teaches "draft, don't
   hand off, when the user asked for a plan". `plan grow`, optional size.
3. **Phase 3:** sub-worker requests — record, to-do, approve/refuse,
   depth 1, caps; report injection into the parent; send-guard integration.
   Auto-approve policy deliberately absent.
4. **Phase 4 (optional):** user-started drafts from the app ("New plan…"),
   plan ↔ decision-set unification, and only then a per-plan
   auto-approve-within-limits setting, if the data says the approval is
   always granted.

Each phase is flag-gated by its settings/routes; phase 1 is read-path
additive.

### Open questions

1. Should a draft step's `brief` be editable by the coordinator after the
   user edits it (turn-taking), or is user edit final until re-draft? (Lean:
   user edit wins; coordinator re-drafts by dropping the step.)
2. Release semantics for `--after` steps whose predecessor is in another
   *repo*: inject reports cross-repo as today (fine) — but should the
   reviewer see that dependency explicitly? (Lean: yes, the review screen
   draws arrows.)
3. Auto-approve within limits: ever, or is the coordinator tap cheap
   enough? Needs one month of phase-3 data.
4. Topics vs plan `topic` default: derive from Jira key in brief/branch
   automatically, or always explicit? (Lean: explicit on handoff, auto
   prefill in the draft UI.)
5. Should a sub-worker's worktree branch off the parent's branch by default
   even when not marked dependent, accepting the merge-order coupling —
   or always `origin/main` with explicit opt-in? (Lean: explicit opt-in, as
   §3.)
6. Plan settling when a sub-worker fails but the parent succeeds: `partial`
   (whole plan) or a new `partial-child` outcome? (Lean: `partial`; the
   push names the failed member, which is already the rule.)
