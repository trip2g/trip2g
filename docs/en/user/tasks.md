---
title: "Task boards template"
free: true
lang_redirect: "[[ru/user/tasks]]"
---

The task boards template keeps tasks as ordinary notes and draws boards over them. A task is a note with a few frontmatter fields. A board is a note with no cards in it: a [[en/user/note-queries|note query]] picks the task notes it shows. One task can appear on several boards, and moving its card on any of them changes one line in the task note.

This is a separate, optional template, not part of trip2g core. The source is at [github.com/trip2g/tasks_template](https://github.com/trip2g/tasks_template).

![[./img/tasks-board.png]]

[[en/user/tasks-demo|▶ Open the live demo]] — every board on one page; open one to see its cards. Visitors see the boards read-only; the site owner can move cards.

## What you get

- `layout: tasks` — a board: columns by `status`, cards with owner, due date (overdue in red), priority, the reason a task is blocked and a pause mark. A click on a card opens the task in a window over the board: its status, the note's text, and Open for the whole page.
- `layout: boards` — every board on one page, with counts per status, overdue, without owner, without due date; the boards that need a decision come first, and a line of people links each to a board filtered to them.
- `skills/tasks-board/` in the repository — a skill for an AI agent that keeps the same notes: create a task, set a status, create a project board, and a lint for a nightly summary.

A signed-in admin can drag a card to another column, drop it on another card to put it in order, tick it done, open a pencil modal that edits the title, status, owners, due date, priority, blocked reason and the text, and add a card to a column. Everyone else sees the board read-only.

## Install

In the root of your vault:

```bash
mkdir -p _layouts queries
base=https://github.com/trip2g/tasks_template/releases/latest/download
curl -L -o _layouts/tasks.html  $base/tasks.html
curl -L -o _layouts/boards.html $base/boards.html
curl -L -o queries/tasks_board.md  $base/tasks_board.md
curl -L -o queries/boards_index.md $base/boards_index.md
```

Sync the vault. The JS bundle loads from the release, so there is nothing else to upload.

The two query notes are `free: true`, so anyone who opens a board can run them. That shows nothing extra: a query sees only the notes its visitor may read, so a guest gets the cards of public tasks and an admin gets all.

The open task goes into the address as `?task=`: Back closes the window, and the link opens the board with that task open.

![[./img/tasks-card.png]]

## A task

Any note with `type: task`, in any folder:

```yaml
---
title: "Replace the hero photo"
type: task
project: "Website"
status: "Blocked"
owner: "Leo"
due: 2026-11-20
blocked: "waiting for the photographer's final files"
---
```

| Field | Meaning |
|---|---|
| `status` | the column the card is in, written exactly as the board names it |
| `priority` | `low`, `medium`, `high` or any text; `high` gets a red edge on the card |
| `order` | a number; cards of a column with one stand in that order, before the cards without |
| `owner` | who does it; a list of names is fine; absent shows «No owner» |
| `due` | `YYYY-MM-DD`; any other text is shown as is and is never overdue |
| `project` | what the example boards filter by; any field can be filtered on |
| `blocked` | why the task cannot move; shown on the card in any column |
| `disposition` | `active` (default), `paused` (marked on the card), `cancelled` (hidden, counted), `completed` |
| `done` | `YYYY-MM-DD` the task was finished; the board sets it when a card enters the done column |

**An empty field is an absent key.** Leave `owner`, `due` or `blocked` out when there is nothing to say; do not write a placeholder such as «not assigned».

A card is overdue when `due` is a date before today, its status is not done, and it is neither `completed` nor `cancelled`.

## A board

```yaml
---
title: Website board
layout: tasks
tasks_filter:
  project: Website
---
```

| Key | Default | Meaning |
|---|---|---|
| `tasks_filter` | all tasks | frontmatter key → value; a list of values means any of them: `owner: [Leo, Sam]` |
| `tasks_columns` | `[Inbox, Planned, In progress, Blocked, Done]` | the columns, left to right; **the last one is the done column** |
| `tasks_done_days` | `14` | done cards older than this many days fold under «Done earlier» |
| `tasks_query` | `"[[tasks_board]]"` | the note query that picks the cards |
| `done` | the last column | statuses that count as finished, e.g. `[Done, Dropped]` |
| `metrics` | Active, Overdue, Blocked | the counts above the columns |

A task whose status is not one of the board's columns is not hidden: it shows in an extra column, «Not a column of this board».

**Your own columns.** Write them in the board's frontmatter, in your language; the task notes use the same words:

```yaml
tasks_columns: ["Входящие", "Запланировано", "В работе", "Заблокировано", "Готово"]
```

**Metrics.** The counts above the columns follow what is on screen: pick an owner or type a search and they change. Pick and name them in `metrics`; `risk: true` paints a non-zero count red:

```yaml
metrics:
  - label: Open
    flag: active
  - label: Late
    flag: overdue
    risk: true
```

**One person's tasks.** A click on a name on a card filters the board to that person and writes `?owner=<name>` into the address, so the filtered board is a link you can send.

**Your own query.** A board with `tasks_query: "[[my_query]]"` shows whatever that note query returns, as long as it has the shape of `queries/tasks_board.md`. Start from a copy of it. The demo's «Overdue everywhere» board is one: every overdue task, whatever its project.

## All boards

```yaml
---
title: All boards
layout: boards
---
```

One row per board: counts per status, overdue, without owner, without a due date, and **needs a decision** — open tasks that are blocked, overdue or have no owner. Boards with the most of those come first.

![[./img/tasks-boards.png]]

## Who can move cards

Only a signed-in admin. Everyone else sees «Sign in to move cards» and the sign-in button in the corner, and the server checks every save.

A move rewrites only the `status` line of the task note (and `done` when the card enters or leaves the done column); every other byte stays. If the note changed in the meantime — in Obsidian, by an agent, on another board — nothing is written and the board reloads the cards.

## From the Kanban template

The [[en/user/kanban|Kanban board template]] keeps a whole board in one note. To move such boards to task notes, `scripts/migrate-kanban-board` in the repository turns each card into a task note and the board into a board note.
