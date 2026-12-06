---
title: Telegram publishing
free: true
home_position: 85
lang_redirect: "[[ru/user/telegram]]"
---

Write posts in Obsidian, publish to your Telegram channel on a schedule or instantly.

### How publishing works

```mermaid
flowchart TD
    A[Create bot in BotFather] --> B[Add bot token in admin panel TG bots]
    B --> C[Create Telegram channel]
    C --> D[Add bot as channel admin<br/>Post messages + Add members]
    D --> E[Write note in Obsidian]
    E --> F[Add telegram_publish_at + telegram_publish_tags]
    F --> G[Sync the note]
    G --> H{Tag matches?}
    H -->|Instant Tag| I[Publish immediately]
    H -->|Scheduled tag| J[Queued until publish_at]
    I --> K[Post live in channel]
    J --> K
```

### Set up a bot

**Create the bot:**

1. Open [@BotFather](https://telegram.me/BotFather) in Telegram
2. Send the command `/newbot`
3. Enter a display name for the bot
4. Enter a username ending in `_bot` (e.g. `myposts_bot`)
5. Copy the token — keep it private

**Add the bot to the admin panel:**

1. Open the admin panel
2. Go to **TG bots**
3. Click **+ Add**
4. Paste the token into the Token field
5. Enter a description, e.g. "Main bot"
6. The system will verify the token and show the bot's name
7. Refresh the page to see the bot in the list

### Connect a Telegram channel

**Create a channel** (public or private — either works).

**Add the bot as admin:**

1. Open the channel settings → Administrators
2. Add your bot
3. Grant two permissions only:
   - Post messages
   - Add members

Publishing needs only "Post messages". "Add members" matters when the same bot also invites readers into a group, see [[en/user/telegram-access]].

**Connect the bot to trip2g first, then add it to the channel.** trip2g learns about a channel from one Telegram event: the bot's status in it changes from "not a member" to member or administrator. trip2g receives that event only for a bot it already knows. So the channel never shows up on the bot's page when:

- the bot was already in the channel before you added its token under **TG bots**;
- you only changed the bot's rights in the channel: that is an administrator-to-administrator change, not a join.

The fix in both cases: remove the bot from the channel completely (in a channel, dismiss it as administrator; in a group, remove it from the members), then add it back as administrator. Open the bot's page in the admin panel and the channel is listed.

### Schedule a post

Add two properties to a note, then sync:

**telegram_publish_at** — the date and time, with seconds

```yaml
telegram_publish_at: 2025-01-15T09:00:00
```

trip2g accepts exactly two forms:

| Form | Example | Time zone |
|------|---------|-----------|
| `YYYY-MM-DDTHH:MM:SS` | `2025-01-15T09:00:00` | the site's **Timezone** setting, UTC if unset |
| RFC 3339, with an offset | `2025-01-15T09:00:00+03:00`, `2025-01-15T09:00:00Z` | the offset in the value |

Quotes around the value make no difference. Anything else is rejected: without seconds (`2025-01-15T09:00`), with a space instead of `T` (`2025-01-15 09:00`), or a date alone (`2025-01-15`). A rejected value does not schedule anything. The sync prints a `WARNING` for it and the note gets a warning in **Admin → Note Warnings**, but the sync CLI still exits with code 0, so a script carries on while no post appears in the queue. To make it fail instead, see [[en/user/telegram#Catch mistakes at sync]].

Obsidian's **Date & time** property writes the value without seconds, which is one of the rejected forms. After picking the date, switch to source mode and add `:00` at the end, or make the property **Text** and type the full value.

**telegram_publish_tags** — type must be **List**

```yaml
telegram_publish_tags:
  - My channel
```

The system matches these tags to channels configured in the admin panel. A note publishes to every channel whose tags overlap.

Sync the note after adding the properties. The post will appear in the queue.

**Where the tags in the admin panel come from.** You do not create publish tags in the admin panel. A tag appears there the first time a note that carries both `telegram_publish_at` and `telegram_publish_tags` is synced. Before any such note exists, the tag list on the bot's page is empty and there is nothing to map a channel to. Two ways to get the tags in:

- Sync the first real post with a future date, then map its tags to channels before that date arrives.
- Sync a note whose date is far in the future, for example `telegram_publish_at: 2099-01-01T00:00:00`, with every tag you plan to use. It stays in the queue and, in practice, never goes out.

A post whose time has come but whose tags are not mapped to any channel waits. It goes out on the scheduler's next run, which happens every minute, after you map one of its tags.

Set the tags before the first publish. Adding a tag to a note that is already published does not deliver it to the newly matched channel — publish state is tracked per note, not per channel. To reach the extra channel, open admin panel → **Telegram posts** → the post → Sent tab → **Reset**, then sync again. Reset deletes the post from every channel it already reached and re-sends it with new message IDs, so links to the old post break.

### Preview a post instantly

Give a private test channel an Instant Tag and a note carrying that tag arrives there the moment you sync it, so you see the finished post before your readers do. See [[en/user/telegram-instant]].

### Check post status

Go to admin panel → **Telegram posts**.

- Date in the past → post already sent
- Date in the future → post is queued

Click a queued post to send it immediately. Click a sent post → open the Sent tab → click **Reset** to delete it from the channel and re-queue it.

The post page shows a **Status**:

| Status | Meaning |
|--------|---------|
| Pending | The publish time has not come yet |
| Scheduled | The publish time has passed and the post has not gone out yet: it goes out on the next scheduler run, or waits for a channel to be mapped to one of its tags |
| Requires attention | The post content has warnings, such as text over the limit; they are listed under **Warnings** |
| Outdated | The publish time was already in the past when the note was first synced; the post still goes out on the next scheduler run |
| Sent | The post was handed to Telegram |

The list shows unsent posts. Tick **Show Sent** to see the rest.

### When a post fails

If Telegram refuses a post, for example because the bot was removed from the channel, the error is shown under **Last Error** on the post page. The status can still read Sent: a post is marked sent when it is handed over, before Telegram answers.

While **Last Error** is set, the scheduler skips the post. Syncing the note again does not clear it, and neither does **Reset**: only a successful send does. To retry:

1. Fix the cause, for example add the bot back to the channel.
2. Open the post and click **Send Now**. It sends to every channel the post's tags map to. A channel that already has the post is skipped, so nothing is sent twice.

A failed instant preview sets **Last Error** too, and holds back the scheduled post. If you do not want to publish yet, fix the cause and sync the note with a change: the preview is sent again, and when it succeeds **Last Error** is cleared.

### Catch mistakes at sync

A value trip2g cannot use does not stop the sync. A `telegram_publish_at` without seconds, or a note with only one of the two properties, prints a `WARNING` in the sync output ("failed to parse telegram_publish_at…", "incomplete telegram publish metadata…"), but the sync CLI still exits with code 0. A script or an AI agent that checks the exit code carries on, and the post never goes out.

[[en/user/validators|Validators]] turn these mistakes into errors: `CRITICAL` in the output and exit code 1. Two notes and one patch per folder are enough.

`validators/telegram_post.md` checks that both properties are present, that the date has seconds (with or without an offset), and that every tag is in the list of tags you have mapped to channels. Edit `tags` to match yours:

````
A Telegram post has both publish properties, a date with seconds,
and only tags that are mapped to a channel.

```jsonnet
local tags = ['news', 'announcements'];
local re = std.native('regexMatch');
local hasAt = std.objectHas(meta, 'telegram_publish_at');
local hasTags = std.objectHas(meta, 'telegram_publish_tags');
local at = std.get(meta, 'telegram_publish_at', null);
local t = std.get(meta, 'telegram_publish_tags', null);
local plain = '^\\d{4}-\\d{2}-\\d{2}T\\d{2}:\\d{2}:\\d{2}$';
local offset = '^\\d{4}-\\d{2}-\\d{2}T\\d{2}:\\d{2}:\\d{2}'
  + '(\\.\\d+)?(Z|[+-]\\d{2}:\\d{2})$';
local okAt = std.isString(at) && (re(plain, at) || re(offset, at));
local err(msg) = {level: 'error', msg: msg};

(
  if hasAt && !hasTags
  then [err('telegram_publish_at without telegram_publish_tags: '
            + 'the post will not be sent')]
  else []
) + (
  if hasTags && !hasAt
  then [err('telegram_publish_tags without telegram_publish_at: '
            + 'the post will not be sent')]
  else []
) + (
  if hasAt && !okAt
  then [err('telegram_publish_at needs seconds, '
            + 'e.g. 2026-12-08T10:00:00')]
  else []
) + (
  if hasTags && std.isArray(t)
  then [err('unknown tag ' + std.toString(x))
        for x in t if !std.member(tags, x)]
  else []
)
```
````

`validators/telegram_import.md` guards a folder of [[en/user/telegram-import|imported]] posts. An imported note has a date in the past, so giving it `telegram_publish_tags` would post it to the channel a second time:

````
An imported post must not get publish tags: its date is in the past,
so it would be posted to the channel a second time.

```jsonnet
if std.objectHas(meta, 'telegram_publish_tags')
then [{
  level: 'error',
  msg: 'imported post with telegram_publish_tags: '
    + 'it would be posted again',
}]
else []
```
````

Attach each to its folder with a [[en/user/frontmatter-patches|frontmatter patch]], the same way as in [[en/user/validators#One validator, many notes]]. Your posts in `posts/`:

````
---
type: frontmatter-patch
include: ["posts/**"]
---

Every note in posts/ is checked as a Telegram post.

```jsonnet
local own = std.get(meta, 'validate', []);
local list = if std.isString(own) then [own] else own;
{ validate: list + ['[[telegram_post]]'] }
```
````

The imported archive in `channel/`:

````
---
type: frontmatter-patch
include: ["channel/**"]
---

The imported channel archive must never be published again.

```jsonnet
local own = std.get(meta, 'validate', []);
local list = if std.isString(own) then [own] else own;
{ validate: list + ['[[telegram_import]]'] }
```
````

A post with `telegram_publish_at: 2026-12-08T10:00` now fails the sync:

```
posts/launch.md
  [CRITICAL] validate validators/telegram_post.md: telegram_publish_at needs seconds, e.g. 2026-12-08T10:00:00
```

The note is still saved; the error is there so the script stops and fixes it. `trip2g lint` runs the same checks locally, see [[en/user/lint]].

### Editing published posts

After a post is published, sync an updated note and the post updates in the channel automatically.

```mermaid
flowchart TD
    E[Want to change a published post] --> Q{What changes?}
    Q -->|Text, formatting,<br/>links, lists| A[Edit note in Obsidian -> Sync<br/>Post updates automatically]
    Q -->|Photos, videos, post type,<br/>number of album photos| B[Open post in admin -> Reset]
    Q -->|Rename the note| B
    B --> C[Edit note in Obsidian]
    C --> D[Sync again<br/>Re-queued and published]
```

**What can be edited:**

- Text content
- Formatting (bold, italic, code)
- Links and lists

**What cannot be changed:**

- Photos and videos — Telegram freezes media after publication
- Post type — you cannot add media to a text post or remove media from a photo post
- Number of photos in an album

To change media or post type: go to admin panel → find the post → click **Reset** → edit the note in Obsidian → sync again.

**Renaming notes:** The system identifies posts by file path and name. Renaming a note creates a second post. If you must rename a published note, reset it first, rename, then sync.

### Post types and limits

The system determines post type from the note's content automatically:

| Post type | Condition | Text limit |
|-----------|-----------|------------|
| Text post | No media in note | 4,096 characters |
| Photo post | 1 media file | 1,024 characters (caption) |
| Album | 2–10 media files | 1,024 characters (caption) |

The limit is measured on visible text — formatting tags are not counted. If the limit is exceeded, a warning appears in the admin panel and the post gets the status Requires attention. The post is not held back: at its time it goes out with the text cut at the limit and ending in an ellipsis. Shorten the note before then.

If a note has more than 10 media files, the system uses the first 10.

### Formatting in posts

Write in Markdown — the service converts it to Telegram formatting.

| Element | Syntax |
|---------|--------|
| Bold | `**bold**` |
| Italic | `*italic*` |
| Bold italic | `***bold italic***` |
| Strikethrough | `~~strikethrough~~` |
| Inline code | `` `code` `` |
| Underline | `<u>underline</u>` |
| Spoiler | `==spoiler==` |
| Code block | ` ```python ... ``` ` |
| Blockquote | `> quote` |
| Collapsible blockquote | `> quote||` |
| Link | `[text](https://example.com)` |
| Wikilink to published note | `[[note-name]]` → becomes a link |
| Wikilink to unpublished note | `[[note-name]]` → becomes underlined text |

When a wikilink points to an unpublished note that has a scheduled `telegram_publish_at`, the system appends a "Coming soon" block to the post automatically.

**What is not supported:**

- Tables
- Nested lists
- Regular images embedded in text (use media attachments instead)
- Unknown HTML tags (only `<u>` is supported)

Notes containing unsupported elements will not publish. A warning appears in the admin panel post list.

### Scheduling tips

- Write a week of posts in advance, set dates, sync once — they publish automatically at the scheduled times
- Keep posts in a dedicated folder to avoid accidentally renaming published notes
- Always preview in a test channel before publishing to your main channel

### Related

- [[en/user/publishing]] — property types and how to use `telegram_publish_at` and `telegram_publish_tags` correctly
- [[en/user/telegram-accounts]] — publish as a Telegram account: longer captions and custom emoji with Premium
- [[en/user/telegram-access]] — link a group to a subgraph: members read gated notes, subscribers join the group
- [[en/user/telegram-api]] — the same setup and recovery through the admin GraphQL API, without the admin panel
- [[en/user/monetization]] — gate content by Telegram group membership or third-party subscriptions
